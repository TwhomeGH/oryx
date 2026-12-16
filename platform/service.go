// Copyright (c) 2022-2024 Winlin
//
// SPDX-License-Identifier: MIT
package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"io/ioutil"
	"net/http"
	"os"
	"path"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/joho/godotenv"

	"github.com/ossrs/go-oryx-lib/errors"
	ohttp "github.com/ossrs/go-oryx-lib/http"
	"github.com/ossrs/go-oryx-lib/logger"

	// Use v8 because we use Go 1.16+, while v9 requires Go 1.18+
	"github.com/go-redis/redis/v8"
)

// serviceStartedAt is when this platform process started; the versions endpoint reports it so an
// operator can tell a fresh container from one that has been running for days.
var serviceStartedAt = time.Now()

// HttpService is a HTTP server for platform.
type HttpService interface {
	Close() error
	Run(ctx context.Context) error
}

func NewHTTPService() HttpService {
	return &httpService{}
}

type httpService struct {
	servers []*http.Server
}

func (v *httpService) Close() error {
	servers := v.servers
	v.servers = nil

	var wg sync.WaitGroup
	defer wg.Wait()

	for index, server := range servers {
		wg.Add(1)
		go func(index int, server *http.Server) {
			defer wg.Done()

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			logger.Tf(ctx, "service shutting down server #%v/%v: %v", index, len(v.servers), server.Addr)
			err := server.Shutdown(ctx)
			logger.Tf(ctx, "service shutdown ok, server #%v/%v: %v, err=%v", index, len(v.servers), server.Addr, err)
		}(index, server)
	}

	return nil
}

func (v *httpService) Run(ctx context.Context) error {
	var wg sync.WaitGroup
	defer wg.Wait()

	// For debugging server, listen at 127.0.0.1:22022
	go func() {
		dh := http.NewServeMux()
		handleDebuggingGoroutines(context.Background(), dh)
		server := &http.Server{Addr: "127.0.0.1:22022", Handler: dh}
		server.ListenAndServe()
	}()

	ctx, cancel := context.WithCancel(ctx)

	handler := http.NewServeMux()
	if true {
		serviceHandler := http.NewServeMux()
		if err := handleHTTPService(ctx, serviceHandler); err != nil {
			cancel()
			return errors.Wrapf(err, "handle service")
		}

		handler.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			// Set common header.
			ohttp.SetHeader(w)

			// Always allow CORS.
			httpAllowCORS(w, r)

			// Allow OPTIONS for CORS.
			if r.Method == http.MethodOptions {
				w.Write(nil)
				return
			}

			// Handle by service handler. The wrapper records the endpoint latency and
			// error rate for the console Redis/API tab (see console-metrics.go).
			consoleMetrics.Wrap(serviceHandler).ServeHTTP(w, r)
		})
	}

	var r0 error
	if true {
		addr := envPlatformListen()
		if !strings.HasPrefix(addr, ":") {
			addr = fmt.Sprintf(":%v", addr)
		}
		logger.Tf(ctx, "HTTP listen at %v", addr)

		server := &http.Server{Addr: addr, Handler: handler}
		v.servers = append(v.servers, server)

		wg.Add(1)
		go func() {
			defer wg.Done()
			<-ctx.Done()
			logger.Tf(ctx, "shutting down HTTP server, addr=%v", addr)
			v.Close()
		}()

		wg.Add(1)
		go func() {
			defer wg.Done()
			defer cancel()
			if err := server.ListenAndServe(); err != nil && ctx.Err() != context.Canceled {
				r0 = errors.Wrapf(err, "listen %v", addr)
			}
			logger.Tf(ctx, "HTTP server is done, addr=%v", addr)
		}()
	}

	var r1 error
	if true {
		addr := envMgmtListen()
		if !strings.HasPrefix(addr, ":") {
			addr = fmt.Sprintf(":%v", addr)
		}
		logger.Tf(ctx, "HTTP listen at %v", addr)

		server := &http.Server{Addr: addr, Handler: handler}
		v.servers = append(v.servers, server)

		wg.Add(1)
		go func() {
			defer wg.Done()
			<-ctx.Done()
			logger.Tf(ctx, "shutting down HTTP server, addr=%v", addr)
			v.Close()
		}()

		wg.Add(1)
		go func() {
			defer wg.Done()
			defer cancel()
			if err := server.ListenAndServe(); err != nil && ctx.Err() != context.Canceled {
				r1 = errors.Wrapf(err, "listen %v", addr)
			}
			logger.Tf(ctx, "HTTP server is done, addr=%v", addr)
		}()
	}

	var r2 error
	if true {
		addr := envHttpListen()
		if !strings.HasPrefix(addr, ":") {
			addr = fmt.Sprintf(":%v", addr)
		}
		logger.Tf(ctx, "HTTPS listen at %v", addr)

		server := &http.Server{
			Addr:    addr,
			Handler: handler,
			TLSConfig: &tls.Config{
				GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
					return certManager.httpsCertificate, nil
				},
			},
		}
		v.servers = append(v.servers, server)

		wg.Add(1)
		go func() {
			defer wg.Done()
			<-ctx.Done()
			logger.Tf(ctx, "shutting down HTTPS server, addr=%v", addr)
			v.Close()
		}()

		wg.Add(1)
		go func() {
			defer wg.Done()
			defer cancel()
			if err := server.ListenAndServeTLS("", ""); err != nil && ctx.Err() != context.Canceled {
				r2 = errors.Wrapf(err, "listen %v", addr)
			}
			logger.Tf(ctx, "HTTPS server is done, addr=%v", addr)
		}()
	}

	wg.Wait()
	for _, r := range []error{r0, r1, r2} {
		if r != nil {
			cancel()
			return r
		}
	}

	cancel()
	return nil
}

// httpError wraps an error with a custom HTTP status code.
type httpError struct {
	err    error
	status int
}

func (e *httpError) Error() string { return e.err.Error() }
func (e *httpError) Status() int   { return e.status }

func middlewareAuthTokenInURL(ctx context.Context, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			q := r.URL.Query()
			token := q.Get("token")
			if token == "" {
				return errors.Errorf("empty token")
			}
			// Convert the token in query to header Bearer token.
			r.Header.Set("Authorization", fmt.Sprintf("Bearer %v", token))

			apiSecret := envApiSecret()

			if err := Authenticate(ctx, apiSecret, "", r.Header); err != nil {
				return errors.Wrapf(err, "authenticate")
			}

			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, &httpError{err: err, status: http.StatusUnauthorized})
			return
		}

		next.ServeHTTP(w, r)
	})
}

func middlewareAuthTokenInBody(ctx context.Context, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				return errors.Wrapf(err, "read http request body")
			}
			// set a new io.ReadCloser to r.Body
			r.Body = io.NopCloser(bytes.NewReader(body))
			bodyReader := io.NopCloser(bytes.NewReader(body))

			apiSecret := envApiSecret()
			var token string
			if err := ParseBody(ctx, bodyReader, &struct {
				Token *string `json:"token"`
			}{
				Token: &token,
			}); err != nil {
				return errors.Wrapf(err, "parse body")
			}

			if err := Authenticate(ctx, apiSecret, token, r.Header); err != nil {
				// A root-secret failure is not final: a short-lived read-only diagnostic token may
				// be accepted for whitelisted read endpoints, and only there.
				if derr := authenticateDiagToken(ctx, r, requestBearerToken(r, token), body); derr == nil {
					return nil
				}
				return errors.Wrapf(err, "authenticate")
			}
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, &httpError{err: err, status: http.StatusUnauthorized})
			return
		}

		next.ServeHTTP(w, r)
	})
}

