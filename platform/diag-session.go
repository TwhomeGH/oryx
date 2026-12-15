package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-redis/redis/v8"
	"github.com/ossrs/go-oryx-lib/errors"
	ohttp "github.com/ossrs/go-oryx-lib/http"
	"github.com/ossrs/go-oryx-lib/logger"
)

// Diagnostic sessions solve a measurement problem rather than a streaming one: a fresh HTTP-FLV
// consumer first drains SRS's GOP cache and consumer queue, so its media/wall ratio is not the source
// rate. A session records a long-lived tap (attached first) and a fresh tap (attached mid-stream)
// over the same wall clock, so the two can be compared instead of trusting one derived number.
const SRS_DIAG_SESSIONS = "SRS_DIAG_SESSIONS"

const (
	diagSessionDefaultTotal = 540
	diagSessionDefaultFresh = 240
	diagSessionMaxTotal     = 1800
	diagSessionWindowSec    = 10.0
)

type diagWindow struct {
	Start          string   `json:"start"`
	Seconds        float64  `json:"seconds"`
	AudioPackets   int      `json:"audioPackets"`
	AudioKbps      float64  `json:"audioKbps"`
	VideoPackets   int      `json:"videoPackets"`
	PtsRollbacks   int      `json:"ptsRollbacks"`
	PtsRollbackMax int64    `json:"ptsRollbackMaxMs"`
	MaxGapMs       int64    `json:"maxGapMs"`
	GapCount1s     int      `json:"gapCount1s"`
	ContentPerSec  float64  `json:"contentPerSec"`
	ExpectedPerSec float64  `json:"expectedPerSec,omitempty"`
	DeliveryPerSec float64  `json:"deliveryPerSec"`
	DeliveryRatio  float64  `json:"deliveryContentRatio"`
	Backlog        bool     `json:"backlog"`
	Anomalies      []string `json:"anomalies"`
}

type diagTap struct {
	Label     string        `json:"label"`
	Status    string        `json:"status"` // waiting/running/done/stopped/error
	StartedAt string        `json:"startedAt,omitempty"`
	EndedAt   string        `json:"endedAt,omitempty"`
	Error     string        `json:"error,omitempty"`
	Windows   []*diagWindow `json:"windows"`
}

type diagSession struct {
	ID              string   `json:"id"`
	Stream          string   `json:"stream"`
	Status          string   `json:"status"` // running/done/stopped/error/interrupted
	StartedAt       string   `json:"startedAt"`
	EndedAt         string   `json:"endedAt,omitempty"`
	TotalSec        int      `json:"totalSec"`
	FreshAfterSec   int      `json:"freshAfterSec"`
	Long            *diagTap `json:"long"`
	Fresh           *diagTap `json:"fresh"`
	LongAvgContent  float64  `json:"longAvgContent,omitempty"`
	FreshFirstRatio float64  `json:"freshFirstRatio,omitempty"`
	LongWindows     int      `json:"longWindows,omitempty"`
	FreshWindows    int      `json:"freshWindows,omitempty"`
	ExpectedPerSec  float64  `json:"expectedPerSec,omitempty"`
	Verdict         string   `json:"verdict,omitempty"`
	BacklogWindows  int      `json:"backlogWindows,omitempty"`
	AnomalyWindows  int      `json:"anomalyWindows,omitempty"`
	MaxGapMs        int64    `json:"maxGapMs,omitempty"`
	PtsRollbacks    int      `json:"ptsRollbacks,omitempty"`
	Note            string   `json:"note,omitempty"`
}

type diagSessionLive struct {
	mu     sync.Mutex
	id     string
	result *diagSession
	cancel context.CancelFunc
}

var diagLive = &diagSessionLive{}

func diagNow() string { return time.Now().Format(time.RFC3339) }

