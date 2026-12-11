// Copyright (c) 2022-2024 Winlin
//
// SPDX-License-Identifier: MIT
package main

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	// From ossrs.
	"github.com/ossrs/go-oryx-lib/errors"
	ohttp "github.com/ossrs/go-oryx-lib/http"
	"github.com/ossrs/go-oryx-lib/logger"

	// Use v8 because we use Go 1.16+, while v9 requires Go 1.18+
	"github.com/go-redis/redis/v8"
	"github.com/google/uuid"
)

var forwardWorker *ForwardWorker

const (
	forwardStateIdle        = "idle"
	forwardStateWaiting     = "waiting_input"
	forwardStateRunning     = "running"
	forwardStateRetrying    = "retrying"
	forwardStateDegraded    = "degraded"
	forwardMaxRetryDelay    = 60 * time.Second
	forwardBaseRetryDelay   = 3500 * time.Millisecond
	forwardCircuitThreshold = 5

	// Whether to restart the fanout when the program publisher changes. Experiment C (see
	// docs) showed that NOT restarting leaves the fanout stuck with no output frames after the
	// program is republished, so the restart is required; the multi-second gap remains until
	// the program publisher itself can change without republishing (design B).
	forwardFanoutRestartOnSwitch = true

	// A fanout that restarts because the program publisher was replaced is not a failure, but a
	// repetition is a symptom: the downstream never stays connected. Six restarts in ten minutes
	// raises a warning once per window instead of hiding behind a green "running" state.
	forwardFanoutStormWindow = 10 * time.Minute
	forwardFanoutStormCount  = 6
)

// errProgramNotReady means the source just went live but the program is not published yet;
// this is a short wait before the fanout can read it, not a forwarding failure.
var errProgramNotReady = errors.New("program not ready")

type ForwardWorker struct {
	cancel context.CancelFunc
	wg     sync.WaitGroup

	// The program worker keeps the internal program streams alive, so that downstream
	// forwarding is not interrupted when a source stream goes offline, see
	// docs/forward-program-bus.md.
	programWorker *ProgramWorker

	// The tasks we have started to forward streams,, key is platform in string, value is *ForwardTask.
	tasks sync.Map

	// bootTestCleaned gates the "disable TEST targets on boot" rule to the FIRST load. The same
	// loadTasks() runs every few seconds; applying it there too disabled test targets right after a
	// test tool enabled them.
	bootTestCleaned bool
}

func NewForwardWorker() *ForwardWorker {
	return &ForwardWorker{programWorker: NewProgramWorker()}
}

func (v *ForwardWorker) GetTask(platform string) *ForwardTask {
	if task, loaded := v.tasks.Load(platform); loaded {
		return task.(*ForwardTask)
	}
	return nil
}

// RemoveTask stops the running FFmpeg process of the task if exists, then removes it
// from the worker. Both the task loop and its FFmpeg attempt are cancelled so a
// removed target cannot leave an idle loop running with stale configuration.
func (v *ForwardWorker) RemoveTask(platform string) {
	if task := v.GetTask(platform); task != nil {
		task.lock.Lock()
		task.removed = true
		if task.loopCancel != nil {
			task.loopCancel()
		}
		task.config.Enabled = false
		if task.cancel != nil {
			task.cancel()
		}
		task.lock.Unlock()
	}

	v.tasks.Delete(platform)
}

// scheduleEndStop stops a target once the end screen has been up for grace seconds. It re-reads the
// config when the timer fires, so a cancel-end (or a new end press) wins and no stale timer can cut a
// target that resumed.
func (v *ForwardWorker) scheduleEndStop(ctx context.Context, platform string, endedAt int64, graceSeconds int) {
	if graceSeconds <= 0 {
		graceSeconds = 30
	}
	go func() {
		timer := time.NewTimer(time.Duration(graceSeconds) * time.Second)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}

		config, err := rdb.HGet(ctx, SRS_FORWARD_CONFIG, platform).Result()
		if err != nil {
			if err != redis.Nil {
				logger.Wf(ctx, "end stop hget err platform=%v %+v", platform, err)
			}
			return
		}
		var conf ForwardConfigure
		if err := json.Unmarshal([]byte(config), &conf); err != nil {
			logger.Wf(ctx, "end stop unmarshal err platform=%v %+v", platform, err)
			return
		}
		// Only stop the end press this timer belongs to.
		if !conf.Ended || conf.EndedAt != endedAt {
			logger.Tf(ctx, "end stop skipped, platform=%v ended=%v", platform, conf.Ended)
			return
		}

		conf.Ended = false
		conf.EndedAt = 0
		conf.Enabled = false
		if b, err := json.Marshal(&conf); err == nil {
			if err := rdb.HSet(ctx, SRS_FORWARD_CONFIG, platform, string(b)).Err(); err != nil && err != redis.Nil {
				logger.Wf(ctx, "end stop hset err platform=%v %+v", platform, err)
			}
		}
		if task := v.GetTask(platform); task != nil {
			task.addEvent("end-stop", fmt.Sprintf("end screen held %vs", graceSeconds))
			task.raiseAlert("end-stop", "info", alertMessage("結束畫面已播放 %v 秒，目標已停止", graceSeconds))
			if err := task.Restart(ctx); err != nil {
				logger.Wf(ctx, "end stop restart err platform=%v %+v", platform, err)
			}
		}
		logger.Tf(ctx, "forward end stop, platform=%v grace=%vs", platform, graceSeconds)
	}()
}

// forwardMasterEnabled reports the global forward switch. When it is off, every forward is
// paused regardless of each target's own enabled preference, so "stop all" does not discard the
// user's chosen set of platforms.
func forwardMasterEnabled(ctx context.Context) bool {
	if v, err := rdb.Get(ctx, SRS_FORWARD_ENABLED).Result(); err != nil && err != redis.Nil {
		logger.Wf(ctx, "ignore forward master get err %+v", err)
	} else if v == "false" {
		return false
	}
	return true
}

