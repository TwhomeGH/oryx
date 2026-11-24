package main

import (
	"strings"
	"time"
)

// ForwardRejection counts one class of platform-side failure. Retrying cannot fix an auth or
// handshake rejection, so the classes are separated instead of being folded into "lastError".
type ForwardRejection struct {
	Count  int    `json:"count"`
	LastAt string `json:"lastAt"`
	Last   string `json:"last,omitempty"`
}

// forwardRejectionRules are checked in order: the first match wins, so credentials and TLS are
// classified before the generic connection errors they often arrive with.
var forwardRejectionRules = []struct {
	kind     string
	patterns []string
}{
	{"auth", []string{"401", "403", "unauthorized", "authentication failed", "access denied",
		"invalid key", "invalid stream key", "permission denied", "forbidden"}},
	// Specific TLS wording only. Bare "ssl"/"tls" matched ffmpeg's own build banner ("--enable-openssl"),
	// which produced a critical "TLS handshake failed" alert for every target pointing at plain RTMP.
	{"handshake", []string{"tls handshake", "handshake failure", "handshake failed", "ssl error",
		"ssl_connect", "ssl routines", "certificate verify failed", "certificate has expired",
		"self-signed certificate", "tlsv1 alert", "wrong version number", "unknown ca", "sslv3"}},
	{"dns", []string{"name or service not known", "getaddrinfo", "name resolution", "nodename nor servname"}},
	{"timeout", []string{"timed out", "timeout", "i/o timeout"}},
	{"connect", []string{"connection refused", "network is unreachable", "no route to host", "connection reset",
		"connection closed", "broken pipe", "econnrefused", "econnreset", "epipe"}},
	{"rejected", []string{"server error", "failed to update header", "error number -", "invalid argument",
		"unexpected eof", "end of file"}},
}

// classifyForwardRejection maps a fanout stderr line to a failure class, or "" when the line is not
// a platform-side rejection (progress lines, codec chatter).
// isForwardBannerLine reports ffmpeg's capability banner. It names every library it was built
// with, so words like "openssl" appear on a healthy start-up and must never be classified.
func isForwardBannerLine(l string) bool {
	if strings.HasPrefix(l, "ffmpeg version") || strings.HasPrefix(l, "built with") ||
		strings.HasPrefix(l, "configuration:") || strings.HasPrefix(l, "libav") ||
		strings.HasPrefix(l, "libsw") {
		return true
	}
	return strings.Contains(l, "copyright (c) 2000-")
}

func classifyForwardRejection(line string) string {
	l := strings.ToLower(strings.TrimSpace(line))
	// ffmpeg's progress, banner and normal start-up lines contain words/numbers that look like
	// errors; classifying them produces false critical alerts.
	if strings.HasPrefix(l, "frame=") || strings.HasPrefix(l, "size=") || strings.HasPrefix(l, "video:") ||
		isForwardBannerLine(l) {
		return ""
	}
	for _, rule := range forwardRejectionRules {
		for _, p := range rule.patterns {
			if strings.Contains(l, p) {
				return rule.kind
			}
		}
	}
	return ""
}

// noteRejection records a classified failure and returns true when it is the first of its kind in
// the current run, so the caller can alert once instead of on every retry.
func (v *ForwardTask) noteRejection(kind, line string) (first bool) {
	if kind == "" {
		return false
	}
	v.lock.Lock()
	defer v.lock.Unlock()
	if v.rejections == nil {
		v.rejections = map[string]*ForwardRejection{}
	}
	r, ok := v.rejections[kind]
	if !ok {
		r = &ForwardRejection{}
		v.rejections[kind] = r
		first = true
	}
	r.Count++
	r.LastAt = time.Now().Format(time.RFC3339)
	r.Last = truncateRejection(line)
	return first
}

// truncateRejection keeps the useful head of an ffmpeg line: the prefix carries address/tag noise
// and the tail is usually the reason.
func truncateRejection(line string) string {
	const limit = 300
	s := strings.TrimSpace(line)
	if len(s) > limit {
		return s[:limit] + "…"
	}
	return s
}

// rejectionSnapshot copies the counters; it takes the lock and is for callers that do not hold it.
func (v *ForwardTask) rejectionSnapshot() map[string]ForwardRejection {
	v.lock.Lock()
	defer v.lock.Unlock()
	return v.rejectionSnapshotLocked()
}

// rejectionSnapshotLocked is the same copy for callers that already hold the task lock.
// queryStatus holds it for its whole body, so calling the locking version there deadlocked the
// status API (the console stopped loading until the process was restarted).
func (v *ForwardTask) rejectionSnapshotLocked() map[string]ForwardRejection {
	if len(v.rejections) == 0 {
		return nil
	}
	out := make(map[string]ForwardRejection, len(v.rejections))
	for k, r := range v.rejections {
		out[k] = *r
	}
	return out
}

// rejectionLabel is the Chinese label used in alerts (the UI translates the codes itself).
func rejectionLabel(kind string) string {
	switch kind {
	case "auth":
		return "驗證失敗"
	case "handshake":
		return "TLS 握手失敗"
	case "dns":
		return "網域解析失敗"
	case "timeout":
		return "連線逾時"
	case "connect":
		return "連線中斷"
	case "rejected":
		return "平台拒絕"
	}
	return kind
}