func diagSave(ctx context.Context, s *diagSession) {
	if rdb == nil {
		return
	}
	// The live session is mutated by two tap goroutines; serialise the marshal with the same lock so a
	// save never observes a half-updated windows slice.
	diagLive.mu.Lock()
	raw, err := json.Marshal(s)
	diagLive.mu.Unlock()
	if err != nil {
		logger.Wf(ctx, "diag session marshal err=%v", err)
		return
	}
	if err := rdb.HSet(ctx, SRS_DIAG_SESSIONS, s.ID, string(raw)).Err(); err != nil {
		logger.Wf(ctx, "diag session save err=%v", err)
		return
	}
	// Keep the session list bounded; a diagnostic record is useful, an unbounded hash is not.
	if all, err := rdb.HKeys(ctx, SRS_DIAG_SESSIONS).Result(); err == nil && len(all) > 20 {
		sort.Strings(all)
		for _, k := range all[:len(all)-20] {
			_ = rdb.HDel(ctx, SRS_DIAG_SESSIONS, k).Err()
		}
	}
}

func diagSnapshot() *diagSession {
	diagLive.mu.Lock()
	defer diagLive.mu.Unlock()
	if diagLive.result == nil {
		return nil
	}
	raw, _ := json.Marshal(diagLive.result)
	var out diagSession
	_ = json.Unmarshal(raw, &out)
	return &out
}

func diagStart(ctx context.Context, stream string, totalSec, freshAfterSec int) (*diagSession, error) {
	if stream == "" {
		return nil, errors.New("stream is required")
	}
	if totalSec <= 0 {
		totalSec = diagSessionDefaultTotal
	}
	if totalSec < 60 || totalSec > diagSessionMaxTotal {
		return nil, errors.Errorf("totalSec must be between 60 and %v", diagSessionMaxTotal)
	}
	if freshAfterSec <= 0 {
		freshAfterSec = diagSessionDefaultFresh
	}
	if freshAfterSec >= totalSec-30 {
		return nil, errors.New("freshAfterSec must be at least 30 seconds before totalSec")
	}
	if rdb == nil {
		return nil, errors.New("redis not available")
	}
	if ok, err := rdb.HExists(ctx, SRS_STREAM_ACTIVE, stream).Result(); err != nil {
		return nil, errors.Wrapf(err, "hget %v", SRS_STREAM_ACTIVE)
	} else if !ok {
		return nil, errors.Errorf("stream %v is not active", stream)
	}

	diagLive.mu.Lock()
	if diagLive.id != "" {
		diagLive.mu.Unlock()
		return nil, errors.New("a diagnostic session is already running")
	}
	id := fmt.Sprintf("diag-%v", time.Now().Format("20060102-150405"))
	s := &diagSession{
		ID: id, Stream: stream, Status: "running", StartedAt: diagNow(),
		TotalSec: totalSec, FreshAfterSec: freshAfterSec,
		Long:  &diagTap{Label: "long-lived", Status: "waiting", Windows: []*diagWindow{}},
		Fresh: &diagTap{Label: "fresh", Status: "waiting", Windows: []*diagWindow{}},
	}
	runCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Duration(totalSec+15)*time.Second)
	diagLive.id = id
	diagLive.result = s
	diagLive.cancel = cancel
	diagLive.mu.Unlock()

	diagSave(ctx, s)
	go diagRun(runCtx, s, totalSec, freshAfterSec)
	logger.Tf(ctx, "diag session start id=%v stream=%v total=%vs fresh=%vs", id, stream, totalSec, freshAfterSec)
	return s, nil
}

func diagStop(ctx context.Context, id string) error {
	diagLive.mu.Lock()
	if diagLive.id == "" {
		diagLive.mu.Unlock()
		return errors.New("no diagnostic session is running")
	}
	if id != "" && id != diagLive.id {
		diagLive.mu.Unlock()
		return errors.Errorf("session %v is not running", id)
	}
	if diagLive.cancel != nil {
		diagLive.cancel()
	}
	var toSave *diagSession
	if diagLive.result != nil {
		diagLive.result.Status = "stopped"
		diagLive.result.EndedAt = diagNow()
		toSave = diagLive.result
	}
	diagLive.mu.Unlock()
	if toSave != nil {
		diagSave(ctx, toSave)
	}
	return nil
}

