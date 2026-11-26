package main

import (
	"testing"
	"time"
)

// TestForwardTestHygiene pins the two rules that keep a forgotten test target from lingering:
// the TEST label predicate, and the short offline-stop policy that ignores the global setting.
func TestForwardTestHygiene(t *testing.T) {
	if !forwardIsTestTarget("TEST quick (copy)") {
		t.Error("TEST-prefixed label not recognised")
	}
	for _, label := range []string{"RStream", "Twitch", "test lower", ""} {
		if forwardIsTestTarget(label) {
			t.Errorf("%q wrongly treated as a test target", label)
		}
	}

	if on, limit := forwardOfflineStopPolicy(false, 0, true); !on || limit != forwardTestOfflineStop {
		t.Errorf("test target must always stop, got %v %v", on, limit)
	}
	if on, limit := forwardOfflineStopPolicy(false, 5, false); on {
		t.Errorf("production target stopped with the policy off, %v", limit)
	}
	if on, limit := forwardOfflineStopPolicy(true, 7, false); !on || limit != 7*time.Minute {
		t.Errorf("production policy not honoured, got %v %v", on, limit)
	}
}