func handleHTTPService(ctx context.Context, handler *http.ServeMux) error {
	ohttp.Server = fmt.Sprintf("Oryx/%v", version)

	if err := callbackWorker.Handle(ctx, handler); err != nil {
		return errors.Wrapf(err, "handle callback")
	}

	if err := transcriptWorker.Handle(ctx, handler); err != nil {
		return errors.Wrapf(err, "handle transcript")
	}

	if err := ocrWorker.Handle(ctx, handler); err != nil {
		return errors.Wrapf(err, "handle ocr")
	}

	if err := transcodeWorker.Handle(ctx, handler); err != nil {
		return errors.Wrapf(err, "handle transcode")
	}

	if err := forwardWorker.Handle(ctx, handler); err != nil {
		return errors.Wrapf(err, "handle forward")
	}

	if err := vLiveWorker.Handle(ctx, handler); err != nil {
		return errors.Wrapf(err, "handle vLive")
	}

	if err := cameraWorker.Handle(ctx, handler); err != nil {
		return errors.Wrapf(err, "handle IP camera")
	}

	if err := handleHooksService(ctx, handler); err != nil {
		return errors.Wrapf(err, "handle hooks")
	}

	if err := handleLiveRoomService(ctx, handler); err != nil {
		return errors.Wrapf(err, "handle live room")
	}

	if err := handleDubbingService(ctx, handler); err != nil {
		return errors.Wrapf(err, "handle dubbing")
	}

	if err := handleAITalkService(ctx, handler); err != nil {
		return errors.Wrapf(err, "handle AI talk")
	}

	var ep string

	handleHostVersions(ctx, handler)
	handleMgmtVersions(ctx, handler)
	handleSrsCapabilities(ctx, handler)
	handleCoreCapabilities(ctx, handler)
	handleCoreSelftest(ctx, handler)
	handleFFmpegVersions(ctx, handler)
	handleMgmtInit(ctx, handler)
	handleMgmtCheck(ctx, handler)
	handleMgmtEnvs(ctx, handler)
	handleMgmtToken(ctx, handler)
	handleMgmtLogin(ctx, handler)
	handleMgmtStatus(ctx, handler)
	handleMgmtBilibili(ctx, handler)
	handleMgmtTutorials(ctx, handler)
	handleMgmtContactQuery(ctx, handler)
	handleMgmtFFmpegCapabilities(ctx, handler)
	handleMgmtLimitsQuery(ctx, handler)
	handleMgmtLimitsUpdate(ctx, handler)
	handleMgmtOpenAIQuery(ctx, handler)
	handleMgmtOpenAIUpdate(ctx, handler)
	handleMgmtBeianQuery(ctx, handler)
	handleMgmtSecretQuery(ctx, handler)
	handleMgmtSecretUpdate(ctx, handler)
	handleMgmtDiagToken(ctx, handler)
	handleMgmtDiagTokenList(ctx, handler)
	handleMgmtDiagTokenRevoke(ctx, handler)
	handleMgmtBeianUpdate(ctx, handler)
	handleMgmtNginxHlsUpdate(ctx, handler)
	handleMgmtNginxHlsQuery(ctx, handler)
	handleMgmtHlsLowLatencyUpdate(ctx, handler)
	handleMgmtHlsLowLatencyQuery(ctx, handler)
	handleMgmtSrsLatencyUpdate(ctx, handler)
	handleMgmtSrsLatencyQuery(ctx, handler)
	handleMgmtSrsHlsUpdate(ctx, handler)
	handleMgmtSrsHlsQuery(ctx, handler)
	handleMgmtDiskQuery(ctx, handler)
	handleMgmtGPUQuery(ctx, handler)
	handleMgmtRecordQuery(ctx, handler)
	handleMgmtDiagSession(ctx, handler)
	handleMgmtRtcQuery(ctx, handler)
	handleMgmtSrsHealthQuery(ctx, handler)
	handleMgmtRedisQuery(ctx, handler)
	handleMgmtAutoSelfSignedCertificate(ctx, handler)
	handleMgmtSsl(ctx, handler)
	handleMgmtLetsEncrypt(ctx, handler)
	handleMgmtCertQuery(ctx, handler)
	handleMgmtStreamsQuery(ctx, handler)
	handleMgmtStreamsFPS(ctx, handler)
	handleMgmtStreamsEventsClear(ctx, handler)
	handleMgmtStreamsKickoff(ctx, handler)
	handleMgmtHttpMetrics(ctx, handler)
	handleMgmtRedisInfo(ctx, handler)
	handleMgmtUI(ctx, handler)

	proxy2023, err := httpCreateProxy("http://" + os.Getenv("SRS_HOST") + ":2023")
	if err != nil {
		return err
	}

	proxy1985, err := httpCreateProxy("http://" + os.Getenv("SRS_HOST") + ":1985")
	if err != nil {
		return err
	}

	proxyWhxp, err := httpCreateProxy("http://"+os.Getenv("SRS_HOST")+":1985", modifySdpRtcPort)
	if err != nil {
		return err
	}

	proxy8080, err := httpCreateProxy("http://" + os.Getenv("SRS_HOST") + ":8080")
	if err != nil {
		return err
	}

	platformFileServer := http.FileServer(http.Dir(path.Join(conf.Pwd, "containers/www")))
	apiFileServer := http.FileServer(http.Dir(path.Join(conf.Pwd, "containers/www/api")))
	wellKnownFileServer := http.FileServer(http.Dir(path.Join(conf.Pwd, "containers/data")))
	hlsFileServer := http.FileServer(http.Dir(path.Join(conf.Pwd, "containers/objs/nginx/html")))

	ep = "/"
	logger.Tf(ctx, "Handle %v", ep)
	handler.HandleFunc(ep, func(w http.ResponseWriter, r *http.Request) {
		// For version management.
		if strings.HasPrefix(r.URL.Path, "/terraform/v1/releases") {
			logger.Tf(ctx, "Proxy %v to backend 2023", r.URL.Path)
			proxy2023.ServeHTTP(w, r)
			return
		}

		// For HTTPS management.
		if strings.HasPrefix(r.URL.Path, "/.well-known/") {
			w.Header().Set("Cache-Control", "no-cache, max-age=0")
			wellKnownFileServer.ServeHTTP(w, r)
			return
		}

		// We directly serve the static files, because we overwrite the www for DVR.
		if strings.HasPrefix(r.URL.Path, "/console/") {
			http.Redirect(w, r, "/mgmt", http.StatusFound)
			return
		}
		// The API spec is generated (scripts/tools/gen-openapi.py) and served as-is for the reference
		// page; no long cache, because a stale spec would document endpoints that changed.
		//
		// Exact path, deliberately not "/api/": that prefix belongs to the SRS HTTP API proxy the
		// console depends on.
		if r.URL.Path == "/openapi.json" {
			w.Header().Set("Cache-Control", "no-cache, max-age=0")
			apiFileServer.ServeHTTP(w, r)
			return
		}

		if strings.HasPrefix(r.URL.Path, "/players/") || strings.HasPrefix(r.URL.Path, "/tools/") {
			if r.URL.Path != "/tools/player.html" && r.URL.Path != "/tools/xgplayer.html" {
				// HTML revalidates and everything else keeps the long cache: pages carry the asset URLs,
				// and those change with the build (?v=<revision>), so a stale css/js cannot survive a
				// deploy even though it is cached for 30 days.
				if strings.HasSuffix(r.URL.Path, ".html") || strings.HasSuffix(r.URL.Path, ".htm") {
					w.Header().Set("Cache-Control", "no-cache, max-age=0")
				} else {
					w.Header().Set("Cache-Control", fmt.Sprintf("public, max-age=%v", 30*24*3600))
				}
			}

			// Pages reference css/js as "file.css?v=__ORYX_VER__"; stamping it here (the HTML itself is
			// no-cache) is what makes the long asset cache safe on every build.
			if strings.HasSuffix(r.URL.Path, ".html") || strings.HasSuffix(r.URL.Path, ".htm") {
				servePlayerHTML(ctx, w, r, path.Join(conf.Pwd, "containers/www"))
				return
			}
			platformFileServer.ServeHTTP(w, r)
			return
		}

		// Proxy to SRS RTC API, by /rtc/ prefix.
		if strings.HasPrefix(r.URL.Path, "/rtc/") {
			q := r.URL.Query()
			if eip := q.Get("eip"); eip != "" {
				logger.Tf(ctx, "Proxy %v to backend 1985, eip=%v, query is %v",
					r.URL.Path, eip, r.URL.RawQuery)
			} else {
				// Allow test to mock and overwrite the host.
				host := r.Header.Get("X-Real-Host")
				if host == "" {
					host = r.Host
				}

				// Resolve the host to ip.
				starttime := time.Now()
				if ip, err := candidateWorker.Resolve(host); err != nil {
					logger.Ef(ctx, "Proxy %v to backend 1985, resolve %v/%v failed, cost=%v, err is %v",
						r.URL.Path, r.Host, host, time.Since(starttime), err)
					ohttp.WriteError(ctx, w, r, err)
					return
				} else if ip != nil {
					eip = ip.String()
					r.URL.RawQuery += fmt.Sprintf("&eip=%v", eip)
					logger.Tf(ctx, "Proxy %v to backend 1985, host=%v/%v, resolved ip=%v, cost=%v, query is %v",
						r.URL.Path, r.Host, host, eip, time.Since(starttime), r.URL.RawQuery)
				}
			}

			proxyWhxp.ServeHTTP(w, r)
			return
		}

		// Use versions API as health check API, no auth.
		if r.URL.Path == "/api/v1/versions" {
			logger.Tf(ctx, "Proxy %v to backend 1985", r.URL.Path)
			proxy1985.ServeHTTP(w, r)
			return
		}

		// Proxy to SRS HTTP API, for console, by /api/ prefix.
		if strings.HasPrefix(r.URL.Path, "/api/") {
			token := r.URL.Query().Get("token")
			apiSecret := envApiSecret()
			if err := Authenticate(ctx, apiSecret, token, r.Header); err != nil {
				w.WriteHeader(http.StatusUnauthorized)
				ohttp.WriteError(ctx, w, r, err)
				return
			}

			logger.Tf(ctx, "Proxy %v to backend 1985", r.URL.Path)
			proxy1985.ServeHTTP(w, r)
			return
		}

		// Always directly serve the HLS ts files.
		if fastCache.HLSHighPerformance && strings.HasSuffix(r.URL.Path, ".m3u8") {
			var m3u8ExpireInSeconds int = 10
			if fastCache.HLSLowLatency {
				m3u8ExpireInSeconds = 1 // Note that we use smaller expire time that fragment duration.
			}

			w.Header().Set("Cache-Control", fmt.Sprintf("public, max-age=%v", m3u8ExpireInSeconds))
			hlsFileServer.ServeHTTP(w, r)
			return
		}
		if strings.HasSuffix(r.URL.Path, ".ts") {
			w.Header().Set("Cache-Control", fmt.Sprintf("public, max-age=%v", 600))
			hlsFileServer.ServeHTTP(w, r)
			return
		}

		if strings.HasSuffix(r.URL.Path, ".flv") || strings.HasSuffix(r.URL.Path, ".m3u8") ||
			strings.HasSuffix(r.URL.Path, ".ts") || strings.HasSuffix(r.URL.Path, ".aac") ||
			strings.HasSuffix(r.URL.Path, ".mp3") {
			logger.Tf(ctx, "Proxy %v to backend 8080", r.URL.Path)
			proxy8080.ServeHTTP(w, r)
			return

		}

		http.Redirect(w, r, "/mgmt", http.StatusFound)
	})

	return nil
}

func handleDebuggingGoroutines(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/debug/goroutines"
	logger.Tf(ctx, "Handle %v", ep)
	handler.HandleFunc(ep, func(w http.ResponseWriter, r *http.Request) {
		// Only accessible with the platform API secret, so even if this
		// debug server is bound beyond loopback it cannot leak goroutine
		// stack traces (which contain file paths and memory details) to
		// external users.
		if err := Authenticate(ctx, envApiSecret(), "", r.Header); err != nil {
			ohttp.WriteError(ctx, w, r, err)
			return
		}

		buf := make([]byte, 1<<16)
		stacklen := runtime.Stack(buf, true)

		// 只記錄在伺服器 log
		logger.Tf(ctx, "stack trace:\n%s", buf[:stacklen])

		// 對外回傳 generic 訊息
		http.Error(w, "internal server error", http.StatusInternalServerError)

	})
}

func handleHostVersions(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/host/versions"
	logger.Tf(ctx, "Handle %v", ep)
	handler.HandleFunc(ep, func(w http.ResponseWriter, r *http.Request) {
		ohttp.WriteData(ctx, w, r, &struct {
			Version string `json:"version"`
		}{
			Version: strings.TrimPrefix(version, "v"),
		})
	})
}

func handleMgmtVersions(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/mgmt/versions"
	logger.Tf(ctx, "Handle %v", ep)
	handler.HandleFunc(ep, func(w http.ResponseWriter, r *http.Request) {
		// The SRS core is a swappable image (ARG SRS_IMAGE), so a version number alone is
		// ambiguous: the same page and the same metrics can come from a different core. Report the
		// running SRS version and where the core came from, and never fail the whole endpoint
		// because SRS is briefly unavailable.
		srsVersion, srsErr := querySrsVersion(ctx)
		ohttp.WriteData(ctx, w, r, &struct {
			Version      string `json:"version"`
			Revision     string `json:"revision"`
			BuildTime    string `json:"buildTime,omitempty"`
			BuildChannel string `json:"buildChannel"`
			GoVersion    string `json:"goVersion"`
			OS           string `json:"os"`
			Arch         string `json:"arch"`
			StartedAt    string `json:"startedAt"`
			UptimeSec    int64  `json:"uptimeSec"`
			Timezone     string `json:"timezone,omitempty"`
			SrsVersion   string `json:"srsVersion,omitempty"`
			SrsSource    string `json:"srsSource"`
			SrsImage     string `json:"srsImage,omitempty"`
			SrsError     string `json:"srsError,omitempty"`
		}{
			Version:      strings.TrimPrefix(version, "v"),
			Revision:     buildRevision(),
			BuildTime:    buildTime(),
			BuildChannel: buildChannel(),
			GoVersion:    runtime.Version(),
			OS:           runtime.GOOS,
			Arch:         runtime.GOARCH,
			StartedAt:    serviceStartedAt.Format(time.RFC3339),
			UptimeSec:    int64(time.Since(serviceStartedAt).Seconds()),
			Timezone:     time.Now().Format("MST"),
			SrsVersion:   srsVersion,
			SrsSource:    envSrsSource(),
			SrsImage:     os.Getenv("ORYX_SRS_IMAGE"),
			SrsError:     srsErr,
		})
	})
}