func diagRun(ctx context.Context, s *diagSession, totalSec, freshAfterSec int) {
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		diagRunTap(ctx, s, s.Long, s.Stream, 0, totalSec, 15)
	}()
	go func() {
		defer wg.Done()
		diagRunTap(ctx, s, s.Fresh, s.Stream, freshAfterSec, totalSec-freshAfterSec, 0)
	}()
	wg.Wait()

	diagLive.mu.Lock()
	if diagLive.id == s.ID {
		diagLive.id = ""
		diagLive.cancel = nil
		if s.Status == "running" {
			if context.DeadlineExceeded == ctx.Err() {
				s.Status = "done"
			} else if context.Canceled == ctx.Err() {
				s.Status = "stopped"
			} else {
				s.Status = "done"
			}
			s.EndedAt = diagNow()
		}
	}
	diagLive.mu.Unlock()
	diagSave(context.WithoutCancel(ctx), s)
	logger.Tf(ctx, "diag session finish id=%v status=%v", s.ID, s.Status)
}

func diagRunTap(ctx context.Context, s *diagSession, tap *diagTap, stream string, delay, duration int, warmup int) {
	if delay > 0 {
		select {
		case <-ctx.Done():
			diagSetTapStatus(s, tap, "stopped", "stopped before connecting")
			return
		case <-time.After(time.Duration(delay) * time.Second):
		}
	}

	deadline := time.Now().Add(time.Duration(duration) * time.Second)
	var body io.ReadCloser
	for {
		url := fmt.Sprintf("http://%v:8080/%v.flv", os.Getenv("SRS_HOST"), stream)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			diagSetTapStatus(s, tap, "error", err.Error())
			return
		}
		resp, err := (&http.Client{Timeout: 0}).Do(req)
		if err == nil && resp.StatusCode == http.StatusOK {
			body = resp.Body
			break
		}
		if resp != nil {
			resp.Body.Close()
		}
		diagSetTapStatus(s, tap, "waiting", "waiting for stream")
		select {
		case <-ctx.Done():
			diagSetTapStatus(s, tap, "stopped", "stopped while waiting for stream")
			return
		case <-time.After(2 * time.Second):
		}
		if time.Now().After(deadline) {
			diagSetTapStatus(s, tap, "error", "stream did not appear before the session ended")
			return
		}
	}
	defer body.Close()

	diagSetTapStatus(s, tap, "running", "")
	started := time.Now()
	diagLive.mu.Lock()
	tap.StartedAt = started.Format(time.RFC3339)
	diagLive.mu.Unlock()
	diagSave(context.WithoutCancel(ctx), s)

	header := make([]byte, 9)
	if _, err := io.ReadFull(body, header); err != nil || string(header[:3]) != "FLV" {
		diagSetTapStatus(s, tap, "error", "not an FLV stream")
		return
	}
	if _, err := io.ReadFull(body, make([]byte, 4)); err != nil {
		diagSetTapStatus(s, tap, "error", "truncated FLV header")
		return
	}

	w := &diagWindowBuilder{expected: 48000.0 / 1024}
	windowStart := time.Now()
	firstAudioAt := time.Time{}
	// Warm-up is measured from the tap start, not from the first audio tag: using the first tag
	// kept the condition true forever when the tag arrived early, and the long-lived tap never
	// produced a single window.
	warmed := warmup <= 0
	reason := "done"
	for {
		if time.Now().After(deadline) || ctx.Err() != nil {
			if ctx.Err() != nil {
				reason = "stopped"
			}
			break
		}
		tagType, ts, size, err := diagReadTagHeader(body)
		if err != nil {
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				break
			}
			diagSetTapStatus(s, tap, "error", err.Error())
			return
		}
		payload := make([]byte, size)
		if _, err := io.ReadFull(body, payload); err != nil {
			break
		}
		if _, err := io.ReadFull(body, make([]byte, 4)); err != nil {
			break
		}
		now := time.Now()
		if tagType == 8 && len(payload) >= 2 && (payload[0]>>4) == 10 {
			switch payload[1] {
			case 0:
				if rate := diagAACRate(payload); rate > 0 {
					w.expected = rate / 1024
				}
			case 1:
				w.addAudio(ts, size, now)
				if firstAudioAt.IsZero() {
					firstAudioAt = now
				}
			}
		} else if tagType == 9 {
			w.videoPackets++
		}

		// The window clock starts at the first audio tag, so the connection handshake is not counted
		// as a missing-audio window.
		if firstAudioAt.IsZero() {
			windowStart = now
			continue
		}
		if !warmed {
			if now.Sub(started) < time.Duration(warmup)*time.Second {
				windowStart = now
				continue
			}
			w = &diagWindowBuilder{expected: w.expected}
			windowStart = now
			warmed = true
		}
		if now.Sub(windowStart) >= time.Duration(diagSessionWindowSec*float64(time.Second)) {
			win := w.finish(windowStart, now)
			diagAppendWindow(s, tap, win)
			w = &diagWindowBuilder{expected: w.expected}
			windowStart = now
		}
	}

	if win := w.finish(windowStart, time.Now()); win != nil {
		diagAppendWindow(s, tap, win)
	}
	diagSetTapStatus(s, tap, reason, "")
	diagLive.mu.Lock()
	tap.EndedAt = diagNow()
	diagLive.mu.Unlock()
	diagSave(context.WithoutCancel(ctx), s)
}

