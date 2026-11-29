package main

import (
	"testing"
)

func TestComputeStreamUptime(t *testing.T) {
	ev := func(kind, stream, ts string) map[string]string {
		return map[string]string{"event": kind, "stream": stream, "time": ts}
	}

	events := []map[string]string{
		// current session started 09:25:27 after a 3s gap -> still one continuous stream
		ev("on_publish", "live/livestream", "2026-11-29T09:25:27+08:00"),
		ev("on_unpublish", "live/livestream", "2026-11-29T09:25:24+08:00"),
		ev("on_publish", "live/livestream", "2026-11-29T09:10:42+08:00"),
		ev("on_unpublish", "live/livestream", "2026-11-29T09:10:40+08:00"),
		ev("on_publish", "live/livestream", "2026-11-29T09:07:57+08:00"),
		ev("on_unpublish", "live/livestream", "2026-11-29T09:07:56+08:00"),
		ev("on_publish", "live/livestream", "2026-11-29T08:49:35+08:00"),
		// a long gap ends the continuous run: keep only the part above
		ev("on_unpublish", "live/livestream", "2026-11-29T07:30:00+08:00"),
		ev("on_publish", "live/livestream", "2026-11-29T07:00:00+08:00"),
		// offline stream: newest event is unpublish -> not reported as live
		ev("on_unpublish", "live/offline", "2026-11-29T09:00:00+08:00"),
		ev("on_publish", "live/offline", "2026-11-29T08:00:00+08:00"),
		// unrelated events are ignored
		ev("kick", "live/livestream", "2026-11-29T08:50:00+08:00"),
		ev("on_publish", "live/badtime", "not-a-time"),
	}

	got := computeStreamUptime(events)
	if len(got) != 1 {
		t.Fatalf("want 1 live stream, got %d: %+v", len(got), got)
	}
	u := got[0]
	if u.Stream != "live/livestream" || !u.Live {
		t.Fatalf("unexpected stream: %+v", u)
	}
	if u.SessionStartedAt != "2026-11-29T09:25:27+08:00" {
		t.Fatalf("session start: %v", u.SessionStartedAt)
	}
	if u.ContinuousSince != "2026-11-29T08:49:35+08:00" {
		t.Fatalf("continuous since: %v", u.ContinuousSince)
	}
	if u.Reconnects != 3 {
		t.Fatalf("reconnects: %d", u.Reconnects)
	}
}

func TestComputeStreamUptimeEndsOnLongGap(t *testing.T) {
	ev := func(kind, ts string) map[string]string {
		return map[string]string{"event": kind, "stream": "live/x", "time": ts}
	}
	events := []map[string]string{
		ev("on_publish", "2026-11-29T10:00:00+08:00"),
		ev("on_unpublish", "2026-11-29T09:58:59+08:00"), // 61s offline: past the reconnect window
		ev("on_publish", "2026-11-29T09:00:00+08:00"),
	}
	u := computeStreamUptime(events)[0]
	if u.Reconnects != 0 || u.ContinuousSince != "2026-11-29T10:00:00+08:00" {
		t.Fatalf("a long gap must start a new run: %+v", u)
	}
}
