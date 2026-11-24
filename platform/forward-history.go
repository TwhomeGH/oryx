// Copyright (c) 2022-2024 Winlin
//
// SPDX-License-Identifier: MIT
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/go-redis/redis/v8"
	"github.com/ossrs/go-oryx-lib/errors"
)

// forwardSessionHistorySize bounds how many past runs are retained per target. An operator needs
// the previous few runs to compare a failure with the run before it; keeping every run forever
// would grow without bound in the in-memory store.
const forwardSessionHistorySize = 10

// ForwardSession is one completed run of a forward target, persisted so a failure can be
// investigated after the process has restarted or the task has moved on.
type ForwardSession struct {
	ID           string  `json:"id"`
	Running      bool    `json:"running,omitempty"`
	StartedAt    string  `json:"startedAt"`
	EndedAt      string  `json:"endedAt"`
	DurationSec  float64 `json:"durationSec"`
	FinalState   string  `json:"finalState"`
	RestartCount int     `json:"restartCount"`
	LastError    string  `json:"lastError,omitempty"`
	// UpdatedAt is refreshed by each checkpoint. A "running" record whose checkpoint stopped
	// updating is stale (task disabled, crashed, or simply not forwarding), and must not be shown
	// as an ever-growing live session.
	UpdatedAt string         `json:"updatedAt,omitempty"`
	Events    []ForwardEvent `json:"events"`
	Logs      []string       `json:"logs"`
	// ProgramArgs and ProgramLogs are the publisher side of the run. Without them a finished
	// session could not answer "which command ran / why did the program die" once the process is
	// gone (O3 of the upstream-fixes contract).
	ProgramArgs       string              `json:"programArgs,omitempty"`
	ProgramLogs       []string            `json:"programLogs,omitempty"`
	ProgramPlan       string              `json:"programPlan,omitempty"`
	ProgramPlanReason string              `json:"programPlanReason,omitempty"`
	Source            *ForwardSourceProbe `json:"source,omitempty"`
}

// ForwardSourceProbe records what the program read from the source for this run.
type ForwardSourceProbe struct {
	Width      int32   `json:"width,omitempty"`
	Height     int32   `json:"height,omitempty"`
	Rate       string  `json:"rate,omitempty"`
	CFR        bool    `json:"cfr"`
	JitterMS   float64 `json:"jitterMs,omitempty"`
	MaxGapMS   float64 `json:"maxGapMs,omitempty"`
	P90GapMS   float64 `json:"p90GapMs,omitempty"`
	Sparse     bool    `json:"sparse,omitempty"`
	AudioKbps  int32   `json:"audioKbps,omitempty"`
	SampleRate int32   `json:"sampleRate,omitempty"`
}

// forwardSessionKey returns the Redis list key holding a target's run history.
func forwardSessionKey(platform string) string {
	return fmt.Sprintf("%v:%v", SRS_FORWARD_SESSIONS, platform)
}

// forwardSessionCurrentKey holds the live snapshot of the run in progress. It exists so the
// diagnostics page can show the current session and so a crash/restart does not erase the record
// of a run that never got to finish.
func forwardSessionCurrentKey(platform string) string {
	return fmt.Sprintf("%v_CURRENT:%v", SRS_FORWARD_SESSIONS, platform)
}

// saveForwardSession appends a completed run to the bounded per-target history. Diagnostics are a
// best-effort side channel: a failure to persist must never break forwarding, so the error is only
// logged.
func saveForwardSession(ctx context.Context, platform string, session ForwardSession) {
	if rdb == nil {
		return
	}
	raw, err := json.Marshal(session)
	if err != nil {
		return
	}
	key := forwardSessionKey(platform)
	if err := rdb.LPush(ctx, key, string(raw)).Err(); err != nil && err != redis.Nil {
		return
	}
	// Keep one extra so a concurrent read during the trim never sees an empty list.
	_ = rdb.LTrim(ctx, key, 0, forwardSessionHistorySize-1).Err()
}

