package main

import "testing"

// queryStatus holds the task lock for its whole body, so the snapshot must not try to take it again.
// This is a regression guard for the deadlock that made the status API hang (2026-11-23).
func TestRejectionSnapshotLocked(t *testing.T) {
	v := &ForwardTask{}
	v.noteRejection("connect", "Connection refused")

	v.lock.Lock()
	snap := v.rejectionSnapshotLocked()
	v.lock.Unlock()

	if len(snap) != 1 || snap["connect"].Count != 1 {
		t.Fatalf("locked snapshot wrong: %+v", snap)
	}

	// The locking variant must also work when the caller does not hold the lock.
	if got := v.rejectionSnapshot(); len(got) != 1 {
		t.Fatalf("snapshot wrong: %+v", got)
	}
}
