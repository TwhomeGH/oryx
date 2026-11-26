package main

import (
	"math"
	"testing"
)

// TestTimelineRescaleTarget pins the rescale rule. Each case corresponds to a real decision:
// the 1.29x live incident must be corrected to 1/1.29, noise under 5% must never move the stream,
// and a manual factor outside the plausible range must be refused rather than trusted.
func TestTimelineRescaleTarget(t *testing.T) {
	cases := []struct {
		name     string
		mode     string
		measured float64
		manual   float64
		want     float64
	}{
		{"auto corrects the live 1.29x", "auto", 1.29, 0, 1 / 1.29},
		{"auto ignores 3% noise", "auto", 1.03, 0, 0},
		{"auto corrects a slow source", "auto", 0.80, 0, 1.25},
		{"auto needs a measurement", "auto", 0, 0, 0},
		{"off never acts", "off", 1.29, 0, 0},
		{"manual applies the configured factor", "manual", 0, 1.29, 1 / 1.29},
		{"manual ignores the measured value", "manual", 1.29, 0, 0},
		{"manual refuses an implausible factor", "manual", 0, 5, 0},
		{"empty mode defaults to auto", "", 1.29, 0, 1 / 1.29},
	}
	for _, c := range cases {
		if got := timelineRescaleTarget(c.mode, c.measured, c.manual); math.Abs(got-c.want) > 1e-9 {
			t.Errorf("%v: target(%q, %v, %v)=%v, want %v", c.name, c.mode, c.measured, c.manual, got, c.want)
		}
	}
}

// TestTimelineRescaleChanged pins when a republish is worth a short downstream gap: any change from
// or to "no scaling", but only a >2% change between two active factors.
func TestTimelineRescaleChanged(t *testing.T) {
	cases := []struct {
		applied, target float64
		want            bool
	}{
		{0, 0, false},
		{0, 0.775, true},
		{0.775, 0, true},
		{0.775, 0.778, false},
		{0.775, 0.75, false}, // 3%: within measurement noise, must not republish
		{0.775, 0.67, true},  // 14%: a real change
	}
	for _, c := range cases {
		if got := timelineRescaleChanged(c.applied, c.target); got != c.want {
			t.Errorf("changed(%v, %v)=%v, want %v", c.applied, c.target, got, c.want)
		}
	}
}
