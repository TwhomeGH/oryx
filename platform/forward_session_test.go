package main

import "testing"

// A run that failed before producing output is the one worth keeping; a run that only waited for a
// source is noise. Regression for the missing record of the 2026-11-22 RStream failure.
func TestShouldSaveForwardSession(t *testing.T) {
	cases := []struct {
		name                 string
		forwarded, attempted bool
		want                 bool
	}{
		{"idle wait for source", false, false, false},
		{"failed after starting a fanout", false, true, true},
		{"forwarded normally", true, false, true},
		{"forwarded and attempted", true, true, true},
	}
	for _, tc := range cases {
		if got := shouldSaveForwardSession(tc.forwarded, tc.attempted); got != tc.want {
			t.Fatalf("%v: got %v want %v", tc.name, got, tc.want)
		}
	}
}
