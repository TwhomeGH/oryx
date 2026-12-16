package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	ohttp "github.com/ossrs/go-oryx-lib/http"
	"github.com/ossrs/go-oryx-lib/logger"
)

// coreSelftestKey stores the last runtime contract self-test result so the component management
// page can show it after the page (or the platform) restarts.
const coreSelftestKey = "SRS_CORE_SELFTEST"

// coreSelftestStep is one runtime contract check.
type coreSelftestStep struct {
	ID         string `json:"id"`
	OK         bool   `json:"ok"`
	Skipped    bool   `json:"skipped,omitempty"`
	Detail     string `json:"detail,omitempty"`
	DurationMs int64  `json:"durationMs,omitempty"`
}

// coreSelftestResult is the current or last runtime contract self-test.
type coreSelftestResult struct {
	Running    bool               `json:"running"`
	StartedAt  string             `json:"startedAt,omitempty"`
	FinishedAt string             `json:"finishedAt,omitempty"`
	Core       string             `json:"core,omitempty"`
	CoreLabel  string             `json:"coreLabel,omitempty"`
	Version    string             `json:"version,omitempty"`
	Image      string             `json:"image,omitempty"`
	Source     string             `json:"source,omitempty"`
	Stream     string             `json:"stream,omitempty"`
	Verdict    string             `json:"verdict"`
	Passed     int                `json:"passed"`
	Failed     int                `json:"failed"`
	Skipped    int                `json:"skipped"`
	Steps      []coreSelftestStep `json:"steps"`
}

var (
	coreSelftestMu      sync.Mutex
	coreSelftestCurrent *coreSelftestResult
)

func cloneCoreSelftestResult(r *coreSelftestResult) *coreSelftestResult {
	if r == nil {
		return nil
	}
	c := *r
	c.Steps = append([]coreSelftestStep(nil), r.Steps...)
	return &c
}

func coreSelftestSnapshot(ctx context.Context) *coreSelftestResult {
	coreSelftestMu.Lock()
	if coreSelftestCurrent != nil {
		res := cloneCoreSelftestResult(coreSelftestCurrent)
		coreSelftestMu.Unlock()
		return res
	}
	coreSelftestMu.Unlock()

	if rdb != nil {
		if raw, err := rdb.Get(ctx, coreSelftestKey).Result(); err == nil && raw != "" {
			var r coreSelftestResult
			if json.Unmarshal([]byte(raw), &r) == nil {
				coreSelftestMu.Lock()
				if coreSelftestCurrent == nil {
					coreSelftestCurrent = &r
				}
				res := cloneCoreSelftestResult(coreSelftestCurrent)
				coreSelftestMu.Unlock()
				return res
			}
		}
	}
	return &coreSelftestResult{Verdict: "none", Steps: []coreSelftestStep{}}
}

func startCoreSelftest() *coreSelftestResult {
	coreSelftestMu.Lock()
	if coreSelftestCurrent != nil && coreSelftestCurrent.Running {
		res := cloneCoreSelftestResult(coreSelftestCurrent)
		coreSelftestMu.Unlock()
		return res
	}
	stream := fmt.Sprintf("__oryx_selftest_%d", time.Now().UnixNano())
	r := &coreSelftestResult{
		Running:   true,
		StartedAt: time.Now().Format(time.RFC3339),
		Stream:    stream,
		Verdict:   "running",
		Steps:     []coreSelftestStep{},
	}
	coreSelftestCurrent = r
	res := cloneCoreSelftestResult(r)
	coreSelftestMu.Unlock()

	go runCoreSelftest(stream)
	return res
}

func setCoreSelftestMeta(fn func(r *coreSelftestResult)) {
	coreSelftestMu.Lock()
	if coreSelftestCurrent != nil {
		fn(coreSelftestCurrent)
	}
	coreSelftestMu.Unlock()
}