func diagSetTapStatus(s *diagSession, tap *diagTap, status, msg string) {
	diagLive.mu.Lock()
	tap.Status = status
	if msg != "" {
		tap.Error = msg
	}
	diagLive.mu.Unlock()
	diagSave(context.Background(), s)
}

func diagAppendWindow(s *diagSession, tap *diagTap, w *diagWindow) {
	if w == nil {
		return
	}
	diagLive.mu.Lock()
	tap.Windows = append(tap.Windows, w)
	diagLive.mu.Unlock()
	diagSave(context.Background(), s)
}

func diagReadTagHeader(r io.Reader) (tagType byte, ts int64, size int, err error) {
	h := make([]byte, 11)
	if _, err = io.ReadFull(r, h); err != nil {
		return
	}
	tagType = h[0]
	size = int(h[1])<<16 | int(h[2])<<8 | int(h[3])
	ts = int64(h[4])<<16 | int64(h[5])<<8 | int64(h[6]) | int64(h[7])<<24
	return
}

func diagAACRate(payload []byte) float64 {
	if len(payload) < 4 {
		return 0
	}
	aot := payload[2] >> 3
	freq := (payload[2]&0x07)<<1 | payload[3]>>7
	rates := []float64{96000, 88200, 64000, 48000, 44100, 32000, 24000, 22050, 16000, 12000, 11025, 8000, 7350}
	if int(freq) >= len(rates) {
		return 0
	}
	samples := 1024.0
	if aot == 5 || aot == 29 {
		samples = 2048
	}
	return rates[freq] * 1024 / samples
}

type diagWindowBuilder struct {
	audioPackets int
	audioBytes   int
	videoPackets int
	pts          []int64
	arrivals     []time.Time
	prevPts      int64
	hasPrev      bool
	rollbacks    []int64
	maxGap       int64
	gap1s        int
	expected     float64
}

func (w *diagWindowBuilder) addAudio(ts int64, size int, at time.Time) {
	w.audioPackets++
	w.audioBytes += size
	if w.hasPrev && ts < w.prevPts {
		d := w.prevPts - ts
		w.rollbacks = append(w.rollbacks, d)
	}
	if w.hasPrev {
		if g := ts - w.prevPts; g > 0 {
			if g > w.maxGap {
				w.maxGap = g
			}
			if g >= 1000 {
				w.gap1s++
			}
		}
	}
	w.prevPts = ts
	w.hasPrev = true
	w.pts = append(w.pts, ts)
	w.arrivals = append(w.arrivals, at)
}