func (v *ForwardWorker) Handle(ctx context.Context, handler *http.ServeMux) error {
	ep := "/terraform/v1/ffmpeg/forward/secret"
	logger.Tf(ctx, "Handle %v", ep)
	handler.Handle(ep, middlewareAuthTokenInBody(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			var action string
			var userConf ForwardConfigure
			if err := ParseBody(ctx, r.Body, &struct {
				Action *string `json:"action"`
				*ForwardConfigure
			}{
				Action: &action, ForwardConfigure: &userConf,
			}); err != nil {
				return errors.Wrapf(err, "parse body")
			}

			allowedActions := []string{"update", "delete", "toggle", "end", "cancel-end", "metrics", "sessions", "timing", "origin", "alerts", "alerts-ack"}
			allowedPlatforms := []string{"wx", "bilibili", "kuaishou"}
			if action != "" {
				if !slicesContains(allowedActions, action) {
					return errors.Errorf("invalid action=%v", action)
				}

				// Alerts are global (a program stall affects every target on that source), so they
				// are handled before the per-target platform check.
				if action == "alerts" {
					alerts, unread, ackAt, err := queryForwardAlerts(ctx, userConf.Platform, 0)
					if err != nil {
						return err
					}
					ohttp.WriteData(ctx, w, r, map[string]interface{}{
						"alerts": alerts, "unread": unread, "ackAt": ackAt,
					})
					return nil
				}
				if action == "alerts-ack" {
					if err := ackForwardAlerts(ctx); err != nil {
						return err
					}
					ohttp.WriteData(ctx, w, r, nil)
					return nil
				}

				if userConf.Platform == "" {
					return errors.New("no platform")
				}

				// Platform should be specified platforms, or starts with forwarding-.
				if !slicesContains(allowedPlatforms, userConf.Platform) && !strings.Contains(userConf.Platform, "forwarding-") {
					return errors.Errorf("invalid platform=%v", userConf.Platform)
				}

				// Only update requires the target server; delete works by platform only.
				if action == "update" && userConf.Server == "" {
					return errors.New("no server")
				}

				// A custom target must own its key: renaming a built-in slot made the internal key
				// (bilibili) disagree with the label (RStream) in every diagnostic. The migration
				// moves legacy entries; new ones are refused here.
				if action == "update" && userConf.Customed && slicesContains(forwardBuiltinPlatforms, userConf.Platform) {
					return errors.Errorf("custom target must use its own forwarding- key, not the built-in %v", userConf.Platform)
				}
			}

			switch action {
			case "update":
				// Allow pasting a full RTMP(S) ingest URL into the Server field, split it
				// into server and secret automatically.
				userConf.Server, userConf.Secret = NormalizeRTMPConfig(userConf.Server, userConf.Secret)

				// Validate the failover mode, empty means the default hold-last-frame.
				if userConf.Failover != "" && userConf.Failover != forwardFailoverHold &&
					userConf.Failover != forwardFailoverSlate {
					return errors.Errorf("invalid failover=%v", userConf.Failover)
				}

				var targetConf ForwardConfigure
				if config, err := rdb.HGet(ctx, SRS_FORWARD_CONFIG, userConf.Platform).Result(); err != nil && err != redis.Nil {
					return errors.Wrapf(err, "hget %v %v", SRS_FORWARD_CONFIG, userConf.Platform)
				} else {
					isNewConfig := config == ""
					if isNewConfig && isForwardCustomPlatform(userConf.Platform, userConf.Customed) {
						if err := ensureForwardCustomLimit(ctx); err != nil {
							return err
						}
					}
					if config != "" {
						if err = json.Unmarshal([]byte(config), &targetConf); err != nil {
							return errors.Wrapf(err, "unmarshal %v", config)
						}
					}
					if err = targetConf.Update(&userConf); err != nil {
						return errors.Wrapf(err, "update %v with %v", targetConf.String(), userConf.String())
					} else if newB, err := json.Marshal(&targetConf); err != nil {
						return errors.Wrapf(err, "marshal %v", targetConf.String())
					} else if err = rdb.HSet(ctx, SRS_FORWARD_CONFIG, userConf.Platform, string(newB)).Err(); err != nil && err != redis.Nil {
						return errors.Wrapf(err, "hset %v %v %v", SRS_FORWARD_CONFIG, userConf.Platform, string(newB))
					}
				}

				// Restart the forwarding if exists.
				if task := v.GetTask(userConf.Platform); task != nil {
					if err := task.Restart(ctx); err != nil {
						return errors.Wrapf(err, "restart task %v", userConf.String())
					}
				}

				ohttp.WriteData(ctx, w, r, nil)
				logger.Tf(ctx, "Forward update secret ok")
				return nil
			case "toggle":
				// Enable/disable one target without resending its (possibly secret) full config.
				if userConf.Platform == "" {
					return errors.Errorf("invalid platform=%v", userConf.Platform)
				}
				var toggleConf ForwardConfigure
				if config, err := rdb.HGet(ctx, SRS_FORWARD_CONFIG, userConf.Platform).Result(); err != nil && err != redis.Nil {
					return errors.Wrapf(err, "hget %v %v", SRS_FORWARD_CONFIG, userConf.Platform)
				} else if config == "" {
					return errors.Errorf("no such platform=%v", userConf.Platform)
				} else if err = json.Unmarshal([]byte(config), &toggleConf); err != nil {
					return errors.Wrapf(err, "unmarshal %v", config)
				}
				toggleConf.Enabled = userConf.Enabled
				if newB, err := json.Marshal(&toggleConf); err != nil {
					return errors.Wrapf(err, "marshal %v", toggleConf.String())
				} else if err = rdb.HSet(ctx, SRS_FORWARD_CONFIG, userConf.Platform, string(newB)).Err(); err != nil && err != redis.Nil {
					return errors.Wrapf(err, "hset %v %v %v", SRS_FORWARD_CONFIG, userConf.Platform, string(newB))
				}
				if task := v.GetTask(userConf.Platform); task != nil {
					if err := task.Restart(ctx); err != nil {
						return errors.Wrapf(err, "restart task %v", userConf.Platform)
					}
				}
				ohttp.WriteData(ctx, w, r, nil)
				logger.Tf(ctx, "forward toggle ok, platform=%v enabled=%v", userConf.Platform, userConf.Enabled)
				return nil
			case "end", "cancel-end":
				// Manually end (or cancel ending) one target. Ending shows the end text for
				// endGraceSeconds, then stops this target; cancelling resumes normal forwarding.
				if userConf.Platform == "" {
					return errors.Errorf("invalid platform=%v", userConf.Platform)
				}
				var endConf ForwardConfigure
				if config, err := rdb.HGet(ctx, SRS_FORWARD_CONFIG, userConf.Platform).Result(); err != nil && err != redis.Nil {
					return errors.Wrapf(err, "hget %v %v", SRS_FORWARD_CONFIG, userConf.Platform)
				} else if config == "" {
					return errors.Errorf("no such platform=%v", userConf.Platform)
				} else if err = json.Unmarshal([]byte(config), &endConf); err != nil {
					return errors.Wrapf(err, "unmarshal %v", config)
				}
				// Only the composite publisher can render the end screen. A hold target is a plain
				// -c copy relay, so it has no picture to change: stop it immediately instead of
				// pretending. This asymmetry is why the UI must say which state is on screen.
				var endTask *ForwardTask
				endTask = v.GetTask(userConf.Platform)
				canRenderEnd := false
				if endTask != nil {
					if bus := endTask.programBus(); bus != nil && bus.currentMode() == programModeComposite {
						canRenderEnd = true
					}
				}

				if action == "end" {
					endConf.Ended = true
					endConf.EndedAt = time.Now().Unix()
					// Keep publishing for a composite target so the end text can be seen; the grace
					// timer below stops it. A hold target stops right away.
					endConf.Enabled = canRenderEnd
				} else {
					endConf.Ended = false
					endConf.EndedAt = 0
					endConf.Enabled = true
				}
				if newB, err := json.Marshal(&endConf); err != nil {
					return errors.Wrapf(err, "marshal %v", endConf.String())
				} else if err = rdb.HSet(ctx, SRS_FORWARD_CONFIG, userConf.Platform, string(newB)).Err(); err != nil && err != redis.Nil {
					return errors.Wrapf(err, "hset %v %v %v", SRS_FORWARD_CONFIG, userConf.Platform, string(newB))
				}
				if endTask != nil {
					slateConf := forwardSlateConfigLoad(ctx)
					if canRenderEnd {
						// The end text is part of the program's filtergraph, and the runtime switch
						// path (FFmpeg's zmq filter) does not work in this image: the filter binds no
						// socket and no target name applies a command. So the program is rebuilt with
						// the end text baked in, which costs a short downstream gap (~5s) at the very
						// end of a broadcast — acceptable, and the fanout reattaches on the program
						// generation change.
						screenText := slateConf.Text
						if endConf.Ended {
							screenText = slateConf.EndText
						}
						endTask.addEvent("end-screen", fmt.Sprintf("text=%v grace=%vs", screenText, slateConf.EndGraceSeconds))
					}

					// Always restart. Cancelling must bring the target back even when the program bus
					// is gone (the target already stopped) or the mode is hold: writing the config
					// alone left it idle, which is why 取消結束 appeared to do nothing.
					if err := endTask.Restart(ctx); err != nil {
						return errors.Wrapf(err, "restart task %v", userConf.Platform)
					}

					if endConf.Ended && canRenderEnd {
						v.scheduleEndStop(ctx, userConf.Platform, endConf.EndedAt, slateConf.EndGraceSeconds)
					}
				}
				ohttp.WriteData(ctx, w, r, nil)
				logger.Tf(ctx, "forward %v ok, platform=%v", action, userConf.Platform)
				return nil
			case "metrics":
				// Return the sampled history for one target (newest first in Redis, reversed here).
				if userConf.Platform == "" {
					return errors.Errorf("invalid platform=%v", userConf.Platform)
				}
				key := fmt.Sprintf("%v:%v", SRS_FORWARD_METRICS, userConf.Platform)
				items, err := rdb.LRange(ctx, key, 0, -1).Result()
				if err != nil && err != redis.Nil {
					return errors.Wrapf(err, "lrange %v", key)
				}
				samples := make([]map[string]interface{}, 0, len(items))
				for i := len(items) - 1; i >= 0; i-- {
					var m map[string]interface{}
					if err := json.Unmarshal([]byte(items[i]), &m); err == nil {
						samples = append(samples, m)
					}
				}
				ohttp.WriteData(ctx, w, r, samples)
				return nil
			case "sessions":
				// Return the persisted run history for one target, newest first. This survives a
				// restart, unlike the in-memory event timeline and log ring.
				if userConf.Platform == "" {
					return errors.Errorf("invalid platform=%v", userConf.Platform)
				}
				sessions, err := queryForwardSessions(ctx, userConf.Platform)
				if err != nil {
					return err
				}
				ohttp.WriteData(ctx, w, r, sessions)
				return nil
			case "origin":
				// O5: list the retained raw source archives for this target's bound source.
				target := v.GetTask(userConf.Platform)
				if target == nil {
					return errors.Errorf("unknown platform=%v", userConf.Platform)
				}
				app, stream := target.timingSource()
				if app == "" || stream == "" {
					ohttp.WriteData(ctx, w, r, map[string]interface{}{"files": []interface{}{}})
					return nil
				}
				ohttp.WriteData(ctx, w, r, map[string]interface{}{
					"source": fmt.Sprintf("%v/%v", app, stream),
					"files":  forwardOriginFiles(app, stream),
				})
				return nil
			case "timing":
				// List the retained source-timing captures (original PTS/DTS per packet) for one
				// target. These are written to the data volume and pruned to the newest runs.
				if userConf.Platform == "" {
					return errors.Errorf("invalid platform=%v", userConf.Platform)
				}
				runs, err := queryForwardTiming(ctx, userConf.Platform)
				if err != nil {
					return err
				}
				ohttp.WriteData(ctx, w, r, runs)
				return nil
			case "delete":
				// Only custom forwarding configs are removable, built-in platforms are protected.
				if !strings.Contains(userConf.Platform, "forwarding-") {
					return errors.Errorf("invalid platform=%v", userConf.Platform)
				}

				if err := rdb.HDel(ctx, SRS_FORWARD_CONFIG, userConf.Platform).Err(); err != nil && err != redis.Nil {
					return errors.Wrapf(err, "hdel %v %v", SRS_FORWARD_CONFIG, userConf.Platform)
				}
				// Also drop the persisted task record: leaving it behind made Start() resurrect the
				// deleted target (with its old input/output) on the next restart, which polluted
				// later test runs.
				if err := rdb.HDel(ctx, SRS_FORWARD_TASK, userConf.Platform).Err(); err != nil && err != redis.Nil {
					logger.Wf(ctx, "ignore forward task hdel err %+v", err)
				}
				v.RemoveTask(userConf.Platform)
				clearForwardSessionCurrent(ctx, userConf.Platform)
				// The per-target history keys outlived the target and showed up as orphans in Redis
				// (and in the console, attached to nothing).
				for _, k := range []string{
					fmt.Sprintf("%v:%v", SRS_FORWARD_METRICS, userConf.Platform),
					fmt.Sprintf("%v:%v", SRS_FORWARD_SESSIONS, userConf.Platform),
				} {
					if err := rdb.Del(ctx, k).Err(); err != nil && err != redis.Nil {
						logger.Wf(ctx, "ignore forward delete del %v err %+v", k, err)
					}
				}
				// Also disconnect the SRS publisher so no stale stream/client is left behind.
				kickForwardStreams(ctx, "live", userConf.Secret)

				ohttp.WriteData(ctx, w, r, nil)
				logger.Tf(ctx, "forward delete config ok, platform=%v", userConf.Platform)
				return nil
			default:
				confObjs := make(map[string]*ForwardConfigure)
				if configs, err := rdb.HGetAll(ctx, SRS_FORWARD_CONFIG).Result(); err != nil && err != redis.Nil {
					return errors.Wrapf(err, "hgetall %v", SRS_FORWARD_CONFIG)
				} else {
					for k, v := range configs {
						var obj ForwardConfigure
						if err = json.Unmarshal([]byte(v), &obj); err != nil {
							return errors.Wrapf(err, "unmarshal %v %v", k, v)
						}
						confObjs[k] = &obj
					}
				}

				ohttp.WriteData(ctx, w, r, confObjs)
				logger.Tf(ctx, "forward query configures ok")
				return nil
			}
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})))

	// The global forward switch: query or toggle whether all forwarding is paused, without
	// changing each target's own enabled preference.
	ep = "/terraform/v1/ffmpeg/forward/enabled"
	logger.Tf(ctx, "Handle %v", ep)
	handler.Handle(ep, middlewareAuthTokenInBody(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			var action string
			enabled := true
			if err := ParseBody(ctx, r.Body, &struct {
				Action  *string `json:"action"`
				Enabled *bool   `json:"enabled"`
			}{Action: &action, Enabled: &enabled}); err != nil {
				return errors.Wrapf(err, "parse body")
			}

			switch action {
			case "", "query":
				ohttp.WriteData(ctx, w, r, &struct {
					Enabled bool `json:"enabled"`
				}{Enabled: forwardMasterEnabled(ctx)})
			case "update":
				if err := rdb.Set(ctx, SRS_FORWARD_ENABLED, fmt.Sprintf("%v", enabled), 0).Err(); err != nil && err != redis.Nil {
					return errors.Wrapf(err, "set %v", SRS_FORWARD_ENABLED)
				}
				// Apply immediately: a task only re-checks the switch between FFmpeg runs, so a
				// running forward must be restarted to pause it (otherwise the pause appears to
				// do nothing until the current run ends).
				v.tasks.Range(func(_, tv interface{}) bool {
					if task, ok := tv.(*ForwardTask); ok {
						if err := task.Restart(ctx); err != nil {
							logger.Wf(ctx, "forward restart for master switch err %+v", err)
						}
					}
					return true
				})
				ohttp.WriteData(ctx, w, r, &struct {
					Enabled bool `json:"enabled"`
				}{Enabled: enabled})
				logger.Tf(ctx, "forward master switch enabled=%v", enabled)
			default:
				return errors.Errorf("invalid action=%v", action)
			}
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})))

	// The fallback slate configuration: timezone of the clock, the explanatory text, and whether
	// to stop a forward after the source has been offline for a while.
	ep = "/terraform/v1/ffmpeg/forward/slate"
	logger.Tf(ctx, "Handle %v", ep)
	handler.Handle(ep, middlewareAuthTokenInBody(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			var action string
			conf := defaultForwardSlateConfig()
			if err := ParseBody(ctx, r.Body, &struct {
				Action *string `json:"action"`
				*forwardSlateConfig
			}{Action: &action, forwardSlateConfig: &conf}); err != nil {
				return errors.Wrapf(err, "parse body")
			}

			switch action {
			case "", "query":
				ohttp.WriteData(ctx, w, r, forwardSlateConfigLoad(ctx))
			case "update":
				if err := forwardSlateConfigSave(ctx, conf); err != nil {
					return err
				}
				// The default is a policy, not a stored value: rebuild the sources that changed.
				if v.programWorker != nil {
					v.programWorker.ReapplyFailover(ctx)
				}
				ohttp.WriteData(ctx, w, r, forwardSlateConfigLoad(ctx))
			default:
				return errors.Errorf("invalid action=%v", action)
			}
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})))

	// Per-source failover override. The program bus is per source, so this is the level at which
	// hold (direct relay) vs slate (composite) can actually differ.
	ep = "/terraform/v1/ffmpeg/forward/source"
	logger.Tf(ctx, "Handle %v", ep)
	handler.Handle(ep, middlewareAuthTokenInBody(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			var action string
			body := struct {
				Action   *string `json:"action"`
				Source   string  `json:"source"`
				Failover string  `json:"failover"`
			}{Action: &action}
			if err := ParseBody(ctx, r.Body, &body); err != nil {
				return errors.Wrapf(err, "parse body")
			}
			conf := struct {
				Source   string
				Failover string
			}{Source: body.Source, Failover: body.Failover}
			app, stream, ok := splitProgramKey(conf.Source)
			if !ok {
				return errors.Errorf("invalid source=%v", conf.Source)
			}
			switch action {
			case "", "query":
				override := forwardSourceFailoverOverride(ctx, app, stream)
				effective, level := resolveForwardFailover(ctx, app, stream)
				ohttp.WriteData(ctx, w, r, map[string]interface{}{
					"source": conf.Source, "override": override,
					"effective": effective, "level": level,
				})
			case "update":
				if err := forwardSourceFailoverSave(ctx, app, stream, conf.Failover); err != nil {
					return err
				}
				if v.programWorker != nil {
					v.programWorker.ReapplyFailover(ctx)
				}
				effective, level := resolveForwardFailover(ctx, app, stream)
				ohttp.WriteData(ctx, w, r, map[string]interface{}{
					"source": conf.Source, "effective": effective, "level": level,
				})
			default:
				return errors.Errorf("invalid action=%v", action)
			}
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})))

	ep = "/terraform/v1/ffmpeg/forward/streams"
	logger.Tf(ctx, "Handle %v", ep)
	handler.Handle(ep, middlewareAuthTokenInBody(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			res := make([]map[string]interface{}, 0)
			if configItems, err := rdb.HGetAll(ctx, SRS_FORWARD_CONFIG).Result(); err != nil && err != redis.Nil {
				return errors.Wrapf(err, "hgetall %v", SRS_FORWARD_CONFIG)
			} else if len(configItems) > 0 {
				for k, configItem := range configItems {
					var config ForwardConfigure
					if err = json.Unmarshal([]byte(configItem), &config); err != nil {
						return errors.Wrapf(err, "unmarshal %v %v", k, configItem)
					}

					task := v.GetTask(config.Platform)
					status := ForwardTaskStatus{State: forwardStateIdle}
					if task != nil {
						status = task.queryStatus()
					}

					elem := map[string]interface{}{
						"test":           forwardIsTestTarget(config.Label),
						"platform":       config.Platform,
						"enabled":        config.Enabled,
						"custom":         config.Customed,
						"label":          config.Label,
						"status":         status.State,
						"loopRunning":    status.LoopRunning,
						"loopPhase":      status.LoopPhase,
						"loopUpdated":    status.LoopUpdated,
						"loopExitReason": status.LoopExitReason,
						"normalize":      config.Normalize,
					}
					if status.Input != "" {
						elem["stream"] = status.Input
						// The local output stream name (safe, no secret), so the console can offer a
						// direct preview of the forwarded picture for local targets.
						if task != nil {
							if own := task.ownOutputStream(); own != "" {
								elem["ownStream"] = own
							}
						}
					}
					if status.Program != "" {
						elem["program"] = status.Program
					}
					if status.ProgramMode != "" {
						elem["programMode"] = status.ProgramMode
						elem["programFailover"] = status.ProgramFailover
						// The fallback is active when the program is holding the last frame or
						// showing the slate because the source is temporarily offline.
						// "fallback" means the program is currently showing the last frame / slate because the source
						// dropped. When the target is idle (no source ever selected, or stopped) there is no fallback —
						// otherwise a restarted server would show "來源中斷" for targets that never started.
						elem["fallback"] = status.State == forwardStateRunning && !status.ProgramSourceActive
						// One explicit screen state instead of leaving the operator to combine "fallback"
						// with the end countdown: the end screen wins whenever a target is ended, because
						// that is what the program is asked to render.
						screen := "live"
						secondsLeft := int64(0)
						if status.Ended && status.EndedAt > 0 {
							screen = "ending"
							grace := status.EndGraceSecs
							if grace <= 0 {
								grace = forwardSlateConfigLoad(ctx).EndGraceSeconds
							}
							if remain := status.EndedAt + int64(grace) - time.Now().Unix(); remain > 0 {
								secondsLeft = remain
							}
						} else if status.State == forwardStateRunning && !status.ProgramSourceActive {
							screen = "source-lost"
						}
						elem["programScreen"] = screen
						if secondsLeft > 0 {
							elem["endSecondsLeft"] = secondsLeft
						}
						// The program bus hides the outage from the downstream platform: it keeps a
						// frozen frame, so remote viewers/platforms cannot tell. The duration is the
						// compensation — the operator can see how long the blind spot has lasted and
						// when the offline auto-stop will cut the target.
						if status.State == forwardStateRunning && !status.ProgramSourceActive {
							if task != nil {
								if bus := task.programBus(); bus != nil {
									elem["fallbackSeconds"] = int64(bus.sourceInactiveFor().Seconds())
								}
							}
							if conf := forwardSlateConfigLoad(ctx); conf.OfflineStopEnabled {
								elem["offlineStopMinutes"] = conf.OfflineStopMinutes
							}
						}
					}
					if pm := status.ProgramMetrics; pm != nil && pm.UpdatedAt != "" {
						elem["programMetrics"] = pm
					}
					// Measured A/V sync of the program. Sent only after a probe produced a verdict, so
					// the UI can never show a fabricated 0 as if it had been measured.
					// Sent as soon as an offset exists: the UI shows "sampling" until enough baseline has
					// accumulated for a trustworthy skew, instead of a number that moves by tens of ms.
					if status.ProgramAVUpdatedAt != "" {
						elem["programAVOffsetMS"] = status.ProgramAVOffsetMS
						elem["programAVSkewPerMin"] = status.ProgramAVSkewPerMin
						elem["programAVSamples"] = status.ProgramAVSamples
						elem["programAVUpdatedAt"] = status.ProgramAVUpdatedAt
					}
					elem["programSwitches"] = status.ProgramSwitches
					if status.ProgramPlan != "" {
						elem["programPlan"] = status.ProgramPlan
						elem["programPlanReason"] = status.ProgramPlanReason
					}
					if status.ProgramSourceActive {
						elem["programSourceCFR"] = status.ProgramSourceCFR
						elem["programSourceJitterMS"] = status.ProgramSourceJitter
						elem["programSourceMaxGapMS"] = status.ProgramSourceGapMS
					}
					if status.ProgramLastError != "" {
						elem["programLastError"] = status.ProgramLastError
					}
					if status.ProgramArgs != "" {
						elem["programArgs"] = status.ProgramArgs
					}
					if len(status.ProgramLogs) > 0 {
						elem["programLogs"] = status.ProgramLogs
					}
					if status.ProgramSourceRate != "" {
						elem["programSourceRate"] = status.ProgramSourceRate
					}
					// Always sent, even when inactive, so the page can say "monitoring" instead of
					// hiding the mechanism: the operator asked to see whether it is working now.
					elem["programRescaleMode"] = status.ProgramRescaleMode
					elem["programRescaleFactor"] = status.ProgramRescaleFactor
					elem["programRescaleSourceRate"] = status.ProgramRescaleSourceRate
					if status.ProgramRescaleSince != "" {
						elem["programRescaleSince"] = status.ProgramRescaleSince
					}
					if len(status.Rejections) > 0 {
						elem["rejections"] = status.Rejections
					}
					if status.SourceSparse {
						elem["programSourceSparse"] = true
						elem["programSourceP90GapMS"] = status.SourceP90GapMS
						elem["programSourceLongGaps"] = status.SourceLongGaps
						elem["programSourceSparseFrom"] = status.SourceSparseFrom
					}
					if status.FailoverLevel != "" {
						elem["failoverLevel"] = status.FailoverLevel
					}
					if status.SourceBound != "" {
						elem["boundSource"] = status.SourceBound
						elem["sourceMode"] = status.SourceMode
						if status.SourceBoundAt != "" {
							elem["boundAt"] = status.SourceBoundAt
						}
					} else if status.SourcePending != "" {
						elem["sourceMode"] = "pinned"
						elem["sourcePending"] = status.SourcePending
					}
					if status.Encoder != "" {
						elem["encoder"] = status.Encoder
					}
					if status.FFmpegArgs != "" {
						elem["ffmpegArgs"] = status.FFmpegArgs
					}
					if status.Start != "" {
						elem["start"] = status.Start
					}
					if status.Ready != "" {
						elem["ready"] = status.Ready
					}
					if status.LastError != "" {
						elem["lastError"] = status.LastError
						elem["lastErrorAt"] = status.LastErrorAt
					}
					if status.NextRetryAt != "" {
						elem["nextRetryAt"] = status.NextRetryAt
					}
					elem["restartCount"] = status.RestartCount
					elem["consecutiveFailures"] = status.ConsecutiveFailures
					if status.FanoutRestarts > 0 {
						elem["fanoutRestarts"] = status.FanoutRestarts
						elem["lastFanoutRestartAt"] = status.LastFanoutRestartAt
						elem["lastFanoutRestartReason"] = status.LastFanoutRestartReason
					}
					if status.Metrics != nil {
						elem["metrics"] = status.Metrics
					}
					if len(status.Events) > 0 {
						elem["events"] = status.Events
					}
					if len(status.Logs) > 0 {
						elem["logs"] = status.Logs
					}

					if status.PID > 0 {
						elem["frame"] = map[string]string{
							"log":    status.Frame,
							"update": status.FrameUpdate,
						}
					}

					res = append(res, elem)
				}
			}

			sort.Slice(res, func(i, j int) bool {
				return res[i]["platform"].(string) < res[j]["platform"].(string)
			})

			ohttp.WriteData(ctx, w, r, res)
			logger.Tf(ctx, "Query forward streams ok")
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})))

	return nil
}

