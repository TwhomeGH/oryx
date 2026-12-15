// Copyright (c) 2022-2024 Winlin
//
// SPDX-License-Identifier: MIT
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	// From ossrs.
	"github.com/ossrs/go-oryx-lib/errors"
	"github.com/ossrs/go-oryx-lib/logger"

	// Use v8 because we use Go 1.16+, while v9 requires Go 1.18+
	"github.com/go-redis/redis/v8"
)

const (
	// The prefix of the internal program bus stream. User streams with this prefix are reserved
	// and hidden from the platform, they never appear in SRS_STREAM_ACTIVE.
	forwardProgramPrefix = "__forward_"

	// The program publisher mode.
	programModeIdle = "idle"
	programModeLive = "live"
	// The composite publisher renders the fallback slate itself (base + source overlay with
	// eof_action=pass), so a source outage never changes the publisher: no republish, and thus
	// no multi-second downstream gap (see runComposite).
	programModeComposite = "composite"
	// programModeSlate publishes only the fallback base. It exists because a source that keeps
	// starving the composite can never be fixed by republishing: without the base-only mode the
	// program stays dead until the target is stopped by hand.
	programModeSlate = "slate"

	// The failover mode: hold the last frame (default) or switch to a fallback slate.
	forwardFailoverHold  = "hold"
	forwardFailoverSlate = "slate"

	// The delay to wait after stopping a program publisher, to let SRS un-publish the stream
	// before the next publisher takes over.
	programHandoffDelay = 300 * time.Millisecond

	// The HTTP endpoint of the local SRS, used to read the source as HTTP-FLV.
	forwardProgramHTTPPort = 2022
	// The max reconnect delay when the source is temporarily offline.
	forwardReconnectDelayMax = 5
	// The HTTP status to reconnect on, when the stream is temporarily unavailable. The platform
	// proxies /live/*.flv to SRS, which may return 502 when a stream is not published yet, so
	// we must reconnect on both 4xx (404) and 5xx (502).
	forwardReconnectHTTPError = "4xx,5xx"

	// The no-update timeout for the forward fanout. It reads a program that holds the last
	// frame during a source outage, so it produces no frames for a while and must not be
	// killed (which would drop the downstream) as aggressively as a normal task.
	// Zero disables the no-update kill: the fanout must survive a program that is temporarily
	// unavailable or holding the last frame, otherwise the downstream is dropped for no reason.
	forwardFanoutNoUpdateTime = 0

	// forwardTimestampJumpSec is the drift delta that marks a broken source timeline; a -c copy
	// fanout cannot absorb it, so the pipeline restarts.
	forwardTimestampJumpSec = 5.0
)

// isForwardProgramStream reports whether the stream is an internal program bus stream, which
// should never be exposed to the platform or stored in Redis.
func isForwardProgramStream(_, stream string) bool {
	return strings.HasPrefix(stream, forwardProgramPrefix)
}

// forwardProgramStreamName builds the internal program stream name for a source stream.
func forwardProgramStreamName(app, stream string) string {
	return fmt.Sprintf("%v%v_%v", forwardProgramPrefix, app, stream)
}

// ProgramWorker manages all program buses. Each bus keeps an always-on program stream so that
// downstream forward tasks never see the source disappear, see docs/forward-program-bus.md.
type ProgramWorker struct {
	cancel context.CancelFunc
	wg     sync.WaitGroup

	lock     sync.Mutex
	baseCtx  context.Context
	programs map[string]*ProgramBus
}

func NewProgramWorker() *ProgramWorker {
	return &ProgramWorker{programs: make(map[string]*ProgramBus)}
}

func (v *ProgramWorker) Start(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	v.cancel = cancel

	ctx = logger.WithContext(ctx)
	v.baseCtx = ctx
	logger.Tf(ctx, "forward program start a worker")

	return nil
}

func (v *ProgramWorker) Close() error {
	if v.cancel != nil {
		v.cancel()
	}
	v.wg.Wait()
	return nil
}

// normalizeForwardFailover maps a failover value to a known mode, defaulting to hold.
func normalizeForwardFailover(failover string) string {
	if failover == forwardFailoverSlate {
		return forwardFailoverSlate
	}
	return forwardFailoverHold
}

// EnsureProgram returns the program bus for the source, creating and starting it on first use.
// The returned bus is reference counted, callers should call ReleaseProgram when done.
func (v *ProgramWorker) EnsureProgram(app, stream, failover, failoverLevel string) *ProgramBus {
	v.lock.Lock()
	defer v.lock.Unlock()

	key := fmt.Sprintf("%v/%v", app, stream)
	if bus, ok := v.programs[key]; ok {
		bus.addRef()
		bus.setFailover(failover)
		bus.setFailoverLevel(failoverLevel)
		return bus
	}

	if v.baseCtx == nil {
		return nil
	}

	ctx, cancel := context.WithCancel(v.baseCtx)
	bus := &ProgramBus{
		sourceApp: app, sourceStream: stream,
		programApp: app, programStream: forwardProgramStreamName(app, stream),
		failover:        normalizeForwardFailover(failover),
		failoverLevel:   failoverLevel,
		failoverChanged: make(chan struct{}, 1),
		cancel:          cancel,
		refs:            1,
	}
	v.programs[key] = bus

	v.wg.Add(1)
	go func() {
		defer v.wg.Done()
		bus.Run(ctx)
	}()

	return bus
}

// ReapplyFailover re-resolves the mode for every running source and rebuilds the ones that changed.
// Called after a settings update or a per-source override so the change takes effect immediately.
func (v *ProgramWorker) ReapplyFailover(ctx context.Context) (changed []string) {
	v.lock.Lock()
	buses := make(map[string]*ProgramBus, len(v.programs))
	for key, bus := range v.programs {
		buses[key] = bus
	}
	v.lock.Unlock()

	for key, bus := range buses {
		app, stream, ok := splitProgramKey(key)
		if !ok {
			continue
		}
		mode, level := resolveForwardFailover(ctx, app, stream)
		if bus.applyFailover(mode, level) {
			changed = append(changed, key)
			logger.Tf(ctx, "forward program failover reapplied, source=%v mode=%v", key, mode)
		}
	}
	return changed
}

// splitProgramKey turns "app/stream" back into its parts.
func splitProgramKey(key string) (app, stream string, ok bool) {
	for i := 0; i < len(key); i++ {
		if key[i] == '/' {
			return key[:i], key[i+1:], key[:i] != "" && key[i+1:] != ""
		}
	}
	return "", "", false
}

// GetProgram returns the program bus for the source without changing the reference count, used
// only to query the status. Returns nil if there is no program for the source.
func (v *ProgramWorker) GetProgram(app, stream string) *ProgramBus {
	v.lock.Lock()
	defer v.lock.Unlock()
	return v.programs[fmt.Sprintf("%v/%v", app, stream)]
}

// ReleaseProgram drops a reference to the program bus, stopping it when the last one is gone.
func (v *ProgramWorker) ReleaseProgram(app, stream string) {
	v.lock.Lock()
	defer v.lock.Unlock()

	key := fmt.Sprintf("%v/%v", app, stream)
	bus, ok := v.programs[key]
	if !ok {
		return
	}

	if bus.delRef() {
		bus.stop()
		delete(v.programs, key)
	}
}

// ProgramBus keeps an internal program stream always published, by running a persistent relay
// that reads the source via HTTP-FLV with reconnect. Because HTTP is the only protocol that
// FFmpeg can auto-reconnect, the relay (and thus the program publisher connection) survives a
// source outage: the program never un-publishes, so downstream consumers are never disconnected
// and simply hold the last frame until the source recovers, see docs/forward-program-bus.md.
type ProgramBus struct {
	sourceApp, sourceStream   string
	programApp, programStream string

	cancel context.CancelFunc

	lock      sync.Mutex
	refs      int
	mode      string
	failover  string
	pubCancel context.CancelFunc
	pid       int32
	switches  int
	// The program's own progress, so the transcode cost is visible instead of inferred.
	metrics      ProgramMetrics
	metricsAt    time.Time
	startedAt    time.Time
	firstFrameAt time.Time
	// generation increments every time a publisher process starts (including retries after the
	// process dies), so downstream consumers can tell that the program was re-published and must
	// reconnect with a fresh ffmpeg.
	generation   int
	sourceActive bool
	// When the source first became inactive, to implement the optional offline-stop policy.
	inactiveSince time.Time
	lastSwitchAt  *time.Time
	lastError     string
	lastErrorAt   time.Time
	attemptAt     time.Time
	// repair: the source turned out to have broken timestamps, so the publisher switches to
	// timestamp regeneration. The cadence (VFR or CFR) is deliberately NOT changed.
	repaired bool
	pubCmd   *exec.Cmd
	// plan/planReason: what the live publisher currently does with the source timeline, and why.
	plan       string
	planReason string

	// failoverChanged wakes Run so it can restart with the new hold/composite topology. The mode is
	// a property of the source, so a settings change must rebuild the publisher, not just store a
	// field (previously a change silently did nothing while another target held the bus).
	failoverChanged chan struct{}
	runCancel       context.CancelFunc
	// failoverLevel records which level decided the mode (source/global/default) so the UI can say
	// WHY this source is in hold or slate instead of guessing from the config.
	failoverLevel string
	// rateSkipNoted limits the "measured rate ignored" event to one per fast-timeline episode.
	rateSkipNoted bool
	// Timeline rescaling state. rescaleFactor is the timestamp factor currently applied (0 = none),
	// rescaleSourceRate is the measured source multiple (undone from our own output), and
	// rescaleCandidateSince tracks how long a deviation has persisted before auto mode acts.
	rescaleFactor         float64
	rescaleSourceRate     float64
	rescaleMode           string
	rescaleSince          time.Time
	rescaleCandidateSince time.Time
	// rescaleNormalSince tracks how long the measurement has looked normal, so a revert also
	// needs the sustained window instead of reacting to one healthy sample.
	rescaleNormalSince time.Time
	// rescaleAlertTimes holds recent rescale changes to detect frequent rebuilds.
	rescaleAlertTimes  []time.Time
	rescaleMeasuredEMA float64

	// Measured program A/V offset samples (the last few, to compute a trend).
	avSamples []avOffsetSample
	avOffset  float64
	avSkew    float64
	avDrift   float64
	// Baseline for the cumulative clock comparison. One 5s window is meaningless (audio packets are
	// ~21ms apart, so its span quantises to +/-250ms/min); comparing cumulative spans since the first
	// probe makes the quantisation negligible.
	avSince      time.Time
	avFirstAudio float64
	avFirstVideo float64
	avAt         time.Time

	// Stall accounting. A single stall is worth a retry; two within two minutes mean the source
	// keeps starving the filter graph, so the bus degrades to the base-only publisher.
	stalls         int
	lastStallAt    time.Time
	slateRequested bool

	// Source reconnect evidence from the relay FFmpeg stderr.
	reconnects      int
	lastReconnectAt *time.Time
	reconnectReason string

	// The source's video size and frame rate, probed while it is live, so the slate can match
	// it — a resolution/fps change at the handoff would disturb the copied downstream.
	srcWidth, srcHeight int32
	// The source's average frame rate as a rational (e.g. "60" or "1475589000/24728941"), used
	// as the slate/base frame rate so the video's media clock tracks the source's real time.
	srcRate string
	// srcCFR is true when the probed average frame rate matches the nominal one, i.e. the source
	// already delivers constant frame rate. Transcoding such a source (CFR->CFR) only burns GPU and
	// can make the program timeline drift, so the program relays it with -c copy instead.
	srcCFR bool
	// srcCadenceOK records whether the cadence sampling produced a verdict. Headers are not a
	// substitute: calling a sparse source "CFR" from r_frame_rate is exactly the wrong label.
	srcCadenceOK bool
	// Measured cadence evidence: the header rates can claim CFR for a source that visibly
	// drops frames, so the verdict is backed by the actual frame spacing.
	srcJitterMS   float64
	srcMaxGapMS   float64
	srcP90GapMS   float64
	srcSparse     bool
	srcLongGaps   int
	sparseLogged  bool
	srcAudioKbps  int32
	srcSampleRate int32

	// The program diagnostics timeline and recent publisher logs (bounded rings).
	events []ForwardEvent
	logs   []string
	// args is the actual publisher command (program layer: normalize/relay/composite), so the
	// diagnostics page can show it next to the fanout's own -c copy command.
	args string
}

