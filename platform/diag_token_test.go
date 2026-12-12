package main

import (
	"strings"
	"testing"
)

func TestDiagPathAllowed(t *testing.T) {
	cases := []struct {
		path   string
		action string
		want   bool
	}{
		{"/terraform/v1/mgmt/streams/query", "", true},
		{"/terraform/v1/mgmt/gpu/query", "", true},
		{"/terraform/v1/mgmt/versions", "", true},
		{"/terraform/v1/ffmpeg/forward/secret", "alerts", true},
		{"/terraform/v1/ffmpeg/forward/secret", "timing", true},
		{"/terraform/v1/ffmpeg/forward/secret", "sessions", true},
		{"/terraform/v1/ffmpeg/forward/secret", "", true},
		// A diagnostic token must never be able to mutate state, rotate secrets, or read them.
		{"/terraform/v1/ffmpeg/forward/secret", "update", false},
		{"/terraform/v1/ffmpeg/forward/secret", "delete", false},
		{"/terraform/v1/ffmpeg/forward/secret", "end", false},
		{"/terraform/v1/ffmpeg/forward/secret", "alerts-ack", false},
		{"/terraform/v1/mgmt/secret/update", "", false},
		{"/terraform/v1/mgmt/secret/query", "", false},
		{"/terraform/v1/mgmt/diag/token", "", false},
		{"/terraform/v1/mgmt/diag/token/revoke", "", false},
		{"/terraform/v1/mgmt/streams/query/unknown", "", false},
	}
	for _, c := range cases {
		if got := diagPathAllowed(c.path, c.action); got != c.want {
			t.Errorf("diagPathAllowed(%q, %q)=%v, want %v", c.path, c.action, got, c.want)
		}
	}
}

func TestNewDiagTokenShape(t *testing.T) {
	token, id := newDiagToken()
	if !strings.HasPrefix(token, diagTokenPrefix) {
		t.Fatalf("token %q lacks prefix", token)
	}
	if len(strings.TrimPrefix(token, diagTokenPrefix)) != 32 {
		t.Fatalf("token payload length = %d, want 32", len(strings.TrimPrefix(token, diagTokenPrefix)))
	}
	if len(id) != 12 {
		t.Fatalf("id length = %d, want 12", len(id))
	}
	if id != diagTokenHash(token)[:12] {
		t.Fatalf("id must derive from the token hash")
	}
	token2, _ := newDiagToken()
	if token == token2 {
		t.Fatal("tokens must be unique")
	}
	if diagTokenHash(token) == token {
		t.Fatal("the stored form must be a hash, never the token")
	}
}

func TestDiagBodyAction(t *testing.T) {
	if got := diagRequestBodyAction([]byte(`{"action":"metrics"}`)); got != "metrics" {
		t.Fatalf("action = %q", got)
	}
	if got := diagRequestBodyAction([]byte(`{}`)); got != "" {
		t.Fatalf("empty action = %q", got)
	}
	if got := diagRequestBodyAction([]byte(`not json`)); got != "" {
		t.Fatalf("malformed body must not invent an action, got %q", got)
	}
}