func (v *ForwardWorker) Close() error {
	if v.cancel != nil {
		v.cancel()
	}
	v.wg.Wait()
	if v.programWorker != nil {
		v.programWorker.Close()
	}
	return nil
}

func (v *ForwardWorker) Start(ctx context.Context) error {
	wg := &v.wg

	ctx, cancel := context.WithCancel(ctx)
	v.cancel = cancel

	ctx = logger.WithContext(ctx)
	logger.Tf(ctx, "forward start a worker")

	// Start the program worker, which keeps the internal program streams alive.
	if v.programWorker != nil {
		if err := v.programWorker.Start(ctx); err != nil {
			return errors.Wrapf(err, "start program worker")
		}
	}

	// Load tasks from redis and force to kill all.
	if objs, err := rdb.HGetAll(ctx, SRS_FORWARD_TASK).Result(); err != nil && err != redis.Nil {
		return errors.Wrapf(err, "hgetall %v", SRS_FORWARD_TASK)
	} else if len(objs) > 0 {
		for uuid, obj := range objs {
			logger.Tf(ctx, "Load task %v object %v", uuid, obj)

			var task ForwardTask
			if err = json.Unmarshal([]byte(obj), &task); err != nil {
				return errors.Wrapf(err, "unmarshal %v %v", uuid, obj)
			}

			if task.PID > 0 {
				task.cleanup(ctx)
			}
		}

		if err = rdb.Del(ctx, SRS_FORWARD_TASK).Err(); err != nil && err != redis.Nil {
			return errors.Wrapf(err, "del %v", SRS_FORWARD_TASK)
		}
	}

	// Load all configurations from redis.
	loadTasks := func() error {
		// The "disable TEST targets" rule applies to exactly one pass: the first one after boot.
		// Setting the flag here (not at the end) matters because an empty config set returns early,
		// and a target created by a test right afterwards must not be mistaken for a boot leftover.
		bootPass := !v.bootTestCleaned
		v.bootTestCleaned = true

		configItems, err := rdb.HGetAll(ctx, SRS_FORWARD_CONFIG).Result()
		if err != nil && err != redis.Nil {
			return errors.Wrapf(err, "hgetall %v", SRS_FORWARD_CONFIG)
		}
		if len(configItems) == 0 {
			return nil
		}

		for platform, configItem := range configItems {
			var config ForwardConfigure
			if err = json.Unmarshal([]byte(configItem), &config); err != nil {
				return errors.Wrapf(err, "unmarshal %v %v", platform, configItem)
			}

			// A forgotten TEST target must not come back by itself after a restart: re-enabling it is
			// the test tool's job, so the boot path clears the flag and records why.
			if bootPass && forwardIsTestTarget(config.Label) && config.Enabled {
				config.Enabled = false
				if b, err := json.Marshal(&config); err == nil {
					_ = rdb.HSet(ctx, SRS_FORWARD_CONFIG, config.Platform, string(b)).Err()
				}
				logger.Tf(ctx, "forward test target %v disabled on boot (tests must re-enable explicitly)", config.Platform)
			}

			var task *ForwardTask
			if tv, loaded := v.tasks.LoadOrStore(config.Platform, &ForwardTask{
				UUID:     uuid.NewString(),
				Platform: config.Platform,
				config:   &config,
			}); loaded {
				task = tv.(*ForwardTask)
				// Keep the in-memory config in sync with Redis. Previously an existing task was
				// skipped, so a config changed outside the update API (or before the task started)
				// stayed stale forever and the task never picked up enabled=true.
				copied := config
				task.lock.Lock()
				task.config = &copied
				task.lock.Unlock()
			} else {
				task = tv.(*ForwardTask)
				logger.Tf(ctx, "Forward create platform=%v task is %v", platform, task.String())
			}

			// Map membership is not proof that initialization or the loop succeeded.
			if err := v.startTask(ctx, task, task.Initialize, task.Run); err != nil {
				logger.Wf(ctx, "forward init failed uuid=%v platform=%v err=%v", task.UUID, task.Platform, err)
			}
		}

		return nil
	}

	wg.Add(1)
	go func() {
		defer wg.Done()

		// When startup, we try to wait for client to publish streams.
		select {
		case <-ctx.Done():
		case <-time.After(3 * time.Second):
		}
		logger.Tf(ctx, "forward start to run tasks")

		for ctx.Err() == nil {
			duration := 3 * time.Second
			if err := loadTasks(); err != nil {
				logger.Wf(ctx, "ignore err %+v", err)
				duration = 10 * time.Second
			}

			select {
			case <-ctx.Done():
			case <-time.After(duration):
			}
		}
	}()

	return nil
}

// startTask claims one loop slot before initialization. Failed initialization and
// exited loops release the slot, allowing the next configuration poll to retry.
// Callers must keep the worker loader alive until all starts have been scheduled.
func (v *ForwardWorker) startTask(ctx context.Context, task *ForwardTask,
	initialize func(context.Context, *ForwardWorker) error, run func(context.Context) error,
) error {
	task.lock.Lock()
	if task.loopRunning || task.removed || ctx.Err() != nil {
		task.lock.Unlock()
		return nil
	}
	loopCtx, stop := context.WithCancel(ctx)
	task.loopRunning, task.loopCancel = true, stop
	task.loopPhase = "initializing"
	task.loopUpdated = time.Now()
	task.addEventLocked("loop-start", "initializing")
	task.lock.Unlock()

	if err := initialize(loopCtx, v); err != nil {
		stop()
		task.finishLoop("initialize-failed")
		return err
	}
	v.wg.Add(1)
	go func() {
		defer v.wg.Done()
		defer stop()
		task.setLoopPhase("starting")
		err := run(loopCtx)
		reason := "returned"
		if ctx.Err() != nil {
			reason = "worker-context: " + ctx.Err().Error()
		} else if loopCtx.Err() != nil {
			reason = "task-context: " + loopCtx.Err().Error()
		} else if err != nil {
			reason = "run-error"
		}
		task.releaseProgram()
		task.finishLoop(reason)
		logger.Tf(ctx, "forward loop exit uuid=%v platform=%v reason=%v", task.UUID, task.Platform, reason)
	}()
	return nil
}

// ForwardConfigure is the configure for forwarding.
type ForwardConfigure struct {
	// The platform name, for example, wx
	Platform string `json:"platform"`
	// the source stream in oryx.
	Stream string `json:"stream"`
	// The RTMP server url, for example, rtmp://localhost/live
	Server string `json:"server"`
	// The RTMP stream and secret, for example, livestream
	Secret string `json:"secret"`
	// Whether enabled.
	Enabled bool `json:"enabled"`
	// Whether custom platform.
	Customed bool `json:"custom"`
	// The label for this configure.
	Label string `json:"label"`
	// The failover mode when the source is offline: empty or "hold" holds the last frame
	// (default), "slate" switches the program to a fallback slate image.
	Failover string `json:"failover"`
	// Whether the operator has manually ended this live; the program shows the end text and the
	// target stops after the grace period unless cancelled.
	Ended bool `json:"ended"`
	// When the manual end started (unix seconds); the target stops after endGraceSeconds.
	EndedAt int64 `json:"endedAt"`
	// Whether to transcode (normalize) the output into a regular CFR stream, to mitigate a
	// source with dropped frames, variable frame rate or timestamp jitter. Costs CPU per target.
	Normalize bool `json:"normalize"`
}

func (v *ForwardConfigure) String() string {
	return fmt.Sprintf("platform=%v, stream=%v, server=%v, secret=%v, enabled=%v, customed=%v, label=%v, failover=%v, normalize=%v",
		v.Platform, v.Stream, v.Server, v.Secret, v.Enabled, v.Customed, v.Label, v.Failover, v.Normalize,
	)
}

func (v *ForwardConfigure) Update(u *ForwardConfigure) error {
	v.Platform = u.Platform
	v.Stream = u.Stream
	v.Server = u.Server
	v.Secret = u.Secret
	v.Label = u.Label
	v.Enabled = u.Enabled
	v.Customed = u.Customed
	v.Failover = u.Failover
	v.Normalize = u.Normalize
	return nil
}

// ForwardTask is a task for FFmpeg to forward stream, with a configure.
type ForwardTask struct {
	// The ID for task.
	UUID string `json:"uuid"`
	// The platform for task.
	Platform string `json:"platform"`

	// The input url.
	Input string `json:"input"`
	// The input stream URL.
	inputStreamURL string
	// The output url
	Output string `json:"output"`

	// FFmpeg pid.
	PID int32 `json:"pid"`
	// FFmpeg last frame.
	frame string
	// The parsed metrics of the last fanout FFmpeg progress line.
	metrics forwardProgress
	// The first valid progress sample of the current fanout run, to measure media-clock drift.
	metricsFirstSec float64
	metricsFirstAt  time.Time
	lastDrift       float64
	timestampJump   bool
	// The diagnostics timeline and recent FFmpeg logs (bounded rings).
	logs   []string
	events []ForwardEvent
	// The last fanout FFmpeg command line (secret redacted), for troubleshooting.
	ffmpegArgs string
	// Deliberate fanout restarts (program publisher swap) and storm detection. A restart loop used
	// to look like a healthy running fanout: cancellations returned nil, so restartCount and
	// consecutiveFailures stayed 0 while FFmpeg was replaced every few seconds.
	fanoutRestarts          int
	fanoutRestartWindow     int
	fanoutWindowStart       time.Time
	lastFanoutRestartAt     time.Time
	lastFanoutRestartReason string
	// pendingRestartReason is set before cancel() so doForward can tell a deliberate swap from
	// FFmpeg dying on its own.
	pendingRestartReason string
	// The last update time.
	update *time.Time
	// The task start time.
	starttime *time.Time
	// The first ready time.
	firstReadyTime *time.Time
	// Runtime health state for API observability and retry control.
	State               string     `json:"state,omitempty"`
	RestartCount        int        `json:"restartCount,omitempty"`
	ConsecutiveFailures int        `json:"consecutiveFailures,omitempty"`
	LastError           string     `json:"lastError,omitempty"`
	LastErrorAt         *time.Time `json:"lastErrorAt,omitempty"`
	NextRetryAt         *time.Time `json:"nextRetryAt,omitempty"`

	// The context for current task.
	cancel context.CancelFunc
	// The task loop outlives individual FFmpeg attempts, but not deletion or shutdown.
	loopCancel     context.CancelFunc
	loopRunning    bool
	removed        bool
	loopPhase      string
	loopUpdated    time.Time
	loopExitReason string

	// The bound source stream and its internal program bus. When bound, the task forwards the
	// internal program stream instead of the source directly, see docs/forward-program-bus.md.
	sourceApp, sourceStream string

	// The configure for forwarding task.
	config *ForwardConfigure
	// The forward worker.
	forwardWorker *ForwardWorker

	// sourceBoundAt/sourceMode record WHEN and HOW the source was bound: "auto" means the newest
	// active stream at bind time, "pinned" means the operator named it. The binding is sticky, so an
	// operator who configured auto still needs to see which stream it actually chose.
	sourceBoundAt *time.Time
	sourceMode    string
	// failoverLevel records which level decided this source's failover mode.
	failoverLevel string
	// timelineFastSince/timelineFastNotified track a sustained fast source timeline. A single
	// sample is noise (rate needs 120s to be meaningful); only a sustained one is reported, once.
	timelineFastSince    time.Time
	timelineFastNotified bool
	// rejections counts platform-side failures by class (auth/handshake/dns/...), so the operator
	// can tell "the platform refused our key" from "the network is flaky" without reading stderr.
	rejections map[string]*ForwardRejection
	// sourceOutageAt remembers when a sustained source outage began, so the timeline can record
	// how long the downstream showed a frozen frame. Hold mode keeps publishing through the outage,
	// which means the remote platform never sees it — this event is the only durable trace.
	sourceOutageAt time.Time

	// To protect the fields.
	lock sync.Mutex
}