// ProgramStatus is a snapshot of a program bus for the API.
// applyProgramProgress folds one "key=value" line from FFmpeg's -progress stream into the metrics.
// Kept separate so the parsing is testable without spawning FFmpeg.
func applyProgramProgress(pm *ProgramMetrics, key, value string) {
	switch key {
	case "frame":
		if n, err := strconv.ParseInt(value, 10, 64); err == nil {
			pm.Frame = n
		}
	case "fps":
		if f, err := strconv.ParseFloat(value, 64); err == nil {
			pm.FPS = f
		}
	case "speed":
		// FFmpeg prints "1.01x", and "N/A" before the first block.
		if f, err := strconv.ParseFloat(strings.TrimSuffix(value, "x"), 64); err == nil {
			pm.Speed = f
		}
	case "bitrate":
		if f, err := strconv.ParseFloat(strings.TrimSuffix(value, "kbits/s"), 64); err == nil {
			pm.BitrateKbps = f
		}
	case "out_time_us":
		if n, err := strconv.ParseInt(value, 10, 64); err == nil {
			pm.MediaSeconds = float64(n) / 1e6
		}
	}
}

// ProgramMetrics is the program publisher's own FFmpeg progress. The fanout metrics only describe
// the copy that leaves the program; without this the transcode itself (fps, speed, bitrate) is
// invisible, so "how long does the composite pipeline take" had no answer.
type ProgramMetrics struct {
	Frame        int64   `json:"frame,omitempty"`
	FPS          float64 `json:"fps,omitempty"`
	Speed        float64 `json:"speed,omitempty"`
	BitrateKbps  float64 `json:"bitrateKbps,omitempty"`
	MediaSeconds float64 `json:"mediaSeconds,omitempty"`
	// EncodedFPS is frame/mediaSeconds, the rate actually delivered rather than the instantaneous one.
	EncodedFPS float64 `json:"encodedFps,omitempty"`
	UpdatedAt  string  `json:"updatedAt,omitempty"`
	// StartupMS is how long the publisher took to produce its first frame in this run.
	StartupMS int64 `json:"startupMs,omitempty"`
}

type ProgramStatus struct {
	Source   string
	Program  string
	Mode     string
	Failover string
	// FailoverLevel is source/global/default, i.e. which rule decided the mode.
	FailoverLevel string
	PID           int32
	Switches      int
	Generation    int
	SourceActive  bool
	// The probed source geometry/audio, so a session record can state what was read at the time.
	SourceWidth      int32
	SourceHeight     int32
	SourceAudioKbps  int32
	SourceSampleRate int32
	// The source's probed average frame rate, to compare with the output (normalize/CFR).
	SourceRate string
	// SourceCFR reports whether the source cadence was classified as constant, which is what
	// "auto" acts on; without it the plan is not explainable from the UI.
	SourceCFR bool
	// Measured frame spacing, so the UI can show the evidence behind the verdict.
	SourceJitterMS float64
	SourceMaxGapMS float64
	// SourceP90GapMS/SourceSparse/SourceLongGaps describe a low-cadence source: a copy plan forwards
	// the holes, which downstream players cannot fill.
	SourceP90GapMS float64
	SourceSparse   bool
	SourceLongGaps int
	LastSwitchAt   string
	// ProgramMetrics is the publisher's own progress, so the transcode cost is measurable.
	ProgramMetrics *ProgramMetrics
	// AVOffsetMS is the measured audio/video offset of the program stream: how far the picture sits
	// from the sound. None of the clock metrics can see this, so without it a desync is invisible.
	AVOffsetMS    float64
	AVSkewPerMin  float64
	AVDriftPerMin float64
	AVSamples     int
	AVUpdatedAt   string
	LastError     string
	// Timeline rescaling: the source can run at a different speed than the wall clock, so the
	// timestamps are rewritten (never the picture). Factor is what is applied right now.
	RescaleMode       string
	RescaleFactor     float64
	RescaleSourceRate float64
	RescaleSince      string
	// Plan is the resolved timeline plan (copy/repair/cfr) and PlanReason why it was chosen.
	Plan       string
	PlanReason string
	// StaleErrorAt/AttemptAt let the caller ignore an error that predates the current publisher
	// attempt: after a restart the old message stayed on screen and looked like a live fault.
	LastErrorAt time.Time
	AttemptAt   time.Time

	Reconnects      int
	LastReconnectAt string
	ReconnectReason string

	Events []ForwardEvent
	// Logs keeps the recent program-publisher stderr lines (bounded), so a failure explains itself
	// in the UI instead of only surfacing "exit status N".
	Logs []string
	// Args is the publisher command line (redacted), the "CFR/normalize" half of the pipeline.
	Args string
}

func (v *ProgramBus) String() string {
	v.lock.Lock()
	defer v.lock.Unlock()
	return fmt.Sprintf("source=%v/%v, program=%v/%v, mode=%v, pid=%v, switches=%v, source_active=%v",
		v.sourceApp, v.sourceStream, v.programApp, v.programStream, v.mode, v.pid, v.switches, v.sourceActive)
}

func (v *ProgramBus) addRef() {
	v.lock.Lock()
	defer v.lock.Unlock()
	v.refs++
}

func (v *ProgramBus) delRef() bool {
	v.lock.Lock()
	defer v.lock.Unlock()
	v.refs--
	return v.refs <= 0
}

func (v *ProgramBus) stop() {
	if v.cancel != nil {
		v.cancel()
	}
}

// setFailover stores the resolved mode. Applying it is a separate step (applyFailover) because the
// caller decides whether a running publisher must be rebuilt.
func (v *ProgramBus) setFailover(failover string) {
	if failover != forwardFailoverSlate {
		failover = forwardFailoverHold
	}
	v.lock.Lock()
	defer v.lock.Unlock()
	v.failover = failover
}

// applyFailover switches the runtime topology when the resolved mode differs from the running one.
// It cancels the current run; Run() then re-dispatches hold/composite. The switch costs one program
// republish, which is why it only happens on an actual mode change.
func (v *ProgramBus) applyFailover(mode, level string) (changed bool) {
	if mode != forwardFailoverSlate {
		mode = forwardFailoverHold
	}
	v.lock.Lock()
	v.failoverLevel = level
	if v.failover == mode {
		v.lock.Unlock()
		return false
	}
	v.failover = mode
	cancel := v.runCancel
	ch := v.failoverChanged
	v.addEventLocked("failover-change", mode)
	v.lock.Unlock()

	if ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	if cancel != nil {
		cancel()
	}
	return true
}

// setFailoverLevel records which level decided the mode without touching the running topology.
func (v *ProgramBus) setFailoverLevel(level string) {
	if level == "" {
		return
	}
	v.lock.Lock()
	v.failoverLevel = level
	v.lock.Unlock()
}

func (v *ProgramBus) failoverMode() string {
	v.lock.Lock()
	defer v.lock.Unlock()
	if v.failover == "" {
		return forwardFailoverHold
	}
	return v.failover
}

func (v *ProgramBus) setPID(pid int32) {
	v.lock.Lock()
	defer v.lock.Unlock()
	v.pid = pid
}

func (v *ProgramBus) setSourceActive(active bool) {
	v.lock.Lock()
	defer v.lock.Unlock()
	wasActive := v.sourceActive
	v.sourceActive = active
	if active {
		v.inactiveSince = time.Time{}
	} else if wasActive && v.inactiveSince.IsZero() {
		// Start the offline clock only after the source was actually active. Starting it on the
		// initial (never-published) state would make the offline-stop policy fire immediately.
		v.inactiveSince = time.Now()
	}
}

// sourceInactiveFor reports how long the source has been inactive (zero when active or unknown).
func (v *ProgramBus) sourceInactiveFor() time.Duration {
	v.lock.Lock()
	defer v.lock.Unlock()
	if v.sourceActive || v.inactiveSince.IsZero() {
		return 0
	}
	return time.Since(v.inactiveSince)
}

func (v *ProgramBus) setLastError(err error) {
	v.lock.Lock()
	defer v.lock.Unlock()
	v.lastError = err.Error()
}

// onRelayLog records the source reconnect evidence from the relay FFmpeg stderr, for example:
//
//	[http @ ...] Will reconnect at 408673 in 0 second(s), error=End of file.
//	[http @ ...] HTTP error 502 Bad Gateway
//
// Each "Will reconnect" is one reconnect attempt against the source. The buffered stderr line
// may contain a long progress blob, so the reason is trimmed to the [http @ ...] marker.
func (v *ProgramBus) onRelayLog(line string) {
	lower := strings.ToLower(line)
	isReconnect := strings.Contains(line, "Will reconnect") || strings.Contains(line, "HTTP error")
	isError := strings.Contains(lower, "error") || strings.Contains(lower, "invalid") ||
		strings.Contains(lower, "no such") || strings.Contains(lower, "cannot") ||
		strings.Contains(lower, "failed") || strings.Contains(lower, "unable")
	// Keep every non-progress line: option/IO failures do not always contain "error", but skip the
	// startup banner so it does not evict the actual error from the bounded ring.
	if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "frame=") ||
		strings.HasPrefix(line, "size=") || strings.Contains(line, "Press [q]") ||
		strings.HasPrefix(line, "ffmpeg version") || strings.HasPrefix(line, "built with") ||
		strings.HasPrefix(line, "configuration:") || strings.HasPrefix(line, "  lib") ||
		strings.HasPrefix(line, "lib") {
		return
	}

	reason := strings.TrimSpace(line)
	if i := strings.Index(reason, "[http @"); i >= 0 {
		reason = reason[i:]
	}
	if len(reason) > 300 {
		reason = reason[:300]
	}

	v.lock.Lock()
	defer v.lock.Unlock()

	if strings.Contains(line, "Will reconnect") {
		v.reconnects++
		v.addEventLocked("program-reconnect", reason)
	}
	v.logs = append(v.logs, reason)
	if len(v.logs) > forwardDiagRingSize {
		v.logs = v.logs[len(v.logs)-forwardDiagRingSize:]
	}
	if isError && !isReconnect {
		v.lastError = reason
		v.addEventLocked("program-error", reason)
	}
	now := time.Now()
	v.lastReconnectAt = &now
	v.reconnectReason = reason
}

func (v *ProgramBus) addEventLocked(name, detail string) {
	v.events = append(v.events, ForwardEvent{At: time.Now().Format(time.RFC3339), Name: name, Detail: detail})
	if len(v.events) > forwardDiagRingSize {
		v.events = v.events[len(v.events)-forwardDiagRingSize:]
	}
}

// rescaleFactorSnapshot returns the timestamp factor currently applied (0 = none).
func (v *ProgramBus) rescaleFactorSnapshot() float64 {
	v.lock.Lock()
	defer v.lock.Unlock()
	return v.rescaleFactor
}

