import {readFileSync, readdirSync} from 'node:fs';
import {resolve} from 'node:path';
import {JSDOM} from 'jsdom';
import {afterEach, beforeEach, describe, expect, it, vi} from 'vitest';

const playerRoot = resolve(process.cwd(), '../platform/containers/www/players');
const helper = readFileSync(resolve(playerRoot, 'js/pushdiag-hls.js'), 'utf8');
const html = readFileSync(resolve(playerRoot, 'pushdiag.html'), 'utf8');
// The page logic lives in an external file now; loading it here keeps the test honest about what the
// browser actually executes.
const pageScript = readFileSync(resolve(playerRoot, 'js/pushdiag.js'), 'utf8');
let dom, w;
beforeEach(() => {
  dom = new JSDOM(html, {url: 'https://example.test/players/pushdiag.html', runScripts: 'outside-only'});
  w = dom.window;
  w.HTMLMediaElement.prototype.play = vi.fn(() => Promise.resolve());
  w.HTMLMediaElement.prototype.pause = vi.fn();
  w.HTMLMediaElement.prototype.load = vi.fn();
  w.HTMLMediaElement.prototype.canPlayType = vi.fn(() => 'probably');
  w.HTMLCanvasElement.prototype.getContext = vi.fn(() => ({}));
  w.Chart = function (_, options) { this.data = options.data; this.update = vi.fn(); };
  w.setInterval = vi.fn();
  w.eval(helper);
});
afterEach(() => dom.window.close());
function loadPage() {
  w.eval(pageScript);
}

describe('Player asset cache busting', () => {
  // A page that references css/js without ?v=__ORYX_VER__ gets a 30-day cached copy that a deploy
  // cannot replace. This caught the split itself: pushdiag.js would otherwise stay stale.
  it('every local css/js reference in the player pages carries the build token', () => {
    const pages = readdirSync(playerRoot).filter(n => n.endsWith('.html'));
    expect(pages.length).toBeGreaterThan(0);
    const problems = [];
    for (const page of pages) {
      const body = readFileSync(resolve(playerRoot, page), 'utf8');
      const refs = body.match(/(href|src)="(css|js)\/[^"]+"/g) || [];
      for (const ref of refs) {
        if (!ref.includes('?v=__ORYX_VER__')) problems.push(page + ': ' + ref);
      }
    }
    expect(problems).toEqual([]);
  });
});

describe('PushDiag deep links', () => {
  it('analyses the stream named in ?stream= instead of the default', () => {
    loadPage();
    const picked = w.applyStreamParam('?app=live&stream=obs-test');
    expect(picked).toEqual({app: 'live', stream: 'obs-test'});
    expect(w.document.getElementById('streamInput').value).toBe('obs-test');
    // The source list must not silently override the link with "follow the newest".
    expect(w.document.getElementById('analysisSelect').value).toBe('manual');
  });

  it('defaults the app to live and ignores a link without a stream', () => {
    loadPage();
    // A link with only ?app= must not overwrite what the operator typed.
    expect(w.applyStreamParam('?app=live')).toBe(null);
    expect(w.document.getElementById('streamInput').value).toBe('livestream');
    expect(w.applyStreamParam('?stream=abc123').app).toBe('live');
  });
});

