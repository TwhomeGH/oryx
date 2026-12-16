package main

import (
	"context"
	"testing"
)

func TestFinishCoreSelftestSetsVerdict(t *testing.T) {
	coreSelftestMu.Lock()
	old := coreSelftestCurrent
	coreSelftestCurrent = &coreSelftestResult{
		Running: true,
		Passed:  2,
		Failed:  0,
		Skipped: 1,
		Steps:   []coreSelftestStep{{ID: "identity.versions", OK: true}},
	}
	coreSelftestMu.Unlock()
	defer func() {
		coreSelftestMu.Lock()
		coreSelftestCurrent = old
		coreSelftestMu.Unlock()
	}()

	finishCoreSelftest()
	snap := coreSelftestSnapshot(context.Background())
	if snap.Running {
		t.Fatalf("running = true, want false")
	}
	if snap.Verdict != "passed" {
		t.Fatalf("verdict = %q, want passed", snap.Verdict)
	}
	if snap.FinishedAt == "" {
		t.Fatalf("finishedAt is empty")
	}

	coreSelftestMu.Lock()
	coreSelftestCurrent = &coreSelftestResult{Running: true, Passed: 1, Failed: 1}
	coreSelftestMu.Unlock()
	finishCoreSelftest()
	snap = coreSelftestSnapshot(context.Background())
	if snap.Verdict != "failed" {
		t.Fatalf("verdict = %q, want failed", snap.Verdict)
	}
}
