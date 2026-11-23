package main

import "testing"

// TestResolveFailoverMode pins the resolution rule: a per-source override wins over the global
// default, and an unset source inherits the global default (hold when that is unset too).
func TestResolveFailoverMode(t *testing.T) {
	cases := []struct {
		name           string
		source, global string
		want           string
	}{
		{"source slate wins over global hold", "slate", "hold", forwardFailoverSlate},
		{"source hold wins over global slate", "hold", "slate", forwardFailoverHold},
		{"inherit global slate", "", "slate", forwardFailoverSlate},
		{"inherit global hold", "", "hold", forwardFailoverHold},
		{"nothing set defaults to hold", "", "", forwardFailoverHold},
	}
	for _, c := range cases {
		if got := resolveFailoverMode(c.source, c.global); got != c.want {
			t.Errorf("%v: resolveFailoverMode(%q,%q)=%v, want %v", c.name, c.source, c.global, got, c.want)
		}
	}
}

// TestSplitProgramKey covers the source key format used by the per-source override API.
func TestSplitProgramKey(t *testing.T) {
	if app, stream, ok := splitProgramKey("live/livestream"); !ok || app != "live" || stream != "livestream" {
		t.Fatalf("splitProgramKey(live/livestream)=%q,%q,%v", app, stream, ok)
	}
	for _, bad := range []string{"", "/", "live/", "/livestream", "novhost"} {
		if _, _, ok := splitProgramKey(bad); ok {
			t.Errorf("splitProgramKey(%q) should be rejected", bad)
		}
	}
}