// applyTimelineRescale decides whether the source timestamps should be rewritten. The measurement is
// taken from the publisher's own progress (frames/second vs media seconds) and then divided by the
// applied factor, because after rescaling the output reads 1.00x and the source would look healthy.
func (v *ProgramBus) applyTimelineRescale(ctx context.Context) {
	conf := forwardSlateConfigLoad(ctx)
	mode := conf.TimelineRescaleMode
	if mode == "" {
		mode = "auto"
	}

	v.lock.Lock()
	applied := v.rescaleFactor
	fps, frame, media := v.metrics.FPS, v.metrics.Frame, v.metrics.MediaSeconds
	sourceActive := v.sourceActive
	v.lock.Unlock()

	// Never decide while the source is offline: the measurement decays during the outage and a
	// rebuild would cost a gap for a number that no longer describes the source.
	if !sourceActive {
		return
	}

	// A run that just (re)started has too little data: frame/media is still dominated by the warm-up
	// burst, which is where the 0.52x readings and factor 1.92 came from.
	if frame < 300 || media < 10 {
		return
	}

	outRate := 0.0
	if fps > 0 && frame > 0 && media > 0 {
		outRate = fps / (float64(frame) / media)
	}
	sourceRate := 0.0
	if outRate > 0 {
		if applied > 0 {
			sourceRate = outRate / applied
		} else {
			sourceRate = outRate
		}
	}
	// Smooth it: the raw ratio moves with encoder pacing, and acting on every wobble would
	// republish (a downstream gap) for nothing. 70/30 keeps a real change visible within a minute.
	if sourceRate > 0 {
		v.lock.Lock()
		if v.rescaleMeasuredEMA <= 0 {
			v.rescaleMeasuredEMA = sourceRate
		} else {
			v.rescaleMeasuredEMA = 0.7*v.rescaleMeasuredEMA + 0.3*sourceRate
		}
		sourceRate = v.rescaleMeasuredEMA
		v.lock.Unlock()
	}

	// Both directions need the sustained window: acting on one 30s sample republished the program
	// every 30-90 seconds during the 2026-12-11 incident (0.52x -> 1.92x -> off -> 1.13x).
	v.lock.Lock()
	if mode == "" || mode == "auto" {
		deviation := sourceRate > 0 && timelineRescaleDeviation(sourceRate) > timelineRescaleTolerance
		if deviation {
			if v.rescaleCandidateSince.IsZero() {
				v.rescaleCandidateSince = time.Now()
			}
			v.rescaleNormalSince = time.Time{}
		} else if sourceRate > 0 && timelineRescaleDeviation(sourceRate) <= timelineRescaleRevertTolerance {
			// Only a genuinely normal rate may start the revert timer; 2-5% holds the current state.
			if v.rescaleNormalSince.IsZero() {
				v.rescaleNormalSince = time.Now()
			}
			v.rescaleCandidateSince = time.Time{}
		} else {
			v.rescaleCandidateSince = time.Time{}
			v.rescaleNormalSince = time.Time{}
		}
	} else {
		v.rescaleCandidateSince = time.Time{}
		v.rescaleNormalSince = time.Time{}
	}
	deviateFor := time.Duration(0)
	if !v.rescaleCandidateSince.IsZero() {
		deviateFor = time.Since(v.rescaleCandidateSince)
	}
	normalFor := time.Duration(0)
	if !v.rescaleNormalSince.IsZero() {
		normalFor = time.Since(v.rescaleNormalSince)
	}
	v.rescaleMode = mode
	v.rescaleSourceRate = sourceRate
	v.lock.Unlock()

	target := timelineRescaleDecision(mode, applied, sourceRate, conf.TimelineRescaleRate, deviateFor, normalFor)
	if !timelineRescaleChanged(applied, target) {
		return
	}

	v.lock.Lock()
	v.rescaleFactor = target
	if target > 0 {
		v.rescaleSince = time.Now()
	} else {
		v.rescaleSince = time.Time{}
	}
	if target > 0 {
		v.addEventLocked("timeline-rescale", fmt.Sprintf(
			"source timeline %.2fx realtime, scaling timestamps by %.3fx (%v)", sourceRate, target, modeLabel(mode)))
	} else {
		v.addEventLocked("timeline-rescale", fmt.Sprintf(
			"source timeline back to normal (%.2fx), timestamps unscaled", sourceRate))
	}
	v.lock.Unlock()
	logger.Tf(ctx, "forward program timeline rescale applied=%.4f source=%.3f mode=%v", target, sourceRate, mode)
	v.raiseRescaleAlert(ctx, applied, target, sourceRate, mode)

	current := v.currentMode()
	if current == "" || current == programModeIdle {
		return // next switchPublisher picks the factor up
	}
	if err := v.switchPublisher(ctx, current); err != nil {
		logger.Wf(ctx, "forward program rebuild after rescale err %+v", err)
	}
}

// raiseRescaleAlert records a rescale rebuild in the alert history: applying or reverting the factor
// republishes the program, which costs the downstream a short gap, so it must not be visible only in
// the event timeline. Three changes within 30 minutes is treated as a storm.
func (v *ProgramBus) raiseRescaleAlert(ctx context.Context, applied, target, sourceRate float64, mode string) {
	if rdb == nil {
		return
	}

	now := time.Now()
	v.lock.Lock()
	keep := v.rescaleAlertTimes[:0]
	for _, at := range v.rescaleAlertTimes {
		if now.Sub(at) <= 30*time.Minute {
			keep = append(keep, at)
		}
	}
	keep = append(keep, now)
	v.rescaleAlertTimes = keep
	count := len(keep)
	app, stream := v.programApp, v.programStream
	v.lock.Unlock()

	label := fmt.Sprintf("節目源 %v/%v", app, stream)
	platform := fmt.Sprintf("program:%v/%v", app, stream)
	kind, severity := "timeline-rescale", "info"
	message := fmt.Sprintf("來源時間軸 %.2fx：時間戳縮放 ×%.3f（重建節目源，下游短暫中斷）", sourceRate, target)
	if target == 0 {
		message = fmt.Sprintf("來源時間軸恢復正常（%.2fx）：取消時間戳縮放（重建節目源）", sourceRate)
	}
	if count >= 3 {
		kind, severity = "timeline-rescale-storm", "warning"
		message = fmt.Sprintf("30 分鐘內重縮放 %d 次（最近：來源 %.2fx → ×%.3f），節目源反覆重建", count, sourceRate, target)
	}

	alertCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	emitForwardAlert(alertCtx, ForwardAlert{
		Platform: platform, Label: label, Kind: kind, Severity: severity, Message: message,
	})
}

// modeLabel keeps the event text readable without translating the stored value.
func modeLabel(mode string) string {
	if mode == "" {
		return "auto"
	}
	return mode
}

// applyMeasuredRate adopts the measured frame rate when it differs from what the publisher was
// built with. A rebuild is cheap compared with encoding at the wrong rate for hours, and the event
// timeline records why it happened.
func (v *ProgramBus) applyMeasuredRate(ctx context.Context) {
	verdict, err := v.probeSourceCadence(ctx)
	if err != nil || !verdict.OK || verdict.Rate <= 0 {
		return
	}
	measured := measuredRateString(verdict.Rate)
	if measured == "" {
		return
	}

	// The cadence probe measures frames per MEDIA second. When the source timeline runs fast, that
	// number is deflated by the same factor (a 60fps source stamped 1.28x fast reads ~47fps), so
	// adopting it would rebuild the publisher onto a wrong rate for no reason. Observed live on
	// 2026-11-26 ("measured 50 fps (was 60), rebuilding").
	if r := v.mediaTimelineRate(); r > 1.05 {
		// Record once per episode: the probe runs every 30s, and 30 identical events buried the
		// rest of the timeline during the 2026-11-26 live test.
		v.lock.Lock()
		report := !v.rateSkipNoted
		v.rateSkipNoted = true
		if report {
			v.addEventLocked("program-rate-skipped", fmt.Sprintf(
				"measured %v fps ignored, source timeline runs %.2fx realtime", measured, r))
		}
		v.lock.Unlock()
		if report {
			logger.Tf(ctx, "forward program measured rate %v ignored, media rate %.3f", measured, r)
		}
		return
	}
	v.lock.Lock()
	v.rateSkipNoted = false
	v.lock.Unlock()

	v.setSourceCadence(verdict)

	_, _, current := v.sourceSize()
	if current == "" || sameRate(current, measured) {
		return
	}

	mode := v.currentMode()
	v.lock.Lock()
	v.srcRate = measured
	v.lock.Unlock()

	if mode == "" || mode == programModeIdle {
		// Nothing is publishing yet: the next switchPublisher uses the measured rate, so there is
		// no reason to spend a republish here.
		return
	}

	v.lock.Lock()
	v.addEventLocked("program-rate", fmt.Sprintf("measured %v fps (was %v), rebuilding publisher", measured, current))
	v.lock.Unlock()
	logger.Tf(ctx, "forward program measured rate %v, previous %v, rebuilding", measured, current)

	if err := v.switchPublisher(ctx, mode); err != nil {
		logger.Wf(ctx, "forward program rebuild after rate change err %+v", err)
	}
}

// mediaTimelineRate returns how much media time the publisher produces per wall second, derived from
// its own progress output (frames/second vs frames of media). Returns 0 when not measurable.
func (v *ProgramBus) mediaTimelineRate() float64 {
	v.lock.Lock()
	defer v.lock.Unlock()
	m := v.metrics
	if m.FPS <= 0 || m.Frame <= 0 || m.MediaSeconds <= 0 {
		return 0
	}
	encoded := float64(m.Frame) / m.MediaSeconds
	if encoded <= 0 {
		return 0
	}
	return m.FPS / encoded
}

// sameRate compares two rate strings, treating rates within 1% as equal.
func sameRate(a, b string) bool {
	aNum, aDen, okA := parseFPS(a)
	bNum, bDen, okB := parseFPS(b)
	if !okA || !okB || aDen == 0 || bDen == 0 {
		return a == b
	}
	av, bv := float64(aNum)/float64(aDen), float64(bNum)/float64(bDen)
	if av <= 0 || bv <= 0 {
		return a == b
	}
	diff := av - bv
	if diff < 0 {
		diff = -diff
	}
	return diff <= bv*0.03
}

// currentMode reports the publisher mode the bus is running (live, composite), taken under the
// lock because the caller is outside the bus.
func (v *ProgramBus) currentMode() string {
	v.lock.Lock()
	defer v.lock.Unlock()
	return v.mode
}

func (v *ProgramBus) queryStatus() ProgramStatus {
	v.lock.Lock()
	defer v.lock.Unlock()

	status := ProgramStatus{
		Source:            fmt.Sprintf("%v/%v", v.sourceApp, v.sourceStream),
		Program:           fmt.Sprintf("%v/%v", v.programApp, v.programStream),
		Mode:              v.mode,
		FailoverLevel:     v.failoverLevel,
		ProgramMetrics:    &v.metrics,
		Failover:          v.failover,
		PID:               v.pid,
		Switches:          v.switches,
		Generation:        v.generation,
		SourceActive:      v.sourceActive,
		SourceRate:        v.srcRate,
		SourceWidth:       v.srcWidth,
		SourceHeight:      v.srcHeight,
		SourceAudioKbps:   v.srcAudioKbps,
		SourceSampleRate:  v.srcSampleRate,
		SourceCFR:         v.srcCFR,
		SourceJitterMS:    v.srcJitterMS,
		SourceMaxGapMS:    v.srcMaxGapMS,
		SourceP90GapMS:    v.srcP90GapMS,
		SourceSparse:      v.srcSparse,
		SourceLongGaps:    v.srcLongGaps,
		LastError:         v.lastError,
		Plan:              v.plan,
		PlanReason:        v.planReason,
		RescaleMode:       v.rescaleMode,
		RescaleFactor:     v.rescaleFactor,
		RescaleSourceRate: v.rescaleSourceRate,
		RescaleSince: func() string {
			if v.rescaleSince.IsZero() {
				return ""
			}
			return v.rescaleSince.Format(time.RFC3339)
		}(),
		AVOffsetMS:      v.avOffset,
		AVSkewPerMin:    v.avDrift,
		AVDriftPerMin:   v.avDrift,
		AVSamples:       len(v.avSamples),
		LastErrorAt:     v.lastErrorAt,
		AttemptAt:       v.attemptAt,
		Reconnects:      v.reconnects,
		ReconnectReason: v.reconnectReason,
		Logs:            append([]string(nil), v.logs...),
		Args:            v.args,
	}
	if status.Mode == "" {
		status.Mode = programModeIdle
	}
	if status.Failover == "" {
		status.Failover = forwardFailoverHold
	}
	if v.lastSwitchAt != nil {
		status.LastSwitchAt = v.lastSwitchAt.Format(time.RFC3339)
	}
	if v.lastReconnectAt != nil {
		status.LastReconnectAt = v.lastReconnectAt.Format(time.RFC3339)
	}
	if !v.avAt.IsZero() {
		status.AVUpdatedAt = v.avAt.Format(time.RFC3339)
	}
	status.Events = append([]ForwardEvent(nil), v.events...)
	return status
}

func (v *ProgramBus) isSourceActive(ctx context.Context) bool {
	streamURL := fmt.Sprintf("%v/%v", v.sourceApp, v.sourceStream)
	if _, err := rdb.HGet(ctx, SRS_STREAM_ACTIVE, streamURL).Result(); err != nil && err != redis.Nil {
		logger.Wf(ctx, "ignore program source check err %+v", err)
		return false
	} else if err == redis.Nil {
		return false
	}
	return true
}

// Run keeps the program published. The failover mode decides how a source outage is handled.
func (v *ProgramBus) Run(ctx context.Context) {
	ctx = logger.WithContext(ctx)
	go v.superviseAVOffset(ctx)
	logger.Tf(ctx, "forward program bus run, %v", v.String())

	// O5: optional raw source archive, independent of the timeline plan and publisher restarts.
	stopArchive := v.startSourceArchive(ctx)
	defer stopArchive()

	for {
		runCtx, cancel := context.WithCancel(ctx)
		mode := v.failoverMode()
		v.lock.Lock()
		v.runCancel = cancel
		v.lock.Unlock()

		done := make(chan struct{})
		go func() {
			defer close(done)
			if mode == forwardFailoverSlate {
				v.runComposite(runCtx)
			} else {
				v.runHold(runCtx)
			}
		}()

		select {
		case <-ctx.Done():
			cancel()
			<-done
			return
		case <-v.failoverChanged:
			logger.Tf(ctx, "forward program failover changed, restarting publisher, mode=%v", v.failoverMode())
			cancel()
			<-done
		}
	}
}