func (w *diagWindowBuilder) finish(start, end time.Time) *diagWindow {
	if w.audioPackets < 2 || len(w.pts) < 2 {
		return nil
	}
	sec := end.Sub(start).Seconds()
	if sec <= 0 {
		return nil
	}
	win := &diagWindow{
		Start: start.Format(time.RFC3339), Seconds: round3(sec),
		AudioPackets: w.audioPackets, AudioKbps: round1(float64(w.audioBytes*8) / 1024 / sec),
		VideoPackets: w.videoPackets, PtsRollbacks: len(w.rollbacks),
		MaxGapMs: w.maxGap, GapCount1s: w.gap1s, ExpectedPerSec: round2(w.expected),
	}
	if len(w.rollbacks) > 0 {
		win.PtsRollbackMax = w.rollbacks[0]
		for _, d := range w.rollbacks[1:] {
			if d > win.PtsRollbackMax {
				win.PtsRollbackMax = d
			}
		}
	}
	media := float64(w.pts[len(w.pts)-1]-w.pts[0]) / 1000
	if media > 0 {
		win.ContentPerSec = round2(float64(len(w.pts)-1) / media)
	}
	if len(w.arrivals) >= 2 {
		arrival := w.arrivals[len(w.arrivals)-1].Sub(w.arrivals[0]).Seconds()
		if arrival > 0 {
			win.DeliveryPerSec = round2(float64(len(w.arrivals)-1) / arrival)
		}
	}
	if win.ContentPerSec > 0 {
		if win.DeliveryPerSec > 0 {
			win.DeliveryRatio = round3(win.DeliveryPerSec / win.ContentPerSec)
			win.Backlog = win.DeliveryRatio > 1.05
		}
		if w.expected > 0 {
			if win.ContentPerSec/w.expected < 0.95 {
				win.Anomalies = append(win.Anomalies, "audio_ratio_low")
			}
		}
	}
	if win.MaxGapMs >= 1000 {
		win.Anomalies = append(win.Anomalies, "audio_gap")
	}
	if win.PtsRollbacks > 0 {
		win.Anomalies = append(win.Anomalies, "pts_rollback")
	}
	if win.Anomalies == nil {
		win.Anomalies = []string{}
	}
	return win
}

func round1(v float64) float64 { return float64(int64(v*10+0.5)) / 10 }

func diagTapAvg(tap *diagTap) float64 {
	if tap == nil || len(tap.Windows) == 0 {
		return 0
	}
	sum := 0.0
	for _, w := range tap.Windows {
		sum += w.ContentPerSec
	}
	return round2(sum / float64(len(tap.Windows)))
}

// diagSummarize derives the fields every client needs (console list and pushdiag card) so the
// interpretation cannot drift between the two pages. The verdict is deliberately about the two
// questions a session can answer: is the source short, and is the fresh reader just catching up?
func diagSummarize(s *diagSession) {
	if s == nil {
		return
	}
	s.LongWindows = 0
	s.FreshWindows = 0
	s.LongAvgContent = 0
	s.FreshFirstRatio = 0
	s.ExpectedPerSec = 0
	s.BacklogWindows = 0
	s.AnomalyWindows = 0
	s.MaxGapMs = 0
	s.PtsRollbacks = 0
	if s.Long != nil {
		s.LongWindows = len(s.Long.Windows)
		s.LongAvgContent = diagTapAvg(s.Long)
		for _, w := range s.Long.Windows {
			diagMergeWindowSummary(s, w)
		}
	}
	if s.Fresh != nil {
		s.FreshWindows = len(s.Fresh.Windows)
		if len(s.Fresh.Windows) > 0 {
			s.FreshFirstRatio = s.Fresh.Windows[0].DeliveryRatio
		}
		for _, w := range s.Fresh.Windows {
			diagMergeWindowSummary(s, w)
		}
	}
	s.Verdict = diagVerdict(s)
}

func diagMergeWindowSummary(s *diagSession, w *diagWindow) {
	if w == nil {
		return
	}
	if s.ExpectedPerSec == 0 && w.ExpectedPerSec > 0 {
		s.ExpectedPerSec = w.ExpectedPerSec
	}
	if w.Backlog {
		s.BacklogWindows++
	}
	s.AnomalyWindows += len(w.Anomalies)
	if w.MaxGapMs > s.MaxGapMs {
		s.MaxGapMs = w.MaxGapMs
	}
	s.PtsRollbacks += w.PtsRollbacks
}

func diagVerdict(s *diagSession) string {
	if s.LongWindows == 0 {
		return "incomplete"
	}
	if s.AnomalyWindows > 0 || (s.ExpectedPerSec > 0 && s.LongAvgContent < s.ExpectedPerSec*0.95) {
		return "source-low"
	}
	if s.FreshFirstRatio >= 1.05 {
		return "cache-catchup"
	}
	return "normal"
}
func round2(v float64) float64 { return float64(int64(v*100+0.5)) / 100 }
func round3(v float64) float64 { return float64(int64(v*1000+0.5)) / 1000 }

