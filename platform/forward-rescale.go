package main

import "time"

// Timeline rescaling. The source's timestamps can run faster (or slower) than the wall clock while
// the frames themselves arrive in real time - measured live on 2026-11-26: 58fps of frames whose
// timestamps advanced 45fps of media per second (1.29x). A `-c copy` relay forwards that faithfully,
// so a destination platform playing at wall-clock speed accumulates an unbounded backlog.
//
// Rescaling divides every timestamp by the measured multiple (`-itsscale`), which changes the
// timeline only: the picture is never re-encoded, and audio is scaled by the same factor so the A/V
// relationship is preserved.
const (
	// timelineRescaleTolerance is how far the measured rate may drift before it is acted on. It is
	// the same 5% the detector uses; smaller differences are ffmpeg's 1s media-time granularity.
	timelineRescaleTolerance = 0.05
	// timelineRescaleSustained is how long a deviation must persist before auto mode acts. The rate
	// itself needs 120s of samples, so this is an additional confirmation, not the only gate.
	timelineRescaleSustained = 90 * 1000 // milliseconds, kept numeric so the rule stays testable
	// timelineRescaleMin/Max bound the plausible multiple; outside this range the measurement or the
	// configuration is wrong and rescaling would do more harm than good.
	// timelineRescaleRevertTolerance is tighter than the apply tolerance on purpose: a source
	// hovering around 1.05x would otherwise apply at >5% and revert at <=5%, republishing every
	// few minutes. Inside 2-5% the current state is held.
	timelineRescaleRevertTolerance = 0.02
	timelineRescaleMin = 0.5
	timelineRescaleMax = 2.0
	// Auto mode only corrects a FAST source. A measured rate below 1.0 means media time advances
	// slower than the wall clock (stalls, gaps, or a corrupt sample), and rescaling that would slow
	// the timeline further; the 2026-12-11 incident produced factor 1.92 from a 0.52 reading.
	// The upper bound stays at timelineRescaleMax: a live 1.63x source is legitimate (measured on
	// 2026-12-11 with setpts-based synthetic input) and must still be corrected.
)

// timelineRescaleTarget returns the timestamp factor to apply (1 means none). A zero result means
// "no rescaling". mode "" is treated as auto, matching the stored default.
func timelineRescaleTarget(mode string, measured, manual float64) float64 {
	if mode == "" {
		mode = "auto"
	}
	switch mode {
	case "manual":
		if manual >= timelineRescaleMin && manual <= timelineRescaleMax &&
			timelineRescaleDeviation(manual) > timelineRescaleTolerance {
			return 1 / manual
		}
		return 0
	case "auto":
		// Fast only, and within the plausible range: a reading outside [1.05, 1.6] is measurement
		// noise or a stalled source, not something a timestamp rewrite can fix.
		if measured > 1+timelineRescaleTolerance && measured <= timelineRescaleMax {
			return 1 / measured
		}
		return 0
	}
	return 0 // off
}

// timelineRescaleDeviation is |rate-1|, with a non-positive rate reported as 0 (not measurable).
func timelineRescaleDeviation(rate float64) float64 {
	if rate <= 0 {
		return 0
	}
	d := rate - 1
	if d < 0 {
		d = -d
	}
	return d
}

// timelineRescaleChanged reports whether a freshly decided factor differs enough from the applied one
// to justify a republish (which costs the downstream a short gap). The bar is high on purpose.
func timelineRescaleChanged(applied, target float64) bool {
	if applied == 0 && target == 0 {
		return false
	}
	if applied == 0 || target == 0 {
		return true
	}
	d := applied - target
	if d < 0 {
		d = -d
	}
	// 10% is deliberate: the source-rate measurement carries a few percent of noise (frames vs
	// media seconds), and a 2% threshold republished every 30s during the first live test.
	return d/applied > 0.10
}


// timelineRescaleDecision returns the factor to keep or apply, given how long the measurement has
// been deviating (fast) or normal. Both directions require the sustained window: the previous code
// reverted to "no scaling" the moment one sample looked normal, which republished the program every
// 30-90 seconds and produced the 0.52x -> 1.92x oscillation observed on 2026-12-11.
func timelineRescaleDecision(mode string, applied, sourceRate, manual float64,
	deviateFor, normalFor time.Duration) (target float64) {
	if mode == "" {
		mode = "auto"
	}
	if mode == "manual" {
		return timelineRescaleTarget(mode, sourceRate, manual)
	}
	if mode != "auto" || sourceRate <= 0 {
		return applied
	}

	sustained := time.Duration(timelineRescaleSustained) * time.Millisecond
	if timelineRescaleDeviation(sourceRate) > timelineRescaleTolerance {
		if deviateFor >= sustained {
			return timelineRescaleTarget("auto", sourceRate, 0)
		}
		return applied
	}
	if timelineRescaleDeviation(sourceRate) <= timelineRescaleRevertTolerance && normalFor >= sustained {
		return 0
	}
	return applied
}
