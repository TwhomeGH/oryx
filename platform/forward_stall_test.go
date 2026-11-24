package main

import (
	"math"
	"testing"
	"time"
)

// A progress block arrives every second even when nothing is rendered, so liveness must be judged
// by advancing media. Regression for the five-minute silent death (2026-11-22).
func TestProgramOutputAdvanced(t *testing.T) {
	cases := []struct {
		name                 string
		prevFrame, prevMedia int64
		frame, media         int64
		want                 bool
	}{
		{"unchanged", 220, 1_810_000, 220, 1_810_000, false},
		{"new frame", 220, 1_810_000, 221, 1_810_000, true},
		{"media advanced 100ms", 220, 1_810_000, 220, 1_910_000, true},
		{"media advanced 20ms (jitter)", 220, 1_810_000, 220, 1_830_000, false},
	}
	for _, tc := range cases {
		if got := programOutputAdvanced(tc.prevFrame, tc.prevMedia, tc.frame, tc.media); got != tc.want {
			t.Fatalf("%v: got %v want %v", tc.name, got, tc.want)
		}
	}
}

// Two stalls inside the window must ask for the fallback base; a lone stall must not.
func TestProgramStallFallback(t *testing.T) {
	v := &ProgramBus{}
	now := time.Now()

	if v.noteStall(now) {
		t.Fatal("first stall must not request the fallback")
	}
	if !v.noteStall(now.Add(5 * time.Second)) {
		t.Fatal("second stall must request the fallback")
	}
	if !v.consumeSlateRequest() {
		t.Fatal("pending fallback request was not consumed")
	}
	if v.consumeSlateRequest() {
		t.Fatal("fallback request must be consumed only once")
	}

	v.resetStalls()
	if v.noteStall(now.Add(10 * time.Minute)) {
		t.Fatal("a stall after reset must not request the fallback")
	}
}

// The measured rate, not the header, decides the output rate. Header rates alone stay nominal-first
// (the fallback) because avg under-reports on a stuttering probe.
func TestMeasuredRateWinsOverHeaders(t *testing.T) {
	cases := []struct {
		fps  float64
		want string
	}{
		{60, "60"},
		{59.94, "60000/1001"},
		{36.7, "37"},
		{119.88, "120000/1001"},
		{0, ""},
		{500, ""},
	}
	for _, tc := range cases {
		if got := measuredRateString(tc.fps); got != tc.want {
			t.Fatalf("measuredRateString(%v) = %q want %q", tc.fps, got, tc.want)
		}
	}

	// Header fallback: nominal preferred, unusable nominal rejected.
	if got := forwardSlateRate("1000/1", "60/1"); got != "60" {
		t.Fatalf("unusable nominal must fall back to avg, got %v", got)
	}
	if got := forwardSlateRate("120/1", "60/1"); got != "120" {
		t.Fatalf("header-only fallback keeps nominal, got %v", got)
	}

	// sameRate tolerates the 1% rounding between 60 and 59.94.
	if !sameRate("60", "60000/1001") {
		t.Fatal("60 and 59.94 must compare equal within 1%")
	}
	if sameRate("60", "30") {
		t.Fatal("60 and 30 must not compare equal")
	}
}

// The cadence probe reports the measured rate, which is what the publisher adopts.
func TestCadenceMeasuresRate(t *testing.T) {
	intervals := make([]float64, 120)
	for i := range intervals {
		intervals[i] = 1.0 / 60
	}
	verdict := classifyCadence(intervals)
	if !verdict.OK || !verdict.CFR {
		t.Fatalf("uniform 60fps must classify as CFR: %+v", verdict)
	}
	if math.Abs(verdict.Rate-60) > 0.5 {
		t.Fatalf("measured rate %v, want ~60", verdict.Rate)
	}
}

// TestShouldDeclareProgramStall pins the sparse-source rule: a stale media clock alone is not a
// stall when SRS still reports the publisher sending bytes. Without this, a healthy 1.5s-cadence
// source was declared stalled twice and silently switched to composite (fake frames).
func TestShouldDeclareProgramStall(t *testing.T) {
	cases := []struct {
		name                                 string
		mediaStale, bytesKnown, bytesAdvance bool
		want                                 bool
	}{
		{"media advancing", false, false, false, false},
		{"stale but bytes still growing", true, true, true, false},
		{"stale and bytes static", true, true, false, true},
		{"stale and bytes unknown", true, false, false, true},
	}
	for _, c := range cases {
		if got := shouldDeclareProgramStall(c.mediaStale, c.bytesKnown, c.bytesAdvance); got != c.want {
			t.Errorf("%v: got %v, want %v", c.name, got, c.want)
		}
	}
}
