package main

import (
	"testing"
	"time"
)

// Unread state must follow the newest occurrence: a folded repeat after the acknowledgement has to
// count as unread again, otherwise a recurring outage looks already handled.
func TestForwardAlertTime(t *testing.T) {
	first := ForwardAlert{At: "2026-11-22T10:00:00+08:00"}
	if got := alertTime(first).Format(time.RFC3339); got != "2026-11-22T10:00:00+08:00" {
		t.Fatalf("no lastAt must use at, got %v", got)
	}

	folded := ForwardAlert{At: "2026-11-22T10:00:00+08:00", LastAt: "2026-11-22T10:05:00+08:00"}
	if got := alertTime(folded).Format(time.RFC3339); got != "2026-11-22T10:05:00+08:00" {
		t.Fatalf("lastAt must win, got %v", got)
	}

	if !alertTime(ForwardAlert{At: "nonsense"}).IsZero() {
		t.Fatal("an unparsable timestamp must be zero, not now")
	}
}