func diagList(ctx context.Context) ([]*diagSession, error) {
	if rdb == nil {
		return nil, nil
	}
	all, err := rdb.HGetAll(ctx, SRS_DIAG_SESSIONS).Result()
	if err != nil && err != redis.Nil {
		return nil, errors.Wrapf(err, "hgetall diag sessions")
	}
	out := make([]*diagSession, 0, len(all))
	for _, raw := range all {
		var s diagSession
		if json.Unmarshal([]byte(raw), &s) == nil {
			out = append(out, &s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt > out[j].StartedAt })
	for _, s := range out {
		diagLive.mu.Lock()
		active := diagLive.id
		diagLive.mu.Unlock()
		if s.Status == "running" && s.ID != active {
			s.Status = "interrupted"
		}
		// The list is polled every few seconds; shipping every window would make it heavy. Keep
		// the derived verdict and numbers and let "get" return the full window table.
		diagSummarize(s)
		s.Long, s.Fresh = nil, nil
	}
	if len(out) > 20 {
		out = out[:20]
	}
	return out, nil
}

func diagGet(ctx context.Context, id string) (*diagSession, error) {
	if rdb == nil {
		return nil, errors.New("redis not available")
	}
	if live := diagSnapshot(); live != nil && live.ID == id {
		diagSummarize(live)
		return live, nil
	}
	raw, err := rdb.HGet(ctx, SRS_DIAG_SESSIONS, id).Result()
	if err != nil {
		return nil, errors.Errorf("session %v not found", id)
	}
	var s diagSession
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		return nil, errors.Wrapf(err, "unmarshal session")
	}
	diagSummarize(&s)
	return &s, nil
}

func diagStreamIsActive(ctx context.Context, stream string) bool {
	if rdb == nil {
		return false
	}
	ok, err := rdb.HExists(ctx, SRS_STREAM_ACTIVE, stream).Result()
	return err == nil && ok
}

// diagFormatStream is the key used by SRS_STREAM_ACTIVE: app/stream.
func diagFormatStream(app, stream string) string {
	if app == "" {
		app = "live"
	}
	return strings.TrimPrefix(app+"/"+stream, "/")
}

func handleMgmtDiagSession(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/mgmt/diag/session"
	logger.Tf(ctx, "Handle %v", ep)
	handler.Handle(ep, middlewareAuthTokenInBody(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			var action, id, stream string
			var totalSec, freshAfterSec int
			if err := ParseBody(ctx, r.Body, &struct {
				Action        *string `json:"action"`
				ID            *string `json:"id"`
				Stream        *string `json:"stream"`
				TotalSec      *int    `json:"totalSec"`
				FreshAfterSec *int    `json:"freshAfterSec"`
			}{
				Action: &action, ID: &id, Stream: &stream,
				TotalSec: &totalSec, FreshAfterSec: &freshAfterSec,
			}); err != nil {
				return errors.Wrapf(err, "parse body")
			}
			if action == "" {
				action = "list"
			}

			switch action {
			case "start":
				s, err := diagStart(ctx, stream, totalSec, freshAfterSec)
				if err != nil {
					return err
				}
				ohttp.WriteData(ctx, w, r, s)
			case "stop":
				if err := diagStop(ctx, id); err != nil {
					return err
				}
				ohttp.WriteData(ctx, w, r, &struct {
					OK bool `json:"ok"`
				}{true})
			case "get":
				s, err := diagGet(ctx, id)
				if err != nil {
					return err
				}
				ohttp.WriteData(ctx, w, r, s)
			case "list":
				all, err := diagList(ctx)
				if err != nil {
					return err
				}
				diagLive.mu.Lock()
				active := diagLive.id
				diagLive.mu.Unlock()
				ohttp.WriteData(ctx, w, r, &struct {
					Sessions []*diagSession `json:"sessions"`
					Active   string         `json:"active,omitempty"`
				}{all, active})
			default:
				return errors.Errorf("unknown action %v", action)
			}
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})))
}