describe('PushDiag timeline marks and drift history', () => {
  it('records a video DTS rollback as a mark at its time', () => {
    loadPage();
    w.state.startTime = w.performance.now() - 10000;
    w.handleTag(9, 5000, new w.Uint8Array([0x17, 1, 0, 0, 0, 0, 0, 0, 1, 0x65]));
    w.handleTag(9, 5000, new w.Uint8Array([0x17, 1, 0, 0, 0, 0, 0, 0, 1, 0x65]));
    expect(w.state.videoRollbackCount).toBe(1);
    expect(w.state.dtsMarks.length).toBe(1);
    expect(w.state.dtsMarks[0].kind).toBe('video');
    expect(w.state.dtsMarks[0].t).toBeGreaterThan(0);
  });

  it('does not report drift until the window is long enough', () => {
    loadPage();
    w.state.startTime = w.performance.now() - 5000;
    w.state.syncSeries = [
      { i: 1, offset: 0, t: 1 },
      { i: 2, offset: 5, t: 4 },
    ];
    // Two samples over three seconds is too short to mean anything.
    expect(w.syncPpm(30)).toBe(null);
  });

  it('reports drift per million over a sufficient window', () => {
    loadPage();
    w.state.startTime = w.performance.now() - 40000;
    // Six samples inside the 30s window (t >= 10), spanning 28s.
    w.state.syncSeries = [
      { i: 1, offset: 0, t: 12 },
      { i: 2, offset: 8, t: 18 },
      { i: 3, offset: 16, t: 24 },
      { i: 4, offset: 24, t: 30 },
      { i: 5, offset: 32, t: 36 },
      { i: 6, offset: 40, t: 40 },
    ];
    // 40 ms over 28 s = 1.43e-3 -> ~1429 ppm.
    const ppm = w.syncPpm(30);
    expect(ppm).toBeGreaterThan(1300);
    expect(ppm).toBeLessThan(1600);
  });
});

describe('PushDiag GOP diagnostics', () => {
  it('excludes AVC configuration tags and keeps short real GOP intervals', () => {
    loadPage();
    w.handleTag(9, 0, new w.Uint8Array([0x17, 1, 0, 0, 0, 0, 0, 0, 1, 0x65]));
    w.handleTag(9, 1500, new w.Uint8Array([0x17, 0, 0, 0, 0]));
    w.handleTag(9, 2000, new w.Uint8Array([0x17, 1, 0, 0, 0, 0, 0, 0, 1, 0x65]));
    w.handleTag(9, 2100, new w.Uint8Array([0x17, 1, 0, 0, 0, 0, 0, 0, 1, 0x65]));
    expect(w.state.keyframes).toBe(3);
    expect(Array.from(w.state.keyGaps)).toEqual([2000, 100]);
  });

  it('collapses back-to-back keyframes into one GOP boundary', () => {
    loadPage();
    // Measured live on 2026-11-29: three IDRs 16-17ms apart at every 2s boundary. Reporting the
    // median of ALL gaps gave "GOP 中位數 0.02s" while the real interval was 2s.
    const idr = () => new w.Uint8Array([0x17, 1, 0, 0, 0, 0, 0, 0, 1, 0x65]);
    [0, 16, 33, 2000, 2016, 2033, 4000].forEach(ts => w.handleTag(9, ts, idr()));
    expect(Array.from(w.state.keyGaps)).toEqual([2000, 2000]);
    expect(Array.from(w.state.keyBursts)).toEqual([3, 3]);
    expect(w.state.keyframes).toBe(7);

    w.state.startTime = w.performance.now() - 15000;
    w.state.videoTags = w.state.audioTags = 10;
    w.renderHealth();
    const text = w.document.getElementById('healthFlags').textContent;
    expect(text).toContain('關鍵影格連續 3 幀／邊界');
  });

  it('identifies retained maximum rather than claiming current GOP or overall health', () => {
    loadPage();
    w.state.startTime = w.performance.now() - 15000;
    w.state.videoTags = w.state.audioTags = 10;
    w.state.keyframes = 3;
    w.state.keyGaps = [5900, 2450];
    w.renderHealth();
    const text = w.document.getElementById('healthFlags').textContent;
    expect(text).toContain('最近 2 個 GOP 最大 5.9s');
    expect(text).toContain('已收到影音封包');
    expect(text).not.toContain('影音正常');
    w.state.keyGaps = [];
    w.renderHealth();
    expect(w.document.getElementById('healthFlags').textContent).toContain('GOP 樣本不足');
  });
});

