package main

import (
	"context"
	"errors"
	"testing"
)

func TestForwardProcessKilled(t *testing.T) {
	// Our own cancel kills FFmpeg with SIGKILL, which Go reports as "signal: killed".
	if !forwardProcessKilled(errors.New("signal: killed")) {
		t.Fatal("signal: killed must be treated as a deliberate stop")
	}
	// An exit status means FFmpeg terminated itself (e.g. the destination closed the session).
	if forwardProcessKilled(errors.New("exit status 187")) {
		t.Fatal("exit status must be treated as a failure")
	}
	if forwardProcessKilled(nil) {
		t.Fatal("nil error is not a kill")
	}
}

func TestNoteFanoutRestartStorm(t *testing.T) {
	v := &ForwardTask{Platform: "forwarding-test"}

	for i := 0; i < forwardFanoutStormCount; i++ {
		v.noteFanoutRestart(context.Background(), "program-switch")
	}

	if v.fanoutRestarts != forwardFanoutStormCount {
		t.Fatalf("restarts: want %d, got %d", forwardFanoutStormCount, v.fanoutRestarts)
	}
	if v.lastFanoutRestartReason != "program-switch" {
		t.Fatalf("last reason: %v", v.lastFanoutRestartReason)
	}

	var sawRestart, sawStorm bool
	for _, ev := range v.events {
		if ev.Name == "fanout-restart" {
			sawRestart = true
		}
		if ev.Name == "fanout-restart-storm" {
			sawStorm = true
		}
	}
	if !sawRestart || !sawStorm {
		t.Fatalf("events missing: restart=%v storm=%v", sawRestart, sawStorm)
	}
}

func TestFanoutRestartWindowExpires(t *testing.T) {
	v := &ForwardTask{Platform: "forwarding-test"}
	v.noteFanoutRestart(context.Background(), "program-switch")
	v.fanoutWindowStart = v.fanoutWindowStart.Add(-forwardFanoutStormWindow - 1)

	v.noteFanoutRestart(context.Background(), "program-switch")
	if v.fanoutRestartWindow != 1 {
		t.Fatalf("window must restart after the storm window: %d", v.fanoutRestartWindow)
	}
	if v.fanoutRestarts != 2 {
		t.Fatalf("total restarts: %d", v.fanoutRestarts)
	}
}