// querySrsVersion reads the running core's version from its own API, so the value describes the
// binary that is actually serving streams rather than what the image was built against.
func querySrsVersion(ctx context.Context) (string, string) {
	host := os.Getenv("SRS_HOST")
	if host == "" {
		host = "127.0.0.1"
	}

	client := &http.Client{Timeout: 2 * time.Second}
	res, err := client.Get(fmt.Sprintf("http://%v:1985/api/v1/versions", host))
	if err != nil {
		return "", fmt.Sprintf("query srs version: %v", err)
	}
	defer res.Body.Close()

	body, err := io.ReadAll(res.Body)
	if err != nil {
		return "", fmt.Sprintf("read srs version: %v", err)
	}

	var parsed struct {
		Data struct {
			Version string `json:"version"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", fmt.Sprintf("parse srs version: %v", err)
	}
	return parsed.Data.Version, ""
}

// envSrsSource names where the SRS core came from: "upstream" for the official image, "local" for
// a fork built locally or in CI. It is stamped by the image build so it cannot drift from the
// binary actually shipped.
func envSrsSource() string {
	if v := os.Getenv("ORYX_SRS_SOURCE"); v != "" {
		return v
	}
	return "upstream"
}

func handleFFmpegVersions(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/ffmpeg/versions"
	logger.Tf(ctx, "Handle %v", ep)
	handler.HandleFunc(ep, func(w http.ResponseWriter, r *http.Request) {
		ohttp.WriteData(ctx, w, r, &struct {
			Version string `json:"version"`
		}{
			Version: strings.TrimPrefix(version, "v"),
		})
	})
}

func handleMgmtInit(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/mgmt/init"
	logger.Tf(ctx, "Handle %v", ep)
	handler.HandleFunc(ep, func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			b, err := ioutil.ReadAll(r.Body)
			if err != nil {
				return errors.Wrapf(err, "read body")
			}

			var password string
			if len(b) > 0 {
				if err := json.Unmarshal(b, &struct {
					Password *string `json:"password"`
				}{
					Password: &password,
				}); err != nil {
					return errors.Wrapf(err, "json unmarshal %v", string(b))
				}
			}

			// If no password, query the system init status.
			if password == "" {
				ohttp.WriteData(ctx, w, r, &struct {
					Init bool `json:"init"`
				}{
					Init: envMgmtPassword() != "",
				})
				return nil
			}

			// If already initialized, never set it again.
			if envMgmtPassword() != "" {
				return errors.New("already initialized")
			}

			// Initialize the system password, save to env.
			envFile := path.Join(conf.Pwd, "containers/data/config/.env")
			if envs, err := godotenv.Read(envFile); err != nil {
				return errors.Wrapf(err, "load envs from %v", envFile)
			} else {
				envs["MGMT_PASSWORD"] = password
				if err := godotenv.Write(envs, envFile); err != nil {
					return errors.Wrapf(err, "write %v", envFile)
				}
			}
			logger.Tf(ctx, "init mgmt password %vB ok, file=%v", len(password), envFile)

			// Refresh the local token.
			if err := godotenv.Overload(envFile); err != nil {
				return errors.Wrapf(err, "load %v", envFile)
			}

			apiSecret := envApiSecret()
			expireAt, createAt, token, err := createToken(apiSecret)
			if err != nil {
				return errors.Wrapf(err, "build token")
			}

			ohttp.WriteData(ctx, w, r, &struct {
				Token    string `json:"token"`
				CreateAt string `json:"createAt"`
				ExpireAt string `json:"expireAt"`
				// Allow user to directly use Bearer token.
				Bearer string `json:"bearer"`
			}{
				Token: token, CreateAt: createAt.Format(time.RFC3339), ExpireAt: expireAt.Format(time.RFC3339),
				Bearer: apiSecret,
			})
			logger.Tf(ctx, "init password ok, create=%v, expire=%v, password=%vB", createAt, expireAt, len(password))
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})
}

func handleMgmtCheck(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/mgmt/check"
	logger.Tf(ctx, "Handle %v", ep)
	handler.HandleFunc(ep, func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			// Check whether redis is ok.
			if r0, err := rdb.HGet(ctx, SRS_AUTH_SECRET, "pubSecret").Result(); err != nil && err != redis.Nil {
				return errors.Wrapf(err, "hget %v pubSecret", SRS_AUTH_SECRET)
			} else if r1, err := rdb.HLen(ctx, SRS_FIRST_BOOT).Result(); err != nil && err != redis.Nil {
				return errors.Wrapf(err, "get %v", SRS_FIRST_BOOT)
			} else if r2, err := rdb.HLen(ctx, SRS_TENCENT_LH).Result(); err != nil && err != redis.Nil {
				return errors.Wrapf(err, "get %v", SRS_TENCENT_LH)
			} else if r0 == "" || r1 <= 0 || r2 <= 0 {
				return errors.New("Redis is not  ready")
			} else {
				logger.Tf(ctx, "system check ok, r0=%v, r1=%v, r2=%v", r0, r1, r2)
			}

			ohttp.WriteData(ctx, w, r, &struct {
				Upgrading bool `json:"upgrading"`
			}{
				Upgrading: false,
			})
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})
}

func handleMgmtEnvs(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/mgmt/envs"
	logger.Tf(ctx, "Handle %v", ep)
	handler.HandleFunc(ep, func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			var locale string
			if err := ParseBody(ctx, r.Body, &struct {
				Locale *string `json:"locale"`
			}{
				Locale: &locale,
			}); err != nil {
				return errors.Wrapf(err, "parse body")
			}

			// Filter the locale.
			if locale != "en" && locale != "zh" {
				locale = "un"
			}

			if err := rdb.Set(ctx, SRS_LOCALE, locale, 0).Err(); err != nil && err != redis.Nil {
				return errors.Wrapf(err, "set %v %v", SRS_LOCALE, locale)
			}

			var forwardLimit int
			if envForwardLimit() != "" {
				if iv, err := strconv.Atoi(envForwardLimit()); err != nil {
					return errors.Wrapf(err, "parse env forward limit %v", envForwardLimit())
				} else {
					forwardLimit = iv
				}
			}

			var vLiveLimit int
			if envVLiveLimit() != "" {
				if iv, err := strconv.Atoi(envVLiveLimit()); err != nil {
					return errors.Wrapf(err, "parse env virtual live limit %v", envVLiveLimit())
				} else {
					vLiveLimit = iv
				}
			}

			var cameraLimit int
			if envCameraLimit() != "" {
				if iv, err := strconv.Atoi(envCameraLimit()); err != nil {
					return errors.Wrapf(err, "parse env camera limit %v", envCameraLimit())
				} else {
					cameraLimit = iv
				}
			}

			platformDocker := envPlatformDocker() != "off"
			candidate := envCandidate() != ""
			ohttp.WriteData(ctx, w, r, &struct {
				// Whether mgmt run in docker.
				MgmtDocker bool `json:"mgmtDocker"`
				// Whether platform run in docker.
				PlatformDocker bool `json:"platformDocker"`
				// Whether set the env CANDIDATE for WebRTC.
				Candidate bool `json:"candidate"`
				// The exposed RTMP port.
				RTMPPort string `json:"rtmpPort"`
				// The exposed HTTP port.
				HTTPPort string `json:"httpPort"`
				// The exposed SRT port.
				SRTPort string `json:"srtPort"`
				// The exposed RTC port.
				RTCPort string `json:"rtcPort"`
				// The limit of the number of forwarding streams.
				ForwardLimit int `json:"forwardLimit"`
				// The limit of the number of vLive streams.
				VLiveLimit int `json:"vLiveLimit"`
				// The limit of the number of IP camera streams.
				CameraLimit int `json:"cameraLimit"`
				// The default locale from the REACT_APP_LOCALE env, for the UI to seed
				// the initial language on first visit. Any value works because all
				// locales are bundled in the single UI build.
				Locale string `json:"locale"`
			}{
				// Whether in docker.
				MgmtDocker: true,
				// Whether platform in docker.
				PlatformDocker: platformDocker,
				// The candidate IP for WebRTC.
				Candidate: candidate,
				// The export port for RTMP.
				RTMPPort: envRtmpPort(),
				// The export port for HTTP.
				HTTPPort: envHttpPort(),
				// The export port for SRT.
				SRTPort: envSrtListen(),
				// The export port for WebRTC.
				RTCPort: envRtcListen(),
				// The limit of the number of forwarding streams.
				ForwardLimit: forwardLimit,
				// The limit of the number of vLive streams.
				VLiveLimit: vLiveLimit,
				// The limit of the number of IP camera streams.
				CameraLimit: cameraLimit,
				// The default locale for the UI.
				Locale: envReactAppLocale(),
			})

			logger.Tf(ctx, "mgmt envs ok, locale=%v, platformDocker=%v, candidate=%v, rtmpPort=%v, httpPort=%v, srtPort=%v, rtcPort=%v, forwardLimit=%v, vLiveLimit=%v, cameraLimit=%v",
				locale, platformDocker, candidate, envRtmpPort(), envHttpPort(),
				envSrtListen(), envRtcListen(), forwardLimit, vLiveLimit, cameraLimit,
			)
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})
}

func handleMgmtToken(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/mgmt/token"
	logger.Tf(ctx, "Handle %v", ep)
	handler.Handle(ep, middlewareAuthTokenInBody(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			expireAt, createAt, token, err := createToken(envApiSecret())
			if err != nil {
				return errors.Wrapf(err, "build token")
			}

			ohttp.WriteData(ctx, w, r, &struct {
				Token    string `json:"token"`
				CreateAt string `json:"createAt"`
				ExpireAt string `json:"expireAt"`
			}{
				Token: token, CreateAt: createAt.Format(time.RFC3339), ExpireAt: expireAt.Format(time.RFC3339),
			})
			logger.Tf(ctx, "login by token ok, create=%v, expire=%v, token=%vB", createAt, expireAt, len(token))
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})))
}

func handleMgmtLogin(ctx context.Context, handler *http.ServeMux) {
	var loginLock sync.Mutex
	ep := "/terraform/v1/mgmt/login"
	logger.Tf(ctx, "Handle %v", ep)
	handler.HandleFunc(ep, func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			if !loginLock.TryLock() {
				return errors.New("login is running, try later")
			}
			defer loginLock.Unlock()

			if envMgmtPassword() == "" {
				return errors.New("not init")
			}

			b, err := ioutil.ReadAll(r.Body)
			if err != nil {
				return errors.Wrapf(err, "read body")
			}

			var password string
			if err := json.Unmarshal(b, &struct {
				Password *string `json:"password"`
			}{
				Password: &password,
			}); err != nil {
				return errors.Wrapf(err, "json unmarshal %v", string(b))
			}

			if password == "" {
				return errors.New("no password")
			}

			if password != envMgmtPassword() {
				wait := time.Duration(10) * time.Second
				logger.Wf(ctx, "Invalid password, wait for %v", wait)

				select {
				case <-time.After(wait):
				case <-ctx.Done():
				}

				return errors.Errorf("invalid password, wait %v", wait)
			}

			apiSecret := envApiSecret()
			expireAt, createAt, token, err := createToken(apiSecret)
			if err != nil {
				return errors.Wrapf(err, "build token")
			}

			ohttp.WriteData(ctx, w, r, &struct {
				Token    string `json:"token"`
				CreateAt string `json:"createAt"`
				ExpireAt string `json:"expireAt"`
				// Allow user to directly use Bearer token.
				Bearer string `json:"bearer"`
			}{
				Token: token, CreateAt: createAt.Format(time.RFC3339), ExpireAt: expireAt.Format(time.RFC3339),
				Bearer: apiSecret,
			})
			logger.Tf(ctx, "login by password ok, create=%v, expire=%v, token=%vB", createAt, expireAt, len(token))
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})
}

func handleMgmtContactQuery(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/mgmt/contact/query"
	logger.Tf(ctx, "Handle %v", ep)
	handler.Handle(ep, middlewareAuthTokenInBody(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			// Return both locales; the frontend merges them so that the english
			// file can be a partial translation overlaying the main file.
			type contactFile struct {
				Exists  bool   `json:"exists"`
				Content string `json:"content"`
			}
			readContact := func(name string) contactFile {
				var cf contactFile
				b, err := os.ReadFile(path.Join(conf.Pwd, "containers/data", name))
				cf.Exists = err == nil
				if err != nil && !os.IsNotExist(err) {
					logger.Wf(ctx, "contact ignore read %v err %+v", name, err)
				}
				cf.Content = string(b)
				return cf
			}

			ohttp.WriteData(ctx, w, r, &struct {
				Zh contactFile `json:"zh"`
				En contactFile `json:"en"`
			}{
				Zh: readContact("contact.md"),
				En: readContact("contact.en.md"),
			})
			logger.Tf(ctx, "contact query ok")
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})))
}

func handleMgmtStatus(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/mgmt/status"
	logger.Tf(ctx, "Handle %v", ep)
	handler.Handle(ep, middlewareAuthTokenInBody(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			upgrading, err := rdb.HGet(ctx, SRS_UPGRADING, "upgrading").Result()
			if err != nil && err != redis.Nil {
				return errors.Wrapf(err, "hget %v upgrading", SRS_UPGRADING)
			}

			ohttp.WriteData(ctx, w, r, &struct {
				Version   string   `json:"version"`
				Releases  Versions `json:"releases"`
				Upgrading bool     `json:"upgrading"`
				Strategy  string   `json:"strategy"`
			}{
				Version:   conf.Versions.Version,
				Releases:  conf.Versions,
				Upgrading: upgrading == "1",
				Strategy:  "manual",
			})
			logger.Tf(ctx, "status ok, versions=%v, upgrading=%v", conf.Versions.String(), upgrading)
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})))
}

// singleflightGroup merges concurrent calls for the same key into one, so a burst of
// requests does not hammer the external API. The fn runs once and its result and error
// are shared by all waiters.
type singleflightGroup struct {
	lock  sync.Mutex
	calls map[string]*singleflightCall
}

type singleflightCall struct {
	done chan struct{}
	res  map[string]interface{}
	err  error
}

func (v *singleflightGroup) Do(key string, fn func() (map[string]interface{}, error)) (map[string]interface{}, error) {
	v.lock.Lock()
	if v.calls == nil {
		v.calls = make(map[string]*singleflightCall)
	}
	if c, ok := v.calls[key]; ok {
		v.lock.Unlock()
		<-c.done
		return c.res, c.err
	}

	c := &singleflightCall{done: make(chan struct{})}
	v.calls[key] = c
	v.lock.Unlock()

	c.res, c.err = fn()
	close(c.done)

	v.lock.Lock()
	delete(v.calls, key)
	v.lock.Unlock()
	return c.res, c.err
}

// bilibiliSingleFlight merges concurrent /terraform/v1/mgmt/bilibili requests for the
// same bvid, see handleMgmtBilibili.
var bilibiliSingleFlight singleflightGroup

// bilibiliLimiter caps the concurrent outbound requests to bilibili to one. The UI fires
// one request per tutorial bvid on each page load (see TutorialsButton.js), so a burst of
// N different bvids would all hit bilibili at once and trigger its risk control (HTTP 412).
// Serializing them, together with the per-bvid cache, keeps the request count minimal.
var bilibiliLimiter = make(chan struct{}, 1)

// saveBilibiliCache stores the fetch result or failure to the redis cache, so a negative
// result is also cached and does not trigger a new request on every query.
func saveBilibiliCache(ctx context.Context, bvid, update string, res map[string]interface{}, errMsg string) {
	obj := struct {
		Update string                 `json:"update"`
		Res    map[string]interface{} `json:"res"`
		Err    string                 `json:"err"`
	}{Update: update, Res: res, Err: errMsg}
	if b, err := json.Marshal(obj); err != nil {
		logger.Wf(ctx, "bilibili marshal cache %v, err=%v", obj, err)
	} else if err = rdb.HSet(ctx, SRS_CACHE_BILIBILI, bvid, string(b)).Err(); err != nil && err != redis.Nil {
		logger.Wf(ctx, "bilibili save cache bvid=%v, err=%v", bvid, err)
	}
}

// queryBilibili returns the metadata of a bilibili video (title, desc, stat, etc.) with
// a layered cache: a per-bvid redis cache (24h success, 5min failure backoff), singleflight
// merging concurrent same-bvid calls, and a limiter serializing the outbound requests. A
// bilibili-side failure is cached too, so a rate limit or transient issue recovers soon.
func queryBilibili(ctx context.Context, bvid string) (map[string]interface{}, error) {
	// The cache for the bilibili video metadata. The err field records a failure
	// of the last request, so negative results (e.g. HTTP 412/429 or an HTML captcha
	// page from bilibili risk control) are also cached, instead of triggering a
	// new request on every query and being rate limited repeatedly.
	bilibiliObj := struct {
		Update string                 `json:"update"`
		Res    map[string]interface{} `json:"res"`
		Err    string                 `json:"err"`
	}{}
	if bilibili, err := rdb.HGet(ctx, SRS_CACHE_BILIBILI, bvid).Result(); err != nil && err != redis.Nil {
		return nil, errors.Wrapf(err, "hget %v %v", SRS_CACHE_BILIBILI, bvid)
	} else if bilibili != "" {
		if err := json.Unmarshal([]byte(bilibili), &bilibiliObj); err != nil {
			return nil, errors.Wrapf(err, "json unmarshal %v", bilibili)
		}
	}

	// Whether the cache is still fresh. A failure (with err) uses a short TTL, so
	// a rate limit or transient issue recovers soon; a success is cached for a day
	// (5 minutes in development). Note that a negative result (err or res=null) is
	// also honored until it expires, previously a res=null triggered a refetch on
	// every query and hammered bilibili.
	cacheExpired := true
	if bilibiliObj.Update != "" {
		duration := time.Duration(24*3600) * time.Second
		if envNodeEnv() == "development" {
			duration = time.Duration(300) * time.Second
		}
		if bilibiliObj.Err != "" {
			duration = time.Duration(5*60) * time.Second
		}

		if updateAt, err := time.Parse(time.RFC3339, bilibiliObj.Update); err != nil {
			cacheExpired = true
		} else if !updateAt.Add(duration).Before(time.Now()) {
			cacheExpired = false
		}
	}

	// Serve the cached result or the cached failure, without hitting bilibili.
	if !cacheExpired {
		if bilibiliObj.Err != "" {
			return nil, errors.New(bilibiliObj.Err)
		}
		logger.Tf(ctx, "bilibili cache hit bvid=%v, update=%v", bvid, bilibiliObj.Update)
		return bilibiliObj.Res, nil
	}

	// Merge concurrent requests for the same bvid, so a burst of queries only
	// hits bilibili once.
	bilibiliRes, err := bilibiliSingleFlight.Do(bvid, func() (map[string]interface{}, error) {
		update := time.Now().Format(time.RFC3339)
		bilibiliURL := fmt.Sprintf("https://api.bilibili.com/x/web-interface/view?bvid=%v", bvid)

		req, err := http.NewRequest("GET", bilibiliURL, nil)
		if err != nil {
			r0 := errors.Wrapf(err, "bilibili create request %v", bilibiliURL)
			saveBilibiliCache(ctx, bvid, update, nil, r0.Error())
			return nil, r0
		}
		// Do not spoof a browser User-Agent: Bilibili may reject Chrome-like
		// API requests with HTTP 412 risk-control HTML. The Go client default UA
		// currently returns normal JSON, and Accept asks for the API response.
		req.Header.Set("Referer", "https://www.bilibili.com")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")

		client := &http.Client{Timeout: 10 * time.Second}
		// Serialize the outbound requests: the UI fires one query per tutorial
		// bvid on page load, and a burst of N different bvids hitting bilibili
		// simultaneously would trigger its risk control (HTTP 412).
		bilibiliLimiter <- struct{}{}
		res, err := client.Do(req)
		<-bilibiliLimiter
		if err != nil {
			r0 := errors.Wrapf(err, "bilibili get %v", bilibiliURL)
			saveBilibiliCache(ctx, bvid, update, nil, r0.Error())
			return nil, r0
		}
		defer res.Body.Close()

		// bilibili risk control may respond with an HTML page (e.g. HTTP 412/429
		// with an "enable JavaScript" captcha page) instead of a normal 200,
		// check the status before parsing. Read the body so the actual reason
		// (JSON error or the captcha page) is visible in the error.
		if res.StatusCode != http.StatusOK {
			body, err := ioutil.ReadAll(res.Body)
			if err != nil {
				r0 := errors.Wrapf(err, "bilibili response status %v, read body, url=%v", res.StatusCode, bilibiliURL)
				saveBilibiliCache(ctx, bvid, update, nil, r0.Error())
				return nil, r0
			}
			b := string(body)
			if len(b) > 500 {
				b = b[:500]
			}
			r0 := errors.Errorf("bilibili response status %v, body=%v, url=%v", res.StatusCode, b, bilibiliURL)
			saveBilibiliCache(ctx, bvid, update, nil, r0.Error())
			return nil, r0
		}

		b, err := ioutil.ReadAll(res.Body)
		if err != nil {
			r0 := errors.Wrapf(err, "bilibili read %v", bilibiliURL)
			saveBilibiliCache(ctx, bvid, update, nil, r0.Error())
			return nil, r0
		}

		// Parse the bilibili view API, the data is the video metadata. A valid
		// response may still carry a non-zero code (e.g. -412 blocked by risk
		// control, or -404 not found), treat it as a cached failure as well.
		resObj := struct {
			Code    int                     `json:"code"`
			Message string                  `json:"message"`
			TTL     int                     `json:"ttl"`
			Data    *map[string]interface{} `json:"data"`
		}{}
		if err := json.Unmarshal(b, &resObj); err != nil {
			r0 := errors.Errorf("bilibili invalid json response, url=%v, body=%v", bilibiliURL, string(b))
			saveBilibiliCache(ctx, bvid, update, nil, r0.Error())
			return nil, r0
		}
		if resObj.Code != 0 || resObj.Data == nil {
			r0 := errors.Errorf("bilibili error code=%v, message=%v, url=%v", resObj.Code, resObj.Message, bilibiliURL)
			saveBilibiliCache(ctx, bvid, update, nil, r0.Error())
			return nil, r0
		}

		saveBilibiliCache(ctx, bvid, update, *resObj.Data, "")
		return *resObj.Data, nil
	})
	if err != nil {
		return nil, err
	}
	return bilibiliRes, nil
}

func handleMgmtBilibili(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/mgmt/bilibili"
	logger.Tf(ctx, "Handle %v", ep)
	handler.Handle(ep, middlewareAuthTokenInBody(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			var bvid string
			if err := ParseBody(ctx, r.Body, &struct {
				BVID *string `json:"bvid"`
			}{
				BVID: &bvid,
			}); err != nil {
				return errors.Wrapf(err, "parse body")
			}

			if bvid == "" {
				return errors.New("no bvid")
			}

			res, err := queryBilibili(ctx, bvid)
			if err != nil {
				return err
			}

			ohttp.WriteData(ctx, w, r, res)
			logger.Tf(ctx, "bilibili fetch ok bvid=%v", bvid)
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})))
}

// TutorialEntry is one entry of the tutorial manifest served by /terraform/v1/mgmt/tutorials.
// The manifest lives at /data/tutorials.json (seeded from the image default on the first
// boot), so the deployer can add or adjust the list without rebuilding or restarting.
type TutorialEntry struct {
	ID     string   `json:"id"`
	Source string   `json:"source"` // bilibili | medium | youtube | ...
	Author string   `json:"author"`
	Langs  []string `json:"langs,omitempty"` // optional, e.g. ["zh"]; empty means all languages
	Title  string   `json:"title,omitempty"`
	Desc   string   `json:"desc,omitempty"`
	Link   string   `json:"link,omitempty"`
	Media  string   `json:"media,omitempty"`
	View   int64    `json:"view,omitempty"`
	Like   int64    `json:"like,omitempty"`
	Share  int64    `json:"share,omitempty"`
}

// loadTutorialsManifest loads the tutorial manifest, seeding the default to /data on the
// first boot so the deployer has an editable copy. If /data is not writable or missing, it
// falls back to the image default so the endpoint always works.
func loadTutorialsManifest(ctx context.Context) (map[string][]*TutorialEntry, error) {
	userFile := path.Join(conf.Pwd, "containers/data/tutorials.json")
	defaultFile := path.Join(conf.Pwd, "containers/conf/tutorials.json")

	var content []byte
	if b, err := ioutil.ReadFile(userFile); err == nil {
		content = b
	} else if os.IsNotExist(err) {
		// Seed the default manifest to /data for the deployer to edit. If /data is not
		// writable, still serve the default.
		if def, err := ioutil.ReadFile(defaultFile); err != nil {
			return nil, errors.Wrapf(err, "read default tutorials %v", defaultFile)
		} else {
			content = def
			if err := os.WriteFile(userFile, def, 0644); err != nil {
				logger.Wf(ctx, "seed tutorials to %v failed, err=%v", userFile, err)
			} else {
				logger.Tf(ctx, "seeded default tutorials to %v", userFile)
			}
		}
	} else {
		return nil, errors.Wrapf(err, "read tutorials %v", userFile)
	}

	var manifest map[string][]*TutorialEntry
	if err := json.Unmarshal(content, &manifest); err != nil {
		return nil, errors.Wrapf(err, "parse tutorials %v", userFile)
	}
	return manifest, nil
}

func resolveTutorialEntry(ctx context.Context, entry *TutorialEntry, query func(context.Context, string) (map[string]interface{}, error)) {
	if entry.Source == "bilibili" {
		entry.Link = fmt.Sprintf("https://www.bilibili.com/video/%v", entry.ID)
		entry.Media = "Bilibili"
		if res, err := query(ctx, entry.ID); err != nil {
			logger.Wf(ctx, "tutorial bilibili %v, err=%v", entry.ID, err)
		} else {
			if title, ok := res["title"].(string); ok {
				entry.Title = title
			}
			if desc, ok := res["desc"].(string); ok {
				entry.Desc = desc
			}
			if stat, ok := res["stat"].(map[string]interface{}); ok {
				if view, ok := stat["view"].(float64); ok {
					entry.View = int64(view)
				}
				if like, ok := stat["like"].(float64); ok {
					entry.Like = int64(like)
				}
				if share, ok := stat["share"].(float64); ok {
					entry.Share = int64(share)
				}
			}
		}
		if entry.Title == "" {
			entry.Title = "前往观看"
		}
	} else if entry.Media == "" && entry.Link != "" {
		// Derive the media name for static entries (youtu.be is a YouTube
		// video, anything else is treated as a blog post).
		if strings.Contains(entry.Link, "youtu.be") {
			entry.Media = "YouTube"
		} else {
			entry.Media = "Medium"
		}
	}
}

func handleMgmtTutorials(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/mgmt/tutorials"
	logger.Tf(ctx, "Handle %v", ep)
	handler.Handle(ep, middlewareAuthTokenInBody(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			manifest, err := loadTutorialsManifest(ctx)
			if err != nil {
				return errors.Wrapf(err, "load tutorials manifest")
			}

			// Resolve the bilibili entries server-side (cached), so the UI does not fire
			// one request per bvid. A bilibili failure falls back to the static title/link
			// embedded in the manifest if any, so the card still renders.
			for _, entries := range manifest {
				for _, entry := range entries {
					resolveTutorialEntry(ctx, entry, queryBilibili)
				}

				// Sort by view descending, so the most popular tutorial comes first;
				// entries without a view (view=0) keep their manifest order.
				sort.SliceStable(entries, func(i, j int) bool {
					return entries[i].View > entries[j].View
				})
			}

			ohttp.WriteData(ctx, w, r, &struct {
				Tutorials map[string][]*TutorialEntry `json:"tutorials"`
			}{manifest})
			logger.Tf(ctx, "query tutorials ok, contexts=%v", len(manifest))
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})))
}

func handleMgmtOpenAIQuery(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/mgmt/openai/query"
	logger.Tf(ctx, "Handle %v", ep)
	handler.Handle(ep, middlewareAuthTokenInBody(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			aiSecretKey, err := rdb.HGet(ctx, SRS_SYS_OPENAI, "key").Result()
			if err != nil && err != redis.Nil {
				return errors.Wrapf(err, "hget %v key", SRS_SYS_OPENAI)
			}

			aiBaseURL, err := rdb.HGet(ctx, SRS_SYS_OPENAI, "url").Result()
			if err != nil && err != redis.Nil {
				return errors.Wrapf(err, "hget %v url", SRS_SYS_OPENAI)
			}

			aiOrganization, err := rdb.HGet(ctx, SRS_SYS_OPENAI, "org").Result()
			if err != nil && err != redis.Nil {
				return errors.Wrapf(err, "hget %v org", SRS_SYS_OPENAI)
			}

			ohttp.WriteData(ctx, w, r, &struct {
				// The AI secret key.
				AISecretKey string `json:"aiSecretKey"`
				// The AI base url.
				AIBaseURL string `json:"aiBaseURL"`
				// The AI organization.
				AIOrganization string `json:"aiOrganization"`
			}{
				AISecretKey: aiSecretKey, AIBaseURL: aiBaseURL, AIOrganization: aiOrganization,
			})

			logger.Tf(ctx, "settings: query openai ok")
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})))
}

func handleMgmtOpenAIUpdate(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/mgmt/openai/update"
	logger.Tf(ctx, "Handle %v", ep)
	handler.Handle(ep, middlewareAuthTokenInBody(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			var aiSecretKey, aiBaseURL, aiOrganization string
			if err := ParseBody(ctx, r.Body, &struct {
				AISecretKey    *string `json:"aiSecretKey"`
				AIBaseURL      *string `json:"aiBaseURL"`
				AIOrganization *string `json:"aiOrganization"`
			}{
				AISecretKey: &aiSecretKey, AIBaseURL: &aiBaseURL,
				AIOrganization: &aiOrganization,
			}); err != nil {
				return errors.Wrapf(err, "parse body")
			}

			if aiSecretKey == "" {
				return errors.New("no aiSecretKey")
			}
			if aiBaseURL == "" {
				return errors.New("no aiBaseURL")
			}

			if err := rdb.HSet(ctx, SRS_SYS_OPENAI, "key", aiSecretKey).Err(); err != nil && err != redis.Nil {
				return errors.Wrapf(err, "hset %v key %v", SRS_SYS_OPENAI, aiSecretKey)
			}
			if err := rdb.HSet(ctx, SRS_SYS_OPENAI, "url", aiBaseURL).Err(); err != nil && err != redis.Nil {
				return errors.Wrapf(err, "hset %v url %v", SRS_SYS_OPENAI, aiBaseURL)
			}
			if err := rdb.HSet(ctx, SRS_SYS_OPENAI, "org", aiOrganization).Err(); err != nil && err != redis.Nil {
				return errors.Wrapf(err, "hset %v org %v", SRS_SYS_OPENAI, aiOrganization)
			}

			ohttp.WriteData(ctx, w, r, nil)
			logger.Tf(ctx, "limits: Update ok, key=%vB, url=%v, org=%v", len(aiSecretKey), aiBaseURL, aiOrganization)
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})))
}

func handleMgmtLimitsQuery(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/mgmt/limits/query"
	logger.Tf(ctx, "Handle %v", ep)
	handler.Handle(ep, middlewareAuthTokenInBody(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			vLiveLimits, err := rdb.HGet(ctx, SRS_SYS_LIMITS, "vlive").Int64()
			if err != nil && err != redis.Nil {
				return errors.Wrapf(err, "hget %v vlive", SRS_SYS_LIMITS)
			} else if vLiveLimits == 0 {
				vLiveLimits = SrsSysLimitsVLive
			}

			ipCameraLimits, err := rdb.HGet(ctx, SRS_SYS_LIMITS, "camera").Int64()
			if err != nil && err != redis.Nil {
				return errors.Wrapf(err, "hget %v camera", SRS_SYS_LIMITS)
			} else if ipCameraLimits == 0 {
				ipCameraLimits = SrsSysLimitsCamera
			}

			ohttp.WriteData(ctx, w, r, &struct {
				// The limits for virtual live streaming.
				VLive int64 `json:"vlive"`
				// The limits for IP camera streaming.
				IPCamera int64 `json:"camera"`
			}{
				VLive: vLiveLimits, IPCamera: ipCameraLimits,
			})

			logger.Tf(ctx, "limits: query ok")
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})))
}

func handleMgmtLimitsUpdate(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/mgmt/limits/update"
	logger.Tf(ctx, "Handle %v", ep)
	handler.Handle(ep, middlewareAuthTokenInBody(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			var vlive, camera int64
			if err := ParseBody(ctx, r.Body, &struct {
				VLive    *int64 `json:"vlive"`
				IPCamera *int64 `json:"camera"`
			}{
				VLive: &vlive, IPCamera: &camera,
			}); err != nil {
				return errors.Wrapf(err, "parse body")
			}

			if vlive <= 0 {
				return errors.Errorf("invalid vlive %v", vlive)
			}
			if camera <= 0 {
				return errors.Errorf("invalid vlive %v", vlive)
			}

			if err := rdb.HSet(ctx, SRS_SYS_LIMITS, "vlive", vlive).Err(); err != nil && err != redis.Nil {
				return errors.Wrapf(err, "hset %v vlive %v", SRS_SYS_LIMITS, vlive)
			}
			if err := rdb.HSet(ctx, SRS_SYS_LIMITS, "camera", camera).Err(); err != nil && err != redis.Nil {
				return errors.Wrapf(err, "hset %v camera %v", SRS_SYS_LIMITS, camera)
			}

			ohttp.WriteData(ctx, w, r, nil)
			logger.Tf(ctx, "limits: Update ok, vlive=%v, camera=%v", vlive, camera)
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})))
}

// Note that this API is not verified by token.
func handleMgmtSecretUpdate(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/mgmt/secret/update"
	logger.Tf(ctx, "Handle %v", ep)
	handler.Handle(ep, middlewareAuthTokenInBody(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			// Rotating is a deliberate security action: the old token stops working immediately, so
			// the caller must already be authenticated with the current one.
			token := newApiSecret()
			update := time.Now().Format(time.RFC3339)
			if err := rdb.HSet(ctx, SRS_PLATFORM_SECRET, "token", token).Err(); err != nil {
				return errors.Wrapf(err, "hset %v token", SRS_PLATFORM_SECRET)
			}
			if err := rdb.HSet(ctx, SRS_PLATFORM_SECRET, "update", update).Err(); err != nil {
				return errors.Wrapf(err, "hset %v update", SRS_PLATFORM_SECRET)
			}
			// Authenticate reads envApiSecret() on every request, so the new value must be live
			// before the response returns; otherwise the UI would be locked out immediately.
			if err := os.Setenv("SRS_PLATFORM_SECRET", token); err != nil {
				return errors.Wrapf(err, "setenv secret")
			}
			ohttp.WriteData(ctx, w, r, token)
			logger.Tf(ctx, "rotate api secret ok, token=%vB at=%v", len(token), update)
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})))
}

func handleMgmtDiagToken(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/mgmt/diag/token"
	logger.Tf(ctx, "Handle %v", ep)
	handler.Handle(ep, middlewareAuthTokenInBody(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			var ttlMinutes int
			var note string
			if err := ParseBody(ctx, r.Body, &struct {
				TTLMinutes *int    `json:"ttlMinutes"`
				Note       *string `json:"note"`
			}{
				TTLMinutes: &ttlMinutes,
				Note:       &note,
			}); err != nil {
				return errors.Wrapf(err, "parse body")
			}

			token, rec, err := createDiagToken(ctx, ttlMinutes, note)
			if err != nil {
				return errors.Wrapf(err, "create diag token")
			}
			ohttp.WriteData(ctx, w, r, &struct {
				Token     string `json:"token"`
				ID        string `json:"id"`
				ExpiresAt string `json:"expiresAt"`
				Note      string `json:"note,omitempty"`
			}{token, rec.ID, rec.ExpiresAt, rec.Note})
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})))
}

func handleMgmtDiagTokenList(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/mgmt/diag/token/list"
	logger.Tf(ctx, "Handle %v", ep)
	handler.Handle(ep, middlewareAuthTokenInBody(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			tokens, err := listDiagTokens(ctx)
			if err != nil {
				return errors.Wrapf(err, "list diag tokens")
			}
			ohttp.WriteData(ctx, w, r, &struct {
				Tokens []*DiagTokenRecord `json:"tokens"`
				Uses   []*DiagTokenUse    `json:"uses"`
			}{tokens, listDiagTokenUses(ctx)})
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})))
}

func handleMgmtDiagTokenRevoke(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/mgmt/diag/token/revoke"
	logger.Tf(ctx, "Handle %v", ep)
	handler.Handle(ep, middlewareAuthTokenInBody(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			var id string
			var all bool
			if err := ParseBody(ctx, r.Body, &struct {
				ID  *string `json:"id"`
				All *bool   `json:"all"`
			}{
				ID:  &id,
				All: &all,
			}); err != nil {
				return errors.Wrapf(err, "parse body")
			}
			if id == "" && !all {
				return errors.New("id or all is required")
			}
			removed, err := revokeDiagTokens(ctx, id, all)
			if err != nil {
				return errors.Wrapf(err, "revoke diag tokens")
			}
			ohttp.WriteData(ctx, w, r, &struct {
				Removed int64 `json:"removed"`
			}{removed})
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})))
}

func handleMgmtBeianQuery(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/mgmt/beian/query"
	logger.Tf(ctx, "Handle %v", ep)
	handler.HandleFunc(ep, func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			r0, err := rdb.HGetAll(ctx, SRS_BEIAN).Result()
			if err != nil && err != redis.Nil {
				return errors.Wrapf(err, "hgetall %v", SRS_BEIAN)
			}

			ohttp.WriteData(ctx, w, r, r0)
			logger.Tf(ctx, "beian: query ok")
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})
}

func handleMgmtSecretQuery(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/mgmt/secret/query"
	logger.Tf(ctx, "Handle %v", ep)
	handler.Handle(ep, middlewareAuthTokenInBody(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			apiSecret := envApiSecret()
			ohttp.WriteData(ctx, w, r, apiSecret)
			logger.Tf(ctx, "query apiSecret ok, versions=%v", conf.Versions.String())
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})))
}

func handleMgmtBeianUpdate(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/mgmt/beian/update"
	logger.Tf(ctx, "Handle %v", ep)
	handler.Handle(ep, middlewareAuthTokenInBody(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			var beian, text string
			if err := ParseBody(ctx, r.Body, &struct {
				Beian *string `json:"beian"`
				Text  *string `json:"text"`
			}{
				Beian: &beian, Text: &text,
			}); err != nil {
				return errors.Wrapf(err, "parse body")
			}

			if beian == "" {
				return errors.New("no beian")
			}
			if text == "" {
				return errors.New("no text")
			}

			if err := rdb.HSet(ctx, SRS_BEIAN, beian, text).Err(); err != nil && err != redis.Nil {
				return errors.Wrapf(err, "hset %v %v %v", SRS_BEIAN, beian, text)
			}

			ohttp.WriteData(ctx, w, r, nil)
			logger.Tf(ctx, "beian: update ok, beian=%v, text=%v", beian, text)
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})))
}

func handleMgmtNginxHlsUpdate(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/mgmt/hphls/update"
	logger.Tf(ctx, "Handle %v", ep)
	handler.Handle(ep, middlewareAuthTokenInBody(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			var noHlsCtx bool
			if err := ParseBody(ctx, r.Body, &struct {
				NoHlsCtx *bool `json:"noHlsCtx"`
			}{
				NoHlsCtx: &noHlsCtx,
			}); err != nil {
				return errors.Wrapf(err, "parse body")
			}

			noHlsCtxValue := fmt.Sprintf("%v", noHlsCtx)
			if err := rdb.HSet(ctx, SRS_HP_HLS, "noHlsCtx", noHlsCtxValue).Err(); err != nil && err != redis.Nil {
				return errors.Wrapf(err, "hset %v noHlsCtx %v", SRS_HP_HLS, noHlsCtxValue)
			}

			if err := srsGenerateConfig(ctx); err != nil {
				return errors.Wrapf(err, "generate SRS config")
			}

			ohttp.WriteData(ctx, w, r, nil)
			logger.Tf(ctx, "nginx hls update ok, enabled=%v", noHlsCtx)
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})))
}

func handleMgmtNginxHlsQuery(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/mgmt/hphls/query"
	logger.Tf(ctx, "Handle %v", ep)
	handler.Handle(ep, middlewareAuthTokenInBody(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			var enabled bool
			if v, err := rdb.HGet(ctx, SRS_HP_HLS, "noHlsCtx").Result(); err != nil && err != redis.Nil {
				return errors.Wrapf(err, "hget %v %v", SRS_HP_HLS, "noHlsCtx")
			} else {
				enabled = v == "true"
			}

			ohttp.WriteData(ctx, w, r, &struct {
				NoHlsCtx bool `json:"noHlsCtx"`
			}{
				NoHlsCtx: enabled,
			})
			logger.Tf(ctx, "nginx hls query ok, enabled=%v", enabled)
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})))
}

func handleMgmtHlsLowLatencyUpdate(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/mgmt/hlsll/update"
	logger.Tf(ctx, "Handle %v", ep)
	handler.Handle(ep, middlewareAuthTokenInBody(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			var hlsLowLatency bool
			if err := ParseBody(ctx, r.Body, &struct {
				HlsLowLatency *bool `json:"hlsLowLatency"`
			}{
				HlsLowLatency: &hlsLowLatency,
			}); err != nil {
				return errors.Wrapf(err, "parse body")
			}

			hlsLowLatencyValue := fmt.Sprintf("%v", hlsLowLatency)
			if err := rdb.HSet(ctx, SRS_LL_HLS, "hlsLowLatency", hlsLowLatencyValue).Err(); err != nil && err != redis.Nil {
				return errors.Wrapf(err, "hset %v hlsLowLatency %v", SRS_LL_HLS, hlsLowLatencyValue)
			}

			if err := srsGenerateConfig(ctx); err != nil {
				return errors.Wrapf(err, "generate SRS config")
			}

			ohttp.WriteData(ctx, w, r, nil)
			logger.Tf(ctx, "hls low latency update ok, enabled=%v", hlsLowLatency)
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})))
}

func handleMgmtHlsLowLatencyQuery(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/mgmt/hlsll/query"
	logger.Tf(ctx, "Handle %v", ep)
	handler.Handle(ep, middlewareAuthTokenInBody(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			var enabled bool
			if v, err := rdb.HGet(ctx, SRS_LL_HLS, "hlsLowLatency").Result(); err != nil && err != redis.Nil {
				return errors.Wrapf(err, "hget %v %v", SRS_LL_HLS, "hlsLowLatency")
			} else {
				enabled = v == "true"
			}

			ohttp.WriteData(ctx, w, r, &struct {
				HlsLowLatency bool `json:"hlsLowLatency"`
			}{
				HlsLowLatency: enabled,
			})
			logger.Tf(ctx, "hls low latency query ok, enabled=%v", enabled)
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})))
}

// handleMgmtSrsLatencyUpdate sets the vhost latency baseline: "compat" (default, stable
// throughput) or "low" (min_latency + tcp_nodelay on). Applied by regenerating the SRS vhost
// config and reloading SRS (no restart).
func handleMgmtSrsLatencyUpdate(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/mgmt/srs/latency/update"
	logger.Tf(ctx, "Handle %v", ep)
	handler.Handle(ep, middlewareAuthTokenInBody(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			var mode string
			if err := ParseBody(ctx, r.Body, &struct {
				Mode *string `json:"mode"`
			}{
				Mode: &mode,
			}); err != nil {
				return errors.Wrapf(err, "parse body")
			}
			if mode != "compat" && mode != "low" {
				return errors.Errorf("invalid mode=%v, expect compat|low", mode)
			}

			if err := rdb.HSet(ctx, SRS_LATENCY_MODE, "mode", mode).Err(); err != nil && err != redis.Nil {
				return errors.Wrapf(err, "hset %v mode %v", SRS_LATENCY_MODE, mode)
			}
			if err := srsGenerateConfig(ctx); err != nil {
				return errors.Wrapf(err, "generate SRS config")
			}

			ohttp.WriteData(ctx, w, r, nil)
			logger.Tf(ctx, "srs latency mode update ok, mode=%v", mode)
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})))
}

func handleMgmtSrsLatencyQuery(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/mgmt/srs/latency/query"
	logger.Tf(ctx, "Handle %v", ep)
	handler.Handle(ep, middlewareAuthTokenInBody(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			mode := "compat"
			if v, err := rdb.HGet(ctx, SRS_LATENCY_MODE, "mode").Result(); err != nil && err != redis.Nil {
				return errors.Wrapf(err, "hget %v mode", SRS_LATENCY_MODE)
			} else if v == "low" {
				mode = "low"
			}

			ohttp.WriteData(ctx, w, r, &struct {
				Mode string `json:"mode"`
			}{Mode: mode})
			logger.Tf(ctx, "srs latency mode query ok, mode=%v", mode)
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})))
}

// handleMgmtSrsHlsUpdate toggles the vhost HLS master switch. HLS is a publisher-side muxer, so
// disabling it stops every stream from writing HLS segments (useful for forward-only setups).
func handleMgmtSrsHlsUpdate(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/mgmt/srs/hls/update"
	logger.Tf(ctx, "Handle %v", ep)
	handler.Handle(ep, middlewareAuthTokenInBody(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			var enabled bool
			if err := ParseBody(ctx, r.Body, &struct {
				Enabled *bool `json:"enabled"`
			}{Enabled: &enabled}); err != nil {
				return errors.Wrapf(err, "parse body")
			}

			if err := rdb.HSet(ctx, SRS_HLS_MASTER, "enabled", fmt.Sprintf("%v", enabled)).Err(); err != nil && err != redis.Nil {
				return errors.Wrapf(err, "hset %v enabled %v", SRS_HLS_MASTER, enabled)
			}
			if err := srsGenerateConfig(ctx); err != nil {
				return errors.Wrapf(err, "generate SRS config")
			}

			ohttp.WriteData(ctx, w, r, nil)
			logger.Tf(ctx, "srs hls master update ok, enabled=%v", enabled)
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})))
}

func handleMgmtSrsHlsQuery(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/mgmt/srs/hls/query"
	logger.Tf(ctx, "Handle %v", ep)
	handler.Handle(ep, middlewareAuthTokenInBody(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			enabled := true
			if v, err := rdb.HGet(ctx, SRS_HLS_MASTER, "enabled").Result(); err != nil && err != redis.Nil {
				return errors.Wrapf(err, "hget %v enabled", SRS_HLS_MASTER)
			} else if v == "false" {
				enabled = false
			}

			ohttp.WriteData(ctx, w, r, &struct {
				Enabled bool `json:"enabled"`
			}{Enabled: enabled})
			logger.Tf(ctx, "srs hls master query ok, enabled=%v", enabled)
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})))
}

func handleMgmtAutoSelfSignedCertificate(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/mgmt/auto-self-signed-certificate"
	logger.Tf(ctx, "Handle %v", ep)
	handler.Handle(ep, middlewareAuthTokenInBody(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			if err := certManager.createSelfSignCertificate(ctx); err != nil {
				return errors.Wrapf(err, "create self sign certificate")
			}

			ohttp.WriteData(ctx, w, r, nil)
			logger.Tf(ctx, "create self-signed cert ok")
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})))
}

func handleMgmtSsl(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/mgmt/ssl"
	logger.Tf(ctx, "Handle %v", ep)
	handler.Handle(ep, middlewareAuthTokenInBody(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			var key, crt string
			if err := ParseBody(ctx, r.Body, &struct {
				Key *string `json:"key"`
				Crt *string `json:"crt"`
			}{
				Key: &key, Crt: &crt,
			}); err != nil {
				return errors.Wrapf(err, "parse body")
			}

			if key = strings.TrimSpace(key); key == "" {
				return errors.New("empty key")
			}
			if crt = strings.TrimSpace(crt); crt == "" {
				return errors.New("empty crt")
			}

			if err := certManager.updateSslFiles(ctx, key+"\n", crt+"\n"); err != nil {
				return errors.Wrapf(err, "updateSslFiles key=%vB, crt=%vB", len(key), len(crt))
			}

			if err := rdb.Set(ctx, SRS_HTTPS, "ssl", 0).Err(); err != nil && err != redis.Nil {
				return errors.Wrapf(err, "set %v %v", SRS_HTTPS, "ssl")
			}

			if err := nginxGenerateConfig(ctx); err != nil {
				return errors.Wrapf(err, "nginx config and reload")
			}

			ohttp.WriteData(ctx, w, r, nil)
			logger.Tf(ctx, "nginx ssl file ok, key=%vB, crt=%vB", len(key), len(crt))
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})))
}

func handleMgmtLetsEncrypt(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/mgmt/letsencrypt"
	logger.Tf(ctx, "Handle %v", ep)
	handler.Handle(ep, middlewareAuthTokenInBody(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			var domain string
			if err := ParseBody(ctx, r.Body, &struct {
				Domain *string `json:"domain"`
			}{
				Domain: &domain,
			}); err != nil {
				return errors.Wrapf(err, "parse body")
			}

			if domain = strings.TrimSpace(domain); domain == "" {
				return errors.New("empty domain")
			}

			if err := certManager.updateLetsEncrypt(ctx, domain); err != nil {
				return errors.Wrapf(err, "updateSslFiles domain=%v", domain)
			}

			if err := rdb.Set(ctx, SRS_HTTPS, "lets", 0).Err(); err != nil && err != redis.Nil {
				return errors.Wrapf(err, "set %v %v", SRS_HTTPS, "lets")
			}
			if err := rdb.Set(ctx, SRS_HTTPS_DOMAIN, domain, 0).Err(); err != nil && err != redis.Nil {
				return errors.Wrapf(err, "set %v %v", SRS_HTTPS_DOMAIN, domain)
			}

			if err := nginxGenerateConfig(ctx); err != nil {
				return errors.Wrapf(err, "nginx config and reload")
			}

			ohttp.WriteData(ctx, w, r, nil)
			logger.Tf(ctx, "nginx letsencrypt ok, domain=%v", domain)
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})))
}

func handleMgmtCertQuery(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/mgmt/cert/query"
	logger.Tf(ctx, "Handle %v", ep)
	handler.Handle(ep, middlewareAuthTokenInBody(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			provider, err := rdb.Get(ctx, SRS_HTTPS).Result()
			if err != nil && err != redis.Nil {
				return errors.Wrapf(err, "get %v", SRS_HTTPS)
			}

			domain, err := rdb.Get(ctx, SRS_HTTPS_DOMAIN).Result()
			if err != nil && err != redis.Nil {
				return errors.Wrapf(err, "get %v", SRS_HTTPS_DOMAIN)
			}

			var key, crt string
			if provider != "" {
				key, crt, err = certManager.QueryCertificate()
				if err != nil {
					return errors.Wrapf(err, "query cert")
				}
			}

			ohttp.WriteData(ctx, w, r, &struct {
				Provider string `json:"provider"`
				Domain   string `json:"domain"`
				Key      string `json:"key"`
				Crt      string `json:"crt"`
			}{
				Provider: provider, Domain: domain, Key: key, Crt: crt,
			})
			logger.Tf(ctx, "query cert ok, provider=%v, domain=%v, key=%vB, crt=%vB",
				provider, domain, len(key), len(crt),
			)
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})))
}

func handleMgmtStreamsQuery(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/mgmt/streams/query"
	logger.Tf(ctx, "Handle %v", ep)
	handler.Handle(ep, middlewareAuthTokenInBody(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			var token string
			var vhost, app, stream string
			if err := ParseBody(ctx, r.Body, &struct {
				Token  *string `json:"token"`
				Vhost  *string `json:"vhost"`
				App    *string `json:"app"`
				Stream *string `json:"stream"`
			}{
				Token: &token, Vhost: &vhost, App: &app, Stream: &stream,
			}); err != nil {
				return errors.Wrapf(err, "parse body")
			}

			apiSecret := envApiSecret()
			if err := Authenticate(ctx, apiSecret, token, r.Header); err != nil {
				// This handler authenticates twice (middleware and here); without the same
				// diagnostic fallback, a valid read-only token would pass the middleware and then
				// be rejected as an invalid bearer token.
				if derr := verifyDiagToken(ctx, requestBearerToken(r, token), r.URL.Path, "", requestIP(r)); derr != nil {
					return errors.Wrapf(err, "authenticate")
				}
			}

			var streamObjects []*SrsStream
			if vhost == "" || app == "" || stream == "" {
				// get all streams
				streams, err := rdb.HGetAll(ctx, SRS_STREAM_ACTIVE).Result()
				if err != nil {
					return errors.Wrapf(err, "hgetall %v", SRS_STREAM_ACTIVE)
				}

				for _, value := range streams {
					var stream SrsStream
					if err := json.Unmarshal([]byte(value), &stream); err != nil {
						return errors.Wrapf(err, "unmarshal %v", value)
					}

					streamObjects = append(streamObjects, &stream)
				}
			} else {
				// get one stream
				streamObject := &SrsStream{Vhost: vhost, App: app, Stream: stream}
				streamURL := streamObject.StreamURL()
				if target, err := rdb.HGet(ctx, SRS_STREAM_ACTIVE, streamURL).Result(); err != nil && err != redis.Nil {
					return errors.Wrapf(err, "hget %v %v", SRS_STREAM_ACTIVE, streamURL)
				} else if target != "" {
					var stream SrsStream
					if err := json.Unmarshal([]byte(target), &stream); err != nil {
						return errors.Wrapf(err, "unmarshal %v", target)
					}

					streamObjects = append(streamObjects, &stream)
				}
			}

			// Recent publish/unpublish events, so the UI can show when a source dropped
			// without reading container logs.
			decodeEvents := func(key string) []map[string]string {
				var list []map[string]string
				if raw, err := rdb.LRange(ctx, key, 0, 199).Result(); err == nil {
					for _, item := range raw {
						var ev map[string]string
						if json.Unmarshal([]byte(item), &ev) == nil {
							list = append(list, ev)
						}
					}
				}
				return list
			}
			events := decodeEvents(SRS_STREAM_EVENTS)
			viewerEvents := decodeEvents(SRS_STREAM_VIEWER_EVENTS)

			// Stream uptime is derived from the same lifecycle events: SRS reports clients[].alive
			// per TCP connection, which restarts on every republish, so the console cannot use it
			// for "how long has this stream been up".
			uptime := computeStreamUptime(events)

			// Ingest rates: cumulative SRS counters sampled over a window, so "the App says 47/s
			// but Oryx only shows 37/s" becomes measurable at the boundary instead of inferred.
			ingest := queryStreamIngest(ctx)

			// The history is only returned for a single stream: the list view would multiply the
			// response by the number of streams for a chart nobody is looking at yet.
			var ingestHistory []*StreamIngestPoint
			if app != "" && stream != "" {
				ingestHistory = queryStreamIngestHistory(ctx, fmt.Sprintf("%v/%v", app, stream))
			}

			ohttp.WriteData(ctx, w, r, &struct {
				Streams       []*SrsStream         `json:"streams"`
				Events        []map[string]string  `json:"events"`
				ViewerEvents  []map[string]string  `json:"viewerEvents"`
				Uptime        []*StreamUptime      `json:"uptime"`
				Ingest        []*StreamIngest      `json:"ingest"`
				IngestHistory []*StreamIngestPoint `json:"ingestHistory,omitempty"`
			}{
				streamObjects, events, viewerEvents, uptime, ingest, ingestHistory,
			})
			logger.Tf(ctx, "query streams ok, streams=%v", len(streamObjects))
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})))
}

// See SRS error code ERROR_RTMP_CLIENT_NOT_FOUND
const ErrorRtmpClientNotFound = 2049

// fpsFlightGroup and fpsFlightCall merge concurrent fps probes of the same stream
// into one, mirroring singleflightGroup above but returning *StreamFPS.
type fpsFlightCall struct {
	done chan struct{}
	res  *StreamFPS
	err  error
}

type fpsFlightGroup struct {
	lock  sync.Mutex
	calls map[string]*fpsFlightCall
}

func (v *fpsFlightGroup) Do(key string, fn func() (*StreamFPS, error)) (*StreamFPS, error) {
	v.lock.Lock()
	if v.calls == nil {
		v.calls = make(map[string]*fpsFlightCall)
	}
	if c, ok := v.calls[key]; ok {
		v.lock.Unlock()
		<-c.done
		return c.res, c.err
	}

	c := &fpsFlightCall{done: make(chan struct{})}
	v.calls[key] = c
	v.lock.Unlock()

	c.res, c.err = fn()
	close(c.done)

	v.lock.Lock()
	delete(v.calls, key)
	v.lock.Unlock()
	return c.res, c.err
}

// streamFPSFlight merges concurrent requests for the same stream, while
// streamFPSLimiter serializes the actual ffprobe sampling across all streams, so a
// burst of /terraform/v1/mgmt/streams/fps requests (the console probes every
// publishing stream each poll) never spawns a wave of ffprobe processes that each
// open an extra RTMP player against SRS.
var streamFPSFlight fpsFlightGroup

var streamFPSLimiter = make(chan struct{}, 1)

// fpsCacheTTL is how long a successful fps sample is served from the redis cache.
// The console re-samples each stream every ~10s; keeping the value fresh for this
// long means concurrent requests (e.g. several console tabs) share one probe
// instead of each spawning its own ffprobe.
const fpsCacheTTL = 8 * time.Second

// fpsCacheErrTTL is the backoff of a failed sample (e.g. the stream just stopped).
// Shorter than fpsCacheTTL so a transient failure recovers quickly.
const fpsCacheErrTTL = 10 * time.Second

type fpsCacheObj struct {
	Update string     `json:"update"`
	Res    *StreamFPS `json:"res"`
	Err    string     `json:"err"`
	// Reason preserves why the sample failed, so a cached failure still reports a specific
	// cause (timeout / no-frames / failed) instead of a bare message.
	Reason string `json:"reason"`
}

// saveFpsCache stores the fps sample (or a failure) to redis, so concurrent and
// repeated requests do not probe the stream again while the value is fresh.
func saveFpsCache(ctx context.Context, key string, fps *StreamFPS, errMsg, reason string) {
	obj := fpsCacheObj{Update: time.Now().Format(time.RFC3339), Res: fps, Err: errMsg, Reason: reason}
	if b, err := json.Marshal(obj); err != nil {
		logger.Wf(ctx, "fps marshal cache %v, err=%v", key, err)
	} else if err = rdb.HSet(ctx, SRS_CACHE_STREAM_FPS, key, string(b)).Err(); err != nil && err != redis.Nil {
		logger.Wf(ctx, "fps save cache key=%v, err=%v", key, err)
	}
}

// loadFpsCache returns the cached fps sample for the stream, or nil if absent.
func loadFpsCache(ctx context.Context, key string) (*fpsCacheObj, error) {
	var obj fpsCacheObj
	if v, err := rdb.HGet(ctx, SRS_CACHE_STREAM_FPS, key).Result(); err != nil && err != redis.Nil {
		return nil, errors.Wrapf(err, "hget %v %v", SRS_CACHE_STREAM_FPS, key)
	} else if v == "" {
		return nil, nil
	} else if err := json.Unmarshal([]byte(v), &obj); err != nil {
		return nil, errors.Wrapf(err, "unmarshal fps cache %v", key)
	}
	return &obj, nil
}

// fpsCacheFresh checks whether the cached value is still served without a new probe.
func fpsCacheFresh(obj *fpsCacheObj) bool {
	if obj == nil || obj.Update == "" {
		return false
	}
	duration := fpsCacheTTL
	if obj.Err != "" {
		duration = fpsCacheErrTTL
	}
	if updateAt, err := time.Parse(time.RFC3339, obj.Update); err != nil {
		return false
	} else {
		return !updateAt.Add(duration).Before(time.Now())
	}
}

// asProbeError extracts the typed probe failure from a wrapped error chain. It unwraps by hand
// because the vendored errors package does not provide errors.As.
func asProbeError(err error) (*FpsProbeError, bool) {
	for err != nil {
		if pe, ok := err.(*FpsProbeError); ok {
			return pe, true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return nil, false
		}
		err = u.Unwrap()
	}
	return nil, false
}

// queryStreamFPS returns the measured fps of a stream with three layers of
// throttling: a redis cache (fpsCacheTTL), a singleflight merging concurrent
// requests of the same stream, and a global limiter serializing the actual ffprobe
// sampling. Sampling opens a real RTMP player (see ProbeStreamFPS), so without
// these layers the console would run one ffprobe per publishing stream per poll.
// When the limiter is busy probing another stream, a stale cached value is served
// instead of queueing, so requests never pile up behind a probe.
func queryStreamFPS(ctx context.Context, app, stream string) (*StreamFPS, error) {
	key := fmt.Sprintf("%v/%v", app, stream)

	// Serve the fresh cached result or failure directly.
	if obj, err := loadFpsCache(ctx, key); err != nil {
		return nil, err
	} else if fpsCacheFresh(obj) {
		if obj.Err != "" {
			reason := obj.Reason
			if reason == "" {
				reason = FpsProbeReasonFailed
			}
			return nil, &FpsProbeError{Reason: reason, Err: errors.New(obj.Err)}
		}
		logger.Tf(ctx, "fps cache hit key=%v, update=%v", key, obj.Update)
		return obj.Res, nil
	}

	// Merge concurrent requests of the same stream, so a burst only samples once.
	res, err := streamFPSFlight.Do(key, func() (*StreamFPS, error) {
		// The value may have just been refreshed by a twin request while we waited
		// to be elected; serve the fresh cache instead of sampling again.
		if obj, rerr := loadFpsCache(ctx, key); rerr != nil {
			return nil, rerr
		} else if fpsCacheFresh(obj) {
			if obj.Err != "" {
				reason := obj.Reason
				if reason == "" {
					reason = FpsProbeReasonFailed
				}
				return nil, &FpsProbeError{Reason: reason, Err: errors.New(obj.Err)}
			}
			return obj.Res, nil
		}

		// Serialize the actual ffprobe sampling across all streams. If another
		// probe is running, return the stale cached value rather than queueing, so
		// a burst of streams refreshes progressively without piling up requests.
		select {
		case streamFPSLimiter <- struct{}{}:
			defer func() { <-streamFPSLimiter }()
		default:
			if obj, rerr := loadFpsCache(ctx, key); rerr == nil && obj != nil {
				logger.Tf(ctx, "fps limiter busy, serve stale key=%v, update=%v", key, obj.Update)
				if obj.Err != "" {
					reason := obj.Reason
					if reason == "" {
						reason = FpsProbeReasonFailed
					}
					return nil, &FpsProbeError{Reason: reason, Err: errors.New(obj.Err)}
				}
				return obj.Res, nil
			}
			// No previous value at all (e.g. a brand-new stream): wait for the
			// limiter so the first sample is not lost.
			streamFPSLimiter <- struct{}{}
			defer func() { <-streamFPSLimiter }()
		}

		fps, err := ProbeStreamFPS(ctx, app, stream)
		if err != nil {
			// fmt.Errorf keeps the error chain intact (%w). The vendored errors.Wrapf does not
			// implement Unwrap, which silently downgraded a typed reason (timeout) to a generic
			// failure by the time the handler classified it.
			r0 := fmt.Errorf("probe fps %v/%v: %w", app, stream, err)
			reason := FpsProbeReasonFailed
			if pe, ok := asProbeError(err); ok {
				reason = pe.Reason
			}
			saveFpsCache(ctx, key, nil, r0.Error(), reason)
			return nil, r0
		}
		saveFpsCache(ctx, key, fps, "", "")
		return fps, nil
	})
	return res, err
}

func handleMgmtStreamsFPS(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/mgmt/streams/fps"
	logger.Tf(ctx, "Handle %v", ep)
	handler.Handle(ep, middlewareAuthTokenInBody(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			var app, stream string
			if err := ParseBody(ctx, r.Body, &struct {
				App    *string `json:"app"`
				Stream *string `json:"stream"`
			}{
				App: &app, Stream: &stream,
			}); err != nil {
				return errors.Wrapf(err, "parse body")
			}

			if app == "" {
				return errors.New("no app")
			}
			if stream == "" {
				return errors.New("no stream")
			}

			// A failed sample is a normal outcome of the probe, not a server fault: report it
			// as data (available=false + reason) so the console can show why, instead of a 500
			// that the UI can only swallow.
			type fpsProbeResult struct {
				Available   bool    `json:"available"`
				FPS         float64 `json:"fps"`
				JitterMS    float64 `json:"jitter_ms"`
				Abnormal    bool    `json:"abnormal"`
				Reason      string  `json:"reason,omitempty"`
				Error       string  `json:"error,omitempty"`
				AttemptedAt string  `json:"attemptedAt"`
			}
			attemptedAt := time.Now().Format(time.RFC3339)

			if fps, err := queryStreamFPS(ctx, app, stream); err != nil {
				reason := FpsProbeReasonFailed
				if pe, ok := asProbeError(err); ok {
					reason = pe.Reason
				}
				logger.Wf(ctx, "stream fps failed, app=%v, stream=%v, reason=%v, err=%v", app, stream, reason, err)
				ohttp.WriteData(ctx, w, r, &fpsProbeResult{
					Available: false, Reason: reason, Error: err.Error(), AttemptedAt: attemptedAt,
				})
				return nil
			} else {
				ohttp.WriteData(ctx, w, r, &fpsProbeResult{
					Available: true, FPS: fps.FPS, JitterMS: fps.JitterMS, Abnormal: fps.Abnormal,
					AttemptedAt: attemptedAt,
				})
				logger.Tf(ctx, "stream fps ok, app=%v, stream=%v, fps=%v, jitter=%vms, abnormal=%v",
					app, stream, fps.FPS, fps.JitterMS, fps.Abnormal)
				return nil
			}
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})))
}

func handleMgmtStreamsKickoff(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/mgmt/streams/kickoff"
	logger.Tf(ctx, "Handle %v", ep)
	handler.Handle(ep, middlewareAuthTokenInBody(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			var vhost, app, stream string
			if err := ParseBody(ctx, r.Body, &struct {
				Vhost  *string `json:"vhost"`
				App    *string `json:"app"`
				Stream *string `json:"stream"`
			}{
				Vhost: &vhost, App: &app, Stream: &stream,
			}); err != nil {
				return errors.Wrapf(err, "parse body")
			}

			if vhost == "" {
				return errors.New("no vhost")
			}
			if app == "" {
				return errors.New("no app")
			}
			if stream == "" {
				return errors.New("no stream")
			}

			streamObject := &SrsStream{Vhost: vhost, App: app, Stream: stream}
			streamURL := streamObject.StreamURL()
			if target, err := rdb.HGet(ctx, SRS_STREAM_ACTIVE, streamURL).Result(); err != nil && err != redis.Nil {
				return errors.Wrapf(err, "hget %v %v", SRS_STREAM_ACTIVE, streamURL)
			} else if target == "" {
				return errors.Errorf("stream not found %v", streamURL)
			} else if err := json.Unmarshal([]byte(target), &streamObject); err != nil {
				return errors.Wrapf(err, "unmarshal %v", target)
			}

			if streamObject.Client == "" {
				return errors.Errorf("no client_id for %v", streamURL)
			}

			// Start request and parse the code.
			requestClient := func(ctx context.Context, clientURL, method string) (int, string, error) {
				req, err := http.NewRequest(method, clientURL, nil)
				if err != nil {
					return 0, "", errors.Wrapf(err, "new request")
				}

				res, err := http.DefaultClient.Do(req.WithContext(ctx))
				if err != nil {
					return 0, "", errors.Wrapf(err, "do request")
				}
				defer res.Body.Close()

				b, err := io.ReadAll(res.Body)
				if err != nil {
					return 0, "", errors.Wrapf(err, "http read body")
				}

				if res.StatusCode != http.StatusOK {
					return 0, "", errors.Errorf("status %v", res.StatusCode)
				}

				var code int
				if err := json.Unmarshal(b, &struct {
					Code *int `json:"code"`
				}{
					Code: &code,
				}); err != nil {
					return 0, "", errors.Wrapf(err, "unmarshal %v", string(b))
				}
				return code, string(b), nil
			}

			// Whether client exists in SRS server.
			var code int
			clientURL := fmt.Sprintf("http://%v:1985/api/v1/clients/%v", os.Getenv("SRS_HOST"), streamObject.Client)
			if r0, body, err := requestClient(ctx, clientURL, http.MethodGet); err != nil {
				return errors.Wrapf(err, "http query client %v", clientURL)
			} else if r0 != 0 && r0 != ErrorRtmpClientNotFound {
				return errors.Errorf("invalid code=%v, body=%v", r0, body)
			} else {
				code = r0
			}

			// Kickoff if exists, ignore if not.
			if code == 0 {
				if r0, body, err := requestClient(ctx, clientURL, http.MethodDelete); err != nil {
					return errors.Wrapf(err, "kickoff %v, body %v", clientURL, body)
				} else if r0 != 0 && r0 != ErrorRtmpClientNotFound {
					return errors.Errorf("invalid code=%v, body=%v", r0, body)
				}
			}

			if err := rdb.HDel(ctx, SRS_STREAM_ACTIVE, streamURL).Err(); err != nil && err != redis.Nil {
				return errors.Wrapf(err, "hdel %v %v", SRS_STREAM_ACTIVE, streamURL)
			}

			ohttp.WriteData(ctx, w, r, nil)
			logger.Tf(ctx, "kickoff stream ok, code=%v", code)
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})))
}

// servePlayerHTML writes a page with the asset version token replaced. Doing the substitution at
// serve time keeps the pages plain HTML in the repo while giving every build unique asset URLs.
//
// The request path is used only as a lookup key into pages discovered from the fixed players/tools
// directories; it never becomes a filesystem path. This keeps traversal and symlink tricks out of
// the read path (and is what CodeQL's go/path-injection rule was flagging).
func servePlayerHTML(ctx context.Context, w http.ResponseWriter, r *http.Request, root string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	pages := loadPlayerHTMLPages(path.Clean(root))
	b, ok := pages[path.Clean("/"+r.URL.Path)]
	if !ok {
		http.NotFound(w, r)
		return
	}
	body := bytes.ReplaceAll(b, []byte("__ORYX_VER__"), []byte(buildRevision()))

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, max-age=0")
	w.Header().Set("Content-Length", fmt.Sprintf("%v", len(body)))
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	if _, err := w.Write(body); err != nil {
		logger.Wf(ctx, "serve %v err %+v", r.URL.Path, err)
	}
}

// loadPlayerHTMLPages reads the known HTML pages under the fixed players/tools directories. The
// returned map is keyed by URL path; nothing from the request is used to build filesystem paths.
func loadPlayerHTMLPages(root string) map[string][]byte {
	pages := map[string][]byte{}
	for _, dir := range []string{"players", "tools"} {
		entries, err := os.ReadDir(path.Join(root, dir))
		if err != nil {
			continue
		}
		for _, entry := range entries {
			info, ierr := entry.Info()
			if ierr != nil || !info.Mode().IsRegular() {
				continue
			}
			name := entry.Name()
			if !strings.HasSuffix(strings.ToLower(name), ".html") && !strings.HasSuffix(strings.ToLower(name), ".htm") {
				continue
			}
			b, rerr := os.ReadFile(path.Join(root, dir, name))
			if rerr != nil {
				continue
			}
			pages[path.Join("/", dir, name)] = b
		}
	}
	return pages
}

func handleMgmtUI(ctx context.Context, handler *http.ServeMux) {
	// Serve the single UI bundle. All locales are bundled and the default language is
	// seeded at runtime from the REACT_APP_LOCALE env, so there is no per-locale build
	// and an unknown locale value cannot break the UI.
	fileRoot := path.Join(conf.Pwd, "../ui/build")

	fileServer := http.FileServer(http.Dir(fileRoot))
	logger.Tf(ctx, "File server at %v", fileRoot)

	mgmtHandler := func(w http.ResponseWriter, r *http.Request) {
		// Trim the start prefix.
		r.URL.Path = r.URL.Path[len("/mgmt"):]

		// If home or route page, always use virtual main page to serve it.
		serveAsMainPage := r.URL.Path == "/index.html" || r.URL.Path == "/" || r.URL.Path == ""
		if strings.Contains(r.URL.Path, "/routers-") {
			serveAsMainPage = true
		}
		// Should never use /index.html, which will be redirect to /.
		if serveAsMainPage {
			r.URL.Path = "/"
		}

		// We should never cache the main page for react: the app shell references hashed bundle
		// names, so a cached shell keeps loading the old UI after a deploy (observed 2026-11-29).
		// Assets keep the long cache because their names change with the content.
		if serveAsMainPage {
			w.Header().Set("Cache-Control", "no-cache, max-age=0")
		} else {
			w.Header().Set("Cache-Control", fmt.Sprintf("public, max-age=%v", 365*24*3600))
		}

		ohttp.SetHeader(w)
		fileServer.ServeHTTP(w, r)
	}

	ep := "/mgmt"
	logger.Tf(ctx, "Handle %v", ep)
	handler.HandleFunc(ep, mgmtHandler)

	ep = "/mgmt/"
	logger.Tf(ctx, "Handle %v", ep)
	handler.HandleFunc(ep, mgmtHandler)
}

// handleMgmtStreamsEventsClear clears the bounded publish/unpublish event log.
func handleMgmtStreamsEventsClear(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/mgmt/streams/events/clear"
	logger.Tf(ctx, "Handle %v", ep)
	handler.Handle(ep, middlewareAuthTokenInBody(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			var token string
			if err := ParseBody(ctx, r.Body, &struct {
				Token *string `json:"token"`
			}{Token: &token}); err != nil {
				return errors.Wrapf(err, "parse body")
			}
			if err := Authenticate(ctx, envApiSecret(), token, r.Header); err != nil {
				return errors.Wrapf(err, "authenticate")
			}
			if err := rdb.Del(ctx, SRS_STREAM_EVENTS).Err(); err != nil && err != redis.Nil {
				return errors.Wrapf(err, "del %v", SRS_STREAM_EVENTS)
			}
			if err := rdb.Del(ctx, SRS_STREAM_VIEWER_EVENTS).Err(); err != nil && err != redis.Nil {
				return errors.Wrapf(err, "del %v", SRS_STREAM_VIEWER_EVENTS)
			}
			ohttp.WriteData(ctx, w, r, nil)
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})))
}

// handleMgmtRedisQuery reports Redis/Valkey health: INFO summary, per-command stats and the
// slow log, so operators can see it without shelling into the container.
func handleMgmtRedisQuery(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/mgmt/redis/query"
	logger.Tf(ctx, "Handle %v", ep)
	handler.Handle(ep, middlewareAuthTokenInBody(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			var token string
			if err := ParseBody(ctx, r.Body, &struct {
				Token *string `json:"token"`
			}{Token: &token}); err != nil {
				return errors.Wrapf(err, "parse body")
			}
			if err := Authenticate(ctx, envApiSecret(), token, r.Header); err != nil {
				// Same double-auth situation as streams/query: accept a read-only diagnostic token
				// here too, otherwise the card is unusable from a diagnostic session.
				if derr := verifyDiagToken(ctx, requestBearerToken(r, token), r.URL.Path, "", requestIP(r)); derr != nil {
					return errors.Wrapf(err, "authenticate")
				}
			}

			res := map[string]interface{}{}
			if raw, err := rdb.Do(ctx, "INFO").Text(); err == nil {
				info := map[string]string{}
				for _, line := range strings.Split(raw, "\n") {
					if v := strings.SplitN(strings.TrimSpace(line), ":", 2); len(v) == 2 {
						info[v[0]] = v[1]
					}
				}
				summary := map[string]string{}
				for _, k := range []string{"redis_version", "used_memory_human", "connected_clients",
					"total_commands_processed", "keyspace_hits", "keyspace_misses", "maxmemory_human"} {
					if v, ok := info[k]; ok {
						summary[k] = v
					}
				}
				res["info"] = summary
			}

			// Operations by command + key family, e.g. "hget:SRS_FORWARD_CONFIG".
			res["families"] = redisOpStats.Top(20)

			if dbsize, err := rdb.DBSize(ctx).Result(); err == nil {
				res["keys"] = dbsize
			}

			if raw, err := rdb.Do(ctx, "INFO", "commandstats").Text(); err == nil {
				type cmd struct {
					Name  string `json:"name"`
					Calls string `json:"calls"`
					Usec  string `json:"usec"`
				}
				var cmds []cmd
				for _, line := range strings.Split(raw, "\n") {
					// Format: cmdstat_get:calls=1,usec=2,usec_per_call=2.0,rejected_calls=0,...
					line = strings.TrimSpace(line)
					if !strings.HasPrefix(line, "cmdstat_") {
						continue
					}
					name, rest, _ := strings.Cut(strings.TrimPrefix(line, "cmdstat_"), ":")
					cur := cmd{Name: name}
					for _, kv := range strings.Split(rest, ",") {
						if p := strings.SplitN(kv, "=", 2); len(p) == 2 {
							switch p[0] {
							case "calls":
								cur.Calls = p[1]
							case "usec":
								cur.Usec = p[1]
							}
						}
					}
					if cur.Calls != "" {
						cmds = append(cmds, cur)
					}
				}
				// Top by call count (string compare is fine for a small list).
				sort.SliceStable(cmds, func(i, j int) bool { return len(cmds[i].Calls) > len(cmds[j].Calls) })
				if len(cmds) > 20 {
					cmds = cmds[:20]
				}
				res["commands"] = cmds
			}

			if items, err := rdb.Do(ctx, "SLOWLOG", "GET", "10").Slice(); err == nil {
				res["slowlogCount"] = len(items)
				var slow []map[string]interface{}
				for _, it := range items {
					if arr, ok := it.([]interface{}); ok && len(arr) >= 4 {
						slow = append(slow, map[string]interface{}{
							"id": arr[0], "timestamp": arr[1], "micros": arr[2], "command": arr[3],
						})
					}
				}
				res["slowlog"] = slow
			}

			ohttp.WriteData(ctx, w, r, res)
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})))
}
