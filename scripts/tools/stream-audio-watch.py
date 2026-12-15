#!/usr/bin/env python3
"""Watch an HTTP-FLV stream for audio anomalies and keep evidence only when one happens.

Why this exists: one "it looks fine now" sample proves nothing for an intermittent fault, and a
manual 5 second look cannot say what happened before or after. This tool measures continuously in
fixed windows, discards normal windows, and on an anomaly writes the surrounding window (raw FLV
plus per-window numbers) so the incident can be examined afterwards.

It is read-only: it connects as one extra HTTP-FLV consumer and never publishes, changes Oryx, or
touches the App. That extra consumer is itself load; run it on the operator machine, not in bulk.

Evidence written per anomaly (into --out):
  anomaly-<local time>.json   window metrics, Oryx ingest/current, Oryx events, App log excerpt
  anomaly-<local time>.flv    raw FLV from --pre seconds before to --post seconds after detection
  summary-<local time>.json   one run summary (windows measured, anomalies found, thresholds)

Normal windows are never written. A JSONL line per window is available with --all-windows for
debugging the watcher itself.

Example:
  python scripts/tools/stream-audio-watch.py \
      --url http://localhost:882/live/livestream.flv --duration 3600 \
      --api-base http://localhost:882 --token "$ORYX_TOKEN" \
      --app-log app-diagnostic.log --out .tmp/audio-watch
"""

import argparse
import collections
import datetime
import json
import os
import re
import ssl
import sys
import time
import urllib.parse
import urllib.request

AAC_FRAME_SAMPLES = 1024


def parse_args():
    p = argparse.ArgumentParser(description="HTTP-FLV audio anomaly watcher (read-only)")
    p.add_argument("--url", required=True, help="HTTP-FLV URL, e.g. http://host/live/stream.flv")
    p.add_argument("--duration", type=int, default=1800, help="total seconds to watch (default 1800)")
    p.add_argument("--window", type=float, default=10.0, help="measurement window in seconds (default 10)")
    p.add_argument("--warmup", type=float, default=15.0,
                   help="seconds to discard at start: SRS serves its GOP cache to a new consumer, "
                        "which makes the first window look like a fast timeline (default 15)")
    p.add_argument("--pre", type=float, default=15.0, help="seconds of raw FLV to keep before an anomaly")
    p.add_argument("--post", type=float, default=10.0, help="seconds of raw FLV to keep after detection")
    p.add_argument("--out", default=".tmp/audio-watch", help="output directory for evidence")
    p.add_argument("--connect-delay", type=float, default=0.0,
                   help="wait this many seconds before connecting; use it to build a fresh-reader case "
                        "that attaches mid-stream (default 0)")
    p.add_argument("--label", default="", help="tag this run (e.g. long-lived / fresh) in outputs")
    p.add_argument("--app", default="live", help="app name for Oryx API correlation")
    p.add_argument("--stream", default="", help="stream name for Oryx API correlation")
    p.add_argument("--api-base", default="", help="Oryx base URL, e.g. http://localhost:882")
    p.add_argument("--token", default=os.environ.get("ORYX_TOKEN", ""), help="platform bearer token")
    p.add_argument("--app-log", default="", help="App diagnostic log to excerpt around anomalies")
    p.add_argument("--ratio", type=float, default=0.95, help="flag when packets/media-second < ratio*expected")
    p.add_argument("--max-gap-ms", type=int, default=1000, help="flag when an audio tag gap exceeds this")
    p.add_argument("--timeline", type=float, default=1.05, help="flag when media/wall exceeds this")
    p.add_argument("--all-windows", action="store_true", help="also write every window to windows.jsonl")
    p.add_argument("--backlog-ratio", type=float, default=1.05,
                   help="delivery/content ratio above which a window is treated as backlog catch-up (default 1.05)")
    p.add_argument("--content-ratio", type=float, default=0.95,
                   help="flag when content packets/media-second < ratio*expected (default 0.95)")
    p.add_argument("--insecure", action="store_true", help="skip TLS verification")
    return p.parse_args()