// queryForwardSessions returns the stored run history of a target, newest first.
func queryForwardSessions(ctx context.Context, platform string) ([]ForwardSession, error) {
	if rdb == nil {
		return nil, errors.New("redis is not ready")
	}
	raw, err := rdb.LRange(ctx, forwardSessionKey(platform), 0, forwardSessionHistorySize-1).Result()
	if err != nil && err != redis.Nil {
		return nil, errors.Wrapf(err, "lrange %v", forwardSessionKey(platform))
	}
	sessions := make([]ForwardSession, 0, len(raw)+1)
	// The running session is not in the history list yet (it is appended when the run ends), so
	// prepend its latest checkpoint; otherwise the panel reads "no completed runs" while a target
	// is actively forwarding.
	if cur, err := rdb.Get(ctx, forwardSessionCurrentKey(platform)).Result(); err == nil && cur != "" {
		var session ForwardSession
		if json.Unmarshal([]byte(cur), &session) == nil {
			// A checkpoint written before UpdatedAt existed cannot prove it is live, so treat it
			// as stale rather than showing a session that claims to have run for hours.
			stale := session.UpdatedAt == ""
			if at, perr := time.Parse(time.RFC3339, session.UpdatedAt); perr == nil {
				stale = time.Since(at) > 90*time.Second
			}
			if stale {
				// Not forwarding any more: drop the live record instead of reporting a session
				// that has been "running" for hours.
				clearForwardSessionCurrent(ctx, platform)
			} else {
				session.Running = true
				sessions = append(sessions, session)
			}
		}
	} else if err != nil && err != redis.Nil {
		return nil, errors.Wrapf(err, "get %v", forwardSessionCurrentKey(platform))
	}
	for _, item := range raw {
		var session ForwardSession
		if err := json.Unmarshal([]byte(item), &session); err != nil {
			continue
		}
		sessions = append(sessions, session)
	}
	return sessions, nil
}

// saveForwardSessionCurrent checkpoints the in-progress run, refreshed periodically by the task.
func saveForwardSessionCurrent(ctx context.Context, platform string, session ForwardSession, ttl time.Duration) {
	if rdb == nil {
		return
	}
	raw, err := json.Marshal(session)
	if err != nil {
		return
	}
	_ = rdb.Set(ctx, forwardSessionCurrentKey(platform), string(raw), ttl).Err()
}

// clearForwardSessionCurrent drops the live checkpoint once the run has been recorded.
func clearForwardSessionCurrent(ctx context.Context, platform string) {
	if rdb == nil {
		return
	}
	_ = rdb.Del(ctx, forwardSessionCurrentKey(platform)).Err()
}

// forwardSessionSnapshot is the state observed while the run was still active. The task has already
// moved on (waiting/idle) by the time a record is written, and stop paths clear the error, so reading
// it afterwards loses the reason the run ended.
type forwardSessionSnapshot struct {
	State        string
	LastError    string
	RestartCount int
}

// buildForwardSession snapshots the live task into a history record, used when a run ends.
func (v *ForwardTask) buildForwardSession(startedAt time.Time) ForwardSession {
	return v.buildForwardSessionAt(startedAt, forwardSessionSnapshot{})
}

// buildForwardSessionAt is buildForwardSession with the run's observed state, preferring the
// snapshot for the fields that stop paths reset.
func (v *ForwardTask) buildForwardSessionAt(startedAt time.Time, snap forwardSessionSnapshot) ForwardSession {
	// Snapshot the program bus BEFORE taking the task lock: programBus() takes that lock, so calling
	// it inside would deadlock the task (the same trap that hung the health-state unit test).
	var prog *ProgramStatus
	if bus := v.programBus(); bus != nil {
		s := bus.queryStatus()
		prog = &s
	}

	v.lock.Lock()
	defer v.lock.Unlock()

	ended := time.Now()
	session := ForwardSession{
		ID:           fmt.Sprintf("%v-%v", v.Platform, startedAt.Unix()),
		StartedAt:    startedAt.Format(time.RFC3339),
		EndedAt:      ended.Format(time.RFC3339),
		DurationSec:  ended.Sub(startedAt).Seconds(),
		FinalState:   v.State,
		RestartCount: v.RestartCount,
		LastError:    v.LastError,
		UpdatedAt:    ended.Format(time.RFC3339),
	}
	session.Events = append([]ForwardEvent(nil), v.events...)
	session.Logs = append([]string(nil), v.logs...)
	if prog != nil {
		session.ProgramArgs = prog.Args
		session.ProgramLogs = append([]string(nil), prog.Logs...)
		session.ProgramPlan, session.ProgramPlanReason = prog.Plan, prog.PlanReason
		session.Source = &ForwardSourceProbe{
			Width: prog.SourceWidth, Height: prog.SourceHeight, Rate: prog.SourceRate,
			CFR: prog.SourceCFR, JitterMS: prog.SourceJitterMS, MaxGapMS: prog.SourceMaxGapMS,
			P90GapMS: prog.SourceP90GapMS, Sparse: prog.SourceSparse,
			AudioKbps: prog.SourceAudioKbps, SampleRate: prog.SourceSampleRate,
		}
	}

	if snap.State != "" {
		session.FinalState = snap.State
	}
	if snap.LastError != "" {
		session.LastError = snap.LastError
	}
	if snap.RestartCount > session.RestartCount {
		session.RestartCount = snap.RestartCount
	}
	return session
}