type ForwardTaskStatus struct {
	LoopRunning    bool
	LoopPhase      string
	LoopUpdated    string
	LoopExitReason string
	// Manual end state and the configured grace, so the UI can show a countdown.
	Ended        bool  `json:"ended"`
	EndedAt      int64 `json:"endedAt"`
	EndGraceSecs int   `json:"endGraceSeconds"`
	PID          int32
	State        string
	Input        string
	Program      string
	// The source actually bound, how it was chosen, and whether a pinned source is still missing.
	SourceBound   string
	SourceMode    string
	SourceBoundAt string
	SourcePending string
	SourcePinned  string
	// FailoverLevel says which level decided the mode: source override, global default, or default.
	FailoverLevel string
	// Sparse-source evidence: the program forwards gaps as-is under a copy plan, so the UI must be
	// able to explain a freezing picture without the operator reading FFmpeg output.
	SourceP90GapMS float64
	SourceSparse   bool
	SourceLongGaps int
	// SourceSparseFrom is "cadence" (p90 of sampled frame gaps) or "output" (the publisher's
	// measured fps, used when the cadence probe cannot finish on a very sparse source).
	SourceSparseFrom    string
	ProgramMode         string
	ProgramFailover     string
	ProgramSourceActive bool
	ProgramSourceRate   string
	// Timeline rescaling state (source timestamps rewritten, the picture is untouched).
	ProgramRescaleMode       string
	ProgramRescaleFactor     float64
	ProgramRescaleSourceRate float64
	ProgramRescaleSince      string
	ProgramLastError         string
	ProgramPlan              string
	ProgramPlanReason        string
	ProgramSourceCFR         bool
	ProgramSourceJitter      float64
	ProgramSourceGapMS       float64
	// ProgramMetrics is the publisher's own progress, so the transcode cost is measurable.
	ProgramMetrics *ProgramMetrics
	// Measured program A/V offset: the one signal the clock metrics cannot see.
	ProgramAVOffsetMS    float64
	ProgramAVSkewPerMin  float64
	ProgramAVDriftPerMin float64
	ProgramAVSamples     int
	ProgramAVUpdatedAt   string
	ProgramArgs          string
	ProgramLogs          []string
	ProgramSwitches      int
	Encoder              string
	FFmpegArgs           string
	Frame                string
	FrameUpdate          string
	Start                string
	Ready                string
	LastError            string
	LastErrorAt          string
	NextRetryAt          string
	RestartCount         int
	ConsecutiveFailures  int
	// Deliberate fanout restarts and their last reason, so a restart loop is visible instead of
	// looking like a healthy running fanout.
	FanoutRestarts          int
	LastFanoutRestartAt     string
	LastFanoutRestartReason string
	Metrics              *ForwardMetrics
	// Rejections counts platform-side failures by class; empty when nothing was refused.
	Rejections map[string]ForwardRejection
	Events     []ForwardEvent
	Logs       []string
}

// ForwardEvent is one entry of the diagnostics timeline (task or program).
type ForwardEvent struct {
	At     string `json:"at"`
	Name   string `json:"name"`
	Detail string `json:"detail,omitempty"`
}

// forwardDiagRingSize bounds the retained diagnostics per forward target. It is larger than the
// on-screen list so a rare cause (a timestamp jump, a muxer error) is not pushed out by routine
// reconnect chatter before the operator opens the panel.
const forwardDiagRingSize = 200

func (v *ForwardTask) String() string {
	// Identity is immutable; avoid racing runtime fields or logging stream secrets.
	return fmt.Sprintf("uuid=%v, platform=%v", v.UUID, v.Platform)
}

// configSnapshot returns a value copy, isolated from concurrent config refreshes.
func (v *ForwardTask) configSnapshot() ForwardConfigure {
	v.lock.Lock()
	defer v.lock.Unlock()
	if v.config == nil {
		return ForwardConfigure{}
	}
	return *v.config
}

// setLoopPhase records where a live loop is working without logging every poll.
func (v *ForwardTask) setLoopPhase(phase string) {
	v.lock.Lock()
	defer v.lock.Unlock()
	v.loopPhase, v.loopUpdated = phase, time.Now()
}

// finishLoop releases the scheduling slot and retains the exit reason.
func (v *ForwardTask) finishLoop(reason string) {
	v.lock.Lock()
	defer v.lock.Unlock()
	v.loopRunning, v.loopCancel = false, nil
	v.loopPhase, v.loopUpdated, v.loopExitReason = "stopped", time.Now(), reason
	v.State = forwardStateDegraded
	if v.removed || (v.config != nil && !v.config.Enabled) {
		v.State = forwardStateIdle
	}
	v.addEventLocked("loop-exit", reason)
}

func (v *ForwardTask) saveTask(ctx context.Context) error {
	v.lock.Lock()
	defer v.lock.Unlock()

	if b, err := json.Marshal(v); err != nil {
		return errors.Wrapf(err, "marshal %v", v.String())
	} else if err = rdb.HSet(ctx, SRS_FORWARD_TASK, v.UUID, string(b)).Err(); err != nil && err != redis.Nil {
		return errors.Wrapf(err, "hset %v %v %v", SRS_FORWARD_TASK, v.UUID, string(b))
	}

	return nil
}

func (v *ForwardTask) cleanup(ctx context.Context) error {
	v.lock.Lock()
	defer v.lock.Unlock()

	if v.PID <= 0 {
		return nil
	}

	logger.Wf(ctx, "kill task pid=%v", v.PID)
	syscall.Kill(int(v.PID), syscall.SIGKILL)

	v.PID = 0
	v.cancel = nil

	return nil
}

func (v *ForwardTask) Restart(ctx context.Context) error {
	v.lock.Lock()

	if v.cancel != nil {
		v.cancel()
	}
	v.State = forwardStateRetrying
	v.NextRetryAt = nil
	v.LastError = ""
	v.LastErrorAt = nil
	v.ConsecutiveFailures = 0
	// A restarted task is a fresh start, reset the accumulated restart counter.
	v.RestartCount = 0

	// Unbind the program, it is re-bound from the reloaded config on the next cycle.
	app, stream := v.sourceApp, v.sourceStream
	v.sourceApp, v.sourceStream = "", ""

	// Reload config from redis.
	if b, err := rdb.HGet(ctx, SRS_FORWARD_CONFIG, v.Platform).Result(); err != nil {
		v.lock.Unlock()
		return errors.Wrapf(err, "hget %v %v", SRS_FORWARD_CONFIG, v.Platform)
	} else if err = json.Unmarshal([]byte(b), v.config); err != nil {
		v.lock.Unlock()
		return errors.Wrapf(err, "unmarshal %v", b)
	}

	v.lock.Unlock()

	// Release the old program outside the lock, to avoid a lock cycle.
	if app != "" && v.forwardWorker != nil && v.forwardWorker.programWorker != nil {
		v.forwardWorker.programWorker.ReleaseProgram(app, stream)
	}

	return nil
}

func (v *ForwardTask) updateFrame(frame string) {
	v.lock.Lock()
	defer v.lock.Unlock()

	v.frame = strings.TrimSpace(frame)

	now := time.Now()
	v.update = &now

	// Parse the progress line into metrics. Unparsable lines (e.g. error logs) keep the last
	// valid progress, so the metrics never regress to zero on a transient log line.
	if progress, ok := parseFFmpegProgress(v.frame); ok {
		progress.at = now
		if !v.metrics.valid {
			v.metricsFirstSec, v.metricsFirstAt = progress.mediaSec, now
		}
		// A sudden jump in the media clock means the source timestamps broke (OBS scene change,
		// encoder reset, reconnect). A -c copy fanout cannot absorb that, so flag it and let the
		// task loop restart the pipeline instead of stalling viewers.
		drift := progress.mediaSec - now.Sub(v.metricsFirstAt).Seconds()
		if v.metrics.valid && math.Abs(drift-v.lastDrift) > forwardTimestampJumpSec {
			v.timestampJump = true
		}
		v.lastDrift = drift
		v.metrics = progress
	}
}

func (v *ForwardTask) queryStatus() ForwardTaskStatus {
	v.lock.Lock()
	defer v.lock.Unlock()

	status := ForwardTaskStatus{
		LoopRunning:         v.loopRunning,
		LoopPhase:           v.loopPhase,
		LoopUpdated:         v.loopUpdated.Format(time.RFC3339),
		LoopExitReason:      v.loopExitReason,
		PID:                 v.PID,
		State:               v.State,
		Input:               v.Input,
		Program:             v.inputStreamURL,
		Frame:               strings.TrimSpace(v.frame),
		RestartCount:        v.RestartCount,
		ConsecutiveFailures: v.ConsecutiveFailures,
		LastError:           v.LastError,
		FanoutRestarts:      v.fanoutRestarts,
		LastFanoutRestartReason: v.lastFanoutRestartReason,
	}
	if status.State == "" {
		status.State = forwardStateIdle
	}
	if !v.lastFanoutRestartAt.IsZero() {
		status.LastFanoutRestartAt = v.lastFanoutRestartAt.Format(time.RFC3339)
	}
	if v.config != nil {
		if v.config.Stream == "" {
			status.SourceMode = "auto"
		} else {
			status.SourceMode = "pinned"
			status.SourcePinned = v.config.Stream
		}
	}
	if v.sourceApp != "" && v.sourceStream != "" {
		status.SourceBound = fmt.Sprintf("%v/%v", v.sourceApp, v.sourceStream)
		if v.sourceMode != "" {
			status.SourceMode = v.sourceMode
		}
		if v.sourceBoundAt != nil {
			status.SourceBoundAt = v.sourceBoundAt.Format(time.RFC3339)
		}
	} else if status.SourceMode == "pinned" {
		// Configured to a named stream that is not publishing yet: say so instead of showing nothing.
		status.SourcePending = v.config.Stream
	}
	if v.firstReadyTime != nil {
		status.Ready = v.firstReadyTime.Format(time.RFC3339)
	}
	if v.update != nil {
		status.FrameUpdate = v.update.Format(time.RFC3339)
	}
	if v.starttime != nil {
		status.Start = v.starttime.Format(time.RFC3339)
	}
	if v.LastErrorAt != nil {
		status.LastErrorAt = v.LastErrorAt.Format(time.RFC3339)
	}
	if v.NextRetryAt != nil {
		status.NextRetryAt = v.NextRetryAt.Format(time.RFC3339)
	}
	var ps *ProgramStatus
	if v.forwardWorker != nil && v.forwardWorker.programWorker != nil && v.sourceApp != "" {
		if bus := v.forwardWorker.programWorker.GetProgram(v.sourceApp, v.sourceStream); bus != nil {
			p := bus.queryStatus()
			ps = &p
			status.ProgramMode, status.ProgramFailover = ps.Mode, ps.Failover
			status.SourceP90GapMS, status.SourceSparse, status.SourceLongGaps = ps.SourceP90GapMS, ps.SourceSparse, ps.SourceLongGaps
			if status.SourceSparse {
				status.SourceSparseFrom = "cadence"
			}
			// Fallback: the cadence probe cannot finish on a very sparse source (ffprobe waits for
			// the next frame), so derive sparseness from what the publisher actually produced. Only
			// copy/repair forward the source cadence; a re-encode creates its own frames.
			if !status.SourceSparse && ps.ProgramMetrics != nil && ps.ProgramMetrics.EncodedFPS > 0 &&
				(ps.Plan == "copy" || ps.Plan == "repair") {
				if enc := ps.ProgramMetrics.EncodedFPS; enc < 3 {
					status.SourceSparse = true
					status.SourceSparseFrom = "output"
					status.SourceP90GapMS = 1000 / enc
				}
			}
			status.FailoverLevel = ps.FailoverLevel
			if status.FailoverLevel == "" {
				status.FailoverLevel = v.failoverLevel
			}
			status.ProgramSourceActive, status.ProgramSwitches = ps.SourceActive, ps.Switches
			if ps.LastError != "" && (ps.AttemptAt.IsZero() || ps.LastErrorAt.After(ps.AttemptAt)) {
				status.ProgramLastError = ps.LastError
			}
			status.ProgramPlan, status.ProgramPlanReason = ps.Plan, ps.PlanReason
			status.ProgramSourceCFR = ps.SourceCFR
			status.ProgramSourceJitter = ps.SourceJitterMS
			status.ProgramSourceGapMS = ps.SourceMaxGapMS
			status.ProgramSourceRate = ps.SourceRate
			status.ProgramRescaleMode = ps.RescaleMode
			status.ProgramRescaleFactor = ps.RescaleFactor
			status.ProgramRescaleSourceRate = ps.RescaleSourceRate
			status.ProgramRescaleSince = ps.RescaleSince
			status.ProgramMetrics = ps.ProgramMetrics
			status.ProgramAVOffsetMS, status.ProgramAVSkewPerMin = ps.AVOffsetMS, ps.AVSkewPerMin
			status.ProgramAVDriftPerMin, status.ProgramAVSamples = ps.AVDriftPerMin, ps.AVSamples
			status.ProgramAVUpdatedAt = ps.AVUpdatedAt
			status.ProgramArgs = ps.Args
			status.ProgramLogs = ps.Logs
		}
	}
	// Report what the pipeline ACTUALLY runs, taken from the program command: the fanout is always
	// -c copy, so the only possible transcode is the program (normalize or the slate composite).
	// Deriving this from configuration was wrong once normalize moved to the global setting and
	// once CFR sources started skipping the transcode.
	status.Encoder = "copy"
	if ps != nil {
		if name := forwardEncoderFromArgs(ps.Args); name != "" {
			status.Encoder = name
		}
	} else if v.config != nil && normalizeForwardFailover(v.config.Failover) == forwardFailoverSlate {
		// Idle target with no program yet: fall back to the configured intent.
		if name := forwardVideoEncoderName(); name != "" {
			status.Encoder = name
		}
	}
	status.FFmpegArgs = v.ffmpegArgs
	if status.FFmpegArgs == "" {
		// Idle targets have no recorded command yet; show the command that WOULD run so the
		// diagnostics page is useful before starting (placeholders mark the unknown parts).
		gop := forwardGOPFrames(status.ProgramSourceRate, forwardSlateConfigLoad(context.Background()).KeyframeSeconds)
		preview := forwardFanoutArgs(v.config != nil && v.config.Normalize, gop,
			fmt.Sprintf("http://localhost:%v/live/__forward_<source>.flv", forwardProgramHTTPPort),
			"rtmp://<platform>/<app>/<stream>")
		redacted := make([]string, len(preview))
		for i, a := range preview {
			redacted[i] = redactForwardURL(a)
		}
		status.FFmpegArgs = strings.Join(redacted, " ") + "   (預覽：尚未啟動)"
	}
	if v.config != nil {
		status.Ended = v.config.Ended
		status.EndedAt = v.config.EndedAt
		status.EndGraceSecs = forwardSlateConfigLoad(context.Background()).EndGraceSeconds
	}
	status.Metrics = v.queryMetrics(ps)
	status.Rejections = v.rejectionSnapshotLocked()
	status.Logs = append([]string(nil), v.logs...)
	status.Events = append([]ForwardEvent(nil), v.events...)
	if ps != nil && len(ps.Events) > 0 {
		status.Events = append(status.Events, ps.Events...)
		sort.Slice(status.Events, func(i, j int) bool { return status.Events[i].At < status.Events[j].At })
	}

	return status
}

