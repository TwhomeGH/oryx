// Copyright (c) 2022-2024 Winlin
//
// SPDX-License-Identifier: MIT
package main

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/ossrs/go-oryx-lib/errors"
	ohttp "github.com/ossrs/go-oryx-lib/http"
	"github.com/ossrs/go-oryx-lib/logger"
)

// srsCapability is the legacy probe shape returned by /mgmt/srs/capabilities.
type srsCapability struct {
	Name string `json:"name"`
	OK   bool   `json:"ok"`
	// The raw output of `srs -t`, contains the error reason when failed.
	Detail string `json:"detail,omitempty"`
}

// coreCapability is one capability of the active RTMP core. The IDs are stable across core
// implementations (SRS, a custom SRS build, or a future nginx-rtmp adapter) so the UI and feature
// gating depend on the contract rather than on SRS-specific directives.
type coreCapability struct {
	ID        string `json:"id"`
	Required  bool   `json:"required"`
	Supported bool   `json:"supported"`
	Detail    string `json:"detail,omitempty"`
}

// coreCapabilitiesResult is the generic core capability report for the component management page.
type coreCapabilitiesResult struct {
	Core         string           `json:"core"`
	CoreLabel    string           `json:"coreLabel"`
	Version      string           `json:"version"`
	VersionError string           `json:"versionError,omitempty"`
	Bin          string           `json:"bin"`
	Image        string           `json:"image,omitempty"`
	Source       string           `json:"source,omitempty"`
	Verdict      string           `json:"verdict"`
	CheckedAt    string           `json:"checkedAt"`
	Capabilities []coreCapability `json:"capabilities"`
}

// coreCapabilitiesVerdict turns capability results into a compatibility verdict. Required
// capabilities missing means incompatible; only optional ones missing means partial support.
func coreCapabilitiesVerdict(caps []coreCapability) string {
	if len(caps) == 0 {
		return "incompatible"
	}
	partial := false
	for _, c := range caps {
		if c.Supported {
			continue
		}
		if c.Required {
			return "incompatible"
		}
		partial = true
	}
	if partial {
		return "partial"
	}
	return "compatible"
}

// srsBinPath returns the SRS binary to verify, configurable by env SRS_BIN, so
// that a custom-built or custom-located SRS can be checked as well.
func srsBinPath() string {
	if v := os.Getenv("SRS_BIN"); v != "" {
		return v
	}
	return "/usr/local/srs/objs/srs"
}

// srsQueryVersion runs `srs -v` and extracts the semver like 7.0.157 from output.
func srsQueryVersion(ctx context.Context) (string, error) {
	out, err := exec.CommandContext(ctx, srsBinPath(), "-v").CombinedOutput()
	if err != nil {
		return "", errors.Wrapf(err, "run %v -v, output=%v", srsBinPath(), strings.TrimSpace(string(out)))
	}

	v := strings.TrimSpace(string(out))
	if m := regexp.MustCompile(`\d+\.\d+\.\d+`).FindString(v); m != "" {
		return m, nil
	}
	return v, nil
}

// srsTestConfig feeds confContent to `srs -t -c`, which parses and validates the
// configuration without binding any port. A feature-specific directive unknown to
// the binary (e.g., srt_server missing in a custom build) makes this fail, which
// is exactly how we detect capabilities.
func srsTestConfig(ctx context.Context, confContent string) (bool, string) {
	dir, err := os.MkdirTemp("", "srs-cap-*")
	if err != nil {
		return false, "mktemp: " + err.Error()
	}
	defer os.RemoveAll(dir)

	confFile := path.Join(dir, "probe.conf")
	if err = os.WriteFile(confFile, []byte(confContent), 0644); err != nil {
		return false, "write: " + err.Error()
	}

	out, err := exec.CommandContext(ctx, srsBinPath(), "-t", "-c", confFile).CombinedOutput()
	detail := strings.TrimSpace(string(out))
	if len(detail) > 400 {
		detail = detail[:400]
	}
	return err == nil, detail
}

type coreCapabilityProbe struct {
	id       string
	required bool
	config   string
}

