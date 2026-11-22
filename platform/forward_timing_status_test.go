package main

import (
	"testing"
	"time"
)

// A capture that never got its final metadata (crash/restart) must not look like a live capture, and
// a failed capture must explain itself. Regression for the silent 0-line run of 2026-11-22.
func TestTimingRunStatus(t *testing.T) {
	now := time.Now()
	started := now.Add(-10 * time.Minute).Format(time.RFC3339)
	old := now.Add(-2 * time.Hour).Format(time.RFC3339)

	cases := []struct {
		name string
		meta forwardTimingMeta
		want string
	}{
		{"finished", forwardTimingMeta{StartedAt: started, EndedAt: now.Format(time.RFC3339), Lines: 100}, "done"},
		{"running", forwardTimingMeta{StartedAt: started}, "open"},
		{"abandoned", forwardTimingMeta{StartedAt: old}, "stale"},
		{"failed", forwardTimingMeta{StartedAt: started, Error: "no packets captured"}, "failed"},
		{"unparsable start", forwardTimingMeta{StartedAt: "nonsense"}, "stale"},
	}
	for _, tc := range cases {
		if got := timingRunStatus(tc.meta, now); got != tc.want {
			t.Fatalf("%v: got %v want %v", tc.name, got, tc.want)
		}
	}
}
