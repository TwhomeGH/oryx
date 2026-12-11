package main

import "testing"

func TestRestartForAbnormalSpeed(t *testing.T) {
	h := &FFmpegHeartbeat{veryFastSpeedCount: 99, verySlowSpeedCount: 0}
	if !h.restartForAbnormalSpeed(30, false) {
		t.Fatal("enabled guard must restart on sustained fast speed")
	}

	h.DisableSpeedGuard = true
	if h.restartForAbnormalSpeed(30, false) {
		t.Fatal("fanout disables the speed guard; a fast source timeline is not a relay fault")
	}
	if !h.restartForAbnormalSpeed(30, true) {
		t.Fatal("the duration timeout must still apply when the speed guard is disabled")
	}

	h.DisableSpeedGuard = false
	h.veryFastSpeedCount = 0
	h.verySlowSpeedCount = 99
	if !h.restartForAbnormalSpeed(30, false) {
		t.Fatal("enabled guard must restart on sustained slow speed")
	}
}