// runHold runs the live relay persistently. It reads the source via HTTP-FLV with reconnect, so
// it survives a source outage and keeps the program published; the downstream stays connected
// and holds the last frame until the source recovers.
func (v *ProgramBus) runHold(ctx context.Context) {
	conf := forwardSlateConfigLoad(ctx)
	// Only the forced-CFR plan needs the source rate/audio before publishing (-r, GOP, audio
	// bitrate). A copy/repair relay does not, so probing first only delayed the first picture:
	// measured on a sparse source, the probes added ~15s and the input analysis another ~20s.
	if forwardNormalizeMode(conf) == "cfr" {
		v.probeSourceSize(ctx)
		v.probeSourceAudio(ctx)
	}
	if err := v.switchPublisher(ctx, programModeLive); err != nil {
		logger.Wf(ctx, "forward program start relay err %+v", err)
	}
	// Probe the source AFTER publishing, in the background, for copy/repair plans. Nothing here
	// changes the plan (auto never forces CFR), but it labels the stream, feeds the sparse
	// diagnostic, and records what was read (resolution / fps / audio) into the run history —
	// without the ~20s of startup delay these probes cost when run before the first frame.
	if forwardNormalizeMode(conf) != "cfr" {
		go func() {
			v.probeSourceSize(ctx)
			v.probeSourceAudio(ctx)
			if plan, why := v.normalizePlan(conf); plan == "copy" {
				v.lock.Lock()
				v.plan, v.planReason = plan, why
				v.lock.Unlock()
			}
		}()
	}

	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()

	wasActive := true
	lastRecoveryProbe := time.Time{}
	lastRateProbe := time.Now()
	for {
		active := v.isSourceActive(ctx)
		v.setSourceActive(active)

		// FFmpeg's HTTP-FLV reconnect does not reliably re-publish the program output after the
		// source returns (the program stays un-published and the fanout never resumes), so
		// restart the relay on recovery (false->true) for a clean re-publish. The fanout reads
		// the program via HTTP-FLV with reconnect, so it survives this publisher change.
		if active && !wasActive {
			logger.Tf(ctx, "forward program source recovered, restart relay")
			if err := v.switchPublisher(ctx, programModeLive); err != nil {
				logger.Wf(ctx, "forward program restart relay err %+v", err)
			}
		}
		wasActive = active

		// Keep measuring: if the real rate changed (an encoder switched profile, or the first
		// probe was a coarse guess), rebuild once instead of encoding at the wrong rate for hours.
		if time.Since(lastRateProbe) > 30*time.Second {
			lastRateProbe = time.Now()
			v.applyMeasuredRate(ctx)
			v.applyTimelineRescale(ctx)
		}

		// On the fallback base, a successful cadence probe is the only proof that the source is
		// delivering frames again (the RTMP session may stay alive while the video path is stuck).
		if v.currentMode() == programModeSlate && time.Since(lastRecoveryProbe) > 5*time.Second {
			lastRecoveryProbe = time.Now()
			if verdict, err := v.probeSourceCadence(ctx); err == nil && verdict.OK {
				logger.Tf(ctx, "forward program source delivers frames again, rebuild composite")
				v.resetStalls()
				v.probeSourceSize(ctx)
				v.probeSourceAudio(ctx)
				_ = v.switchPublisher(ctx, programModeComposite)
			}
		}

		select {
		case <-ctx.Done():
			v.stopPublisher()
			logger.Tf(ctx, "forward program bus done, %v", v.String())
			return
		case <-ticker.C:
		}
	}
}

// runComposite runs a single persistent publisher that renders the picture itself: a base (dark
// colour + clock) with the source overlaid, end-on-EOF. When the source goes away the overlay
// passes the base, so the program keeps flowing with NO publisher change — unlike switching to a
// separate slate publisher, which republishes the program and was the cause of the multi-second
// downstream gap. The fanout therefore never sees a republish, and the outage is seamless. On
// recovery the composite is restarted to read the source again (a source that ended cannot be
// re-added to a running filtergraph), which is the only remaining (brief) reconnect.
func (v *ProgramBus) runComposite(ctx context.Context) {
	// The composite path is not governed by normalizePlan: it always encodes onto a fixed frame
	// rate (the base is generated at the source's nominal rate), so the source cadence is not
	// preserved. Leaving plan empty made the console show nothing for slate targets.
	v.lock.Lock()
	v.plan, v.planReason = "composite", "composite"
	v.lock.Unlock()

	// Learn the source size/fps while it is live, so the slate base matches it.
	v.probeSourceSize(ctx)
	v.probeSourceAudio(ctx)
	// Prefer the measured frame rate over the header guess: a 60fps source has probed as
	// r=1000/1 and later r=120/1, and the composite would then encode at the wrong rate.
	v.applyMeasuredRate(ctx)
	if err := v.switchPublisher(ctx, programModeComposite); err != nil {
		logger.Wf(ctx, "forward program start composite err %+v", err)
	}

	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()

	wasActive := true
	lastRescaleProbe := time.Now()
	for {
		active := v.isSourceActive(ctx)
		v.setSourceActive(active)

		if time.Since(lastRescaleProbe) > 30*time.Second {
			lastRescaleProbe = time.Now()
			v.applyTimelineRescale(ctx)
		}

		if active && !wasActive {
			logger.Tf(ctx, "forward program source recovered, restart composite")
			v.probeSourceSize(ctx)
			v.probeSourceAudio(ctx)
			if err := v.switchPublisher(ctx, programModeComposite); err != nil {
				logger.Wf(ctx, "forward program restart composite err %+v", err)
			}
		}
		wasActive = active

		select {
		case <-ctx.Done():
			v.stopPublisher()
			logger.Tf(ctx, "forward program bus done, %v", v.String())
			return
		case <-ticker.C:
		}
	}
}

// avOffsetSample is one measured offset, kept so a trend can be computed. A single number says
// "the picture is 40ms off now"; the slope says "it is drifting 60ms per minute" - the latter is
// what actually becomes visible to a viewer.
type avOffsetSample struct {
	at       time.Time
	offsetMS float64
}

// avDeliveryOffsetMS is the median of "audio PTS minus video PTS" at the moment each frame arrives.
// It is NOT the lip-sync offset: the comparison is against the newest delivered audio packet, so its
// absolute value carries a fraction-of-an-audio-frame bias and cannot see a constant content offset.
// It is a gross-stall check (audio stops advancing while video continues).
func avDeliveryOffsetMS(video, audio []float64) (float64, bool) {
	if len(video) < 3 || len(audio) < 3 {
		return 0, false
	}
	sort.Float64s(video)
	sort.Float64s(audio)

	offsets := make([]float64, 0, len(video))
	ai := 0
	lastAudio := 0.0
	haveAudio := false
	for _, vpts := range video {
		for ai < len(audio) && audio[ai] <= vpts {
			lastAudio, haveAudio = audio[ai], true
			ai++
		}
		if haveAudio {
			// audio - video, matching the diagnostics page's sign convention.
			offsets = append(offsets, (lastAudio-vpts)*1000)
		}
	}
	if len(offsets) < 3 {
		return 0, false
	}
	sort.Float64s(offsets)
	return offsets[len(offsets)/2], true
}

// avClockSkewPerMin compares how far each track's timeline advanced since the first probe. Equal
// advances (0) mean the clocks stay locked; a sustained non-zero value accumulates into visible
// desynchronisation, which is exactly the failure a re-encode can introduce. At least one minute of
// baseline is required so packet quantisation stays in the low single digits of ms/min.
func avClockSkewPerMin(audioFirst, audioLast, videoFirst, videoLast, wallMinutes float64) (float64, bool) {
	if wallMinutes < 1 || audioLast <= audioFirst || videoLast <= videoFirst {
		return 0, false
	}
	audioSpan := audioLast - audioFirst
	videoSpan := videoLast - videoFirst
	// A track that advanced less than half of the elapsed time is stalled, not slower; reporting it
	// as a rate difference would point at the wrong fault.
	wallSec := wallMinutes * 60
	if audioSpan < wallSec*0.5 || videoSpan < wallSec*0.5 {
		return 0, false
	}
	return (audioSpan - videoSpan) / wallMinutes * 1000, true
}

// avPercentile interpolates a sorted slice. Local copy so the program bus stays independent of the
// diagnostics page's helpers.
func avPercentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	pos := p * float64(len(sorted)-1)
	lo := int(pos)
	hi := lo + 1
	if hi >= len(sorted) {
		return sorted[len(sorted)-1]
	}
	frac := pos - float64(lo)
	return sorted[lo]*(1-frac) + sorted[hi]*frac
}

// superviseAVOffset keeps one long-lived ffprobe on the program stream and derives the A/V clock
// comparison from it every 30s.
//
// The probe must be long-lived: SRS serves each new FLV consumer from its cached start, so separate
// short probes all report timestamps near 0..5s and a cross-probe comparison can never detect drift
// (a bug that made the metric silently report nothing). One consumer per publisher lifetime also
// keeps the cost to a single extra demux stream.
func (v *ProgramBus) superviseAVOffset(ctx context.Context) {
	for ctx.Err() == nil {
		if v.currentMode() == programModeIdle {
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
			}
			continue
		}
		v.captureAVOffset(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}

// captureAVOffset reads packet timestamps until the publisher goes away, then returns so the caller
// can start a fresh capture (a new publisher means a new timeline and a new baseline).
func (v *ProgramBus) captureAVOffset(ctx context.Context) {
	url := fmt.Sprintf("http://localhost:%v/%v/%v.flv", forwardProgramHTTPPort, v.programApp, v.programStream)
	cmd := exec.CommandContext(ctx, "ffprobe", "-v", "error",
		"-show_entries", "packet=codec_type,pts_time", "-of", "csv=p=0", url)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		logger.Wf(ctx, "forward program av capture pipe err %+v", err)
		return
	}
	if err := cmd.Start(); err != nil {
		logger.Wf(ctx, "forward program av capture start err %+v", err)
		return
	}
	defer func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}()

	var firstAudio, firstVideo, lastAudio, lastVideo float64
	var seenAudio, seenVideo bool
	var hadBaseline bool
	var recentAudio, recentVideo []float64
	lastSample := time.Now()

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		parts := strings.Split(strings.TrimSpace(scanner.Text()), ",")
		if len(parts) < 2 {
			continue
		}
		pts, err := strconv.ParseFloat(parts[1], 64)
		if err != nil {
			continue
		}
		switch parts[0] {
		case "video":
			if !seenVideo {
				firstVideo, seenVideo = pts, true
			}
			lastVideo = pts
			recentVideo = append(recentVideo, pts)
		case "audio":
			if !seenAudio {
				firstAudio, seenAudio = pts, true
			}
			lastAudio = pts
			recentAudio = append(recentAudio, pts)
		default:
			continue
		}
		// Keep ~10s of each track: the delivery offset is a 5s measurement and pruning by pts keeps
		// the buffers independent of the stream's frame rate.
		recentVideo = prunePTS(recentVideo, lastVideo-10)
		recentAudio = prunePTS(recentAudio, lastAudio-10)

		if !hadBaseline && seenAudio && seenVideo {
			hadBaseline = true
			v.lock.Lock()
			v.avSince = time.Now()
			v.avFirstAudio, v.avFirstVideo = firstAudio, firstVideo
			v.lock.Unlock()
			logger.Tf(ctx, "forward program av baseline set, audio=%v video=%v", firstAudio, firstVideo)
		}

		if hadBaseline && time.Since(lastSample) >= 30*time.Second {
			lastSample = time.Now()
			v.recordAVOffset(ctx, recentVideo, recentAudio, firstAudio, lastAudio, firstVideo, lastVideo)
		}
	}
}

// prunePTS drops samples at or below cutoff, keeping the slice allocation.
func prunePTS(pts []float64, cutoff float64) []float64 {
	i := 0
	for i < len(pts) && pts[i] <= cutoff {
		i++
	}
	if i == 0 {
		return pts
	}
	return append(pts[:0], pts[i:]...)
}