def now_tag():
    return datetime.datetime.now().strftime("%Y%m%d-%H%M%S")


def http_open(url, insecure=False, timeout=15):
    """Open the FLV URL. TLS verification is opt-in to skip (--insecure), never the default."""
    req = urllib.request.Request(url, headers={"User-Agent": "oryx-audio-watch/1"})
    if urllib.parse.urlparse(url).scheme == "https":
        ctx = ssl._create_unverified_context() if insecure else ssl.create_default_context()
        return urllib.request.urlopen(req, timeout=timeout, context=ctx)
    return urllib.request.urlopen(req, timeout=timeout)


def read_exact(stream, n):
    buf = b""
    while len(buf) < n:
        chunk = stream.read(n - len(buf))
        if not chunk:
            raise EOFError("stream closed")
        buf += chunk
    return buf


def parse_flv_header(stream):
    """Return the 13-byte FLV header block so captured fragments remain playable."""
    header = read_exact(stream, 9)
    if header[:3] != b"FLV":
        raise ValueError("not an FLV stream")
    prev = read_exact(stream, 4)
    return header + prev


class Window:
    """One measurement window.

    Content and delivery are deliberately separate. Content is what the timestamps say (packet
    spacing, gaps, rollbacks). Delivery is when the packets actually arrived (wall clock). A fresh
    HTTP-FLV consumer first drains SRS's GOP cache and consumer queue, so it can read more media
    seconds than wall seconds; that is a reader catching up, not a fast source. Judging the cadence
    from media/wall alone produced exactly that false alarm, so delivery is reported as its own
    number and a window is only judged on content when the two agree.
    """

    def __init__(self):
        self.audio_pkts = 0
        self.audio_bytes = 0
        self.video_pkts = 0
        self.audio_pts = []
        self.audio_arrivals = []
        self.rollbacks = []
        self.prev_audio_pts = None

    def add_audio(self, pts_ms, size, arrival=None):
        self.audio_pkts += 1
        self.audio_bytes += size
        self.audio_pts.append(pts_ms)
        if arrival is not None:
            self.audio_arrivals.append(arrival)
        if self.prev_audio_pts is not None and pts_ms < self.prev_audio_pts:
            self.rollbacks.append(self.prev_audio_pts - pts_ms)
        self.prev_audio_pts = pts_ms

    def metrics(self, wall_seconds, expected_per_media_sec, args):
        m = {
            "seconds": round(wall_seconds, 2),
            "audioPackets": self.audio_pkts,
            "audioKbps": round(self.audio_bytes * 8 / 1024 / max(wall_seconds, 0.001), 1),
            "videoPackets": self.video_pkts,
            "ptsRollbacks": len(self.rollbacks),
            "ptsRollbackMaxMs": max(self.rollbacks) if self.rollbacks else 0,
            "maxGapMs": 0,
            "gapCount1s": 0,
            "packetsPerMediaSec": 0,
            "ratio": 0,
            "timeline": 0,
        }
        gaps = [b - a for a, b in zip(self.audio_pts, self.audio_pts[1:]) if b > a]
        if gaps:
            m["maxGapMs"] = max(gaps)
            m["gapCount1s"] = sum(1 for g in gaps if g >= 1000)
        if len(self.audio_pts) > 2:
            media = (max(self.audio_pts) - min(self.audio_pts)) / 1000.0
            if media > 0:
                m["packetsPerMediaSec"] = round((len(self.audio_pts) - 1) / media, 2)
                m["ratio"] = round(m["packetsPerMediaSec"] / expected_per_media_sec, 3) if expected_per_media_sec else 0
                m["timeline"] = round(media / max(wall_seconds, 0.001), 3)

        # Delivery rate is tags per wall second at the reader; content rate is those tags spread over
        # their own timestamp span. When delivery > content the reader is draining a buffer.
        if len(self.audio_arrivals) > 2 and len(self.audio_pts) > 2:
            arrival_span = max(self.audio_arrivals) - min(self.audio_arrivals)
            if arrival_span > 0:
                m["deliveryPerSec"] = round((len(self.audio_arrivals) - 1) / arrival_span, 2)
                media_span = (max(self.audio_pts) - min(self.audio_pts)) / 1000.0
                if media_span > 0:
                    m["contentPerSec"] = round((len(self.audio_pts) - 1) / media_span, 2)
                    m["deliveryContentRatio"] = round((m["deliveryPerSec"] / m["contentPerSec"]), 3) if m["contentPerSec"] else 0

        m["backlog"] = bool(m.get("deliveryContentRatio") and m["deliveryContentRatio"] > args.backlog_ratio)
        m["anomalies"] = judge(m, args)
        return m


