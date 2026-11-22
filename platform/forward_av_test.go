package main

import (
	"math"
	"testing"
)

// The cumulative comparison is what detects clock divergence: over one 5s window packet
// quantisation would swamp the signal, over minutes it is negligible.
func TestAVClockSkewPerMin(t *testing.T) {
	// 2ms/s faster video over 5 minutes: (300.0 - 300.6) / 5 * 1000 = -120 ms/min.
	skew, ok := avClockSkewPerMin(0, 300.0, 0, 300.6, 5)
	if !ok || math.Abs(skew+120) > 1 {
		t.Fatalf("skew %v ok %v, want -120 ms/min", skew, ok)
	}

	// Equal advances: locked clocks.
	if skew, ok := avClockSkewPerMin(0, 300, 0, 300, 5); !ok || math.Abs(skew) > 0.001 {
		t.Fatalf("equal spans must be 0, got %v", skew)
	}

	// Less than a minute of baseline is not a verdict.
	if _, ok := avClockSkewPerMin(0, 10, 0, 10, 0.5); ok {
		t.Fatal("under one minute must not produce a verdict")
	}

	// A stalled track must not be reported as a rate difference.
	if _, ok := avClockSkewPerMin(0, 0.04, 0, 300, 5); ok {
		t.Fatal("a stalled track must not produce a skew")
	}
	// A track that advanced only a third of the elapsed time is stalled too.
	if _, ok := avClockSkewPerMin(0, 100, 0, 300, 5); ok {
		t.Fatal("a slow-advancing track must not be called a rate difference")
	}
}

// The delivery offset deliberately cannot see a constant content offset: with a fine audio cadence
// the comparison is against an audio packet that is essentially at the same instant, so an injected
// 40ms offset measures ~0. This test pins that limitation so nobody later reads the number as
// lip-sync.
func TestAVDeliveryOffsetIsNotLipSync(t *testing.T) {
	video := []float64{}
	audio := []float64{}
	for i := 0; i < 300; i++ {
		video = append(video, float64(i)/60+0.040)
	}
	for i := 0; i < 5000; i++ {
		audio = append(audio, float64(i)/1000)
	}

	median, ok := avDeliveryOffsetMS(video, audio)
	if !ok {
		t.Fatal("expected a verdict")
	}
	if math.Abs(median) > 2 {
		t.Fatalf("median %v: a content offset must not appear as a delivery offset", median)
	}

	if _, ok := avDeliveryOffsetMS(video[:2], audio); ok {
		t.Fatal("too few frames must not produce a verdict")
	}
}
