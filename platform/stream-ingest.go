package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/ossrs/go-oryx-lib/errors"
	"github.com/ossrs/go-oryx-lib/logger"
)

// Ingest telemetry. SRS exposes cumulative per-stream counters, but a cumulative number cannot
// answer "is the source sending the expected audio packet rate". Sampling the counters over a window
// does: a 48kHz AAC-LC source must deliver 46.875 audio frames/s, and the App's own counters only
// describe what it believes it sent. Measured 2026-12-12: a stream the App reported at 46-49/s
// arrived at 37-38/s, and the RTMP and HTTP-FLV consumers agreed with the SRS counter, so the loss
// was upstream of Oryx; this block makes that comparison visible without a packet capture.

// SRS_CACHE_STREAM_INGEST holds the previous counter sample and computed rates per stream.
const (
	// SRS_CACHE_STREAM_INGEST holds the previous counter sample and the computed rates per stream.
	SRS_CACHE_STREAM_INGEST = "SRS_CACHE_STREAM_INGEST"
	// streamIngestMinWindow is the shortest counter window worth dividing by. SRS counters arrive in
	// bursts as the publisher flushes: measured on one healthy 48kHz stream, a 6s window read 165/s,
	// a 10s window 70/s and a 60s window exactly 46.88/s (the expected rate), while the consumer saw
	// 46.86/s. Thirty seconds still read 54.8/s on the same stream, so the window is 60s: the
	// publisher flushes in bursts longer than 30s and only a minute averages them out.
	streamIngestMinWindow = 60 * time.Second
)

// StreamIngest is the ingest-side view of one live stream, returned by mgmt/streams/query.
type StreamIngest struct {
	Stream              string  `json:"stream"`
	AudioPerSec         float64 `json:"audioPerSec"`
	VideoPerSec         float64 `json:"videoPerSec"`
	RecvKbps            float64 `json:"recvKbps"`
	ExpectedAudioPerSec float64 `json:"expectedAudioPerSec"`
	AudioRatio          float64 `json:"audioRatio"`
	At                  string  `json:"at"`
}

type srsStreamCounters struct {
	App         string `json:"app"`
	Name        string `json:"name"`
	AudioFrames int64  `json:"audio_frames"`
	VideoFrames int64  `json:"video_frames"`
	RecvBytes   int64  `json:"recv_bytes"`
	Audio       struct {
		Codec      string `json:"codec"`
		SampleRate int    `json:"sample_rate"`
		Profile    string `json:"profile"`
	} `json:"audio"`
}

type ingestSample struct {
	At        int64   `json:"at"`
	Audio     int64   `json:"audio"`
	Video     int64   `json:"video"`
	Bytes     int64   `json:"bytes"`
	AudioRate float64 `json:"audioRate"`
	VideoRate float64 `json:"videoRate"`
	Kbps      float64 `json:"kbps"`
	Expected  float64 `json:"expected"`
}

// expectedAudioFramesPerSec is the AAC frame rate implied by the stream's own audio config.
// AAC-LC uses 1024 samples per frame; HE-AAC/SBR doubles it.
func expectedAudioFramesPerSec(sampleRate int, profile string) float64 {
	if sampleRate <= 0 {
		return 0
	}
	frame := 1024.0
	p := strings.ToUpper(profile)
	if strings.Contains(p, "HE") || strings.Contains(p, "SBR") || strings.Contains(p, "PS") {
		frame = 2048
	}
	return float64(sampleRate) / frame
}

// computeIngestRates divides the counter delta by the wall time. A counter that went backwards means
// the publisher republished, so the rates are restarted instead of going negative.
func computeIngestRates(prev, cur ingestSample, dt time.Duration, sampleRate int, profile string) ingestSample {
	out := ingestSample{
		At: cur.At, Audio: cur.Audio, Video: cur.Video, Bytes: cur.Bytes,
		Expected: expectedAudioFramesPerSec(sampleRate, profile),
	}
	if dt < streamIngestMinWindow || prev.At == 0 {
		return out
	}
	// A baseline captured before the publisher connected holds zeros; dividing across that gap
	// makes a healthy 46.9/s stream read 39/s (measured with a source that started mid-window).
	// Restart the baseline instead of counting idle time as missing packets.
	if prev.Audio == 0 && prev.Video == 0 {
		return out
	}
	secs := dt.Seconds()
	if cur.Audio >= prev.Audio {
		out.AudioRate = float64(cur.Audio-prev.Audio) / secs
	}
	if cur.Video >= prev.Video {
		out.VideoRate = float64(cur.Video-prev.Video) / secs
	}
	if cur.Bytes >= prev.Bytes {
		out.Kbps = float64(cur.Bytes-prev.Bytes) * 8 / 1024 / secs
	}
	return out
}