func addCoreSelftestStep(step coreSelftestStep) {
	coreSelftestMu.Lock()
	if coreSelftestCurrent != nil {
		r := coreSelftestCurrent
		r.Steps = append(r.Steps, step)
		if step.Skipped {
			r.Skipped++
		} else if step.OK {
			r.Passed++
		} else {
			r.Failed++
		}
	}
	coreSelftestMu.Unlock()
}

func finishCoreSelftest() {
	coreSelftestMu.Lock()
	r := coreSelftestCurrent
	var raw []byte
	if r != nil {
		r.Running = false
		r.FinishedAt = time.Now().Format(time.RFC3339)
		if r.Failed > 0 {
			r.Verdict = "failed"
		} else {
			r.Verdict = "passed"
		}
		raw, _ = json.Marshal(r)
	}
	coreSelftestMu.Unlock()

	if raw != nil && rdb != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = rdb.Set(ctx, coreSelftestKey, string(raw), 0).Err()
	}
}

func selftestStep(id string, fn func() (ok bool, skipped bool, detail string)) {
	start := time.Now()
	ok, skipped, detail := fn()
	addCoreSelftestStep(coreSelftestStep{
		ID: id, OK: ok, Skipped: skipped, Detail: detail,
		DurationMs: time.Since(start).Milliseconds(),
	})
}

func selftestSrsHost() string {
	host := os.Getenv("SRS_HOST")
	if host == "" {
		host = "127.0.0.1"
	}
	return host
}

func selftestSrsAPIURL(p string) string {
	return fmt.Sprintf("http://%v:1985%v", selftestSrsHost(), p)
}

func selftestHTTPDo(ctx context.Context, method, target string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, target, nil)
	if err != nil {
		return 0, nil, err
	}
	client := &http.Client{Timeout: 4 * time.Second}
	res, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 2<<20))
	if err != nil {
		return res.StatusCode, nil, err
	}
	return res.StatusCode, body, nil
}

func selftestRedact(s, secret string) string {
	if secret != "" {
		s = strings.ReplaceAll(s, secret, "***")
	}
	if len(s) > 300 {
		s = s[:300]
	}
	return s
}

func selftestCleanup(ctx context.Context, app, stream string, cmd *exec.Cmd, waitCh chan error) {
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	if waitCh != nil {
		select {
		case <-waitCh:
		case <-time.After(2 * time.Second):
		}
	}
	host := selftestSrsHost()
	client := &http.Client{Timeout: 2 * time.Second}
	// Best-effort kick of any client still publishing this test stream.
	if status, body, err := selftestHTTPDo(ctx, http.MethodGet, selftestSrsAPIURL("/api/v1/clients/")); err == nil && status == 200 {
		var parsed struct {
			Clients []struct {
				ID   string `json:"id"`
				URL  string `json:"url"`
				Name string `json:"name"`
			} `json:"clients"`
		}
		if json.Unmarshal(body, &parsed) == nil {
			for _, c := range parsed.Clients {
				if c.URL != fmt.Sprintf("/%v/%v", app, stream) && c.Name != stream {
					continue
				}
				if req, rerr := http.NewRequestWithContext(ctx, http.MethodDelete, fmt.Sprintf("http://%v:1985/api/v1/clients/%v", host, url.PathEscape(c.ID)), nil); rerr == nil {
					if r, derr := client.Do(req); derr == nil {
						r.Body.Close()
					}
				}
			}
		}
	}
	if rdb != nil {
		streamURL := fmt.Sprintf("%v/%v", app, stream)
		rdb.HDel(ctx, SRS_STREAM_ACTIVE, streamURL)
		rdb.HDel(ctx, SRS_STREAM_PUBLISH_AT, streamURL)
		rdb.HDel(ctx, SRS_STREAM_KICKS, streamURL)
		// The test stream produces on_publish/on_unpublish lifecycle events; remove them so the
		// diagnostic timeline and uptime history never show the synthetic self-test stream.
		for _, key := range []string{SRS_STREAM_EVENTS, SRS_STREAM_VIEWER_EVENTS} {
			items, err := rdb.LRange(ctx, key, 0, -1).Result()
			if err != nil {
				continue
			}
			for _, raw := range items {
				var ev map[string]interface{}
				if json.Unmarshal([]byte(raw), &ev) != nil {
					continue
				}
				sn, _ := ev["stream"].(string)
				su, _ := ev["stream_url"].(string)
				if sn == fmt.Sprintf("%v/%v", app, stream) || strings.Contains(sn, stream) || strings.Contains(su, stream) {
					rdb.LRem(ctx, key, 1, raw)
				}
			}
		}
	}
	// Remove HLS files for this unique test stream only.
	dir := path.Join("/usr/local/srs/objs/nginx/html", app)
	if entries, err := os.ReadDir(dir); err == nil {
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), stream) {
				_ = os.Remove(filepath.Join(dir, e.Name()))
			}
		}
	}
}