describe('PushDiag HLS compatibility', () => {
  it('converts only the stream path while preserving authentication parameters', () => {
    expect(w.PushDiagHls.derive('https://example.test/live/key.flv?token=a%2Bb')).toBe('https://example.test/live/key.m3u8?token=a%2Bb');
    expect(w.PushDiagHls.derive('https://example.test/rtc/v1/whep/?app=live&stream=test&token=secret')).toBe('https://example.test/live/test.m3u8?token=secret');
    expect(w.PushDiagHls.derive('javascript:alert(1)')).toBe('');
    expect(w.PushDiagHls.derive('http://example.test/live/key.flv')).toBe('');
    expect(w.PushDiagHls.derive('https://example.test/custom-whep')).toBe('');
  });
  it('prefers native HLS without depending on MSE or HLS.js', () => {
    const video = w.document.getElementById('hlsVideo');
    const status = vi.fn();
    const check = w.PushDiagHls.create(video, status);
    check.start('https://example.test/live/test.m3u8');
    expect(video.src).toBe('https://example.test/live/test.m3u8');
    expect(video.muted && video.playsInline).toBe(true);
    video.dispatchEvent(new w.Event('playing'));
    expect(status).toHaveBeenLastCalledWith('原生 HLS：播放中', false);
    check.stop();
    expect(video.hasAttribute('src')).toBe(false);
  });
  it('handles autoplay rejection without an unhandled promise or false codec failure', async () => {
    const video = w.document.getElementById('hlsVideo');
    video.play = vi.fn(() => Promise.reject(Object.assign(new Error(), {name: 'NotAllowedError'})));
    const status = vi.fn();
    const check = w.PushDiagHls.create(video, status);
    check.start('https://example.test/live/test.m3u8');
    await vi.waitFor(() => expect(status.mock.lastCall[0]).toContain('請點影片播放按鈕'));
    expect(status.mock.lastCall[1]).toBe(false);
  });
  it('uses HLS.js when native HLS is absent and releases it on fatal errors', () => {
    const video = w.document.getElementById('hlsVideo');
    video.canPlayType = () => '';
    const handlers = {}, destroy = vi.fn(), attachMedia = vi.fn();
    w.Hls = function () { this.on = (e, cb) => { handlers[e] = cb; }; this.loadSource = vi.fn(); this.attachMedia = attachMedia; this.destroy = destroy; };
    w.Hls.isSupported = () => true;
    w.Hls.Events = {ERROR: 'error', MANIFEST_PARSED: 'manifest'};
    const status = vi.fn();
    w.PushDiagHls.create(video, status).start('https://example.test/live/test.m3u8');
    expect(attachMedia).toHaveBeenCalledWith(video);
    handlers.error(null, {fatal: true});
    expect(destroy).toHaveBeenCalledOnce();
    expect(status.mock.lastCall[1]).toBe(true);
  });
  it('keeps FLV diagnostics as the primary route when preview is unavailable', () => {
    loadPage();
    w.startPreview('https://example.test/live/test.flv');
    expect(w.document.getElementById('previewVideo').hasAttribute('src')).toBe(false);
    expect(w.document.getElementById('fallbackNotice').classList.contains('hidden')).toBe(true);
    expect(w.document.getElementById('previewStatus').textContent).toBe('僅分析 FLV 封包');
    expect(w.document.getElementById('flvPanel').classList.contains('hidden')).toBe(false);
  });
  it('parses fragmented raw FLV packets without any media playback capability', async () => {
    loadPage();
    // FLV header followed by an MP3 audio tag, split across network reads.
    const bytes = new w.Uint8Array([70,76,86,1,4,0,0,0,9,0,0,0,0,
      8,0,0,2,0,0,40,0,0,0,0,47,0,0,0,0,13]);
    let rejectRead;
    const read = vi.fn().mockResolvedValueOnce({value: bytes.slice(0, 18), done: false})
      .mockResolvedValueOnce({value: bytes.slice(18), done: false})
      .mockImplementation(() => new Promise((_, reject) => { rejectRead = reject; }));
    w.fetch = vi.fn(async (_, options) => {
      options.signal.addEventListener('abort', () => rejectRead?.(Object.assign(new Error(), {name: 'AbortError'})));
      return {ok: true, headers: {get: () => 'video/x-flv'}, body: {getReader: () => ({read})}};
    });
    const analysis = w.startAnalysis();
    await vi.waitFor(() => expect(w.state.audioTags).toBe(1));
    expect(w.state.running).toBe(true);
    expect(w.state.audioLastTs).toBe(40);
    expect(w.document.getElementById('previewStatus').textContent).toBe('僅分析 FLV 封包');
    expect(w.document.getElementById('hlsPanel').classList.contains('hidden')).toBe(true);
    w.stopAnalysis();
    await analysis;
  });
  it('enables the managed media preview path and isolates player errors', () => {
    loadPage();
    let onError;
    const player = {on: (_, cb) => { onError = cb; }, attachMediaElement: vi.fn(),
      load: vi.fn(), play: vi.fn(() => Promise.resolve()), destroy: vi.fn()};
    w.mpegts = {getFeatureList: () => ({mseLivePlayback: true}), createPlayer: () => player, Events: {ERROR: 'error'}};
    w.state.running = true;
    w.startPreview('https://example.test/live/test.flv');
    expect(w.document.getElementById('previewVideo').disableRemotePlayback).toBe(true);
    expect(player.play).toHaveBeenCalledOnce();
    onError();
    expect(player.destroy).toHaveBeenCalledOnce();
    expect(w.state.running).toBe(true);
    expect(w.document.getElementById('previewStatus').textContent).toBe('僅分析 FLV 封包');
  });
  it('populates the source selectors from the SRS stream API', async () => {
    w.localStorage.setItem('SRS_TERRAFORM_TOKEN', JSON.stringify({bearer: 'test-bearer'}));
    w.fetch = vi.fn(async () => ({json: async () => ({code: 0, streams: [
      {vhost: '__defaultVhost__', app: 'live', name: 'streamA', kbps: {recv_30s: 1000, send_30s: 900}, publish: {active: true}, clients: 2},
    ]})}));
    loadPage();
    await vi.waitFor(() => {
      expect([...w.document.getElementById('analysisSelect').options].some(o => o.value.includes('streamA'))).toBe(true);
    });
    expect(w.fetch).toHaveBeenCalledWith('/api/v1/streams/', expect.objectContaining({headers: {Authorization: 'Bearer test-bearer'}}));
    expect(w.document.getElementById('streamInput').value).toBe('streamA');
    expect(w.document.getElementById('appInput').value).toBe('live');
  });
  it('smooths the WebRTC frame-drop rate over a rolling window', () => {
    loadPage();
    const fn = w.computeFrameDropRates;
    expect(typeof fn).toBe('function');
    // Below the minimum window: no recent rate yet, cumulative still reported.
    let r = fn([{t: 0, decoded: 0, dropped: 0}, {t: 1000, decoded: 5, dropped: 5}], 1000, 3000, 1500);
    expect(r.recent).toBeNull();
    expect(r.cumulative).toBeCloseTo(50);
    // The 3s window excludes the early spike (t=0); the cumulative keeps it.
    const samples = [
      {t: 0, decoded: 0, dropped: 10},
      {t: 2000, decoded: 100, dropped: 10},
      {t: 3000, decoded: 150, dropped: 11},
      {t: 5000, decoded: 250, dropped: 12},
    ];
    r = fn(samples, 5000, 3000, 1500);
    expect(r.recent).toBeCloseTo(2 / 152 * 100);
    expect(r.cumulative).toBeCloseTo(12 / 262 * 100);
  });
  it('restores RTC controls and offers HLS when WebRTC is unavailable', async () => {
    loadPage();
    w.console.error = vi.fn();
    w.document.getElementById('rtcUrlInput').value = 'https://example.test/rtc/v1/whep/?app=live&stream=test';
    await w.startRtcAnalysis();
    expect(w.document.getElementById('rtcStartBtn').classList.contains('hidden')).toBe(false);
    w.document.getElementById('fallbackBtn').click();
    expect(w.document.getElementById('hlsUrlInput').value).toBe('https://example.test/live/test.m3u8');
    expect(w.rtcState.running).toBe(false);
  });
});

