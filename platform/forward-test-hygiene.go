package main

import (
	"strings"
	"time"
)

// Test-target hygiene. A target created by the test tools carries a "TEST " label prefix. Tests are
// meant to be short-lived, but a forgotten enabled test target keeps publishing to a local stream
// (and holds the program bus) long after the test ended, which pollutes real diagnostics and wastes
// resources. Relying on the operator to disable it every time is a design defect, so the platform
// enforces two rules instead:
//   - a TEST target is never auto-started after a restart (it must be re-enabled explicitly),
//   - a TEST target stops 2 minutes after its source goes offline, regardless of the global policy.
const (
	forwardTestLabelPrefix = "TEST "
	forwardTestOfflineStop = 2 * time.Minute
)

// forwardIsTestTarget reports whether a target was created by a test tool.
func forwardIsTestTarget(label string) bool {
	return strings.HasPrefix(strings.TrimSpace(label), forwardTestLabelPrefix)
}

// forwardOfflineStopPolicy resolves the offline auto-stop for one target. TEST targets always use
// the short limit: a test that lost its source is over, and keeping a publisher alive only hides the
// failure. Production targets keep the operator's global policy.
func forwardOfflineStopPolicy(globalEnabled bool, globalMinutes int, test bool) (enabled bool, limit time.Duration) {
	if test {
		return true, forwardTestOfflineStop
	}
	if !globalEnabled || globalMinutes <= 0 {
		return false, 0
	}
	return true, time.Duration(globalMinutes) * time.Minute
}