// srsProbeFeatures verifies every feature that Oryx relies on.
func srsProbeFeatures(ctx context.Context) []coreCapability {
	const (
		pListenRTMP = "listen 11935;\nmax_connections 1000;\ndaemon off;\n"
		pHTTPAPI    = "http_api {\n    enabled on;\n    listen 11985;\n}\n"
		pHTTPServer = "http_server {\n    enabled on;\n    listen 18080;\n    dir ./objs/nginx/html;\n}\n"
		pRTCSrv     = "rtc_server {\n    enabled on;\n    listen 18000;\n    candidate 127.0.0.1;\n}\n"
		pSRTSrv     = "srt_server {\n    enabled on;\n    listen 11080;\n}\n"
	)

	vh := func(inner string) string {
		return "vhost __defaultVhost__ {\n" + inner + "}\n"
	}

	probes := []coreCapabilityProbe{
		{id: "rtmp", required: true, config: pListenRTMP},
		{id: "http_api", required: true, config: pListenRTMP + pHTTPAPI},
		{id: "hls", config: pListenRTMP + pHTTPServer +
			vh("    hls {\n        enabled on;\n        hls_path ./objs/nginx/html;\n    }\n")},
		{id: "webrtc", config: pListenRTMP + pRTCSrv +
			vh("    rtc {\n        enabled on;\n    }\n")},
		{id: "srt", config: pListenRTMP + pSRTSrv},
		// Native protocol-level forward, see forward-architecture.md track 2.
		{id: "forward", config: pListenRTMP + vh("    forward 127.0.0.1:19999;\n")},
		{id: "hooks", required: true, config: pListenRTMP +
			vh("    http_hooks {\n        enabled on;\n        on_publish http://127.0.0.1:10000/terraform/v1/hooks/srs/verify;\n    }\n")},
	}

	res := make([]coreCapability, 0, len(probes))
	for _, p := range probes {
		ok, detail := srsTestConfig(ctx, p.config)
		logger.Tf(ctx, "core capability probe id=%v, required=%v, ok=%v, detail=%v", p.id, p.required, ok, detail)
		res = append(res, coreCapability{ID: p.id, Required: p.required, Supported: ok, Detail: detail})
	}
	return res
}

// probeSrsCoreCapabilities builds the generic capability report for the SRS core. Other core
// implementations (for example nginx-rtmp) can provide their own adapter returning the same shape.
func probeSrsCoreCapabilities(ctx context.Context) *coreCapabilitiesResult {
	version, verr := srsQueryVersion(ctx)
	caps := srsProbeFeatures(ctx)

	res := &coreCapabilitiesResult{
		Core:         "srs",
		CoreLabel:    "SRS",
		Version:      version,
		Bin:          srsBinPath(),
		Image:        os.Getenv("ORYX_SRS_IMAGE"),
		Source:       envSrsSource(),
		Verdict:      coreCapabilitiesVerdict(caps),
		CheckedAt:    time.Now().Format(time.RFC3339),
		Capabilities: caps,
	}
	if verr != nil {
		res.VersionError = verr.Error()
	}
	return res
}

// probeCoreCapabilities dispatches to the adapter for the active core. SRS is the only adapter in
// P1; a future core adds its adapter here without changing the UI or capability IDs.
func probeCoreCapabilities(ctx context.Context) *coreCapabilitiesResult {
	return probeSrsCoreCapabilities(ctx)
}

// handleSrsCapabilities exposes the legacy SRS capability endpoint. Its response keeps the
// original features field while the component management page uses handleCoreCapabilities.
func handleSrsCapabilities(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/mgmt/srs/capabilities"
	logger.Tf(ctx, "Handle %v", ep)
	handler.Handle(ep, middlewareAuthTokenInBody(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			res := probeCoreCapabilities(ctx)
			features := make([]srsCapability, 0, len(res.Capabilities))
			for _, c := range res.Capabilities {
				features = append(features, srsCapability{Name: c.ID, OK: c.Supported, Detail: c.Detail})
			}
			ohttp.WriteData(ctx, w, r, &struct {
				Version    string          `json:"version"`
				VersionErr string          `json:"versionError,omitempty"`
				Bin        string          `json:"bin"`
				Features   []srsCapability `json:"features"`
			}{
				Version: res.Version, VersionErr: res.VersionError, Bin: res.Bin, Features: features,
			})
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})))
}

// handleCoreCapabilities exposes the active core's identity and capability matrix for the
// component management page. Capability IDs are core-neutral so other RTMP cores can coexist.
func handleCoreCapabilities(ctx context.Context, handler *http.ServeMux) {
	ep := "/terraform/v1/mgmt/core/capabilities"
	logger.Tf(ctx, "Handle %v", ep)
	handler.Handle(ep, middlewareAuthTokenInBody(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := func() error {
			ohttp.WriteData(ctx, w, r, probeCoreCapabilities(ctx))
			return nil
		}(); err != nil {
			ohttp.WriteError(ctx, w, r, err)
		}
	})))
}