// superviseForwardHistory samples the run every 5s for the pipeline charts. It samples from the task
// (not from the fanout's progress line) because one of the series - the delivery lag - compares the
// program's media time with the fanout's, and the fanout alone cannot see the program.
func (v *ForwardTask) superviseForwardHistory(ctx context.Context) {
	if rdb == nil {
		return
	}
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if !v.forwarding() {
			continue
		}

		var ps *ProgramStatus
		if bus := v.programBus(); bus != nil {
			s := bus.queryStatus()
			ps = &s
		}

		v.lock.Lock()
		m := v.queryMetrics(ps)
		v.lock.Unlock()
		if m == nil {
			continue
		}
		v.noteTimelineHealth(ctx, m)

		// "t" is the wall clock (the chart's x axis is a time of day); the media position gets its
		// own field so a 00:00:02.27 value can never be mistaken for a timestamp.
		sample := map[string]interface{}{
			"t": time.Now().Format(time.RFC3339), "media": m.MediaSecond,
			"fps": m.OutputFPS, "kbps": m.BitrateKbps,
			"drift": m.MediaClockDrift, "noOut": m.NoOutputSeconds, "frame": m.Frame,
		}
		// Only a measured lag is recorded: zeros would read as "no delay", which is a claim the
		// platform cannot make.
		if m.FanoutLagSec > 0 {
			sample["lag"] = m.FanoutLagSec
		}
		b, err := json.Marshal(sample)
		if err != nil {
			continue
		}
		key := fmt.Sprintf("%v:%v", SRS_FORWARD_METRICS, v.Platform)
		rdb.LPush(ctx, key, string(b))
		rdb.LTrim(ctx, key, 0, 719)
	}
}

// isDegraded reports whether the target is in the circuit-breaker state.
func (v *ForwardTask) isDegraded() bool {
	v.lock.Lock()
	defer v.lock.Unlock()
	return v.State == forwardStateDegraded
}

// forwardActive reports whether the target is doing something a record should cover: forwarding, or
// trying to (retrying/degraded). Waiting for a source is not a run.
func (v *ForwardTask) forwardActive() bool {
	v.lock.Lock()
	defer v.lock.Unlock()
	switch v.State {
	case forwardStateRunning, forwardStateRetrying, forwardStateDegraded:
		return true
	}
	return false
}

// superviseForwardSession records each burst and keeps a live checkpoint. It polls instead of riding
// the run loop because doForward blocks for the whole burst.
func (v *ForwardTask) superviseForwardSession(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()

	var burstStart time.Time
	active := false
	lastCheckpoint := time.Time{}
	var snap forwardSessionSnapshot

	save := func(sessionStart time.Time) {
		// The request context is already cancelled when the target is disabled or the platform
		// stops; a write on it fails silently, which is how a failed run lost its record.
		saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		saveForwardSession(saveCtx, v.Platform, v.buildForwardSessionAt(sessionStart, snap))
		clearForwardSessionCurrent(saveCtx, v.Platform)
	}

	for {
		select {
		case <-ctx.Done():
			if active {
				save(burstStart)
			}
			return
		case <-ticker.C:
		}

		if v.forwardActive() {
			if !active {
				active, burstStart, lastCheckpoint = true, time.Now(), time.Time{}
				snap = forwardSessionSnapshot{}
			}
			v.lock.Lock()
			snap.State = v.State
			if v.LastError != "" {
				snap.LastError = v.LastError
			}
			if v.RestartCount > snap.RestartCount {
				snap.RestartCount = v.RestartCount
			}
			v.lock.Unlock()
			if time.Since(lastCheckpoint) >= 10*time.Second {
				lastCheckpoint = time.Now()
				saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
				saveForwardSessionCurrent(saveCtx, v.Platform, v.buildForwardSessionAt(burstStart, snap), 5*time.Minute)
				cancel()
			}
		} else if active {
			save(burstStart)
			active = false
		}
	}
}

// shouldSaveForwardSession reports whether a run is worth recording. Runs that only waited for a
// source are noise; runs that started a fanout and then failed are the ones an operator needs.
func shouldSaveForwardSession(forwarded, attempted bool) bool {
	return forwarded || attempted
}

// forwarding reports whether the task is currently pushing to its downstream targets.
func (v *ForwardTask) forwarding() bool {
	v.lock.Lock()
	defer v.lock.Unlock()
	return v.State == forwardStateRunning
}

// stoppedNoOutput returns the time since the last output, but 0 once the task is no longer
// running, so a stopped target does not keep an ever-growing "no output" timer.
func (v *ForwardTask) stoppedNoOutput() float64 {
	if v.State != forwardStateRunning {
		return 0
	}
	// Cap the counter: a fanout that stopped receiving frames hours ago must not report an
	// ever-growing number. Past the cap the UI shows "stalled" instead of a bogus duration.
	const maxNoOutput = 300.0
	sec := time.Since(v.metrics.at).Seconds()
	if sec > maxNoOutput {
		return maxNoOutput
	}
	if sec < 0 {
		return 0
	}
	return sec
}

// timelineRateVerdict classifies a measured timeline rate. One second of ffmpeg media time is the
// granularity, so a small deviation is measurement noise; 5% sustained is a real clock difference.
func timelineRateVerdict(rate float64) string {
	switch {
	case rate <= 0:
		return ""
	case rate > 1.05:
		return "fast"
	case rate < 0.95:
		return "slow"
	}
	return "ok"
}

// noteTimelineHealth reports a source timeline that runs materially faster than the wall clock.
// This is not a forwarding fault: a `-c copy` relay faithfully forwards the source timestamps, but
// a destination platform plays at wall-clock speed, so the backlog grows without bound. Observed
// live at 1.28x on 2026-11-26 (frames arrived at 58fps while timestamps advanced ~45fps per second).
func (v *ForwardTask) noteTimelineHealth(ctx context.Context, m *ForwardMetrics) {
	if m == nil {
		return
	}
	verdict := timelineRateVerdict(m.TimelineRate)
	if verdict == "" {
		return // rate not measurable yet (needs 120s of samples)
	}

	v.lock.Lock()
	if verdict != "fast" {
		v.timelineFastSince, v.timelineFastNotified = time.Time{}, false
		v.lock.Unlock()
		return
	}
	if v.timelineFastSince.IsZero() {
		v.timelineFastSince = time.Now()
	}
	since := v.timelineFastSince
	notify := !v.timelineFastNotified && time.Since(since) >= 90*time.Second
	if notify {
		v.timelineFastNotified = true
		v.addEventLocked("source-timeline-fast", fmt.Sprintf("rate %.3f, drift %.0fs, ahead for %v",
			m.TimelineRate, m.MediaClockDrift, time.Since(since).Round(time.Second)))
	}
	v.lock.Unlock()

	if notify {
		v.raiseAlert("source-timeline-fast", "warning", alertMessage(
			"來源時間軸比實際時間快 %.0f%%（速率 %.3f），下游緩衝會持續增加；請檢查推流端的時間戳",
			(m.TimelineRate-1)*100, m.TimelineRate))
	}
}

// queryMetrics builds the local output-progress metrics. It must be called with v.lock held.
func (v *ForwardTask) queryMetrics(ps *ProgramStatus) *ForwardMetrics {
	if !v.metrics.valid {
		return nil
	}

	m := &ForwardMetrics{
		Frame:           v.metrics.frame,
		OutputFPS:       v.metrics.fps,
		Speed:           v.metrics.speed,
		BitrateKbps:     v.metrics.bitrateKbps,
		SizeBytes:       v.metrics.sizeBytes,
		MediaTime:       v.metrics.mediaTime,
		MediaSecond:     v.metrics.mediaSec,
		NoOutputSeconds: v.stoppedNoOutput(),
	}
	if v.metrics.mediaSec > 0 && v.metrics.frame > 0 {
		m.AvgFPS = float64(v.metrics.frame) / v.metrics.mediaSec
	}
	// The media clock ahead of the wall clock since the first sample of this run. A sustained
	// positive drift indicates timestamp jumps (e.g. after a relay reconnect); ~0 means the
	// output advances at realtime.
	if !v.metricsFirstAt.IsZero() {
		wall := v.metrics.at.Sub(v.metricsFirstAt).Seconds()
		media := v.metrics.mediaSec - v.metricsFirstSec
		m.MediaClockDrift = media - wall
		// Split the one number into the two questions: how fast is the timeline running, and is the
		// lead growing? A short window cannot answer either, so require at least 30s of samples.
		// FFmpeg reports media time in 1s steps, so the rate is only as precise as the span: 60s
		// gives ~1.7%, 300s ~0.3%. Gates keep a noisy number from being read as a fault.
		if wall >= 120 {
			m.TimelineRate = media / wall
		}
		if wall >= 300 {
			m.DriftPerHour = (m.TimelineRate - 1) * 3600
		}
	}
	if ps != nil {
		m.RelayReconnects = ps.Reconnects
		m.LastReconnectAt = ps.LastReconnectAt
		m.ReconnectReason = ps.ReconnectReason

		// The program and the fanout both publish media time. Comparing them at the same instant
		// measures the hop the fanout adds (SRS play queue + copy), which is the one part of the
		// delivery path that is actually observable from inside Oryx.
		if pm := ps.ProgramMetrics; pm != nil && pm.UpdatedAt != "" && v.metrics.at.After(v.metricsFirstAt) {
			if programAt, err := time.Parse(time.RFC3339, pm.UpdatedAt); err == nil {
				// Extrapolate the program's media time to the fanout sample instant: the two
				// -progress streams are sampled independently, so comparing raw values would
				// include up to one stats period of skew.
				programNow := pm.MediaSeconds + v.metrics.at.Sub(programAt).Seconds()
				m.ProgramMediaSec = pm.MediaSeconds
				m.FanoutLagSec = programNow - v.metrics.mediaSec
			}
		}
		m.SrsQueueLimitSec, m.SrsPlayLatencyMs = srsPlayBufferSettings()
		m.DestinationUnknown = true
	}
	return m
}

// srsPlayBufferSettings reports the declared play-side buffering: the queue ceiling and the
// merged-write window. They are read from the generated vhost config because that file is the single
// source of truth for what SRS was started with.
func srsPlayBufferSettings() (queueLimitSec float64, playLatencyMs int) {
	playLatencyMs = 350
	queueLimitSec = 10

	b, err := os.ReadFile("/data/config/srs.vhost.conf")
	if err != nil {
		b, err = os.ReadFile(filepath.Join(conf.Pwd, "containers/conf/srs.vhost.conf"))
	}
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "queue_length ") {
			if f, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimPrefix(line, "queue_length "), ";"), 64); err == nil && f > 0 {
				queueLimitSec = f
			}
		}
		if strings.HasPrefix(line, "mw_latency ") {
			if n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(line, "mw_latency "), ";")); err == nil && n > 0 {
				playLatencyMs = n
			}
		}
	}
	return
}

// forwardDiagnosticMarkers select the FFmpeg stderr lines worth retaining for diagnostics; the
// banner and routine lines are dropped to keep the API payload small.
var forwardDiagnosticMarkers = []string{
	"Will reconnect", "HTTP error", "Exiting", "Connection refused",
	"Input/output error", "Server returned", "Broken pipe", "No such file",
	"Invalid data", "error", "Error",
	// Timestamp / container integrity: these are the lines that explain a freeze or a jump.
	"Non-monotonous DTS", "non monotonically increasing dts", "Non-monotonic DTS",
	"PES packet size mismatch", "Invalid timestamps", "timestamp discontinuity",
	"Packet corrupt", "corrupt input packet", "Application provided invalid",
	"Past duration", "DTS ", "missing picture", "decode_slice_header error",
	"Truncating packet", "Partial file",
}

func isForwardDiagnosticLine(line string) bool {
	for _, m := range forwardDiagnosticMarkers {
		if strings.Contains(line, m) {
			return true
		}
	}
	return false
}

func (v *ForwardTask) addLogLocked(line string) {
	line = strings.TrimSpace(line)
	if !isForwardDiagnosticLine(line) {
		return
	}
	if len(line) > 300 {
		line = line[:300]
	}
	v.logs = append(v.logs, fmt.Sprintf("%v %v", time.Now().Format("15:04:05"), line))
	if len(v.logs) > forwardDiagRingSize {
		v.logs = v.logs[len(v.logs)-forwardDiagRingSize:]
	}
}

func (v *ForwardTask) addLog(line string) {
	v.lock.Lock()
	defer v.lock.Unlock()
	v.addLogLocked(line)
}

func (v *ForwardTask) addEventLocked(name, detail string) {
	v.events = append(v.events, ForwardEvent{At: time.Now().Format(time.RFC3339), Name: name, Detail: detail})
	if len(v.events) > forwardDiagRingSize {
		v.events = v.events[len(v.events)-forwardDiagRingSize:]
	}
}

func (v *ForwardTask) addEvent(name, detail string) {
	v.lock.Lock()
	defer v.lock.Unlock()
	v.addEventLocked(name, detail)
}