// shouldRestartIngestBaseline reports whether the stored sample cannot be used as a baseline.
// SRS can list a fresh stream before its frame counters advance (observed: recv_bytes growing while
// audio_frames/video_frames stayed 0), which would otherwise be averaged as missing packets until
// the next window.
func shouldRestartIngestBaseline(prev, cur ingestSample) bool {
	if prev.At == 0 {
		return true
	}
	if prev.Audio == 0 && prev.Video == 0 && (cur.Audio > 0 || cur.Video > 0) {
		return true
	}
	return false
}

func querySrsStreamCounters(ctx context.Context) ([]srsStreamCounters, error) {
	host := os.Getenv("SRS_HOST")
	if host == "" {
		host = "127.0.0.1"
	}
	client := &http.Client{Timeout: 2 * time.Second}
	res, err := client.Get(fmt.Sprintf("http://%v:1985/api/v1/streams", host))
	if err != nil {
		return nil, errors.Wrapf(err, "query srs streams")
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, errors.Wrapf(err, "read srs streams")
	}
	var parsed struct {
		Streams []srsStreamCounters `json:"streams"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, errors.Wrapf(err, "parse srs streams")
	}
	return parsed.Streams, nil
}

// queryStreamIngest samples SRS counters and returns the rates plus the expected audio rate. It never
// fails the caller: losing this telemetry must not break the streams list.
func queryStreamIngest(ctx context.Context) []*StreamIngest {
	if rdb == nil {
		return nil
	}
	streams, err := querySrsStreamCounters(ctx)
	if err != nil {
		logger.Wf(ctx, "query stream ingest failed, err is %+v", err)
		return nil
	}

	now := time.Now()
	result := make([]*StreamIngest, 0, len(streams))
	for _, s := range streams {
		key := fmt.Sprintf("%v/%v", s.App, s.Name)
		expected := expectedAudioFramesPerSec(s.Audio.SampleRate, s.Audio.Profile)
		cur := ingestSample{
			At: now.Unix(), Audio: s.AudioFrames, Video: s.VideoFrames, Bytes: s.RecvBytes,
		}

		var prev ingestSample
		raw, gerr := rdb.HGet(ctx, SRS_CACHE_STREAM_INGEST, key).Result()
		if gerr == nil && raw != "" {
			_ = json.Unmarshal([]byte(raw), &prev)
		}

		sample := prev
		if shouldRestartIngestBaseline(prev, cur) {
			// First observation, or counters that only started advancing now: store the baseline and
			// report zeros until a full window has elapsed.
			sample = cur
			if b, merr := json.Marshal(&sample); merr == nil {
				_ = rdb.HSet(ctx, SRS_CACHE_STREAM_INGEST, key, string(b)).Err()
			}
			sample = ingestSample{At: cur.At, Expected: expected}
		} else if now.Sub(time.Unix(prev.At, 0)) >= streamIngestMinWindow {
			sample = computeIngestRates(prev, cur, now.Sub(time.Unix(prev.At, 0)),
				s.Audio.SampleRate, s.Audio.Profile)
			if b, merr := json.Marshal(&sample); merr == nil {
				_ = rdb.HSet(ctx, SRS_CACHE_STREAM_INGEST, key, string(b)).Err()
			}
		}
		sample.Expected = expected

		ratio := 0.0
		if sample.Expected > 0 {
			ratio = sample.AudioRate / sample.Expected
		}
		result = append(result, &StreamIngest{
			Stream: key, AudioPerSec: sample.AudioRate, VideoPerSec: sample.VideoRate,
			RecvKbps: sample.Kbps, ExpectedAudioPerSec: sample.Expected,
			AudioRatio: ratio, At: time.Unix(sample.At, 0).Format(time.RFC3339),
		})
	}
	return result
}
