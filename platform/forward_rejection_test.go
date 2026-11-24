package main

import "testing"

// Real fanout stderr lines, classified so the operator can tell a rejected key from a flaky network.
func TestClassifyForwardRejection(t *testing.T) {
	cases := []struct {
		line string
		want string
	}{
		{"[rtmp @ 0x5555] Server error: Authentication failed", "auth"},
		{"[http @ 0x5555] HTTP error 401 Unauthorized", "auth"},
		{"rtmp://live.restream.io/live/re_xxx: Invalid stream key", "auth"},
		{"[tls @ 0x5555] TLS handshake failed: certificate verify failed", "handshake"},
		{"[tcp @ 0x5555] tcp connect: Name or service not known", "dns"},
		{"[tcp @ 0x5555] Connection refused", "connect"},
		{"[http @ 0x5555] I/O error: Broken pipe", "connect"},
		{"[tcp @ 0x5555] Operation timed out", "timeout"},
		{"[rtmp @ 0x5555] Failed to update header", "rejected"},
		{"frame=53731 fps=60 q=-1.0 size=444182KiB time=00:18:33.45 bitrate=3268.0kbits/s", ""},
		{"Press [q] to stop, [?] for help", ""},
		{"", ""},
	}
	for _, tc := range cases {
		if got := classifyForwardRejection(tc.line); got != tc.want {
			t.Fatalf("%q: got %q want %q", tc.line, got, tc.want)
		}
	}
}

// The counters are per class, so 3 auth failures and 1 timeout must stay distinguishable.
func TestNoteRejectionCounts(t *testing.T) {
	v := &ForwardTask{}
	if !v.noteRejection("auth", "401 Unauthorized") {
		t.Fatal("first auth failure must report first=true")
	}
	if v.noteRejection("auth", "401 Unauthorized again") {
		t.Fatal("a repeat must not report first=true")
	}
	v.noteRejection("timeout", "Operation timed out")

	snap := v.rejectionSnapshot()
	if len(snap) != 2 {
		t.Fatalf("expected 2 classes, got %v", snap)
	}
	if snap["auth"].Count != 2 || snap["timeout"].Count != 1 {
		t.Fatalf("counts wrong: %+v", snap)
	}
	if snap["auth"].LastAt == "" {
		t.Fatal("lastAt must be recorded")
	}
	if got := rejectionLabel("auth"); got != "驗證失敗" {
		t.Fatalf("label %q", got)
	}
}

// TestForwardRejectionIgnoresBanner pins the false positive that produced a critical "TLS handshake
// failed" alert for a plain RTMP target: ffmpeg prints its build configuration on every start, and
// that banner contains "--enable-openssl".
func TestForwardRejectionIgnoresBanner(t *testing.T) {
	banner := []string{
		`ffmpeg version N-128532-g5d85b7bfb2-20261106 Copyright (c) 2000-2026 the FFmpeg developers`,
		`  built with gcc 16.2.0 (crosstool-NG 1.29.0.7_b1a94f6)`,
		`  configuration: --prefix=/ffbuild/prefix --enable-gpl --enable-openssl --enable-libx264`,
		`  libavutil      61. 20.100 / 61. 20.100`,
		`  libswresample   6.  1.100 /  6.  1.100`,
	}
	for _, line := range banner {
		if kind := classifyForwardRejection(line); kind != "" {
			t.Errorf("banner line classified as %q: %v", kind, line)
		}
	}
	// Real TLS failures must still be classified.
	real := []string{
		`[rtmps @ 0x1] TLS error: handshake failure`,
		`SSL_connect failed: certificate verify failed`,
		`tlsv1 alert unknown ca`,
	}
	for _, line := range real {
		if kind := classifyForwardRejection(line); kind != "handshake" {
			t.Errorf("real TLS line classified as %q, want handshake: %v", kind, line)
		}
	}
}
