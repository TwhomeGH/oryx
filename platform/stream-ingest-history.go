package main

import (
	"context"
	"encoding/json"
	"time"

	"github.com/ossrs/go-oryx-lib/logger"
)

// Ingest history. The live ingest rate answers "what is happening now", but the incident that
// matters is reviewed afterwards ("was the source short at 21:58?"). Sampling the 60s rate every
// 10s into a bounded Redis ring keeps roughly two hours per stream, so the dips are inspectable
// without a packet capture or a live page.

// SRS_STREAM_INGEST_HISTORY is the Redis key prefix for the per-stream ingest-rate history ring.
const (
	SRS_STREAM_INGEST_HISTORY = "SRS_STREAM_INGEST_HISTORY:"
	// 720 points at one per 10s is about two hours.
	streamIngestHistoryMax    = 720
	streamIngestHistoryPeriod = 10 * time.Second
	streamIngestHistoryTTL    = 6 * time.Hour
)

// StreamIngestPoint is one history sample of the ingest rates.
type StreamIngestPoint struct {
	Time                string  `json:"time"`
	AudioPerSec         float64 `json:"audioPerSec"`
	VideoPerSec         float64 `json:"videoPerSec"`
	RecvKbps            float64 `json:"recvKbps"`
	ExpectedAudioPerSec float64 `json:"expectedAudioPerSec"`
	AudioRatio          float64 `json:"audioRatio"`
}

func streamIngestHistoryKey(stream string) string {
	return SRS_STREAM_INGEST_HISTORY + stream
}

// queryStreamIngestHistory returns the samples oldest first.
func queryStreamIngestHistory(ctx context.Context, stream string) []*StreamIngestPoint {
	if rdb == nil || stream == "" {
		return nil
	}
	raw, err := rdb.LRange(ctx, streamIngestHistoryKey(stream), 0, -1).Result()
	if err != nil {
		return nil
	}
	points := make([]*StreamIngestPoint, 0, len(raw))
	for _, item := range raw {
		var p StreamIngestPoint
		if json.Unmarshal([]byte(item), &p) == nil {
			points = append(points, &p)
		}
	}
	return points
}

// recordStreamIngestHistory appends the current 60s-window rates. A stream that has not accumulated
// the window yet reports zeros and is skipped, so the history never contains fake points.
func recordStreamIngestHistory(ctx context.Context) {
	if rdb == nil {
		return
	}
	for _, ing := range queryStreamIngest(ctx) {
		if ing == nil || (ing.AudioPerSec <= 0 && ing.VideoPerSec <= 0) {
			continue
		}
		point := StreamIngestPoint{
			Time:                time.Now().Format(time.RFC3339),
			AudioPerSec:         ing.AudioPerSec,
			VideoPerSec:         ing.VideoPerSec,
			RecvKbps:            ing.RecvKbps,
			ExpectedAudioPerSec: ing.ExpectedAudioPerSec,
			AudioRatio:          ing.AudioRatio,
		}
		body, err := json.Marshal(&point)
		if err != nil {
			continue
		}
		key := streamIngestHistoryKey(ing.Stream)
		if err := rdb.RPush(ctx, key, string(body)).Err(); err != nil {
			logger.Wf(ctx, "ingest history push %v err %v", ing.Stream, err)
			continue
		}
		_ = rdb.LTrim(ctx, key, -streamIngestHistoryMax, -1).Err()
		_ = rdb.Expire(ctx, key, streamIngestHistoryTTL).Err()
	}
}

// startStreamIngestHistory samples in the background so history exists even when nobody has the
// console open.
func startStreamIngestHistory(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(streamIngestHistoryPeriod)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				recordStreamIngestHistory(ctx)
			}
		}
	}()
}