// setPendingRestartReason records why a deliberate cancel is about to happen. It must be called
// before cancel(), so doForward can distinguish a planned program swap from FFmpeg dying.
func (v *ForwardTask) setPendingRestartReason(reason string) {
	v.lock.Lock()
	defer v.lock.Unlock()
	v.pendingRestartReason = reason
}

func (v *ForwardTask) takePendingRestartReason() string {
	v.lock.Lock()
	defer v.lock.Unlock()
	reason := v.pendingRestartReason
	v.pendingRestartReason = ""
	return reason
}

// noteFanoutRestart records a deliberate fanout replacement and warns once per window when the
// fanout keeps restarting, because that means the downstream never stays connected even though
// every individual restart is intentional.
func (v *ForwardTask) noteFanoutRestart(ctx context.Context, reason string) {
	now := time.Now()

	v.lock.Lock()
	v.fanoutRestarts++
	v.lastFanoutRestartAt = now
	v.lastFanoutRestartReason = reason
	if v.fanoutWindowStart.IsZero() || now.Sub(v.fanoutWindowStart) > forwardFanoutStormWindow {
		v.fanoutWindowStart = now
		v.fanoutRestartWindow = 0
	}
	v.fanoutRestartWindow++
	count := v.fanoutRestartWindow
	v.addEventLocked("fanout-restart", fmt.Sprintf("%v (#%d in window)", reason, count))
	storm := count == forwardFanoutStormCount
	v.lock.Unlock()

	if !storm {
		return
	}
	v.addEvent("fanout-restart-storm", fmt.Sprintf("%d restarts within %v, the fanout is not staying connected", count, forwardFanoutStormWindow))
	v.raiseAlert("fanout-restart-storm", "warning",
		alertMessage("fanout 反覆重連：%v 分鐘內 %d 次（最近原因：%v），下游無法穩定連線",
			int(forwardFanoutStormWindow.Minutes()), count, reason))
}

// forwardProcessKilled reports whether FFmpeg was terminated by our own cancel. exec.CommandContext
// kills with SIGKILL, which surfaces as "signal: killed"; an exit status (for example 187) means
// FFmpeg terminated itself and must be treated as a failure.
func forwardProcessKilled(err error) bool {
	if err == nil {
		return false
	}
	if strings.Contains(err.Error(), "signal: killed") {
		return true
	}
	var exitErr *exec.ExitError
	if stderrors.As(err, &exitErr) {
		if ws, ok := exitErr.Sys().(interface{ Signaled() bool }); ok {
			return ws.Signaled()
		}
	}
	return false
}

func (v *ForwardTask) markWaitingInput() {
	v.lock.Lock()
	defer v.lock.Unlock()
	v.State = forwardStateWaiting
	v.NextRetryAt = nil
}

func (v *ForwardTask) markRunning(pid int32, inputURL, inputStreamURL, outputURL string) {
	v.lock.Lock()
	defer v.lock.Unlock()
	v.PID = pid
	v.Input, v.inputStreamURL, v.Output = inputURL, inputStreamURL, outputURL
	v.State = forwardStateRunning
	v.NextRetryAt = nil
	// Reset the output metrics of the previous run.
	v.metrics, v.metricsFirstSec, v.metricsFirstAt = forwardProgress{}, 0, time.Time{}
	v.lastDrift, v.timestampJump = 0, false
	v.addEventLocked("start", redactForwardURL(outputURL))
}

// setFFmpegArgs records the fanout command line for troubleshooting, with any ?secret= value
// masked so credentials are not exposed in the status/API/UI.
// redactForwardURL masks the stream key (the last path segment) and any ?secret= value, since
// platform ingest URLs (e.g. Restream/Twitch) carry the key in the path, not the query.
func redactForwardURL(s string) string {
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "rtmp" && u.Scheme != "rtmps") {
		return s
	}
	// Mask the last path segment (usually the stream key on a real platform) but keep it readable
	// for local targets, where the segment is the output stream name and identifies the target.
	if parts := strings.Split(strings.Trim(u.Path, "/"), "/"); len(parts) >= 2 {
		isLocal := u.Host == "localhost" || strings.HasPrefix(u.Host, "127.0.0.1") || strings.HasPrefix(u.Host, "localhost:")
		if !isLocal {
			parts[len(parts)-1] = "***"
			u.Path = "/" + strings.Join(parts, "/")
		}
	}
	if u.RawQuery != "" {
		u.RawQuery = "secret=***"
	}
	return u.String()
}

// redactForwardArgs joins and redacts an ffmpeg command line.
func redactForwardArgs(args []string) string {
	out := make([]string, len(args))
	for i, a := range args {
		out[i] = redactForwardURL(a)
	}
	return strings.Join(out, " ")
}

func (v *ForwardTask) setFFmpegArgs(args []string) {
	redacted := make([]string, len(args))
	for i, a := range args {
		redacted[i] = redactForwardURL(a)
	}
	v.lock.Lock()
	defer v.lock.Unlock()
	v.ffmpegArgs = strings.Join(redacted, " ")
}

func (v *ForwardTask) markFailure(err error) time.Duration {
	v.lock.Lock()
	defer v.lock.Unlock()

	v.ConsecutiveFailures++
	v.RestartCount++
	now := time.Now()
	v.LastError = err.Error()
	v.LastErrorAt = &now
	v.addEventLocked("failure", err.Error())
	delay := forwardRetryDelay(v.ConsecutiveFailures)
	next := now.Add(delay)
	v.NextRetryAt = &next
	if v.ConsecutiveFailures >= forwardCircuitThreshold {
		v.State = forwardStateDegraded
	} else {
		v.State = forwardStateRetrying
	}
	return delay
}

func (v *ForwardTask) markHealthy() {
	// Resolve the bus BEFORE taking the task lock: programBus() takes the same lock, so calling it
	// while holding it deadlocks the task (this hung the health-state unit test for its full timeout).
	var inactiveFor time.Duration
	hasBus := false
	if bus := v.programBus(); bus != nil {
		inactiveFor, hasBus = bus.sourceInactiveFor(), true
	}

	v.lock.Lock()
	defer v.lock.Unlock()
	if v.ConsecutiveFailures > 0 {
		// Include how long the downstream was frozen: the event is the only trace left of an outage
		// that the downstream platform never saw.
		if hasBus {
			v.addEventLocked("source-back", fmt.Sprintf("resumed after %v", inactiveFor.Round(time.Second)))
		} else {
			v.addEventLocked("source-back", "resumed after failure")
		}
	}
	v.ConsecutiveFailures = 0
	v.LastError = ""
	v.LastErrorAt = nil
	v.NextRetryAt = nil
	if v.config != nil && v.config.Enabled {
		v.State = forwardStateWaiting
	} else {
		v.State = forwardStateIdle
	}
}

func forwardRetryDelay(failures int) time.Duration {
	if failures <= 1 {
		return forwardBaseRetryDelay
	}

	multiplier := math.Pow(2, float64(failures-1))
	delay := time.Duration(float64(forwardBaseRetryDelay) * multiplier)
	if delay > forwardMaxRetryDelay {
		return forwardMaxRetryDelay
	}
	return delay
}

func ensureForwardCustomLimit(ctx context.Context) error {
	limit := 10
	if envForwardLimit() != "" {
		if iv, err := strconv.Atoi(envForwardLimit()); err != nil {
			return errors.Wrapf(err, "parse env forward limit %v", envForwardLimit())
		} else {
			limit = iv
		}
	}
	if limit <= 0 {
		return errors.Errorf("invalid forward limit %v", limit)
	}

	configItems, err := rdb.HGetAll(ctx, SRS_FORWARD_CONFIG).Result()
	if err != nil && err != redis.Nil {
		return errors.Wrapf(err, "hgetall %v", SRS_FORWARD_CONFIG)
	}

	customs := 0
	for platform, configItem := range configItems {
		var config ForwardConfigure
		if err = json.Unmarshal([]byte(configItem), &config); err != nil {
			return errors.Wrapf(err, "unmarshal %v %v", platform, configItem)
		}
		if isForwardCustomPlatform(config.Platform, config.Customed) {
			customs++
		}
	}
	if customs >= limit {
		return errors.Errorf("forward custom config limit exceeded, limit=%v", limit)
	}

	return nil
}

func isForwardCustomPlatform(platform string, customed bool) bool {
	return customed || strings.Contains(platform, "forwarding-")
}

func (v *ForwardTask) Initialize(ctx context.Context, w *ForwardWorker) error {
	v.lock.Lock()
	v.forwardWorker = w
	v.lock.Unlock()
	logger.Tf(ctx, "forward initialize uuid=%v, platform=%v", v.UUID, v.Platform)

	if err := v.saveTask(ctx); err != nil {
		return errors.Wrapf(err, "save task")
	}

	return nil
}

func (v *ForwardTask) Run(ctx context.Context) error {
	ctx = logger.WithContext(ctx)
	logger.Tf(ctx, "forward run task %v", v.String())

	// Persist each forwarding burst so a failure can be investigated afterwards. This runs in its
	// own goroutine: doForward blocks for the whole burst, so the loop body never executes while a
	// run is in progress, and any bookkeeping written there only ever saw the state after the fact
	// (which is why the 2026-11-22 failure left no record at all).
	go v.superviseForwardSession(ctx)
	go v.superviseForwardHistory(ctx)
	// Capture the ORIGINAL source timestamps for every publishing burst. A CFR transcode destroys
	// them, so these files are how the source's real cadence can still be traced afterwards.
	go v.superviseTimingCapture(ctx)
	// A new run starts a new timeline: clear the previous run's samples so the chart reflects this
	// run only. Otherwise the "last hour" view can mix samples from two unrelated runs (or from
	// before a restart) and the drift/fps range looks wrong.
	if rdb != nil {
		if err := rdb.Del(ctx, fmt.Sprintf("%v:%v", SRS_FORWARD_METRICS, v.Platform)).Err(); err != nil && err != redis.Nil {
			logger.Wf(ctx, "ignore forward metrics clear err %+v", err)
		}
	}

	// select active stream by stream name or random select one when stream name is empty.
	selectActiveStream := func() (*SrsStream, error) {
		streams, err := rdb.HGetAll(ctx, SRS_STREAM_ACTIVE).Result()
		if err != nil {
			return nil, errors.Wrapf(err, "hgetall %v", SRS_STREAM_ACTIVE)
		}

		streamName := v.configSnapshot().Stream
		// Never select any forward output stream as a source: normalize/slate make outputs look
		// like fresh active streams, so an auto-select could bind a target to another target's
		// output (a loop and wrong ordering). Exclude this task's own output and every other
		// configured target's output stream.
		ownOutput := v.ownOutputStream()
		forwardOutputs := map[string]bool{}
		if conf, err := rdb.HGetAll(ctx, SRS_FORWARD_CONFIG).Result(); err == nil {
			for platform, raw := range conf {
				if platform == v.Platform {
					continue
				}
				var other ForwardConfigure
				if err := json.Unmarshal([]byte(raw), &other); err != nil {
					continue
				}
				if s := forwardOutputName(other); s != "" {
					forwardOutputs[s] = true
				}
			}
		}

		var best *SrsStream
		for _, v := range streams {
			var stream SrsStream
			if err := json.Unmarshal([]byte(v), &stream); err != nil {
				return nil, errors.Wrapf(err, "unmarshal %v", v)
			}

			if ownOutput != "" && stream.Stream == ownOutput {
				continue
			}
			if forwardOutputs[stream.Stream] {
				continue
			}

			if streamName != "" {
				if stream.Stream == streamName {
					best = &stream
					break
				}
				continue
			}

			if best == nil {
				best = &stream
				continue
			}

			bestUpdate, err := time.Parse(time.RFC3339, best.Update)
			if err != nil {
				return nil, errors.Wrapf(err, "parse %v", best.Update)
			}

			streamUpdate, err := time.Parse(time.RFC3339, stream.Update)
			if err != nil {
				return nil, errors.Wrapf(err, "parse %v", stream.Update)
			}

			if bestUpdate.Before(streamUpdate) {
				best = &stream
			}
		}

		// Ignore if no active stream.
		if best == nil {
			return nil, nil
		}

		logger.Tf(ctx, "forward use best=%v as input for platform=%v", best.StreamURL(), v.Platform)
		return best, nil
	}

	pfn := func(ctx context.Context) error {
		config := v.configSnapshot()
		v.setLoopPhase("checking-policy")
		// Ignore when not enabled, or when the global forward switch is off (a pause that does
		// not change each target's own enabled preference).
		if !config.Enabled || !forwardMasterEnabled(ctx) {
			v.releaseProgram()
			v.markHealthy()
			return nil
		}

		// A manual end shows the configured end text for a grace period, then stops this target
		// (the operator need not wait for the offline-stop policy).
		// Timestamp jump: restart the pipeline so the downstream gets a clean timeline instead of
		// stalling on a broken one.
		v.lock.Lock()
		jumped := v.timestampJump
		if jumped {
			v.timestampJump = false
		}
		v.lock.Unlock()
		if jumped {
			v.addEvent("timestamp-jump", "來源時間戳跳躍，重啟管線")
			logger.Wf(ctx, "forward %v source timestamp jump, restarting pipeline", v.Platform)
			if err := v.Restart(ctx); err != nil {
				return errors.Wrapf(err, "restart after timestamp jump")
			}
			return nil
		}
		if config.Ended && config.EndedAt > 0 {
			grace := int64(forwardSlateConfigLoad(ctx).EndGraceSeconds)
			if time.Now().Unix() >= config.EndedAt+grace {
				logger.Tf(ctx, "forward platform=%v manual end grace expired, stop", v.Platform)
				v.addEvent("end-stop", "manual end grace expired")
				v.lock.Lock()
				// A newer configuration may have cancelled the manual end while policy was read.
				if !v.config.Ended || v.config.EndedAt != config.EndedAt {
					v.lock.Unlock()
					return nil
				}
				v.config.Ended = false
				v.config.EndedAt = 0
				v.config.Enabled = false
				if b, err := json.Marshal(v.config); err == nil {
					if err := rdb.HSet(ctx, SRS_FORWARD_CONFIG, v.Platform, string(b)).Err(); err != nil && err != redis.Nil {
						logger.Wf(ctx, "ignore forward end hset err %+v", err)
					}
				}
				v.lock.Unlock()
				v.releaseProgram()
				v.markWaitingInput()
				return nil
			}
		}

		// Optional policy: stop the forward when the source has been offline long enough, so a
		// permanently-ended live does not keep the slate (and the forward) alive forever.
		off, mins := forwardSlateOfflineStop(ctx)
		if enabled, limit := forwardOfflineStopPolicy(off, mins, forwardIsTestTarget(v.configSnapshot().Label)); enabled {
			if bus := v.programBus(); bus != nil && bus.sourceInactiveFor() >= limit {
				logger.Tf(ctx, "forward platform=%v source offline over %v, stop", v.Platform, limit)
				v.addEvent("offline-stop", fmt.Sprintf("source offline over %v", limit))
				v.raiseAlert("offline-stop", "warning", alertMessage("來源離線超過 %v，已停止此目標", limit))
				v.releaseProgram()
				v.markWaitingInput()
				return nil
			}
		}

		// Bind the source and its internal program bus on first use. Once bound, we keep
		// forwarding the program even when the source is temporarily offline, because the
		// program bus keeps the program published (the downstream holds the last frame).
		if !v.hasProgram() {
			v.setLoopPhase("selecting-source")
			input, err := selectActiveStream()
			if err != nil {
				return errors.Wrapf(err, "select input")
			}

			if input == nil {
				v.markWaitingInput()
				return nil
			}

			mode := "auto"
			if v.configSnapshot().Stream != "" {
				mode = "pinned"
			}
			now := time.Now()
			v.lock.Lock()
			v.sourceBoundAt, v.sourceMode = &now, mode
			v.lock.Unlock()
			v.addEvent("source-bind", fmt.Sprintf("%v/%v (%v)", input.App, input.Stream, mode))
			v.bindProgram(ctx, input.App, input.Stream)
		}

		// Start forward task.
		v.setLoopPhase("forwarding")
		if err := v.doForward(ctx); err != nil {
			return fmt.Errorf("do forward: %w", err)
		}

		return nil
	}

	for ctx.Err() == nil {
		errPfn := pfn(ctx)
		v.setLoopPhase("cycle-returned")

		if err := errPfn; err != nil {
			if ctx.Err() != nil {
				return nil
			}
			// The program is not published yet (the source was just selected): wait briefly and
			// retry without counting a failure/restart, so the diagnostics stay clean.
			if stderrors.Is(err, errProgramNotReady) {
				select {
				case <-ctx.Done():
				case <-time.After(500 * time.Millisecond):
				}
				continue
			}
			// Failures raised before ffmpeg starts (output precheck, DNS) never reach its stderr, so
			// classify the error itself too - otherwise the most common platform refusal is invisible.
			if kind := classifyForwardRejection(err.Error()); kind != "" {
				if first := v.noteRejection(kind, err.Error()); first && (kind == "auth" || kind == "handshake") {
					v.raiseAlert("platform-reject", "critical",
						alertMessage("平台端拒絕（%v）：%v", rejectionLabel(kind), truncateRejection(err.Error())))
				}
			}
			delay := v.markFailure(err)
			if v.isDegraded() {
				detail := alertMessage("連續失敗，已進入降級：%v", err)
				if snap := v.rejectionSnapshot(); len(snap) > 0 {
					// Name the dominant class: "degraded" alone does not say whether the platform
					// refused the key or the network dropped.
					dominant, best := "", 0
					for kind, r := range snap {
						if r.Count > best {
							dominant, best = kind, r.Count
						}
					}
					detail = alertMessage("連續失敗，已進入降級（主要為%v ×%v）：%v",
						rejectionLabel(dominant), best, err)
				}
				v.raiseAlert("degraded", "critical", detail)
			}
			v.setLoopPhase("retry-wait")
			logger.Wf(ctx, "ignore %v err %+v, retry in %v", v.String(), err, delay)

			select {
			case <-ctx.Done():
			case <-time.After(delay):
			}
			continue
		}
		v.markHealthy()
		v.setLoopPhase("poll-wait")

		select {
		case <-ctx.Done():
		case <-time.After(300 * time.Millisecond):
		}
	}

	return nil
}