// recordAVOffset stores one measurement and alerts when the picture and the sound have diverged.
func (v *ProgramBus) recordAVOffset(ctx context.Context, video, audio []float64,
	firstAudio, lastAudio, firstVideo, lastVideo float64) {
	delivery, ok := avDeliveryOffsetMS(video, audio)
	if !ok {
		logger.Tf(ctx, "forward program av delivery no verdict, video=%v audio=%v", len(video), len(audio))
		return
	}

	v.lock.Lock()
	wallMinutes := time.Since(v.avSince).Minutes()
	skew, haveSkew := avClockSkewPerMin(firstAudio, lastAudio, firstVideo, lastVideo, wallMinutes)
	if haveSkew && wallMinutes >= 2 {
		v.avSamples = append(v.avSamples, avOffsetSample{at: time.Now(), offsetMS: skew})
		if len(v.avSamples) > 10 {
			v.avSamples = v.avSamples[len(v.avSamples)-10:]
		}
		v.avSkew, v.avDrift = skew, skew
	}
	v.avOffset = delivery
	v.avAt = time.Now()
	samples, drift := len(v.avSamples), v.avDrift
	app, stream := v.sourceApp, v.sourceStream
	v.lock.Unlock()

	if haveSkew {
		logger.Tf(ctx, "forward program av skew %v ms/min (wall=%v min)", skew, wallMinutes)
	} else {
		logger.Tf(ctx, "forward program av no skew verdict, wall=%v min", wallMinutes)
	}

	// 100ms/min of accumulated divergence becomes visible within minutes; 200ms of delivery skew
	// means one track has effectively stopped relative to the other.
	if haveSkew && ((samples >= 2 && math.Abs(drift) > 100) || math.Abs(delivery) > 200) {
		go emitForwardAlert(context.Background(), ForwardAlert{
			Platform: "", Label: "節目源", Kind: "av-desync", Severity: "critical",
			Message: fmt.Sprintf("節目源 %v/%v 音畫時鐘分歧 %.0f ms/分（交貨偏移 %.0f ms）", app, stream, skew, delivery),
		})
	}
}

// programOutputAdvanced reports whether the publisher produced new media since the last sample.
// FFmpeg emits a "progress" block every stats_period even when it renders nothing, so the block
// itself is not evidence of liveness: treating it as such let a dead publisher sit for five minutes
// until SRS removed it.
func programOutputAdvanced(prevFrame, prevMediaUS, frame, mediaUS int64) bool {
	// 50ms of new media is a real frame at any sane rate; below that it is progress-line jitter.
	return frame > prevFrame || mediaUS > prevMediaUS+50_000
}

// shouldDeclareProgramStall decides whether a publisher is really stuck. Media time alone is not
// enough: a sparse source (a capture app that only sends frames when the picture changes) produces
// long gaps between progress blocks while the publisher is healthy. SRS's cumulative byte counter is
// independent evidence: if it is still growing, the publisher is alive and the sparse cadence is the
// explanation, not a stall.
func shouldDeclareProgramStall(mediaStale, bytesKnown, bytesAdvanced bool) bool {
	if !mediaStale {
		return false
	}
	if bytesKnown && bytesAdvanced {
		return false
	}
	return true
}

// programStallTimeout is the no-output window that counts as stalled. A var so tests can shorten it.
var programStallTimeout = 10 * time.Second

// noteStall records a stalled publisher and reports whether the bus should stop retrying the
// composite. Two stalls inside two minutes mean the source is not delivering frames.
func (v *ProgramBus) noteStall(now time.Time) (fallback bool) {
	v.lock.Lock()
	defer v.lock.Unlock()

	if !v.lastStallAt.IsZero() && now.Sub(v.lastStallAt) > 2*time.Minute {
		v.stalls = 0
	}
	v.stalls++
	v.lastStallAt = now
	if v.stalls >= 2 {
		v.slateRequested = true
	}
	return v.slateRequested
}

// resetStalls clears the accounting once the source proves it can deliver frames again.
func (v *ProgramBus) resetStalls() {
	v.lock.Lock()
	defer v.lock.Unlock()
	v.stalls, v.slateRequested = 0, false
}

// consumeSlateRequest takes the pending fallback request, if any.
func (v *ProgramBus) consumeSlateRequest() bool {
	v.lock.Lock()
	defer v.lock.Unlock()
	want := v.slateRequested
	v.slateRequested = false
	return want
}

func (v *ProgramBus) stopPublisher() {
	v.lock.Lock()
	cancel := v.pubCancel
	v.pubCancel = nil
	v.pid = 0
	v.mode = programModeIdle
	v.lock.Unlock()

	if cancel != nil {
		cancel()
		time.Sleep(programHandoffDelay)
	}
}

func (v *ProgramBus) switchPublisher(parent context.Context, mode string) error {
	v.stopPublisher()

	ctx, cancel := context.WithCancel(parent)

	v.lock.Lock()
	v.mode = mode
	v.pubCancel = cancel
	v.switches++
	now := time.Now()
	v.lastSwitchAt = &now
	switches := v.switches
	v.addEventLocked("program-switch", mode)
	v.lock.Unlock()

	logger.Tf(parent, "forward program switch, program=%v/%v, mode=%v, switches=%v",
		v.programApp, v.programStream, mode, switches)

	go func() {
		defer cancel()
		for ctx.Err() == nil {
			v.lock.Lock()
			v.generation++
			v.attemptAt = time.Now()
			v.lock.Unlock()
			if err := v.runPublisherOnce(ctx, mode); err != nil {
				v.setLastError(err)
				logger.Wf(parent, "forward program publisher err %+v, retry in 2s", err)

				// The source keeps starving the graph: republishing the composite would stall
				// again, so keep the program alive with the fallback base instead.
				if mode != programModeSlate && v.consumeSlateRequest() {
					logger.Wf(parent, "forward program keeps stalling, publishing the fallback base")
					v.switchPublisher(parent, programModeSlate)
					return
				}

				select {
				case <-ctx.Done():
					return
				case <-time.After(2 * time.Second):
				}
				continue
			}
			return
		}
	}()

	return nil
}

