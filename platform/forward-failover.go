package main

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/go-redis/redis/v8"
	"github.com/ossrs/go-oryx-lib/errors"
	"github.com/ossrs/go-oryx-lib/logger"
)

// SRS_FORWARD_SOURCE_CONF holds per-source failover overrides, keyed by "app/stream". The program
// bus is per source, so hold (direct relay) vs slate (composite) is a property of the source; a
// per-target setting could never be honoured when several targets share one source.
const SRS_FORWARD_SOURCE_CONF = "SRS_FORWARD_SOURCE_CONF"

// forwardSourceFailoverOverride returns the override for a source, or "" when it inherits.
func forwardSourceFailoverOverride(ctx context.Context, app, stream string) string {
	if rdb == nil || app == "" || stream == "" {
		return ""
	}
	b, err := rdb.HGet(ctx, SRS_FORWARD_SOURCE_CONF, app+"/"+stream).Result()
	if err != nil && err != redis.Nil {
		logger.Wf(ctx, "ignore forward source failover get err %+v", err)
		return ""
	}
	if b == "" {
		return ""
	}
	var conf struct {
		Failover string `json:"failover"`
	}
	if json.Unmarshal([]byte(b), &conf) != nil {
		return ""
	}
	if conf.Failover != forwardFailoverSlate {
		if conf.Failover == forwardFailoverHold {
			return forwardFailoverHold
		}
		return ""
	}
	return forwardFailoverSlate
}

// forwardSourceFailoverSave writes (or clears, with mode=="") the override for a source.
func forwardSourceFailoverSave(ctx context.Context, app, stream, mode string) error {
	if rdb == nil {
		return errors.New("redis is not ready")
	}
	key := app + "/" + stream
	if key == "/" || app == "" || stream == "" {
		return errors.Errorf("invalid source %v", key)
	}
	if mode == "" {
		return rdb.HDel(ctx, SRS_FORWARD_SOURCE_CONF, key).Err()
	}
	if mode != forwardFailoverHold && mode != forwardFailoverSlate {
		return errors.Errorf("invalid failover=%v", mode)
	}
	b, err := json.Marshal(map[string]string{"failover": mode})
	if err != nil {
		return errors.Wrapf(err, "marshal")
	}
	return rdb.HSet(ctx, SRS_FORWARD_SOURCE_CONF, key, string(b)).Err()
}

// resolveFailoverMode is the single resolution rule: source override > global default > hold.
func resolveFailoverMode(source, global string) string {
	if source == forwardFailoverSlate {
		return forwardFailoverSlate
	}
	if source == forwardFailoverHold {
		return forwardFailoverHold
	}
	if global == forwardFailoverSlate {
		return forwardFailoverSlate
	}
	return forwardFailoverHold
}

// forwardSlateFailoverConfigured reports whether the stored global config actually carries the
// failover field. Without it, "hold" is a synthesised default and reporting it as a configured
// policy would be misleading.
func forwardSlateFailoverConfigured(ctx context.Context) bool {
	if rdb == nil {
		return false
	}
	b, err := rdb.Get(ctx, SRS_FORWARD_SLATE).Result()
	if err != nil || b == "" {
		return false
	}
	var raw map[string]interface{}
	if json.Unmarshal([]byte(b), &raw) != nil {
		return false
	}
	_, ok := raw["failover"]
	return ok
}

// resolveForwardFailover resolves the mode for a source and reports which level decided it.
func resolveForwardFailover(ctx context.Context, app, stream string) (mode, level string) {
	source := forwardSourceFailoverOverride(ctx, app, stream)
	mode = resolveFailoverMode(source, forwardSlateConfigLoad(ctx).Failover)
	switch {
	case source != "":
		level = "source"
	case forwardSlateFailoverConfigured(ctx):
		level = "global"
	default:
		level = "default"
	}
	return mode, level
}

// describeFailoverSource is used in events/diagnostics.
func describeFailoverSource(app, stream, mode, level string) string {
	return fmt.Sprintf("%v/%v mode=%v level=%v", app, stream, mode, level)
}