describe('PushDiag audio diagnostics', () => {
  // 48kHz AAC-LC stereo: AOT 2, frequency index 3, channel config 2 -> 0x11 0x90.
  const ASC = [0xAF, 0, 0x11, 0x90];
  const FRAME = [0xAF, 1, 1, 2, 3];
  const feed = (ts, bytes) => w.handleTag(8, ts, new w.Uint8Array(bytes));
  const audioLayer = () => w.buildLayerDiag().find(l => l.name === '音訊串流');

  it('reads the AAC header and passes a normal 46.9/s stream', () => {
    loadPage();
    feed(0, ASC);
    for (let i = 0; i < 10; i++) feed(100 + i * 21.333, FRAME);
    const layer = audioLayer();
    expect(layer.status).toBe('ok');
    expect(layer.actual).toContain('AOT=2 48000Hz 2ch');
    expect(layer.details.join(' ')).toContain('音訊間隔：中位');
  });

  it('treats a republish timestamp reset as a restart, not a PTS rollback', () => {
    loadPage();
    feed(0, ASC);
    for (let i = 0; i < 10; i++) feed(50000 + i * 21.333, FRAME);
    // A republished source sends a fresh ASC and restarts its timeline at zero.
    feed(0, ASC);
    for (let i = 0; i < 10; i++) feed(i * 21.333, FRAME);
    expect(w.state.audioRestartCount).toBeGreaterThan(0);
    expect(w.state.audioDisorderCount || 0).toBe(0);
    const layer = audioLayer();
    expect(layer.status).toBe('ok');
    expect(layer.details.join(' ')).toContain('時間戳重置');
  });

  it('flags a real out-of-order PTS with its magnitude', () => {
    loadPage();
    feed(0, ASC);
    feed(1000, FRAME);
    feed(1021, FRAME);
    feed(1000, FRAME);
    const layer = audioLayer();
    expect(w.state.audioDisorderCount).toBe(1);
    expect(layer.status).toBe('warn');
    expect(layer.actual).toContain('PTS 亂序 1 次');
    expect(layer.details.join(' ')).toContain('最後亂序');
  });

  it('ignores a duplicate tag in the same millisecond', () => {
    loadPage();
    feed(0, ASC);
    feed(1000, FRAME);
    feed(1000, FRAME);
    feed(1021, FRAME);
    expect(w.state.audioMicroCount).toBe(1);
    expect(w.state.audioDisorderCount || 0).toBe(0);
    expect(audioLayer().status).toBe('ok');
  });

  it('warns when a gap breaks the frame interval even if the average looks right', () => {
    loadPage();
    feed(0, ASC);
    // 46 frames over 3s minus one 500ms hole: the rate stays plausible, the hole does not.
    let ts = 100;
    for (let i = 0; i < 46; i++) {
      feed(ts, FRAME);
      ts += (i === 20 ? 600 : 21.333);
    }
    const layer = audioLayer();
    expect(layer.status).toBe('warn');
    expect(layer.details.join(' ')).toContain('>500ms');
  });
});

