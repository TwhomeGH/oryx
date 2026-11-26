package main

import "testing"

// TestTimelineRateVerdict pins the thresholds: 5% deviation is the point where a real clock
// difference is distinguishable from ffmpeg's 1s media-time granularity. The live incident on
// 2026-11-26 measured 1.28x and must be classified as fast.
func TestTimelineRateVerdict(t *testing.T) {
	cases := []struct {
		rate float64
		want string
	}{
		{0, ""}, // not measurable yet
		{1.0, "ok"},
		{1.03, "ok"},   // noise
		{1.05, "ok"},   // boundary stays ok
		{1.28, "fast"}, // the observed live case
		{0.94, "slow"},
		{0.97, "ok"},
	}
	for _, c := range cases {
		if got := timelineRateVerdict(c.rate); got != c.want {
			t.Errorf("timelineRateVerdict(%v)=%q, want %q", c.rate, got, c.want)
		}
	}
}