func (v *ForwardTask) hasProgram() bool {
	v.lock.Lock()
	defer v.lock.Unlock()
	return v.sourceApp != ""
}

func (v *ForwardTask) programSource() (string, string) {
	v.lock.Lock()
	defer v.lock.Unlock()
	return v.sourceApp, v.sourceStream
}

// forwardEncoderFromArgs returns the video encoder an FFmpeg command line actually uses, or "" for
// a pure copy. The program args are the authoritative record of whether anything is encoded.
func forwardEncoderFromArgs(args string) string {
	if args == "" {
		return ""
	}
	if strings.Contains(args, "-c copy") || strings.Contains(args, "-c:v copy") || strings.Contains(args, "-vcodec copy") {
		return ""
	}
	for _, name := range []string{"h264_nvenc", "hevc_nvenc", "h264_amf", "hevc_amf", "h264_qsv", "hevc_qsv", "h264_vaapi", "hevc_vaapi", "libx264", "libx265"} {
		if strings.Contains(args, name) {
			return name
		}
	}
	return ""
}

// forwardEncoderArgs is the video-encoder FFmpeg args, chosen once: NVENC (GPU) when the container
// has a usable GPU, otherwise software libx264. GPU encoding keeps CPU low on the transcode paths
// (normalize, the program slate). NVENC presence is not enough (the GPU may be unusable), so we
// probe it with a tiny encode and fall back on any failure.
var forwardEncoderOnce sync.Once
var forwardEncoderKind string

// forwardVideoEncodeArgs returns the video-encoder args, choosing NVENC (GPU) when usable, and
// applies the operator-configured output bitrate (Mbps) as a cap.
func forwardVideoEncodeArgs(mbps, cq int, presets, tunes map[string]string) []string {
	if mbps <= 0 {
		mbps = 6
	}
	if cq <= 0 || cq > 51 {
		cq = 21
	}
	if presets == nil {
		presets = map[string]string{}
	}
	if tunes == nil {
		tunes = map[string]string{}
	}
	br := fmt.Sprintf("%dM", mbps)
	buf := fmt.Sprintf("%dM", mbps*2)
	forwardEncoderOnce.Do(func() {
		// Use a size above the hardware encoders' minimum: NVENC rejects small frames (e.g. 64x64
		// with "Frame Dimension less than the minimum supported value"), which would make a
		// working GPU look unavailable and silently fall back to libx264.
		probe := exec.CommandContext(context.Background(), "ffmpeg", "-hide_banner", "-loglevel", "error",
			"-f", "lavfi", "-i", "color=c=black:s=256x256:r=1", "-frames:v", "1",
			"-c:v", "h264_nvenc", "-f", "null", "-")
		if err := probe.Run(); err == nil {
			forwardEncoderKind = "h264_nvenc"
			logger.Tf(context.Background(), "forward: using NVENC (GPU) H.264 encoder")
		} else {
			forwardEncoderKind = "libx264"
			logger.Tf(context.Background(), "forward: NVENC unavailable, using libx264")
		}
	})
	if forwardEncoderKind == "h264_nvenc" {
		p := presets["nvenc"]
		if p == "" {
			p = "p4"
		}
		t := tunes["nvenc"]
		if t == "" {
			t = "hq"
		}
		args := []string{"-c:v", "h264_nvenc", "-preset", p, "-profile:v", "high", "-pix_fmt", "yuv420p", "-rc", "vbr", "-cq", strconv.Itoa(cq), "-b:v", br, "-maxrate", br, "-bufsize", buf}
		if t != "none" {
			args = append(args, "-tune", t)
		}
		return args
	}
	p := presets["x264"]
	if p == "" {
		p = "veryfast"
	}
	t := tunes["x264"]
	// Default to no tune: x264's zerolatency disables B-frames/lookahead and costs quality; the
	// operator can still pick one explicitly.
	args := []string{"-c:v", "libx264", "-preset", p, "-profile:v", "high", "-pix_fmt", "yuv420p", "-crf", strconv.Itoa(cq), "-maxrate", br, "-bufsize", buf}
	if t != "" && t != "none" {
		args = append(args, "-tune", t)
	}
	return args
}

// forwardVideoEncoderName reports the resolved video encoder for status, e.g. "h264_nvenc"
// (hardware) or "libx264" (software).
func forwardVideoEncoderName() string {
	forwardVideoEncodeArgs(6, 21, nil, nil)
	return forwardEncoderKind
}

// forwardKeyframeIntervalSeconds is the target GOP duration; platforms generally require a
// keyframe interval of at most 2 seconds.
const forwardKeyframeIntervalSeconds = 2

// forwardGOPFrames computes the GOP in frames from the source's average frame rate, so the
// keyframe interval stays the required duration. A hardcoded -g 50 is 2s at 25fps but only 0.83s
// at 60fps, which adds I-frames and causes bitrate spikes.
func forwardGOPFrames(rate string, seconds int) int {
	fps := 25.0
	if num, den, ok := parseFPS(rate); ok && den > 0 && num > 0 {
		if f := float64(num) / float64(den); f >= 1 && f <= 120 {
			fps = f
		}
	}
	if seconds <= 0 || seconds > 10 {
		seconds = forwardKeyframeIntervalSeconds
	}
	gop := int(fps*float64(seconds) + 0.5)
	if gop < 1 {
		gop = 1
	}
	if gop > 1000 {
		gop = 1000
	}
	return gop
}

// forwardFanoutArgs builds the FFmpeg arguments for the fanout. When normalize is on, the
// program is transcoded into a regular CFR stream (software H.264 + AAC) so a source with
// dropped frames, variable frame rate or timestamp jitter is regularized; otherwise it is a
// zero-transcode `-c copy`. The input reads the program via HTTP-FLV with reconnect.
func forwardFanoutArgs(normalize bool, gop int, programInputURL, outputURL string) []string {
	args := []string{
		"-reconnect", "1", "-reconnect_at_eof", "1", "-reconnect_streamed", "1",
		"-reconnect_on_http_error", forwardReconnectHTTPError,
		"-reconnect_delay_max", fmt.Sprintf("%v", forwardReconnectDelayMax),
	}

	// The program is already normalized once when the global option is on, so every target
	// simply remuxes it; this keeps a single encode shared by all platforms.
	args = append(args, "-i", programInputURL, "-c", "copy")

	// If RTMP use flv, if SRT use mpegts, otherwise do not set.
	if strings.HasPrefix(outputURL, "rtmp://") || strings.HasPrefix(outputURL, "rtmps://") {
		// A timestamp jump on one stream must not make the muxer buffer for seconds waiting for
		// the other to catch up; a silent RTMP connection is exactly what platforms drop.
		args = append(args, "-max_interleave_delta", "0", "-f", "flv")
	} else if strings.HasPrefix(outputURL, "srt://") {
		args = append(args, "-pes_payload_size", "0", "-f", "mpegts")
	}
	args = append(args, outputURL)

	return args
}

// programBus returns the program bus of the bound source, or nil.
func (v *ForwardTask) programBus() *ProgramBus {
	v.lock.Lock()
	defer v.lock.Unlock()
	if v.forwardWorker == nil || v.forwardWorker.programWorker == nil || v.sourceApp == "" {
		return nil
	}
	return v.forwardWorker.programWorker.GetProgram(v.sourceApp, v.sourceStream)
}