func (v *ProgramBus) runPublisherOnce(ctx context.Context, mode string) error {
	output := v.programPublishURL(ctx)

	// Report progress so a hung publisher (e.g. blocked writing to a socket SRS already closed) can
	// be detected and restarted; without this the program stayed unpublished until the target was
	// disabled by hand.
	args := []string{"-progress", "pipe:1", "-stats_period", "1"}
	switch mode {
	case programModeLive:
		// Read the source via HTTP-FLV with reconnect. HTTP is the only protocol FFmpeg can
		// auto-reconnect, so when the source is temporarily offline the relay stays alive (and
		// keeps the program publisher slot) instead of exiting, which would un-publish the
		// program and disconnect every downstream consumer.
		srcURL := fmt.Sprintf("http://localhost:%v/%v/%v.flv", forwardProgramHTTPPort, v.sourceApp, v.sourceStream)
		args = append(args,
			"-reconnect", "1", "-reconnect_at_eof", "1", "-reconnect_streamed", "1",
			"-reconnect_on_http_error", forwardReconnectHTTPError,
			"-reconnect_delay_max", fmt.Sprintf("%v", forwardReconnectDelayMax),
			// A stalled (not closed) HTTP body blocks av_read_frame forever: the publisher then
			// writes nothing and SRS kills it after publish.normal_timeout (7s). Treat 5s of
			// silence as an error so the reconnect path takes over instead of hanging.
			"-rw_timeout", "5000000",
			// Bound the input analysis window. With the defaults, a sparse source kept ffmpeg
			// probing for ~20s before its first output frame (measured 20.9s vs 1.6s on a 30fps
			// source), so viewers waited that long for any picture.
			"-analyzeduration", "2000000", "-probesize", "500000",
		)
		if k := v.rescaleFactorSnapshot(); k > 0 {
			args = append(args, "-itsscale", fmt.Sprintf("%.6f", k))
		}
		args = append(args, "-i", srcURL)
		// With the global normalize option on, the program is transcoded ONCE here so every
		// downstream target can -c copy the identical stream. Otherwise it is a zero-transcode
		// relay. (Experiment C2 showed the republish, not the codec change, is the handoff root
		// cause.)
		conf := forwardSlateConfigLoad(ctx)
		// Decide between preserving the source cadence (copy) and forcing a constant frame rate.
		// Forcing CFR inserts duplicate frames and destroys the original VFR timing, so it is opt-in
		// (mode=cfr) or a fallback; "auto" preserves a variable-rate source as-is.
		plan, why := v.normalizePlan(conf)
		v.lock.Lock()
		v.plan, v.planReason = plan, why
		v.lock.Unlock()
		logger.Tf(ctx, "forward program normalize plan, plan=%v reason=%v mode=%v sourceCFR=%v",
			plan, why, conf.NormalizeMode, v.sourceCFR())
		if plan == "repair" {
			// Broken source timeline: regenerate timestamps and keep the cadence. igndts makes the
			// demuxer rebuild DTS from PTS (broken DTS is the common failure), genpts fills gaps,
			// passthrough prevents the encoder-side frame duplication that CFR would introduce.
			args = append(args, "-fflags", "+genpts+igndts", "-fps_mode", "passthrough", "-c", "copy")
		} else if plan == "copy" {
			args = append(args, "-c", "copy")
		} else if plan == "cfr" {
			rate := v.resolveOutputRate(conf)
			gop := forwardGOPFrames(rate, conf.KeyframeSeconds)
			// Pin the output rate explicitly. Without -r, ffmpeg derives CFR from its own guess
			// of the input rate (avg_frame_rate), which varies run to run (59.5 / 36.7) and
			// changes after a program restart. The GOP below uses the same pinned rate.
			args = append(args, "-fflags", "+genpts", "-fps_mode", "cfr", "-r", rate)
			args = append(args, forwardVideoEncodeArgs(conf.OutputBitrateMbps, conf.OutputCQ, conf.OutputPresets, conf.OutputTunes)...)
			args = append(args, "-g", fmt.Sprintf("%d", gop), "-keyint_min", fmt.Sprintf("%d", gop))
			// Keep keyframes at the fixed -g interval: x264 uses -sc_threshold 0, NVENC the
			// equivalent -no-scenecut 1 (disable adaptive I-frame insertion at scene cuts).
			if forwardVideoEncoderName() == "libx264" {
				args = append(args, "-sc_threshold", "0")
			} else {
				args = append(args, "-no-scenecut", "1")
			}
			args = append(args, "-af", "aresample=async=1:first_pts=0", "-c:a", "aac", "-b:a", fmt.Sprintf("%dk", v.audioKbps()))
		} else {
			args = append(args, "-c", "copy")
		}
		// Keep the muxer tolerant of the source's initial timestamp offset (audio can start ~2s before
		// video); without this FLV/RTMP can reject the first packets with EINVAL.
		args = append(args, "-avoid_negative_ts", "make_zero",
			// Do not buffer output waiting for the other stream to catch up: a source with a big
			// PTS/DTS jump would otherwise keep ffmpeg silent for seconds and SRS then kills the
			// publisher as dead.
			"-max_interleave_delta", "0", "-f", "flv", output)
	case programModeComposite:
		// A single persistent publisher that renders the slate itself: a dark base with a
		// ticking clock, the source overlaid end-on-EOF, and the audio mixed with silence (so
		// it lasts when the source ends). The program never republishes, so a source outage is
		// seamless for the downstream, see runComposite.
		w, h, _ := v.sourceSize()
		srcURL := fmt.Sprintf("http://localhost:%v/%v/%v.flv", forwardProgramHTTPPort, v.sourceApp, v.sourceStream)
		slateConf := forwardSlateConfigLoad(ctx)
		rate := v.resolveOutputRate(slateConf)
		filter := fmt.Sprintf(
			"[0:v]%v,%v[bg];[bg][2:v]overlay=eof_action=pass:x=0:y=0,%v[v];[1:a][2:a]amix=inputs=2:duration=longest:dropout_transition=0,aresample=async=1:first_pts=0[a]",
			forwardSlateTextDrawtext(forwardSlateActiveText(slateConf, forwardEndedAny(ctx))), forwardSlateDrawtext(),
			// The end text is drawn after the overlay so it is visible over a live picture too, and
			// it starts empty: painting the "source lost" message over a healthy picture would be
			// the opposite of what it means.
			forwardEndDrawtext(forwardEndOverlayText(slateConf, forwardEndedAny(ctx))),
		)
		args = append(args,
			"-re",
			"-f", "lavfi", "-i", forwardSlateVideo(w, h, rate),
			"-f", "lavfi", "-i", fmt.Sprintf("anullsrc=channel_layout=stereo:sample_rate=%d", v.sampleRate()),
			// See the live branch: a silent socket must not block the whole graph, otherwise the
			// composite stops emitting frames and SRS drops the publisher.
			"-rw_timeout", "5000000",
			"-analyzeduration", "2000000", "-probesize", "500000",
		)
		if k := v.rescaleFactorSnapshot(); k > 0 {
			args = append(args, "-itsscale", fmt.Sprintf("%.6f", k))
		}
		args = append(args,
			"-i", srcURL,
			"-filter_complex", filter,
			"-map", "[v]", "-map", "[a]",
		)
		gop := forwardGOPFrames(rate, slateConf.KeyframeSeconds)
		args = append(args, "-r", rate)
		args = append(args, forwardVideoEncodeArgs(slateConf.OutputBitrateMbps, slateConf.OutputCQ, slateConf.OutputPresets, slateConf.OutputTunes)...)
		args = append(args, "-g", fmt.Sprintf("%d", gop), "-keyint_min", fmt.Sprintf("%d", gop),
			"-sc_threshold", "0", "-c:a", "aac", "-b:a", fmt.Sprintf("%dk", v.audioKbps()),
			"-avoid_negative_ts", "make_zero", "-max_interleave_delta", "0", "-f", "flv", output)
	case programModeSlate:
		// Base only: no source input at all, so nothing can block the graph. Used when the source
		// keeps starving the composite; the composite is rebuilt once frames flow again.
		w, h, _ := v.sourceSize()
		conf := forwardSlateConfigLoad(ctx)
		rate := v.resolveOutputRate(conf)
		v.lock.Lock()
		v.plan, v.planReason = "slate", "source-stalled"
		v.lock.Unlock()

		filter := fmt.Sprintf("[0:v]%v,%v,%v[v]",
			forwardSlateTextDrawtext(forwardSlateActiveText(conf, forwardEndedAny(ctx))),
			forwardSlateDrawtext(),
			forwardEndDrawtext(forwardEndOverlayText(conf, forwardEndedAny(ctx))),
		)
		args = append(args,
			"-re",
			"-f", "lavfi", "-i", forwardSlateVideo(w, h, rate),
			"-f", "lavfi", "-i", fmt.Sprintf("anullsrc=channel_layout=stereo:sample_rate=%d", v.sampleRate()),
			"-filter_complex", filter,
			"-map", "[v]", "-map", "1:a",
		)
		gop := forwardGOPFrames(rate, conf.KeyframeSeconds)
		args = append(args, "-r", rate)
		args = append(args, forwardVideoEncodeArgs(conf.OutputBitrateMbps, conf.OutputCQ, conf.OutputPresets, conf.OutputTunes)...)
		args = append(args, "-g", fmt.Sprintf("%d", gop), "-keyint_min", fmt.Sprintf("%d", gop),
			"-sc_threshold", "0", "-c:a", "aac", "-b:a", fmt.Sprintf("%dk", v.audioKbps()),
			"-avoid_negative_ts", "make_zero", "-max_interleave_delta", "0", "-f", "flv", output)
	default:
		return errors.Errorf("invalid program mode %v", mode)
	}

	v.lock.Lock()
	v.args = redactForwardArgs(args)
	v.lock.Unlock()
	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	// The slate clock uses the process timezone; honor the configured one (the container default
	// is usually UTC, which would show the wrong local time).
	if mode == programModeComposite || mode == programModeSlate {
		if conf := forwardSlateConfigLoad(ctx); conf.TZ != "" {
			cmd.Env = append(os.Environ(), "TZ="+conf.TZ)
		}
	}

	stderr, err := cmd.StderrPipe()
	if err != nil {
		return errors.Wrapf(err, "pipe process")
	}
	progress, err := cmd.StdoutPipe()
	if err != nil {
		return errors.Wrapf(err, "pipe progress")
	}

	if err := cmd.Start(); err != nil {
		return errors.Wrapf(err, "execute ffmpeg %v", strings.Join(args, " "))
	}

	v.setPID(int32(cmd.Process.Pid))
	v.lock.Lock()
	v.pubCmd = cmd
	v.lock.Unlock()
	defer func() {
		v.setPID(0)
		v.lock.Lock()
		if v.pubCmd == cmd {
			v.pubCmd = nil
		}
		v.lock.Unlock()
	}()
	startedAt := time.Now()
	v.lock.Lock()
	v.startedAt = startedAt
	v.firstFrameAt = time.Time{}
	v.metrics = ProgramMetrics{}
	v.metricsAt = time.Time{}
	v.lock.Unlock()
	logger.Tf(ctx, "forward program publisher started, mode=%v, pid=%v", mode, cmd.Process.Pid)

	// Watch the progress stream: if the publisher stops producing media for 10s, kill it so the
	// retry loop republishes the program instead of leaving it silently dead.
	var lastOutputAt atomic.Int64
	lastOutputAt.Store(time.Now().UnixNano())
	var seenFrame, seenMediaUS atomic.Int64
	// Independent liveness evidence from SRS, see shouldDeclareProgramStall.
	var lastBytes float64
	sawBytes, sparseNoted := false, false
	go func() {
		scanner := bufio.NewScanner(progress)
		var pending ProgramMetrics
		for scanner.Scan() {
			line := scanner.Text()
			key, value, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			switch key {
			case "frame":
				if n, err := strconv.ParseInt(value, 10, 64); err == nil {
					pending.Frame = n
				}
			case "fps":
				if f, err := strconv.ParseFloat(value, 64); err == nil {
					pending.FPS = f
				}
			case "speed":
				// FFmpeg may print "1.01x" or "N/A".
				if f, err := strconv.ParseFloat(strings.TrimSuffix(value, "x"), 64); err == nil {
					pending.Speed = f
				}
			case "bitrate":
				if f, err := strconv.ParseFloat(strings.TrimSuffix(value, "kbits/s"), 64); err == nil {
					pending.BitrateKbps = f
				}
			case "out_time_us":
				if n, err := strconv.ParseInt(value, 10, 64); err == nil {
					pending.MediaSeconds = float64(n) / 1e6
				}
			case "progress":
				// A block finished. It proves the process is alive, not that it produced media:
				// only an advancing frame/media time resets the stall clock.
				mediaUS := int64(pending.MediaSeconds * 1e6)
				if programOutputAdvanced(seenFrame.Load(), seenMediaUS.Load(), pending.Frame, mediaUS) {
					seenFrame.Store(pending.Frame)
					seenMediaUS.Store(mediaUS)
					lastOutputAt.Store(time.Now().UnixNano())
				}
				if pending.MediaSeconds > 0 && pending.Frame > 0 {
					pending.EncodedFPS = float64(pending.Frame) / pending.MediaSeconds
				}

				v.lock.Lock()
				first := v.firstFrameAt.IsZero()
				pending.UpdatedAt = time.Now().Format(time.RFC3339)
				if first && pending.Frame > 0 && !v.startedAt.IsZero() {
					v.firstFrameAt = time.Now()
					pending.StartupMS = time.Since(v.startedAt).Milliseconds()
				} else if !v.firstFrameAt.IsZero() && pending.StartupMS == 0 {
					pending.StartupMS = time.Since(v.startedAt).Milliseconds()
				}
				v.metrics = pending
				v.metricsAt = time.Now()
				v.lock.Unlock()
			}
		}
	}()
	done := make(chan struct{})
	defer close(done)
	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				if !v.sourceIsActive() {
					// No source: hold-mode relays legitimately emit nothing while reconnecting, and
					// killing them here would republish the program on every retry.
					lastOutputAt.Store(time.Now().UnixNano())
					continue
				}
				mediaStale := time.Since(time.Unix(0, lastOutputAt.Load())) > programStallTimeout
				bytesKnown, bytesAdvanced := false, false
				if mediaStale {
					if bytes, ok := v.programPublishedBytes(ctx); ok {
						bytesKnown = true
						bytesAdvanced = !sawBytes || bytes > lastBytes
						if !sawBytes {
							sawBytes = true
						}
						lastBytes = bytes
					}
				}
				if shouldDeclareProgramStall(mediaStale, bytesKnown, bytesAdvanced) {
					fallback := v.noteStall(time.Now())
					logger.Wf(ctx, "forward program publisher stalled %v, restarting, mode=%v fallback=%v",
						programStallTimeout, mode, fallback)
					v.setLastError(errors.Errorf("program publisher stalled (no output for %v)", programStallTimeout))
					v.lock.Lock()
					v.addEventLocked("program-stall", "no output, restarting publisher")
					if fallback {
						v.addEventLocked("program-fallback", "source keeps starving the program, publishing the fallback base")
					}
					source := fmt.Sprintf("%v/%v", v.sourceApp, v.sourceStream)
					v.lock.Unlock()

					go emitForwardAlert(context.Background(), ForwardAlert{
						Platform: "", Label: "節目源", Kind: "program-stall", Severity: "warning",
						Message: alertMessage("節目源 %v 沒有輸出，已重啟發佈者", source),
					})
					if fallback {
						go emitForwardAlert(context.Background(), ForwardAlert{
							Platform: "", Label: "節目源", Kind: "program-fallback", Severity: "critical",
							Message: alertMessage("節目源 %v 持續停滯，已改發備援畫面", source),
						})
					}
					_ = cmd.Process.Kill()
					return
				} else if mediaStale && bytesAdvanced {
					// The media clock looked stale but SRS shows the publisher still sending bytes:
					// keep it alive and explain it once, instead of faking frames via composite.
					lastOutputAt.Store(time.Now().UnixNano())
					if !sparseNoted {
						sparseNoted = true
						v.lock.Lock()
						v.addEventLocked("program-sparse", "media progress is sparse but the publisher is still sending bytes")
						v.lock.Unlock()
						logger.Tf(ctx, "forward program publisher is sparse but alive, mode=%v", mode)
					}
				}
			}
		}
	}()

	// Drain the stderr (otherwise FFmpeg blocks when the pipe buffer is full) and count the
	// reconnect attempts, the source-side evidence of a flaky upstream.
	go func() {
		scanner := bufio.NewScanner(stderr)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for scanner.Scan() {
			line := scanner.Text()
			v.onRelayLog(line)
			if m := forwardTimestampBroken(line); m != "" {
				v.maybeRepair(m)
			}
		}
		if err := scanner.Err(); err != nil {
			logger.Wf(context.Background(), "forward relay stderr scan err %+v", err)
		}
	}()

	err = cmd.Wait()
	if ctx.Err() != nil {
		// Stopped by the program bus on purpose.
		return nil
	}

	return err
}

// programPublishURL builds the internal publish URL for the program stream, including the
// global publish secret (if any) so the SRS on_publish hook accepts it. Note that program
// streams are hidden from Redis by the hook, see isForwardProgramStream.
func (v *ProgramBus) programPublishURL(ctx context.Context) string {
	url := fmt.Sprintf("rtmp://localhost/%v/%v", v.programApp, v.programStream)
	if secret := forwardPublishSecret(ctx); secret != "" {
		url += "?secret=" + secret
	}
	return url
}

// forwardPublishSecret returns the global publish secret used to authenticate the internal
// program publisher against the SRS on_publish hook.
func forwardPublishSecret(ctx context.Context) string {
	if s, err := rdb.HGet(ctx, SRS_AUTH_SECRET, "pubSecret").Result(); err != nil && err != redis.Nil {
		logger.Wf(ctx, "ignore hget pubSecret err %+v", err)
	} else {
		return s
	}
	return ""
}

// forwardSlateVideo is the lavfi video source for the slate (a dark solid color), sized and paced
// to match the source so switching does not change the resolution or frame rate mid-stream. The
// rate is the source's average frame rate, so the video's media clock tracks the source's real
// time (a source that reports 60 but averages 59.67 would otherwise drift ~33s/hour against its
// own audio, because the audio keeps the source timestamps while this base re-clocks the video).
func forwardSlateVideo(w, h int32, rate string) string {
	if w <= 0 || h <= 0 {
		w, h = 1280, 720
	}
	if rate == "" {
		rate = "25"
	}
	return fmt.Sprintf("color=c=0x111111:s=%dx%d:r=%v", w, h, rate)
}

