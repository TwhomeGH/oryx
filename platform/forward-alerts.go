package main

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/go-redis/redis/v8"
	"github.com/ossrs/go-oryx-lib/errors"
	"github.com/ossrs/go-oryx-lib/logger"
)

// Alert storage. The alert list is the durable record of "something went wrong while nobody was
// watching"; a desktop notification is only a nudge on top of it.
const (
	SRS_FORWARD_ALERTS     = "SRS_FORWARD_ALERTS"
	SRS_FORWARD_ALERTS_ACK = "SRS_FORWARD_ALERTS_ACK"

	forwardAlertLimit = 500
	// Repeats of the same kind on the same target are folded into one record for this long, so a
	// retry loop cannot bury the rest of the history.
	forwardAlertCooldown = 5 * time.Minute
)

// ForwardAlert is one operational event worth surfacing outside the per-target detail view. Kind is
// a stable code translated by the UI; Message keeps the measured values.
type ForwardAlert struct {
	ID       string `json:"id"`
	At       string `json:"at"`
	LastAt   string `json:"lastAt,omitempty"`
	Platform string `json:"platform"`
	Label    string `json:"label"`
	Kind     string `json:"kind"`
	Severity string `json:"severity"`
	Message  string `json:"message"`
	Count    int    `json:"count"`
}

// emitForwardAlert appends an alert, folding a repeat of the same kind on the same target inside the
// cooldown window into the existing record.
func emitForwardAlert(ctx context.Context, alert ForwardAlert) {
	if rdb == nil {
		return
	}
	now := time.Now()
	alert.At = now.Format(time.RFC3339)
	alert.Count = 1
	alert.ID = fmt.Sprintf("%v-%v", now.UnixNano(), alert.Kind)

	items, err := rdb.LRange(ctx, SRS_FORWARD_ALERTS, 0, 19).Result()
	if err == nil {
		for i, raw := range items {
			var prev ForwardAlert
			if json.Unmarshal([]byte(raw), &prev) != nil {
				continue
			}
			if prev.Platform != alert.Platform || prev.Kind != alert.Kind {
				continue
			}
			last := prev.LastAt
			if last == "" {
				last = prev.At
			}
			when, err := time.Parse(time.RFC3339, last)
			if err != nil || now.Sub(when) > forwardAlertCooldown {
				break
			}
			prev.Count++
			prev.LastAt = alert.At
			if alert.Message != "" {
				prev.Message = alert.Message
			}
			if b, err := json.Marshal(prev); err == nil {
				if err := rdb.LSet(ctx, SRS_FORWARD_ALERTS, int64(i), string(b)).Err(); err == nil {
					return
				}
			}
			break
		}
	}

	b, err := json.Marshal(alert)
	if err != nil {
		return
	}
	if err := rdb.LPush(ctx, SRS_FORWARD_ALERTS, string(b)).Err(); err != nil && err != redis.Nil {
		logger.Wf(ctx, "ignore forward alert push err %+v", err)
		return
	}
	_ = rdb.LTrim(ctx, SRS_FORWARD_ALERTS, 0, forwardAlertLimit-1).Err()
}

// raiseAlert reports an alert for this target without blocking the forwarding path. The caller may
// hold the task lock, so the platform/label snapshot happens in the goroutine.
func (v *ForwardTask) raiseAlert(kind, severity, message string) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()

		platform, label := v.Platform, v.configSnapshot().Label
		if label == "" {
			label = platform
		}
		emitForwardAlert(ctx, ForwardAlert{
			Platform: platform, Label: label, Kind: kind, Severity: severity, Message: message,
		})
	}()
}

// queryForwardAlerts returns the alert history (newest first), the unread count and the last
// acknowledgement time. A platform filters the list but not the unread count, which is global.
func queryForwardAlerts(ctx context.Context, platform string, limit int) ([]ForwardAlert, int, string, error) {
	if rdb == nil {
		return nil, 0, "", errors.New("redis is not ready")
	}
	if limit <= 0 || limit > forwardAlertLimit {
		limit = 200
	}

	ackAt, _ := rdb.Get(ctx, SRS_FORWARD_ALERTS_ACK).Result()
	var ack time.Time
	if ackAt != "" {
		ack, _ = time.Parse(time.RFC3339, ackAt)
	}

	items, err := rdb.LRange(ctx, SRS_FORWARD_ALERTS, 0, forwardAlertLimit-1).Result()
	if err != nil && err != redis.Nil {
		return nil, 0, ackAt, errors.Wrapf(err, "lrange %v", SRS_FORWARD_ALERTS)
	}

	alerts := make([]ForwardAlert, 0, len(items))
	unread := 0
	for _, raw := range items {
		var a ForwardAlert
		if json.Unmarshal([]byte(raw), &a) != nil {
			continue
		}
		if a.Count == 0 {
			a.Count = 1
		}
		if alertTime(a).After(ack) {
			unread++
		}
		if platform != "" && a.Platform != platform {
			continue
		}
		if len(alerts) >= limit {
			continue
		}
		alerts = append(alerts, a)
	}
	return alerts, unread, ackAt, nil
}

// alertTime is the newest occurrence of an alert, which is what unread state is based on.
func alertTime(a ForwardAlert) time.Time {
	s := a.LastAt
	if s == "" {
		s = a.At
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

// ackForwardAlerts marks everything as read by moving the watermark to now.
func ackForwardAlerts(ctx context.Context) error {
	if rdb == nil {
		return errors.New("redis is not ready")
	}
	now := time.Now().Format(time.RFC3339)
	if err := rdb.Set(ctx, SRS_FORWARD_ALERTS_ACK, now, 0).Err(); err != nil {
		return errors.Wrapf(err, "set %v", SRS_FORWARD_ALERTS_ACK)
	}
	return nil
}

// alertMessage formats a value-bearing alert message consistently.
func alertMessage(format string, args ...interface{}) string {
	return fmt.Sprintf(format, args...)
}
