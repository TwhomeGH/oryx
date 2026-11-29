package main

import (
	"sort"
	"time"
)

// streamReconnectGap is how long a publisher may be away before the stream is considered
// restarted instead of reconnected. OBS and similar encoders reconnect within a second or two,
// and the audience sees no interruption, so those must not reset the reported stream uptime.
const streamReconnectGap = 60 * time.Second

// StreamUptime separates the two durations that the console used to conflate:
//
//   - SessionStartedAt: the current publisher TCP connection (SRS clients[].alive), which restarts
//     on every republish;
//   - ContinuousSince: the first publish of a run whose republish gaps are all <= streamReconnectGap,
//     which is what a viewer experiences as one continuous broadcast.
//
// Both are timestamps rather than durations so the UI can keep counting between polls.
type StreamUptime struct {
	// Stream is the "app/stream" key used by the lifecycle events.
	Stream string `json:"stream"`
	// Live is true only when the newest recorded event is a publish.
	Live bool `json:"live"`
	// SessionStartedAt is the current publisher connection, RFC3339. Empty when not live.
	SessionStartedAt string `json:"sessionStartedAt,omitempty"`
	// ContinuousSince is the start of the current continuous run, RFC3339.
	ContinuousSince string `json:"continuousSince,omitempty"`
	// Reconnects counts short republishes folded into the continuous run.
	Reconnects int `json:"reconnects"`
}

// computeStreamUptime derives per-stream uptime from the newest-first lifecycle events
// (SRS_STREAM_EVENTS). Events with other actions, or without a parsable timestamp, are ignored.
func computeStreamUptime(events []map[string]string) []*StreamUptime {
	type marker struct {
		kind string // on_publish or on_unpublish
		at   time.Time
	}

	// Events are stored newest-first; group while preserving that order per stream.
	groups := make(map[string][]marker)
	var order []string
	for _, ev := range events {
		kind := ev["event"]
		if kind != "on_publish" && kind != "on_unpublish" {
			continue
		}
		key := ev["stream"]
		if key == "" {
			continue
		}
		at, err := time.Parse(time.RFC3339, ev["time"])
		if err != nil {
			continue
		}
		if _, ok := groups[key]; !ok {
			order = append(order, key)
		}
		groups[key] = append(groups[key], marker{kind: kind, at: at})
	}

	out := make([]*StreamUptime, 0, len(order))
	for _, key := range order {
		marks := groups[key]
		if len(marks) == 0 || marks[0].kind != "on_publish" {
			continue // offline: nothing to report for a live row
		}

		u := &StreamUptime{
			Stream:           key,
			Live:             true,
			SessionStartedAt: marks[0].at.Format(time.RFC3339),
			ContinuousSince:  marks[0].at.Format(time.RFC3339),
		}

		// Walk older pairs: (publish N, unpublish N-1). The offline gap of session N is the time
		// between that unpublish and its own publish; a short one means the stream never really
		// stopped, so the run continues into the older session.
		for i := 0; i+2 < len(marks); i += 2 {
			if marks[i].kind != "on_publish" || marks[i+1].kind != "on_unpublish" {
				break
			}
			offline := marks[i].at.Sub(marks[i+1].at)
			if offline < 0 || offline > streamReconnectGap {
				break
			}
			if marks[i+2].kind != "on_publish" {
				break
			}
			u.Reconnects++
			u.ContinuousSince = marks[i+2].at.Format(time.RFC3339)
		}

		out = append(out, u)
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Stream < out[j].Stream })
	return out
}