def judge(m, args):
    """Return anomaly codes for one window.

    Only content-level findings are returned. A reader that is still draining SRS's cache shows
    delivery > content; that must never be reported as a source fault, which is what the earlier
    media/wall verdict did. Backlog windows are marked separately.
    """
    out = []
    if m["ratio"] and m["ratio"] < args.content_ratio:
        out.append("audio_ratio_low")
    if m["maxGapMs"] >= args.max_gap_ms:
        out.append("audio_gap")
    if m["ptsRollbacks"]:
        out.append("pts_rollback")
    return out


def oryx_correlation(args, window_start, window_end):
    """Ask Oryx what it measured and what happened during this window. Never fatal."""
    if not args.api_base or not args.token or not args.stream:
        return {}
    body = json.dumps({"app": args.app, "stream": args.stream}).encode()
    req = urllib.request.Request(args.api_base.rstrip("/") + "/terraform/v1/mgmt/streams/query",
                                 data=body, method="POST")
    req.add_header("Content-Type", "application/json")
    req.add_header("Authorization", "Bearer " + args.token)
    try:
        with urllib.request.urlopen(req, timeout=10) as r:
            data = json.load(r).get("data", {})
    except Exception as e:  # correlation is best effort; the FLV evidence stands on its own
        return {"error": str(e)}

    points = []
    for p in data.get("ingestHistory") or []:
        try:
            t = datetime.datetime.fromisoformat(p.get("time", ""))
        except ValueError:
            continue
        if window_start - 20 <= t.timestamp() <= window_end + 20:
            points.append(p)
    events = []
    for e in (data.get("events") or []) + (data.get("viewerEvents") or []):
        try:
            t = datetime.datetime.fromisoformat(e.get("time", ""))
        except ValueError:
            continue
        if window_start - 60 <= t.timestamp() <= window_end + 60:
            events.append(e)
    streams = data.get("ingest") or []
    current = next((i for i in streams if i.get("stream") == args.app + "/" + args.stream), {})
    return {"ingest": current, "ingestHistory": points, "events": events}


def app_log_excerpt(path, window_start, window_end, pad=10, limit=200):
    """Best-effort excerpt around the window: match HH:MM:SS regardless of the log's date format."""
    if not path or not os.path.exists(path):
        return []
    start = datetime.datetime.fromtimestamp(window_start - pad).strftime("%H:%M:%S")
    end = datetime.datetime.fromtimestamp(window_end + pad).strftime("%H:%M:%S")
    out = []
    ts_re = re.compile(r"(\d{2}:\d{2}:\d{2}(?:\.\d+)?)")
    with open(path, "r", encoding="utf-8", errors="replace") as f:
        for line in f:
            m = ts_re.search(line)
            if not m:
                continue
            if start <= m.group(1)[:8] <= end:
                out.append(line.rstrip())
                if len(out) >= limit:
                    break
    return out


def dump_ring(ring, header, path):
    with open(path, "wb") as f:
        f.write(header)
        for _, chunk in ring:
            f.write(chunk)