// waitStreamReady polls the HTTP-FLV URL until it returns 200, or the timeout is reached.
func waitStreamReady(ctx context.Context, url string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	for {
		err := func() error {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
			if err != nil {
				return err
			}

			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				return err
			}
			defer resp.Body.Close()

			if resp.StatusCode != http.StatusOK {
				return errors.Errorf("status %v", resp.StatusCode)
			}
			return nil
		}()
		if err == nil {
			return nil
		}

		select {
		case <-ctx.Done():
			return errors.Wrapf(ctx.Err(), "wait %v", url)
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// ownOutputStream returns the local stream name this task publishes to, used to avoid
// selecting our own output stream as the source (which would loop). It only makes sense for
// a local target, so it returns empty for remote platforms.
func (v *ForwardTask) ownOutputStream() string {
	v.lock.Lock()
	defer v.lock.Unlock()

	if v.config == nil || !strings.Contains(v.config.Server, "localhost") {
		return ""
	}

	secret := v.config.Secret
	if i := strings.Index(secret, "?"); i >= 0 {
		secret = secret[:i]
	}
	full := fmt.Sprintf("%v/%v", strings.TrimSuffix(v.config.Server, "/"), strings.TrimPrefix(secret, "/"))
	if i := strings.LastIndex(full, "/"); i >= 0 {
		return full[i+1:]
	}
	return full
}

// forwardOutputName returns the local output stream name of a target config ("" for remote
// platforms), used to exclude other targets' outputs from source auto-selection.
func forwardOutputName(conf ForwardConfigure) string {
	if !strings.Contains(conf.Server, "localhost") {
		return ""
	}
	secret := conf.Secret
	if i := strings.Index(secret, "?"); i >= 0 {
		secret = secret[:i]
	}
	full := fmt.Sprintf("%v/%v", strings.TrimSuffix(conf.Server, "/"), strings.TrimPrefix(secret, "/"))
	if i := strings.LastIndex(full, "/"); i >= 0 {
		return full[i+1:]
	}
	return full
}

// bindProgram binds the source stream and starts (or joins) its internal program bus, so the
// task can forward a stable program stream instead of the volatile source.
func (v *ForwardTask) bindProgram(ctx context.Context, app, stream string) {
	v.lock.Lock()
	v.sourceApp, v.sourceStream = app, stream
	v.lock.Unlock()

	// Failover belongs to the SOURCE (the program bus is per source). Resolution:
	// per-source override > global default > hold. The per-target field is no longer read.
	failover, failoverLevel := resolveForwardFailover(ctx, app, stream)
	v.lock.Lock()
	v.failoverLevel = failoverLevel
	v.lock.Unlock()
	v.addEvent("failover", describeFailoverSource(app, stream, failover, failoverLevel))
	if v.forwardWorker != nil && v.forwardWorker.programWorker != nil {
		v.forwardWorker.programWorker.EnsureProgram(app, stream, failover, failoverLevel)
	}

	logger.Tf(ctx, "forward bind program, platform=%v, source=%v/%v, program=%v, failover=%v",
		v.Platform, app, stream, forwardProgramStreamName(app, stream), failover)
}

// releaseProgram drops the program bus reference, called when the task stops forwarding.
func (v *ForwardTask) releaseProgram() {
	v.lock.Lock()
	app, stream := v.sourceApp, v.sourceStream
	v.sourceApp, v.sourceStream = "", ""
	v.lock.Unlock()

	if app != "" && v.forwardWorker != nil && v.forwardWorker.programWorker != nil {
		v.forwardWorker.programWorker.ReleaseProgram(app, stream)
	}
}

// trackSourceOutage records how long the downstream held a frozen frame. It must run concurrently
// with the forwarding loop, because doForward blocks for the entire run: anything placed on the
// loop boundary would only observe the gap between runs. Hold mode keeps publishing through a
// source outage, so the remote platform never sees it and this event is the durable trace.
func (v *ForwardTask) trackSourceOutage(ctx context.Context, done <-chan struct{}) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()

	// 5s filters blips that never reached a viewer.
	const threshold = 5 * time.Second

	for {
		select {
		case <-ctx.Done():
			return
		case <-done:
			return
		case <-ticker.C:
			bus := v.programBus()
			if bus == nil {
				continue
			}
			inactive := bus.sourceInactiveFor()

			v.lock.Lock()
			if inactive >= threshold && v.sourceOutageAt.IsZero() {
				v.sourceOutageAt = time.Now()
				v.addEventLocked("source-outage", "downstream holding last frame")
				v.lock.Unlock()
				v.raiseAlert("source-outage", "warning",
					alertMessage("來源中斷 %v，下游凍結最後一格", inactive.Round(time.Second)))
				v.lock.Lock()
			} else if inactive == 0 && !v.sourceOutageAt.IsZero() {
				lasted := time.Since(v.sourceOutageAt).Round(time.Second)
				v.sourceOutageAt = time.Time{}
				v.addEventLocked("source-back", fmt.Sprintf("outage lasted %v", lasted))
				v.lock.Unlock()
				v.raiseAlert("source-recovered", "info", alertMessage("來源已恢復（中斷 %v）", lasted))
				v.lock.Lock()
			}
			v.lock.Unlock()
		}
	}
}

func (v *ForwardTask) doForward(ctx context.Context) error {
	// Metrics history belongs to one ffmpeg instance. Clearing at the start of each run — not only
	// when the task starts — keeps a reconnect from stitching two instances into one chart, which
	// looked like a large negative drift.
	if rdb != nil {
		if err := rdb.Del(ctx, fmt.Sprintf("%v:%v", SRS_FORWARD_METRICS, v.Platform)).Err(); err != nil && err != redis.Nil {
			logger.Wf(ctx, "ignore forward metrics reset err %+v", err)
		}
	}
	// Watch the source while this run is in flight; the run itself blocks the task loop.
	outageDone := make(chan struct{})
	defer close(outageDone)
	go v.trackSourceOutage(ctx, outageDone)

	config := v.configSnapshot()
	// Create context for current task.
	parentCtx := ctx
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	v.lock.Lock()
	v.cancel = cancel
	v.lock.Unlock()

	// Stop the forward when the source has been offline long enough, if configured. The run loop
	// only re-checks between FFmpeg runs, so a running fanout must be cancelled explicitly.
	offPolicy, minsPolicy := forwardSlateOfflineStop(ctx)
	if enabled, limit := forwardOfflineStopPolicy(offPolicy, minsPolicy, forwardIsTestTarget(v.configSnapshot().Label)); enabled {
		if bus := v.programBus(); bus != nil {
			go func() {
				ticker := time.NewTicker(10 * time.Second)
				defer ticker.Stop()
				for {
					select {
					case <-ctx.Done():
						return
					case <-ticker.C:
						if bus.sourceInactiveFor() >= limit {
							logger.Tf(ctx, "forward platform=%v source offline over %v, cancel", v.Platform, limit)
							cancel()
							return
						}
					}
				}
			}()
		}
	}

	// The program bus keeps the internal program stream alive, so we always read from the
	// program instead of the source directly, see docs/forward-program-bus.md.
	sourceApp, sourceStream := v.programSource()
	host := "localhost"
	programStream := forwardProgramStreamName(sourceApp, sourceStream)
	programURL := fmt.Sprintf("rtmp://%v/%v/%v", host, sourceApp, programStream)
	sourceURL := fmt.Sprintf("%v/%v", sourceApp, sourceStream)
	// Read the program as HTTP-FLV with reconnect (HTTP is the only protocol FFmpeg can
	// auto-reconnect), so a program publisher handoff (e.g. the fallback slate) or a relay
	// restart does not kill the fanout and drop the downstream: the fanout keeps its output
	// connection and simply holds the last frame until the input comes back.
	programInputURL := fmt.Sprintf("http://localhost:%v/%v/%v.flv", forwardProgramHTTPPort, sourceApp, programStream)

	// Build output URL.
	outputServer := strings.ReplaceAll(config.Server, "localhost", host)
	if !strings.HasSuffix(outputServer, "/") && !strings.HasPrefix(config.Secret, "/") && config.Secret != "" {
		outputServer += "/"
	}
	outputURL := fmt.Sprintf("%v%v", outputServer, config.Secret)
	// A local target on this SRS still needs publish authentication, but its secret must stay a
	// clean stream name: if ?secret= were part of the secret field, SRS would parse the stream
	// wrongly (e.g. the stream becomes the secret value). Append the local publish secret here.
	if strings.Contains(config.Server, "localhost") && !strings.Contains(outputURL, "?secret=") {
		if pub := forwardPublishSecret(ctx); pub != "" {
			outputURL += "?secret=" + pub
		}
	}

	// B4: Check the output URL structure before probing, to fail fast with a clear reason
	// instead of a cryptic FFmpeg error like exit status 251.
	if err := CheckRTMPOutputURL(outputURL); err != nil {
		return errors.Wrapf(err, "output url precheck")
	}

	// B3: Probe the output server before starting FFmpeg, to fail fast with a clear reason,
	// instead of a cryptic FFmpeg dial error after several seconds.
	v.setLoopPhase("probing-output")
	if err := ProbeTCPServer(ctx, outputURL, 2*time.Second); err != nil {
		return errors.Wrapf(err, "output precheck")
	}

	// Create a heartbeat to poll and manage the status of FFmpeg process. The fanout reads the
	// program, which holds the last frame during a source outage, so use a longer no-update
	// timeout to avoid killing the fanout and dropping the downstream.
	heartbeat := NewFFmpegHeartbeat(cancel, func(h *FFmpegHeartbeat) {
		h.MaxNoUpdateTime = forwardFanoutNoUpdateTime
		// See DisableSpeedGuard: a fast source timeline is not a fanout fault, and restarting it
		// drops the downstream for no benefit.
		h.DisableSpeedGuard = true
	})
	v.starttime, v.firstReadyTime = &heartbeat.starttime, nil
	defer func() {
		v.starttime = nil
	}()

	// Wait for the program to be published before reading it. The fanout reads HTTP-FLV, whose
	// initial connection fails hard (FFmpeg does not auto-retry a failed initial open) when the
	// program is not published yet (the platform proxy returns 502), which would cause a
	// spurious restart.
	v.setLoopPhase("waiting-program")
	if err := waitStreamReady(ctx, programInputURL, 10*time.Second); err != nil {
		return fmt.Errorf("%w: %v", errProgramNotReady, err)
	}

	// Build the FFmpeg arguments. Optionally normalize (transcode) the output into a regular
	// CFR stream, to mitigate a source with dropped frames, VFR or timestamp jitter.
	// Keep the keyframe interval at 2s of the output's frame rate instead of a fixed 50 frames.
	gop := 50
	if bus := v.programBus(); bus != nil {
		_, _, rate := bus.sourceSize()
		gop = forwardGOPFrames(rate, forwardSlateConfigLoad(ctx).KeyframeSeconds)
	}
	args := forwardFanoutArgs(config.Normalize, gop, programInputURL, outputURL)
	v.setFFmpegArgs(args)
	// Create the command object.
	cmd := exec.CommandContext(ctx, "ffmpeg", args...)

	stderr, err := cmd.StderrPipe()
	if err != nil {
		return errors.Wrapf(err, "pipe process")
	}

	v.setLoopPhase("starting-ffmpeg")
	if err := cmd.Start(); err != nil {
		return errors.Wrapf(err, "execute ffmpeg %v", strings.Join(args, " "))
	}

	v.markRunning(int32(cmd.Process.Pid), sourceURL, programURL, outputURL)
	defer func() {
		// If we got a PID, sleep for a while, to avoid too fast restart.
		if v.PID > 0 {
			select {
			case <-ctx.Done():
			case <-time.After(1 * time.Second):
			}
		}

		// When canceled, we should still write to redis, so we must not use ctx(which is cancelled).
		v.cleanup(parentCtx)
		v.saveTask(parentCtx)
	}()
	logger.Tf(ctx, "forward start, platform=%v, stream=%v, program=%v, pid=%v",
		v.Platform, sourceURL, programURL, v.PID)

	if err := v.saveTask(ctx); err != nil {
		return errors.Wrapf(err, "save task %v", v.String())
	}

	// Note that we no longer watch the source stream here. The program bus keeps the program
	// published across source outages (the downstream holds the last frame), so the FFmpeg
	// output persists until it fails or is cancelled, keeping the downstream session alive.

	// Pull the latest log frame.
	heartbeat.Polling(ctx, stderr)
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-heartbeat.firstReadyCtx.Done():
			v.firstReadyTime = &heartbeat.firstReadyTime
			v.addEvent("ready", "")
		}

		for {
			select {
			case <-ctx.Done():
				return
			case frame := <-heartbeat.FrameLogs:
				v.updateFrame(frame)
			case line := <-heartbeat.ExtraLogs:
				v.addLog(line)
				if kind := classifyForwardRejection(line); kind != "" {
					if first := v.noteRejection(kind, line); first && (kind == "auth" || kind == "handshake") {
						// Credentials and TLS cannot be fixed by retrying: surface it once, loudly.
						v.raiseAlert("platform-reject", "critical",
							alertMessage("平台端拒絕（%v）：%v", rejectionLabel(kind), truncateRejection(line)))
					}
				}
			}
		}
	}()

	// Experiment C: SRS keeps consumers across a publisher change (SrsLiveSource::on_unpublish
	// does not touch consumers), so a fanout should ride through the brief program handoff
	// instead of being restarted. Restarting the fanout here was the main cause of the multi
	// second downstream gap. Set forwardFanoutRestartOnSwitch to true to restore the old behavior.
	if forwardFanoutRestartOnSwitch {
		if bus := v.programBus(); bus != nil {
			startSwitches := bus.queryStatus().Switches
			startGeneration := bus.queryStatus().Generation
			go func() {
				ticker := time.NewTicker(2 * time.Second)
				defer ticker.Stop()
				for {
					select {
					case <-ctx.Done():
						return
					case <-ticker.C:
						// A killed publisher restarts in place (mode unchanged), so the switch
						// counter does not move; the generation does. Without this the fanout
						// stayed stuck on a dead HTTP-FLV consumer forever.
						st := bus.queryStatus()
						if st.Switches != startSwitches || st.Generation != startGeneration {
							logger.Tf(ctx, "forward: program publisher changed, restart fanout, platform=%v", v.Platform)
							v.setPendingRestartReason("program-switch")
							cancel()
							return
						}
					}
				}
			}()
		}
	}

	// Process terminated, or user cancel the process.
	v.setLoopPhase("waiting-ffmpeg")
	select {
	case <-parentCtx.Done():
	case <-ctx.Done():
	case <-heartbeat.PollingCtx.Done():
	}
	logger.Tf(ctx, "Forward: Cycle stopping, platform=%v, stream=%v, pid=%v",
		v.Platform, sourceURL, v.PID)

	v.setLoopPhase("joining-ffmpeg")
	err = cmd.Wait()
	logger.Tf(ctx, "forward done, platform=%v, stream=%v, pid=%v, err=%v",
		v.Platform, sourceURL, v.PID, err,
	)

	// The heartbeat cancels this context when FFmpeg's stderr closes, which happens for EVERY exit,
	// including a real failure. Treat only our own kill as deliberate; a self-exit, such as the
	// destination closing the RTMP session, must count as a failure instead of a clean stop.
	if err == nil {
		return nil
	}
	if ctx.Err() != nil && forwardProcessKilled(err) {
		if reason := v.takePendingRestartReason(); reason != "" {
			v.noteFanoutRestart(parentCtx, reason)
		}
		return nil
	}
	return err
}

// kickForwardStreams disconnects SRS clients publishing app/stream, so deleting a target
// does not leave a stale SRS_STREAM_ACTIVE entry or lingering clients. (A graceful end lets
// FFmpeg exit normally and SRS fire on_unpublish, so end does not call this.)
func kickForwardStreams(ctx context.Context, app, stream string) {
	host := os.Getenv("SRS_HOST")
	if host == "" {
		host = "127.0.0.1"
	}
	base := fmt.Sprintf("http://%v:1985/api/v1/clients/", host)

	// Mark the intent before deleting: the following on_unpublish can then report why.
	markForwardKick(ctx, fmt.Sprintf("%v/%v", app, stream))

	client := &http.Client{Timeout: 3 * time.Second}
	res, err := client.Get(base)
	if err != nil {
		logger.Wf(ctx, "forward kick list err %+v", err)
		return
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		logger.Wf(ctx, "forward kick read err %+v", err)
		return
	}

	var parsed struct {
		Clients []struct {
			ID     string `json:"id"`
			Stream string `json:"stream"`
			App    string `json:"app"`
		} `json:"clients"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		logger.Wf(ctx, "forward kick unmarshal err %+v", err)
		return
	}
	for _, cl := range parsed.Clients {
		if cl.App != app || cl.Stream != stream {
			continue
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodDelete, base+cl.ID, nil)
		if err != nil {
			continue
		}
		if r, err := client.Do(req); err == nil {
			r.Body.Close()
			logger.Tf(ctx, "forward kick client=%v app=%v stream=%v", cl.ID, app, stream)
		}
	}
}

// forwardTargetsUsingSource lists enabled forward targets bound to a source stream, so an
// unpublish event can say who it affected. Targets with an empty stream use auto-selection and
// cannot be attributed reliably, so they are skipped rather than guessed.
func forwardTargetsUsingSource(ctx context.Context, streamURL string) string {
	if rdb == nil {
		return ""
	}
	stream := streamURL
	if i := strings.LastIndex(streamURL, "/"); i >= 0 {
		stream = streamURL[i+1:]
	}
	all, err := rdb.HGetAll(ctx, SRS_FORWARD_CONFIG).Result()
	if err != nil {
		return ""
	}
	var names []string
	for platform, raw := range all {
		var conf ForwardConfigure
		if json.Unmarshal([]byte(raw), &conf) != nil || !conf.Enabled || conf.Stream == "" || conf.Stream != stream {
			continue
		}
		names = append(names, platform)
	}
	if len(names) > 5 {
		names = append(names[:5], "…")
	}
	return strings.Join(names, ", ")
}

// markForwardKick records that the platform dropped a publisher, so the following unpublish event
// can report the reason instead of leaving it unknown.
func markForwardKick(ctx context.Context, streamURL string) {
	if rdb == nil || streamURL == "" {
		return
	}
	rdb.HSet(ctx, SRS_STREAM_KICKS, streamURL, fmt.Sprintf("%d", time.Now().Unix()))
}
