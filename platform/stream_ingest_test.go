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
	// A 60s window: 46.87 audio/s, 49 video/s, 2539 kbps.
	prev := ingestSample{At: 1000, Audio: 1000, Video: 2000, Bytes: 1_000_000}
	cur := ingestSample{At: 1060, Audio: 3812, Video: 4940, Bytes: 20_500_000}

	got := computeIngestRates(prev, cur, 60*time.Second, 48000, "LC")
	if diff := got.AudioRate - 46.8666666; diff > 0.001 || diff < -0.001 {
		t.Fatalf("audio rate: want 46.87, got %v", got.AudioRate)
	}
	if got.VideoRate != 49 {
		t.Fatalf("video rate: want 49, got %v", got.VideoRate)
	}
	if diff := got.Kbps - 2539.0625; diff > 0.01 || diff < -0.01 {
		t.Fatalf("kbps: want 2539.06, got %v", got.Kbps)
	}
	if got.Expected != 46.875 {
		t.Fatalf("expected: %v", got.Expected)
	}

	// A counter reset (republish) must not produce a negative rate.
	reset := computeIngestRates(cur, ingestSample{At: 1120, Audio: 10, Video: 20, Bytes: 1000},
		60*time.Second, 48000, "LC")
	if reset.AudioRate != 0 || reset.VideoRate != 0 || reset.Kbps != 0 {
		t.Fatalf("counter reset must yield zero rates, got %+v", reset)
	}

	// A baseline captured before the publisher connected must not make the stream look short.
	prePublish := computeIngestRates(ingestSample{At: 900}, cur, 60*time.Second, 48000, "LC")
	if prePublish.AudioRate != 0 || prePublish.VideoRate != 0 {
		t.Fatalf("pre-publish baseline must not produce a rate, got %+v", prePublish)
	}

	// Sub-60s windows are burst-prone on a real publisher; they must not produce a rate.
	for _, d := range []time.Duration{20 * time.Second, 45 * time.Second} {
		if short := computeIngestRates(prev, cur, d, 48000, "LC"); short.AudioRate != 0 {
			t.Fatalf("%v window must not compute a rate, got %v", d, short.AudioRate)
		}
	}
}

func TestShouldRestartIngestBaseline(t *testing.T) {
	if !shouldRestartIngestBaseline(ingestSample{}, ingestSample{Audio: 10}) {
		t.Fatal("first observation must start a baseline")
	}
	if !shouldRestartIngestBaseline(ingestSample{At: 1}, ingestSample{Audio: 10, Video: 5}) {
		t.Fatal("counters that only started advancing must restart the baseline")
	}
	if shouldRestartIngestBaseline(ingestSample{At: 1, Audio: 5}, ingestSample{Audio: 10}) {
		t.Fatal("an advancing baseline must be kept")
	}
}
