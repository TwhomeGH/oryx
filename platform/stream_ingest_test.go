package main

import (
	"testing"
	"time"
)

func TestExpectedAudioFramesPerSec(t *testing.T) {
	cases := []struct {
		rate    int
		profile string
		want    float64
	}{
		{48000, "LC", 46.875},
		{44100, "LC", 43.06640625},
		{48000, "HE", 23.4375},
		{48000, "HE-AAC", 23.4375},
		{0, "LC", 0},
	}
	for _, c := range cases {
		if got := expectedAudioFramesPerSec(c.rate, c.profile); got != c.want {
			t.Errorf("expectedAudioFramesPerSec(%d, %q)=%v, want %v", c.rate, c.profile, got, c.want)
		}
	}
}

func TestComputeIngestRates(t *testing.T) {
	prev := ingestSample{At: 1000, Audio: 1000, Video: 2000, Bytes: 1_000_000}
	cur := ingestSample{At: 1010, Audio: 1370, Video: 2490, Bytes: 4_250_000}

	got := computeIngestRates(prev, cur, 10*time.Second, 48000, "LC")
	if got.AudioRate != 37 {
		t.Fatalf("audio rate: want 37, got %v", got.AudioRate)
	}
	if got.VideoRate != 49 {
		t.Fatalf("video rate: want 49, got %v", got.VideoRate)
	}
	if got.Kbps != 2539.0625 {
		t.Fatalf("kbps: want 2539.0625, got %v", got.Kbps)
	}
	if got.Expected != 46.875 {
		t.Fatalf("expected: %v", got.Expected)
	}

	// A counter reset (republish) must not produce a negative rate.
	reset := computeIngestRates(cur, ingestSample{At: 1020, Audio: 10, Video: 20, Bytes: 1000},
		10*time.Second, 48000, "LC")
	if reset.AudioRate != 0 || reset.VideoRate != 0 || reset.Kbps != 0 {
		t.Fatalf("counter reset must yield zero rates, got %+v", reset)
	}

	// A too-short window is not divided by: it would amplify scheduling jitter into fake loss.
	short := computeIngestRates(prev, cur, 2*time.Second, 48000, "LC")
	if short.AudioRate != 0 {
		t.Fatalf("short window must not compute a rate, got %v", short.AudioRate)
	}
	// A 20s window is still burst-prone on a real publisher; the rate is only meaningful at 30s.
	bursty := computeIngestRates(prev, cur, 20*time.Second, 48000, "LC")
	if bursty.AudioRate != 0 {
		t.Fatalf("a sub-30s window must not compute a rate, got %v", bursty.AudioRate)
	}
}
