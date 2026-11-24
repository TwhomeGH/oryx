package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// TestPruneForwardOrigin pins the retention rule: newest N files survive, older ones are removed.
// The archive is opt-in and disk-hungry, so an unbounded directory here would be a real outage risk.
func TestPruneForwardOrigin(t *testing.T) {
	dir := t.TempDir()
	names := []string{"20260101-000001.flv", "20260101-000002.flv", "20260101-000003.flv", "20260101-000004.flv"}
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	pruneForwardOrigin(context.Background(), dir, 2)

	left, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 2 {
		t.Fatalf("kept %v files, want 2", len(left))
	}
	for _, e := range left {
		if e.Name() != names[2] && e.Name() != names[3] {
			t.Errorf("kept %v, want only the newest two", e.Name())
		}
	}
}
