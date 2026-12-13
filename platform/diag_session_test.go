package main

import (
	"testing"
	"time"
)

// A window with normal AAC spacing and matching arrival times is healthy: content is 46.9/s and
// delivery/content is ~1.0, so nothing is reported.
func TestDiagWindowHealthy(t *testing.T) {
	w := &diagWindowBuilder{expected: 48000.0 / 1024}
	start := time.Now()
	for i := 0; i < 470; i++ {
		at := start.Add(time.Duration(i) * 21333 * time.Microsecond)
		w.addAudio(int64(i)*21+1000, 200, at)
	}
	got := w.finish(start, start.Add(10*time.Second))
	if got == nil {
		t.Fatal("finish returned nil")
	}
	if got.ContentPerSec < 46 || got.ContentPerSec > 48 {
		t.Fatalf("contentPerSec = %v, want ~46.9", got.ContentPerSec)
	}
	if got.Backlog {
		t.Fatalf("a normal reader must not be marked as catch-up: %+v", got)
	}
	if len(got.Anomalies) != 0 {
		t.Fatalf("anomalies = %v, want none", got.Anomalies)
	}
}

// The same media read faster than it is produced is a reader draining SRS's cache. It must be flagged
// as backlog and must not turn into an audio-ratio fault.
func TestDiagWindowBacklog(t *testing.T) {
	w := &diagWindowBuilder{expected: 48000.0 / 1024}
	start := time.Now()
	for i := 0; i < 470; i++ {
		// 21ms of media per tag, but two tags arrive every 10ms while draining.
		at := start.Add(time.Duration(i) * 10 * time.Millisecond)
		w.addAudio(int64(i)*21, 200, at)
	}
	got := w.finish(start, start.Add(time.Second*2))
	if got == nil {
		t.Fatal("finish returned nil")
	}
	if !got.Backlog {
		t.Fatalf("expected backlog, got %+v", got)
	}
	if got.DeliveryRatio <= 1.5 {
		t.Fatalf("deliveryContentRatio = %v, want >1.5", got.DeliveryRatio)
	}
	if len(got.Anomalies) != 0 {
		t.Fatalf("backlog must not be a content anomaly: %v", got.Anomalies)
	}
}

func TestDiagAACRate(t *testing.T) {
	// AAC-LC 48kHz: 0x11 0x90 carries AOT=2 and sampling index 3.
	payload := []byte{0xAF, 0x00, 0x11, 0x90}
	if got := diagAACRate(payload); got != 48000 {
		t.Fatalf("rate = %v, want 48000", got)
	}
	// AAC-LC 44.1kHz: index 4.
	payload = []byte{0xAF, 0x00, 0x12, 0x10}
	if got := diagAACRate(payload); got != 44100 {
		t.Fatalf("rate = %v, want 44100", got)
	}
	if got := diagAACRate([]byte{0xAF, 0x00}); got != 0 {
		t.Fatalf("short config = %v, want 0", got)
	}
}