describe('PushDiag audio summary card', () => {
  const ASC = [0xAF, 0, 0x11, 0x90];
  const FRAME = [0xAF, 1, 1, 2, 3];

  it('carries rate, bitrate, interval and PTS detail instead of only the codec header', () => {
    loadPage();
    const feed = (ts, bytes) => w.handleTag(8, ts, new w.Uint8Array(bytes));
    feed(0, ASC);
    let ts = 100;
    for (let i = 0; i < 12; i++) {
      feed(ts, FRAME);
      ts += (i === 6 ? 600 : 21.333);
    }
    w.renderAudioCard();
    const text = w.document.getElementById('audioInfo').textContent;
    expect(text).toContain('AAC LC');
    expect(text).toContain('量測幀率');
    expect(text).toContain('位元率');
    expect(text).toContain('音訊間隔');
    expect(text).toContain('間隔異常');
    expect(text).toContain('PTS 異常');
    expect(text).toContain('>1.5× 影格 1 次');
  });
});

describe('PushDiag ingest attribution', () => {
  it('derives the expected AAC frame rate from the stream config', () => {
    loadPage();
    expect(w.expectedAacFramesPerSec(48000, 'LC')).toBeCloseTo(46.875, 3);
    expect(w.expectedAacFramesPerSec(44100, 'LC')).toBeCloseTo(43.066, 3);
    expect(w.expectedAacFramesPerSec(48000, 'HE-AAC')).toBeCloseTo(23.4375, 3);
    expect(w.expectedAacFramesPerSec(0, 'LC')).toBe(0);
  });

  it('attributes a short audio rate to the source, and a post-ingest gap to delivery', () => {
    loadPage();
    expect(w.judgeIngestRate(46.875, 46.7, 46.9).status).toBe('ok');
    expect(w.judgeIngestRate(46.875, 37.4, 37.4)).toEqual(
      {status: 'warn', note: '來源音訊少送（80%）'});
    expect(w.judgeIngestRate(46.875, 46.8, 37.4)).toEqual(
      {status: 'warn', note: 'FLV 量測低於接收，後段可能掉包'});
    expect(w.judgeIngestRate(46.875, null, 0).status).toBe('pending');
  });

  it('computes a 60s ingest rate and restarts after a republish', () => {
    loadPage();
    const t0 = 1_700_000_000_000;
    const now = vi.spyOn(w.Date, 'now');
    now.mockReturnValue(t0);
    w.updateIngestSamples([{app: 'live', stream: 's', audio_frames: 1000, video_frames: 2000, recv_bytes: 1_000_000}]);

    // 61s later: 2812 audio, 2940 video and 19.5MB more -> 46.87/s, 49/s, 2539 kbps.
    now.mockReturnValue(t0 + 61_000);
    w.updateIngestSamples([{app: 'live', stream: 's', audio_frames: 3812, video_frames: 4940, recv_bytes: 20_500_000}]);
    expect(w.ingestRateOf('live', 's').rate.audio).toBeCloseTo(46.1, 1);
    expect(w.ingestRateOf('live', 's').rate.video).toBeCloseTo(48.2, 1);

    // A republish resets the counters: the baseline restarts instead of reporting a negative rate.
    now.mockReturnValue(t0 + 62_000);
    w.updateIngestSamples([{app: 'live', stream: 's', audio_frames: 10, video_frames: 20, recv_bytes: 1000}]);
    expect(w.ingestRateOf('live', 's').rate).toBe(null);
    expect(w.ingestRateOf('live', 's').resets).toBe(1);
    now.mockRestore();
  });
});