// forwardSlateRate picks the base frame rate from ffprobe's r/avg frame rate, preferring the
// nominal r_frame_rate: avg_frame_rate is derived from frames/duration, varies between probes
// (59.5 vs 36.7 on the same source) and changes after a restart, which would silently change the
// CFR output rate. The avg is only a fallback when the nominal rate is missing or implausible.
// forwardSlateRate resolves the output rate used by the re-encoding paths.
//
// ffprobe's r_frame_rate is a heuristic ("the lowest rate that can express every timestamp"), not a
// measurement: the same 60fps source probed as 1000/1 once and 120/1 another time while avg stayed
// 60/1. Preferring the nominal value therefore forced a 120fps composite onto 60fps content. When
// the two disagree by more than 1.5x, trust the average, which cannot exceed the frames actually
// delivered.
func forwardSlateRate(rFrame, avgFrame string) string {
	reduce := func(s string) (string, bool) {
		num, den, ok := parseFPS(s)
		if !ok || den <= 0 || num <= 0 {
			return "", false
		}
		if g := gcd(num, den); g > 1 {
			num, den = num/g, den/g
		}
		if num/den < 1 || num/den > 120 {
			return "", false
		}
		if den == 1 {
			return fmt.Sprintf("%d", num), true
		}
		return fmt.Sprintf("%d/%d", num, den), true
	}
	// Header rates alone cannot decide: the same 60fps source probed r=1000/1 once and r=120/1
	// another time while avg stayed 60/1, and avg itself under-reports on a stuttering probe
	// (29.97 for a 60fps source). The measured cadence wins when it is available (see
	// probeSourceCadence); this is only the fallback, where the nominal value is the safer default.
	if s, ok := reduce(rFrame); ok {
		return s
	}
	if s, ok := reduce(avgFrame); ok {
		return s
	}
	return "25"
}

// measuredRateString turns a measured frame rate into a value parseFPS understands, snapping to the
// standard broadcast rates so the GOP stays exact.
func measuredRateString(fps float64) string {
	if fps <= 0 {
		return ""
	}
	// Nearest standard rate wins. A map would pick 59.94 for a measured 60.00 depending on
	// iteration order, because both fall within the 1% window.
	standards := []struct {
		fps  float64
		text string
	}{
		{23.976, "24000/1001"}, {24, "24"}, {25, "25"}, {29.97, "30000/1001"}, {30, "30"},
		{50, "50"}, {59.94, "60000/1001"}, {60, "60"}, {100, "100"},
		{119.88, "120000/1001"}, {120, "120"},
	}
	best, bestDiff := "", math.MaxFloat64
	for _, s := range standards {
		if d := math.Abs(fps - s.fps); d < bestDiff {
			best, bestDiff = s.text, d
		}
	}
	for _, s := range standards {
		if s.text == best && bestDiff <= s.fps*0.03 {
			return best
		}
	}
	if fps < 1 || fps > 120 {
		return ""
	}
	return strconv.Itoa(int(math.Round(fps)))
}

func gcd(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	if a < 0 {
		a = -a
	}
	return a
}

// setSourceSize / sourceSize guard the probed source size and frame rate.
func (v *ProgramBus) setSourceSize(w, h int32, rate string) {
	v.lock.Lock()
	defer v.lock.Unlock()
	v.srcWidth, v.srcHeight, v.srcRate = w, h, rate
}

// setSourceAudio / sourceAudio carry the probed source audio bitrate so the transcode can keep
// the original quality instead of forcing every stream to 128kbps.
func (v *ProgramBus) setSourceAudio(kbps int32) {
	v.lock.Lock()
	defer v.lock.Unlock()
	v.srcAudioKbps = kbps
}

// audioKbps returns the source audio bitrate, clamped to a sane AAC range, defaulting to 128.
func (v *ProgramBus) audioKbps() int32 {
	k := v.sourceAudio()
	if k < 32 || k > 320 {
		return 128
	}
	return k
}

// setSourceSampleRate / sourceSampleRate carry the source audio sample rate so the composite's
// silence base matches it (amix otherwise resamples everything to the anullsrc rate).
func (v *ProgramBus) setSourceSampleRate(rate int32) {
	v.lock.Lock()
	defer v.lock.Unlock()
	v.srcSampleRate = rate
}

func (v *ProgramBus) sourceSampleRate() int32 {
	v.lock.Lock()
	defer v.lock.Unlock()
	return v.srcSampleRate
}

// sampleRate returns the source sample rate (default 48000) so the silence base and the mixed
// audio keep the original rate instead of being resampled to 44100.
func (v *ProgramBus) sampleRate() int32 {
	sr := v.sourceSampleRate()
	if sr != 44100 && sr != 48000 && sr != 32000 && sr != 22050 {
		return 48000
	}
	return sr
}

func (v *ProgramBus) sourceAudio() int32 {
	v.lock.Lock()
	defer v.lock.Unlock()
	return v.srcAudioKbps
}

// SetScreenText is kept as an explicit no-op explanation: FFmpeg's zmq filter is unusable here
// (verified: the filter binds no socket and no target name applies a command), so the end screen is
// delivered by rebuilding the program with the end text baked in instead.
// resolveOutputRate returns the frame rate used by the paths that re-encode (composite/slate and
// forced CFR). "auto" follows the source's nominal rate; "fixed" uses the configured value, but is
// clamped to the source rate when it would be higher: inventing frames only costs bitrate and
// smoothness without adding information.
func (v *ProgramBus) resolveOutputRate(conf forwardSlateConfig) string {
	_, _, srcRate := v.sourceSize()
	if conf.OutputRateMode == "fixed" && conf.OutputRate > 0 {
		if num, den, ok := parseFPS(srcRate); ok && num > 0 && den > 0 {
			if src := float64(num) / float64(den); src < conf.OutputRate {
				return srcRate
			}
		}
		return strconv.FormatFloat(conf.OutputRate, 'f', -1, 64)
	}
	return srcRate
}

func (v *ProgramBus) sourceSize() (w, h int32, rate string) {
	v.lock.Lock()
	defer v.lock.Unlock()
	return v.srcWidth, v.srcHeight, v.srcRate
}

// sourceIsCFR reports whether the nominal and average frame rates agree, meaning the source is
// already constant-rate and does not need the normalize transcode.
func sourceIsCFR(nominal, avg string) bool {
	aNum, aDen, ok := parseFPS(avg)
	if !ok || aDen == 0 {
		return false
	}
	a := float64(aNum) / float64(aDen)
	if a <= 0 {
		return false
	}
	// r_frame_rate is unreliable in practice: some muxers report placeholders such as 1000/1.
	// When it is a sane value, compare against it; otherwise accept the average when it sits on a
	// whole frame rate, which is what a constant-rate encoder produces (a VFR source averages to
	// something like 4.4 or 36.7).
	if nNum, nDen, okN := parseFPS(nominal); okN && nDen != 0 {
		n := float64(nNum) / float64(nDen)
		if n > 0 && n <= 240 {
			return math.Abs(a-n)/n < 0.02
		}
	}
	// Otherwise only accept the standard broadcast frame rates: a VFR source averages to an odd
	// value (4.4, 29.04, 36.7), which must still be normalized.
	for _, common := range []float64{23.976, 24, 25, 29.97, 30, 48, 50, 59.94, 60, 90, 100, 120, 144, 240} {
		if math.Abs(a-common)/common < 0.01 {
			return true
		}
	}
	return false
}

// forwardTimestampMarkers are the FFmpeg messages that mean the source timeline itself is broken
// (not merely variable): non-monotonic DTS, invalid timestamps, corrupt packets.
var forwardTimestampMarkers = []string{
	"Non-monotonous DTS", "non monotonically increasing dts", "Invalid timestamps",
	"Packet corrupt", "corrupt input packet", "PES packet size mismatch",
	"Timestamp discontinuity", "Truncating packet",
}

func forwardTimestampBroken(line string) string {
	for _, m := range forwardTimestampMarkers {
		if strings.Contains(line, m) {
			return m
		}
	}
	return ""
}

func (v *ProgramBus) isRepairing() bool {
	v.lock.Lock()
	defer v.lock.Unlock()
	return v.repaired
}

// maybeRepair switches the publisher to timestamp regeneration when the source turns out to have
// broken timestamps. It deliberately does NOT change the frame cadence: a variable-rate source
// stays variable-rate, the broken timeline is just regenerated. CFR remains an explicit operator
// choice. The current publisher is killed so the retry loop restarts it with the repair plan; the
// retry loop itself keeps running (unlike stopPublisher, which ends it).
func (v *ProgramBus) maybeRepair(reason string) {
	v.lock.Lock()
	if v.repaired || v.mode != programModeLive {
		v.lock.Unlock()
		return
	}
	conf := forwardSlateConfigLoad(context.Background())
	if mode := conf.NormalizeMode; mode == "off" || mode == "cfr" {
		// "off" means no processing at all; "cfr" already re-times everything.
		v.lock.Unlock()
		return
	}
	v.repaired = true
	v.addEventLocked("normalize-repair", fmt.Sprintf("source timestamps broken (%v), regenerating timestamps, cadence preserved", reason))
	pid := v.pid
	cmd := v.pubCmd
	v.lock.Unlock()

	logger.Wf(context.Background(), "forward program repairing timestamps, reason=%v, pid=%v", reason, pid)
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

// forwardNormalizeMode maps the config (including the legacy boolean) to the effective mode.
func forwardNormalizeMode(conf forwardSlateConfig) string {
	mode := conf.NormalizeMode
	if mode == "" {
		if conf.Normalize {
			mode = "auto"
		} else {
			mode = "off"
		}
	}
	return mode
}

// normalizePlan decides how the live program handles the source timeline.
// "copy" preserves the source exactly (CFR source or a variable-rate source we choose to keep),
// "cfr" transcodes onto a fixed grid. CFR is lossy (duplicate frames, VFR timing unrecoverable), so
// "auto" only preserves; forcing CFR is an explicit operator choice.
func (v *ProgramBus) normalizePlan(conf forwardSlateConfig) (plan string, why string) {
	mode := conf.NormalizeMode
	if mode == "" {
		if conf.Normalize {
			mode = "auto"
		} else {
			mode = "off"
		}
	}
	// The second value is a stable code, not prose: the console shows it next to the plan and
	// translates it, so the reason is readable in every locale.
	switch mode {
	case "off":
		return "copy", "normalize-off"
	case "passthrough":
		return "copy", "passthrough"
	case "cfr":
		if v.sourceCFR() {
			return "copy", "cfr-but-source-cfr"
		}
		return "cfr", "cfr-forced"
	default: // auto
		// Repair keeps the cadence and only rebuilds damaged timestamps, so it applies even when the
		// cadence itself could not be measured.
		if v.isRepairing() {
			return "repair", "auto-repair"
		}
		if !v.sourceCadenceMeasured() {
			return "copy", "auto-unmeasured"
		}
		if v.sourceCFR() {
			return "copy", "auto-cfr"
		}
		return "copy", "auto-vfr"
	}
}

func (v *ProgramBus) sourceCadenceMeasured() bool {
	v.lock.Lock()
	defer v.lock.Unlock()
	return v.srcCadenceOK
}

func (v *ProgramBus) sourceIsActive() bool {
	v.lock.Lock()
	defer v.lock.Unlock()
	return v.sourceActive
}

func (v *ProgramBus) setSourceCFR(cfr bool) {
	v.lock.Lock()
	defer v.lock.Unlock()
	v.srcCFR = cfr
}

func (v *ProgramBus) sourceCFR() bool {
	v.lock.Lock()
	defer v.lock.Unlock()
	return v.srcCFR
}

// cadenceVerdict is the measured frame-spacing classification of a source.
type cadenceVerdict struct {
	CFR      bool
	Frames   int
	JitterMS float64
	MaxGapMS float64
	OK       bool
	// Sparse marks a source that delivers frames far apart (p90 interval > 1s). This is a separate
	// signal from CFR/VFR: a "copy" plan forwards the holes untouched, and downstream players cannot
	// play the gaps, so the operator must see why the picture freezes.
	Sparse   bool
	P90GapMS float64
	LongGaps int
	// Rate is the measured frames per second (1 / median interval). Header rates are a heuristic;
	// this is what the source actually delivers.
	Rate float64
}

// classifyCadence decides CFR vs VFR from the actual frame intervals. Header rates cannot be
// trusted for this: a source that drops frames irregularly still reports r_frame_rate == average
// == 60, so only the spacing tells the truth. Uniform means every interval is within
// max(3ms, 10%) of the median and no gap exceeds 1.5x the median.
func classifyCadence(intervals []float64) cadenceVerdict {
	v := cadenceVerdict{Frames: len(intervals) + 1}
	if len(intervals) > 0 {
		sorted := append([]float64(nil), intervals...)
		sort.Float64s(sorted)
		median := sorted[len(sorted)/2]
		if median > 0 {
			v.Rate = 1 / median
		}
	}
	if len(intervals) > 0 {
		sortedGaps := append([]float64(nil), intervals...)
		sort.Float64s(sortedGaps)
		p90 := sortedGaps[int(math.Round(float64(len(sortedGaps)-1)*0.9))]
		v.P90GapMS = math.Round(p90*1000*10) / 10
		v.Sparse = p90 > 1.0
		for _, d := range intervals {
			if d > 1.0 {
				v.LongGaps++
			}
		}
	}

	if len(intervals) < 20 {
		return v
	}

	sorted := append([]float64(nil), intervals...)
	sort.Float64s(sorted)
	median := sorted[len(sorted)/2]
	if median <= 0 {
		return v
	}

	tolerance := median * 0.10
	if tolerance < 0.003 {
		tolerance = 0.003
	}

	uniform := true
	var maxGap float64
	for _, d := range intervals {
		if dev := math.Abs(d - median); dev > tolerance {
			uniform = false
		}
		if d > maxGap {
			maxGap = d
		}
		if d > median*1.5 {
			uniform = false
		}
	}

	v.CFR = uniform
	v.MaxGapMS = math.Round(maxGap*1000*10) / 10
	v.JitterMS = math.Round((maxGap-median)*1000*10) / 10
	v.OK = true
	return v
}

// programPublishedBytes returns the cumulative byte counter SRS reports for the program stream.
// It is an independent liveness signal: a sparse source keeps changing characters in the media
// clock slowly, but the publisher is still writing bytes the whole time.
func (v *ProgramBus) programPublishedBytes(ctx context.Context) (float64, bool) {
	host := os.Getenv("SRS_HOST")
	if host == "" {
		host = "127.0.0.1"
	}
	url := fmt.Sprintf("http://%v:1985/api/v1/streams/", host)
	client := &http.Client{Timeout: 3 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, false
	}
	res, err := client.Do(req)
	if err != nil {
		return 0, false
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		return 0, false
	}
	var parsed struct {
		Streams []struct {
			Name  string  `json:"name"`
			Bytes float64 `json:"bytes"`
		} `json:"streams"`
	}
	if json.Unmarshal(body, &parsed) != nil {
		return 0, false
	}
	for _, s := range parsed.Streams {
		if s.Name == v.programStream {
			return s.Bytes, true
		}
	}
	return 0, false
}

// probeSourceCadence samples the source's frame timestamps and measures their spacing.
func (v *ProgramBus) probeSourceCadence(ctx context.Context) (cadenceVerdict, error) {
	url := fmt.Sprintf("http://localhost:%v/%v/%v.flv", forwardProgramHTTPPort, v.sourceApp, v.sourceStream)
	// A freshly published stream has no cached GOP yet, so one 5s attempt fails exactly when the
	// answer matters most (the output rate is derived from it). Retry instead of silently falling
	// back to the unreliable header rates.
	// A sparse source (a capture app that only sends frames when the picture changes) delivers a few
	// frames per second, and ffprobe needs to wait for the next frame to finish a short window: a 3s
	// window with a 6s deadline was killed on exactly those sources, so cadence and the sparse signal
	// were never measured. Use a 5s window and a deadline with headroom; dense sources still return
	// in well under a second.
	var out []byte
	var err error
	for attempt := 0; attempt < 2; attempt++ {
		probeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 6*time.Second)
		out, err = exec.CommandContext(probeCtx, "ffprobe", "-v", "error", "-select_streams", "v:0",
			"-show_entries", "frame=pts_time", "-of", "csv=p=0",
			"-read_intervals", "%+5", url).Output()
		cancel()
		if err == nil {
			break
		}
		select {
		case <-ctx.Done():
			return cadenceVerdict{}, err
		case <-time.After(500 * time.Millisecond):
		}
	}
	if err != nil {
		return cadenceVerdict{}, errors.Wrapf(err, "probe cadence %v", url)
	}

	var prev float64
	var intervals []float64
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		pts, err := strconv.ParseFloat(strings.TrimSpace(line), 64)
		if err != nil {
			continue
		}
		if prev > 0 && pts > prev {
			intervals = append(intervals, pts-prev)
		}
		prev = pts
	}
	return classifyCadence(intervals), nil
}