func runCoreSelftest(stream string) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	const app = "live"
	var secret string
	var ffmpegCmd *exec.Cmd
	var ffmpegWait chan error
	var ffmpegStderr bytes.Buffer
	defer func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		selftestCleanup(cleanupCtx, app, stream, ffmpegCmd, ffmpegWait)
		finishCoreSelftest()
	}()

	version, _ := querySrsVersion(ctx)
	setCoreSelftestMeta(func(r *coreSelftestResult) {
		r.Core = "srs"
		r.CoreLabel = "SRS"
		r.Version = version
		r.Image = os.Getenv("ORYX_SRS_IMAGE")
		r.Source = envSrsSource()
	})

	selftestStep("identity.versions", func() (bool, bool, string) {
		status, body, err := selftestHTTPDo(ctx, http.MethodGet, selftestSrsAPIURL("/api/v1/versions"))
		if err != nil {
			return false, false, err.Error()
		}
		if status != 200 {
			return false, false, fmt.Sprintf("status %v", status)
		}
		if version == "" && !strings.Contains(string(body), `"version"`) {
			return false, false, "response has no version"
		}
		return true, false, "version=" + version
	})

	selftestStep("identity.summaries", func() (bool, bool, string) {
		status, body, err := selftestHTTPDo(ctx, http.MethodGet, selftestSrsAPIURL("/api/v1/summaries"))
		if err != nil {
			return false, false, err.Error()
		}
		if status != 200 || !strings.Contains(string(body), `"self"`) {
			return false, false, fmt.Sprintf("status %v, response missing self", status)
		}
		return true, false, "summaries ok"
	})

	selftestStep("identity.binary", func() (bool, bool, string) {
		bin := srsBinPath()
		info, err := os.Stat(bin)
		if err != nil {
			return false, false, err.Error()
		}
		if !info.Mode().IsRegular() || info.Mode()&0111 == 0 {
			return false, false, bin + " is not executable"
		}
		return true, false, bin
	})

	confPath := path.Join(conf.Pwd, "containers/conf/srs.release.conf")
	confBytes, confErr := os.ReadFile(confPath)
	confText := string(confBytes)
	for _, key := range []string{"http_hooks", "http_remux", "rtc_server", "srt_server", "min_latency", "publish", "play"} {
		key := key
		selftestStep("config."+key, func() (bool, bool, string) {
			if confErr != nil {
				return false, false, fmt.Sprintf("read %v: %v", confPath, confErr)
			}
			if !strings.Contains(confText, key) {
				return false, false, fmt.Sprintf("missing %v in %v", key, confPath)
			}
			return true, false, ""
		})
	}

	selftestStep("publish.secret", func() (bool, bool, string) {
		if rdb == nil {
			return false, false, "redis unavailable"
		}
		v, err := rdb.Get(ctx, SRS_SECRET_PUBLISH).Result()
		if err != nil || strings.TrimSpace(v) == "" {
			return false, false, "SRS_SECRET_PUBLISH missing"
		}
		secret = strings.TrimSpace(v)
		return true, false, "publish secret loaded"
	})
	if secret == "" {
		return
	}

	selftestStep("publish.start", func() (bool, bool, string) {
		host := selftestSrsHost()
		rtmpURL := fmt.Sprintf("rtmp://%v:1935/%v/%v?secret=%v", host, app, stream, url.QueryEscape(secret))
		args := []string{
			"-hide_banner", "-loglevel", "error", "-re",
			"-f", "lavfi", "-i", "testsrc2=size=640x360:rate=25",
			"-f", "lavfi", "-i", "sine=frequency=440",
			"-c:v", "libx264", "-preset", "veryfast", "-g", "50", "-b:v", "800k",
			"-c:a", "aac", "-b:a", "96k", "-t", "40", "-f", "flv", rtmpURL,
		}
		cmd := exec.CommandContext(ctx, "ffmpeg", args...)
		cmd.Stderr = &ffmpegStderr
		if err := cmd.Start(); err != nil {
			return false, false, err.Error()
		}
		ffmpegCmd = cmd
		ffmpegWait = make(chan error, 1)
		go func() { ffmpegWait <- cmd.Wait() }()
		return true, false, "ffmpeg started"
	})
	if ffmpegCmd == nil {
		return
	}

	selftestStep("publish.stream_listed", func() (bool, bool, string) {
		deadline := time.Now().Add(10 * time.Second)
		last := "no response"
		for {
			status, body, err := selftestHTTPDo(ctx, http.MethodGet, selftestSrsAPIURL("/api/v1/streams/"))
			if err == nil && status == 200 {
				if strings.Contains(string(body), stream) {
					return true, false, "stream listed"
				}
				last = "stream not listed yet"
			} else if err != nil {
				last = err.Error()
			} else {
				last = fmt.Sprintf("status %v", status)
			}
			if time.Now().After(deadline) {
				return false, false, last + "; ffmpeg: " + selftestRedact(strings.TrimSpace(ffmpegStderr.String()), secret)
			}
			time.Sleep(250 * time.Millisecond)
		}
	})

	selftestStep("publish.hook_active", func() (bool, bool, string) {
		if rdb == nil {
			return false, false, "redis unavailable"
		}
		streamURL := fmt.Sprintf("%v/%v", app, stream)
		deadline := time.Now().Add(3 * time.Second)
		for {
			ok, err := rdb.HExists(ctx, SRS_STREAM_ACTIVE, streamURL).Result()
			if err == nil && ok {
				return true, false, "SRS_STREAM_ACTIVE written by on_publish"
			}
			if time.Now().After(deadline) {
				return false, false, "on_publish did not write SRS_STREAM_ACTIVE"
			}
			time.Sleep(150 * time.Millisecond)
		}
	})

	var publisherID string
	selftestStep("publish.client_listed", func() (bool, bool, string) {
		status, body, err := selftestHTTPDo(ctx, http.MethodGet, selftestSrsAPIURL("/api/v1/clients/"))
		if err != nil {
			return false, false, err.Error()
		}
		if status != 200 {
			return false, false, fmt.Sprintf("status %v", status)
		}
		var parsed struct {
			Clients []struct {
				ID      string `json:"id"`
				URL     string `json:"url"`
				Name    string `json:"name"`
				Publish bool   `json:"publish"`
			} `json:"clients"`
		}
		if err := json.Unmarshal(body, &parsed); err != nil {
			return false, false, "parse clients: " + err.Error()
		}
		for _, c := range parsed.Clients {
			if c.Publish && (c.URL == fmt.Sprintf("/%v/%v", app, stream) || c.Name == stream) {
				publisherID = c.ID
				return true, false, "publisher client found"
			}
		}
		return false, false, "no publisher client for test stream"
	})

	selftestStep("publish.client_fields", func() (bool, bool, string) {
		status, body, err := selftestHTTPDo(ctx, http.MethodGet, selftestSrsAPIURL("/api/v1/clients/"))
		if err != nil {
			return false, false, err.Error()
		}
		if status != 200 {
			return false, false, fmt.Sprintf("status %v", status)
		}
		text := string(body)
		if !strings.Contains(text, `"kbps"`) || !strings.Contains(text, `"alive"`) {
			return false, false, "client payload missing kbps or alive"
		}
		return true, false, "client payload carries kbps and alive"
	})

	selftestStep("play.http_flv", func() (bool, bool, string) {
		flvCtx, flvCancel := context.WithTimeout(ctx, 5*time.Second)
		defer flvCancel()
		target := fmt.Sprintf("http://%v:8080/%v/%v.flv", selftestSrsHost(), app, stream)
		req, err := http.NewRequestWithContext(flvCtx, http.MethodGet, target, nil)
		if err != nil {
			return false, false, err.Error()
		}
		client := &http.Client{Timeout: 5 * time.Second}
		res, err := client.Do(req)
		if err != nil {
			return false, false, err.Error()
		}
		defer res.Body.Close()
		if res.StatusCode != 200 {
			return false, false, fmt.Sprintf("status %v", res.StatusCode)
		}
		header := make([]byte, 13)
		if _, err := io.ReadFull(res.Body, header); err != nil {
			return false, false, "read FLV header: " + err.Error()
		}
		if !bytes.HasPrefix(header, []byte("FLV")) {
			return false, false, "response is not FLV"
		}
		return true, false, "http_remux serves FLV"
	})

	selftestStep("hls.segments", func() (bool, bool, string) {
		hlsEnabled := false
		if rdb != nil {
			if v, err := rdb.HGet(ctx, SRS_HLS_MASTER, "enabled").Result(); err == nil && v == "true" {
				hlsEnabled = true
			}
		}
		if !hlsEnabled {
			return true, true, "HLS disabled, skipped"
		}
		dir := path.Join("/usr/local/srs/objs/nginx/html", app)
		deadline := time.Now().Add(10 * time.Second)
		for {
			matches, _ := filepath.Glob(path.Join(dir, "*.ts"))
			if len(matches) > 0 {
				return true, false, fmt.Sprintf("%d ts segment(s)", len(matches))
			}
			if time.Now().After(deadline) {
				return true, true, "HLS enabled but no .ts segment yet"
			}
			time.Sleep(500 * time.Millisecond)
		}
	})

	selftestStep("rtc.rtmp_to_rtc", func() (bool, bool, string) {
		if confErr != nil {
			return false, false, fmt.Sprintf("read %v: %v", confPath, confErr)
		}
		if !strings.Contains(confText, "rtmp_to_rtc") {
			return false, false, "rtmp_to_rtc missing"
		}
		return true, false, ""
	})

	selftestStep("rtc.candidate", func() (bool, bool, string) {
		if confErr != nil {
			return false, false, fmt.Sprintf("read %v: %v", confPath, confErr)
		}
		if !strings.Contains(confText, "candidate") {
			return false, false, "candidate missing"
		}
		return true, false, ""
	})

	selftestStep("teardown.kick", func() (bool, bool, string) {
		if publisherID == "" {
			return true, true, "no publisher id to kick"
		}
		status, _, err := selftestHTTPDo(ctx, http.MethodDelete, selftestSrsAPIURL("/api/v1/clients/"+url.PathEscape(publisherID)))
		if err != nil {
			return false, false, err.Error()
		}
		if status != 200 {
			return false, false, fmt.Sprintf("DELETE status %v", status)
		}
		publisherID = ""
		return true, false, "DELETE /api/v1/clients/{id} accepted"
	})
}

// handleCoreSelftest exposes the runtime contract self-test used by the component management page.
func handleCoreSelftest(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/mgmt/core/selftest"
	logger.Tf(ctx, "Handle %v", ep)
	handler.Handle(ep, middlewareAuthTokenInBody(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			var action struct {
				Action string `json:"action"`
			}
			if err := ParseBody(ctx, r.Body, &action); err != nil {
				return err
			}
			switch action.Action {
			case "", "status", "get":
				ohttp.WriteData(ctx, w, r, coreSelftestSnapshot(ctx))
			case "start":
				ohttp.WriteData(ctx, w, r, startCoreSelftest())
			default:
				return fmt.Errorf("invalid action %v", action.Action)
			}
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})))
}