describe('PushDiag delivery timeline', () => {
  // A fresh HTTP-FLV consumer drains SRS's GOP cache, so it reads more media seconds than wall
  // seconds. That must be reported as catch-up, never as a fast source (2026-12-13 false alarm).
  it('detects a reader catching up on the cache instead of blaming the source', () => {
    loadPage();
    const now = w.performance.now();
    const hist = [];
    for (let i = 0; i < 60; i++) {
      // 21.33ms of media per tag, but tags arrive every 10ms of wall time while draining cache.
      hist.push({ts: 1000 + i * 21.333, wall: now - 3000 + i * 10});
    }
    w.state.audioTsHistory = hist;
    w.state.audioLastTs = hist[hist.length - 1].ts;
    const ratio = w.deliveryContentRatio('audio');
    expect(ratio).toBeGreaterThan(1.05);
  });

  it('reports roughly 1.0 when delivery matches the media it carries', () => {
    loadPage();
    const now = w.performance.now();
    const hist = [];
    for (let i = 0; i < 60; i++) {
      hist.push({ts: 1000 + i * 21.333, wall: now - 3000 + i * 21.333});
    }
    w.state.audioTsHistory = hist;
    w.state.audioLastTs = hist[hist.length - 1].ts;
    const ratio = w.deliveryContentRatio('audio');
    expect(ratio).toBeGreaterThan(0.9);
    expect(ratio).toBeLessThan(1.1);
  });
});