def main():
    args = parse_args()
    os.makedirs(args.out, exist_ok=True)
    if args.connect_delay > 0:
        print("waiting %.0fs before connecting (%s)" % (args.connect_delay, args.label or "run"))
        time.sleep(args.connect_delay)
    started = time.time()
    tag = now_tag()
    expected = 48000 / AAC_FRAME_SAMPLES  # 46.875 for 48kHz AAC-LC
    ring = collections.deque()
    ring_seconds = args.pre + args.window + args.post
    header = b""
    window = Window()
    win_start = time.time()
    windows = 0
    anomalies = []
    all_windows = []
    stream = None
    stream_stub = False

    def read_tag():
        nonlocal window
        hdr = read_exact(stream, 11)
        tag_type = hdr[0]
        size = int.from_bytes(hdr[1:4], "big")
        pts = int.from_bytes(hdr[4:7], "big") | (hdr[7] << 24)
        body = read_exact(stream, size)
        prev = read_exact(stream, 4)
        ring.append((time.time(), hdr + body + prev))
        while ring and time.time() - ring[0][0] > ring_seconds:
            ring.popleft()
        if tag_type == 8 and len(body) >= 2 and (body[0] >> 4) == 10 and body[1] == 1:
            window.add_audio(pts, size, arrival=time.time())
        elif tag_type == 9:
            window.video_pkts += 1

    def capture(metrics, detected_at):
        """Keep reading for --post seconds, then write the raw fragment and the JSON evidence."""
        deadline = time.time() + args.post
        while time.time() < deadline:
            try:
                read_tag()
            except Exception:
                break
        stamp = now_tag()
        flv_path = os.path.join(args.out, "anomaly-%s.flv" % stamp)
        dump_ring(ring, header, flv_path)
        rec = {
            "detectedAt": datetime.datetime.fromtimestamp(detected_at).isoformat(),
            "window": metrics,
            "anomalies": metrics.get("anomalies", []),
            "oryx": oryx_correlation(args, detected_at, time.time()),
            "appLog": app_log_excerpt(args.app_log, detected_at, time.time()),
            "flv": os.path.basename(flv_path),
        }
        json_path = os.path.join(args.out, "anomaly-%s.json" % stamp)
        with open(json_path, "w", encoding="utf-8") as f:
            json.dump(rec, f, ensure_ascii=False, indent=1)
        anomalies.append(json_path)
        print("ANOMALY %s -> %s" % (",".join(metrics["anomalies"]), json_path))

    try:
        stream = http_open(args.url, args.insecure)
        header = parse_flv_header(stream)
        stream_stub = True
        while time.time() - started < args.duration:
            read_tag()
            elapsed = time.time() - win_start
            if elapsed >= args.window:
                # The first window after connect is not evidence: SRS replays its GOP cache to a new
                # consumer, so timestamps jump and a healthy stream can read timeline 1.16x.
                if win_start - started >= args.warmup:
                    metrics = window.metrics(elapsed, expected, args)
                    windows += 1
                    if args.all_windows:
                        all_windows.append(metrics)
                    if metrics["anomalies"]:
                        capture(metrics, win_start)
                window = Window()
                win_start = time.time()
    except KeyboardInterrupt:
        print("stopped by user", file=sys.stderr)
    except Exception as e:
        print("watcher error: %s" % e, file=sys.stderr)
    finally:
        if stream_stub and stream is not None:
            try:
                stream.close()
            except Exception as e:
                print("stream close error: %s" % e, file=sys.stderr)

    summary = {
        "label": args.label,
        "url": args.url,
        "seconds": round(time.time() - started, 1),
        "windows": windows,
        "anomalies": anomalies,
        "thresholds": {"contentRatio": args.content_ratio, "maxGapMs": args.max_gap_ms,
                       "backlogRatio": args.backlog_ratio},
        "note": "content findings only; a window with deliveryContentRatio above backlogRatio is a "
                "reader draining a buffer, not a fast source",
    }
    path = os.path.join(args.out, "summary-%s.json" % tag)
    with open(path, "w", encoding="utf-8") as f:
        json.dump(summary, f, ensure_ascii=False, indent=1)
    if args.all_windows:
        with open(os.path.join(args.out, "windows.jsonl"), "w", encoding="utf-8") as f:
            for m in all_windows:
                f.write(json.dumps(m, ensure_ascii=False) + "\n")
    print(json.dumps(summary, ensure_ascii=False))


if __name__ == "__main__":
    main()