func (v *ProgramBus) setSourceCadence(verdict cadenceVerdict) {
	v.lock.Lock()
	v.srcCFR = verdict.CFR
	v.srcCadenceOK = verdict.OK
	v.srcJitterMS = verdict.JitterMS
	v.srcMaxGapMS = verdict.MaxGapMS
	v.srcP90GapMS = verdict.P90GapMS
	v.srcSparse = verdict.Sparse
	v.srcLongGaps = verdict.LongGaps
	report := verdict.Sparse && !v.sparseLogged
	if report {
		v.sparseLogged = true
		// Record it once per program lifetime: a sparse source is a source property, so repeating the
		// event on every cadence probe would bury the rest of the timeline.
		v.addEventLocked("source-sparse", fmt.Sprintf("p90 gap %.0fms, %v gap(s) > 1s; the current plan forwards them as-is",
			verdict.P90GapMS, verdict.LongGaps))
	}
	v.lock.Unlock()

	if report && rdb != nil {
		source := fmt.Sprintf("%v/%v", v.sourceApp, v.sourceStream)
		go emitForwardAlert(context.Background(), ForwardAlert{
			Platform: "", Label: "節目源", Kind: "source-sparse", Severity: "warning",
			Message: alertMessage("節目源 %v 幀率稀疏（p90 間隔 %.0fms），下游可能在空洞期間凍結或重新緩衝", source, verdict.P90GapMS),
		})
	}
}

func (v *ProgramBus) probeSourceSize(ctx context.Context) {
	url := fmt.Sprintf("http://localhost:%v/%v/%v.flv", forwardProgramHTTPPort, v.sourceApp, v.sourceStream)
	// The source may have just been published, so its header/metadata is not always ready on the
	// first probe. Retry briefly: the output rate (-r) depends on this value, and an empty value
	// makes NVENC fail with "Invalid framerate value" so the program never publishes.
	for attempt := 0; attempt < 10; attempt++ {
		out, err := exec.CommandContext(ctx, "ffprobe", "-v", "error",
			"-analyzeduration", "2000000", "-probesize", "500000",
			"-select_streams", "v:0",
			"-show_entries", "stream=width,height,r_frame_rate,avg_frame_rate", "-of", "csv=p=0", url).Output()
		if err == nil {
			parts := strings.Split(strings.TrimSpace(string(out)), ",")
			if len(parts) == 4 {
				w, _ := strconv.Atoi(strings.TrimSpace(parts[0]))
				h, _ := strconv.Atoi(strings.TrimSpace(parts[1]))
				rate := forwardSlateRate(parts[2], parts[3])
				// Bound the dimensions before narrowing to int32: ffprobe output is untrusted.
				const maxVideoDim = 16384
				if w > 0 && h > 0 && w <= maxVideoDim && h <= maxVideoDim {
					v.setSourceSize(int32(w), int32(h), rate)
					// Prefer the measured spacing; the header rates can claim CFR for a source
					// that visibly drops frames. The metadata verdict stays as a fallback so a
					// failed sample never turns into "unknown".
					if cadence, cerr := v.probeSourceCadence(ctx); cerr == nil && cadence.OK {
						v.setSourceCadence(cadence)
						logger.Tf(ctx, "forward program cadence measured cfr=%v frames=%v jitter=%.1fms maxGap=%.1fms",
							cadence.CFR, cadence.Frames, cadence.JitterMS, cadence.MaxGapMS)
					} else {
						v.setSourceCFR(sourceIsCFR(parts[2], parts[3]))
						if cerr != nil {
							logger.Wf(ctx, "forward program cadence probe failed, using header rates: %v", cerr)
						}
					}
					logger.Tf(ctx, "forward program probed source size %vx%v@%v (r=%v avg=%v)", w, h, rate, parts[2], parts[3])
					return
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(500 * time.Millisecond):
		}
	}
	logger.Wf(ctx, "forward program probe failed, using default 30fps for source=%v/%v", v.sourceApp, v.sourceStream)
}

// probeSourceAudio reads the source audio bitrate (bits/s) so the program transcode can match it
// instead of upscaling a low-bitrate source to 128kbps.
func (v *ProgramBus) probeSourceAudio(ctx context.Context) {
	url := fmt.Sprintf("http://localhost:%v/%v/%v.flv", forwardProgramHTTPPort, v.sourceApp, v.sourceStream)
	for attempt := 0; attempt < 6; attempt++ {
		// Bound the analysis window: with the defaults this probe took 19s on a sparse live FLV
		// (measured), which delayed the program publisher by the same amount before any video.
		out, err := exec.CommandContext(ctx, "ffprobe", "-v", "error",
			"-analyzeduration", "2000000", "-probesize", "500000",
			"-select_streams", "a:0",
			"-show_entries", "stream=bit_rate,sample_rate", "-of", "default=nw=1", url).Output()
		if err == nil {
			// csv=p=0 orders fields by the stream's own layout (seen: sample_rate before
			// bit_rate), so parse named keys instead of positional columns. Bound both values
			// before narrowing to int32: ffprobe output is untrusted.
			const maxSourceSampleRate = 384000
			const maxSourceAudioKbps = 100000
			bps, sr := int64(0), int64(0)
			for _, line := range strings.Split(string(out), "\n") {
				line = strings.TrimSpace(line)
				if v, ok := strings.CutPrefix(line, "bit_rate="); ok {
					if n, perr := strconv.ParseInt(v, 10, 64); perr == nil && n > 0 {
						bps = n
					}
				}
				if v, ok := strings.CutPrefix(line, "sample_rate="); ok {
					if n, perr := strconv.ParseInt(v, 10, 64); perr == nil && n > 0 {
						sr = n
					}
				}
			}
			if kbps := bps / 1000; kbps > 0 && kbps <= maxSourceAudioKbps {
				v.setSourceAudio(int32(kbps))
			}
			if sr > 0 && sr <= maxSourceSampleRate {
				v.setSourceSampleRate(int32(sr))
			}
			if bps > 0 || sr > 0 {
				logger.Tf(ctx, "forward program probed source audio %vkbps %vHz", bps/1000, sr)
				return
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// parseFPS parses an ffprobe frame rate such as "25/1" or "30000/1001".
func parseFPS(s string) (num, den int, ok bool) {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '/'); i > 0 {
		n, err1 := strconv.Atoi(strings.TrimSpace(s[:i]))
		d, err2 := strconv.Atoi(strings.TrimSpace(s[i+1:]))
		return n, d, err1 == nil && err2 == nil && d > 0
	}
	if n, err := strconv.Atoi(s); err == nil {
		return n, 1, true
	}
	return 0, 0, false
}

// forwardSlateDrawtext overlays a realtime clock on the slate, so viewers can tell the stream is
// still alive. It degrades to a pass-through when no font is available.
func forwardSlateDrawtext() string {
	font := forwardSlateFont()
	if font == "" {
		return "null"
	}
	return fmt.Sprintf("drawtext=fontfile=%v:text='%%{localtime\\:%%Y-%%m-%%d %%T}':fontcolor=white:fontsize=48:x=(w-text_w)/2:y=(h-text_h)/2", font)
}

// forwardSlateFont picks an available font for the slate clock, or "" if none is found.
func forwardSlateFont() string {
	for _, f := range []string{
		// Prefer a CJK-capable font first: Roboto has no Chinese glyphs, so the slate text
		// (e.g. the outage message) would render as tofu boxes.
		"/usr/local/share/fonts/NotoSansSC-Regular.ttf",
		"/usr/local/share/fonts/Roboto-Regular.ttf",
		"/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf",
		"/usr/share/fonts/truetype/liberation/LiberationSans-Regular.ttf",
		"/System/Library/Fonts/Supplemental/Arial.ttf",
	} {
		if _, err := os.Stat(f); err == nil {
			return f
		}
	}
	return ""
}

// forwardSlateActiveText picks the message for the composite overlay: the end text once the
// operator has ended the live, otherwise the source-outage text.
func forwardSlateActiveText(conf forwardSlateConfig, ended bool) string {
	if ended && conf.EndText != "" {
		return conf.EndText
	}
	return conf.Text
}

// forwardEndedAny reports whether any target is in the manual "ended" state, so the shared
// program shows the end text. Per-target text would require a separate program per target.
func forwardEndedAny(ctx context.Context) bool {
	if rdb == nil {
		return false
	}
	items, err := rdb.HGetAll(ctx, SRS_FORWARD_CONFIG).Result()
	if err != nil {
		return false
	}
	for _, raw := range items {
		var c ForwardConfigure
		if json.Unmarshal([]byte(raw), &c) == nil && c.Ended {
			return true
		}
	}
	return false
}