describe('PushDiag source timeline', () => {
  it('flags a timestamp timeline that runs faster than the audio content', () => {
    loadPage();
    expect(w.timelineVerdict(1.0).status).toBe('ok');
    expect(w.timelineVerdict(1.03).status).toBe('ok');
    var fast = w.timelineVerdict(1.32);
    expect(fast.status).toBe('warn');
    expect(fast.note).toContain('時間軸比實際快 32%');
    expect(w.timelineVerdict(0.90).status).toBe('warn');
    expect(w.timelineVerdict(null).status).toBe('pending');
  });
  it('measures the timeline from the audio tag arrivals, not analysis start', () => {
    loadPage();
    expect(w.computeTimelineRate(1000, 14000, 0, 10000)).toBeCloseTo(1.3, 3);
    expect(w.computeTimelineRate(1000, 11000, 0, 10000)).toBeCloseTo(1.0, 3);
    expect(w.computeTimelineRate(1000, 6000, 0, 5000)).toBe(null);
    expect(w.computeTimelineRate(null, 6000, 0, 20000)).toBe(null);
  });
});

describe('PushDiag silent seconds row', () => {
  it('derives silence from the media gap, not from per-second byte buckets', () => {
    loadPage();
    expect(w.silenceSecondsFromGap(21)).toBe(0);
    expect(w.silenceSecondsFromGap(999)).toBe(0);
    expect(w.silenceSecondsFromGap(1000)).toBe(1);
    expect(w.silenceSecondsFromGap(3400)).toBe(3);
  });

  it('keeps the last occurrence instead of vanishing when the window recovers', () => {
    loadPage();
    // Before any audio tag arrives the row must not fabricate an outage history.
    expect(w.audioSilenceText(3, 5, Date.now())).toBe('尚未取得音訊');
    // Nor may the pre-audio seconds inside the window count as silence.
    w.state.firstAudioPts = 1000;
    w.state.firstAudioWall = Date.now();
    expect(w.audioSilenceText(4, 5, Date.now() + 1000)).toBe('量測中（近 5 秒）');
    w.state.firstAudioPts = null;
    w.state.firstAudioWall = null;
    w.state.firstAudioPts = 1000;
    w.state.firstAudioWall = Date.now();
    const now = Date.now() + 6000;  // past the 5s warm-up, so the pre-audio seconds are excluded
    const during = w.audioSilenceText(2, 5, now);
    expect(during).toContain('2 秒');
    expect(during).toContain('⚠');

    const after = w.audioSilenceText(0, 5, now);
    expect(after).toContain('0 秒');
    expect(after).toContain('最近');
    expect(after).toContain('累計 1 次');

    // Another clean window must not increment the event count or drop the history.
    const again = w.audioSilenceText(0, 5, now);
    expect(again).toContain('累計 1 次');

    // A new outage increments it, and the row remains present (always rendered by the card).
    const second = w.audioSilenceText(1, 5, now + 1000);
    expect(second).toContain('1 秒');
    const afterSecond = w.audioSilenceText(0, 5, now + 2000);
    expect(afterSecond).toContain('累計 2 次');
  });
});
