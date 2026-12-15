// Push diagnostics page logic. Extracted from pushdiag.html so it can be cached and edited
// without rewriting a 144KB document; globals are kept on purpose so the existing tests and the
// small inline bootstrap keep working.
// ── 預覽模式（file:// 直接開啟）──
var isPreview = window.location.protocol === 'file:';
if (isPreview) {
    document.getElementById('preview_banner').textContent = 'Running locally — 診斷需要連線 SRS 伺服器才能分析。';
    document.getElementById('preview_banner').classList.remove('hidden');
} else if (window.location.origin && window.location.origin !== 'null') {
    // Default the connection target to the origin that served this page, so the FLV
    // and WHEP checks hit the SRS server the user is actually looking at. The previous
    // hard-coded localhost made a remote page probe the viewer's own machine, fail, and
    // wrongly report that the browser does not support HTTP-FLV.
    document.getElementById('hostInput').value = window.location.origin;
    document.getElementById('rtcUrlInput').value = window.location.origin + '/rtc/v1/whep/?app=live&stream=livestream';
}

// ── 模式切換 ──
document.getElementById('tabFlv').addEventListener('click', function () {
    hlsCheck.stop();
    document.getElementById('hlsPanel').classList.add('hidden');
    document.getElementById('tabHls').classList.remove('active');
    this.classList.add('active');
    document.getElementById('tabRtc').classList.remove('active');
    document.getElementById('flvPanel').classList.remove('hidden');
    document.getElementById('rtcPanel').classList.add('hidden');
});
document.getElementById('tabRtc').addEventListener('click', function () {
    hlsCheck.stop();
    document.getElementById('hlsPanel').classList.add('hidden');
    document.getElementById('tabHls').classList.remove('active');
    this.classList.add('active');
    document.getElementById('tabFlv').classList.remove('active');
    document.getElementById('rtcPanel').classList.remove('hidden');
    document.getElementById('flvPanel').classList.add('hidden');
});

/* ══════════════ FLV 分析 ══════════════ */

var fallbackSource = '';
var hlsCheck = PushDiagHls.create(document.getElementById('hlsVideo'), function (message, error) {
  var status = document.getElementById('hlsStatus');
  status.textContent = message;
  status.className = error ? 'text-err' : 'text-dim';
});
function offerHlsFallback(reason, source) {
  fallbackSource = source;
  document.getElementById('fallbackReason').textContent = reason;
  document.getElementById('fallbackNotice').classList.remove('hidden');
}
function openHlsCheck(source) {
  stopAnalysis();
  stopRtcAnalysis();
  hlsCheck.stop();
  document.getElementById('flvPanel').classList.add('hidden');
  document.getElementById('rtcPanel').classList.add('hidden');
  document.getElementById('tabFlv').classList.remove('active');
  document.getElementById('tabRtc').classList.remove('active');
  document.getElementById('tabHls').classList.add('active');
  document.getElementById('hlsPanel').classList.remove('hidden');
  document.getElementById('fallbackNotice').classList.add('hidden');
  document.getElementById('hlsUrlInput').value = PushDiagHls.derive(source);
  document.getElementById('hlsMetrics').textContent = '解析度與緩衝資料會在播放後顯示。';
  document.getElementById('hlsStatus').textContent = '請確認 HLS 網址，再按「開始 HLS 檢查」。';
}
document.getElementById('fallbackBtn').addEventListener('click', function () { openHlsCheck(fallbackSource); });
document.getElementById('tabHls').addEventListener('click', function () {
  var source = document.getElementById('tabRtc').classList.contains('active')
    ? document.getElementById('rtcUrlInput').value
    : getFlvUrl();
  openHlsCheck(source);
});
document.getElementById('hlsStartBtn').addEventListener('click', function () {
  hlsCheck.start(document.getElementById('hlsUrlInput').value.trim());
});
document.getElementById('hlsStopBtn').addEventListener('click', function () {
  hlsCheck.stop();
  document.getElementById('hlsStatus').textContent = '已停止';
});
document.getElementById('hlsVideo').addEventListener('timeupdate', function () {
  var buffered = 0;
  for (var i = 0; i < this.buffered.length; i++) {
    if (this.buffered.start(i) <= this.currentTime && this.buffered.end(i) >= this.currentTime) buffered = this.buffered.end(i) - this.currentTime;
  }
  document.getElementById('hlsMetrics').textContent = this.videoWidth + '×' + this.videoHeight + '｜已緩衝 ' + buffered.toFixed(1) + ' 秒';
});

// ── 全域狀態 ──
var state = {
  running: false,
  controller: null,
  buffer: new Uint8Array(0),
  bufOff: 0,
  bytes: 0,
  startTime: 0,
  seq: 0,
  videoTags: 0,
  audioTags: 0,
  scriptTags: 0,
  keyframes: 0,
  lastKeyTs: null,
  keyGaps: [],
  // Several IDRs can arrive back-to-back (measured 2026-11-29: three keyframes 16ms apart at every
  // 2s boundary). Those are ONE GOP boundary, not three 0.02s GOPs, so the gap is only recorded when
  // the burst ends; keyBursts keeps the per-boundary keyframe count.
  keyBursts: [],
  keyBurstRun: 1,
  lastBoundaryTs: null,
  // DTS/PTS rollbacks are events, not values: they are plotted as marks on the shared timeline so
  // the exact moment is visible instead of only a running count.
  dtsMarks: [],
  // Audio clock drift history: the instantaneous ppm alone cannot show whether it is accumulating.
  driftSeries: [],
  lastDriftAt: 0,
  // Timestamps parallel to keyGaps: the GOP chart needs time, every other reader needs numbers.
  keyGapTimes: [],
  lastTs: null,
  videoLastTs: null,
  audioLastTs: null,
  meta: null,
  sps: null,
  naluLenSize: 4,
  aacCfg: null,
  pendingRows: [],
  audioBlocks: [],
  videoBlocks: [],
  videoTsHistory: [],
  audioTsHistory: [],
  fpsSamples: [],
  offsetSamples: [],
  rawCache: new Map(),
  rawMeta: new Map(),
  rawCacheBytes: 0,
  lastPktTime: 0,
  perSec: new Map(),
  packetSeries: [],
  syncSeries: [],
  paused: false,
  previewUrl: null,
  _lastVct: null,
  _stallCount: 0,
  // Layered diagnostics: each field records the observed value of one layer of the
  // RTMP/FLV pipeline, so the UI can show expected -> actual and pinpoint which layer
  // is abnormal (transport / container / AVC / timestamps / AAC / A-V sync).
  diag: {
    httpStatus: null,
    httpType: null,
    httpError: null,
    flvVersion: null,
    flvHasVideo: null,
    flvHasAudio: null,
    flvHeaderSize: null,
    flvHeaderErr: false,
    firstVideoSeq: null,
    firstVideoKind: null,
    seqHeaders: 0,
    seqError: null,
    seqAnomalies: 0,
    seqChanged: 0,
    lastSpsKey: null,
    naluLenSize: null,
    firstAudioSeq: null,
    firstAudioKind: null,
    aacSeqHeaders: 0,
    aacSeqError: null,
  },
};

var bitrateChart, packetChart, syncChart, gopChart, driftChart;

var chartCommon = {
  responsive: true,
  maintainAspectRatio: false,
  animation: false,
  plugins: { legend: { labels: { color: '#cbd5e1', boxWidth: 12 } } },
  scales: {
    x: { ticks: { color: '#94a3b8', maxTicksLimit: 12 }, grid: { color: 'rgba(148,163,184,0.1)' } },
    y: { ticks: { color: '#94a3b8' }, grid: { color: 'rgba(148,163,184,0.1)' } },
  },
};

function buildCharts() {
  var timeX = timeAxisOptions();
  bitrateChart = new Chart(document.getElementById('bitrateChart'), {
    type: 'line',
    data: { datasets: [
      { label: '影片', data: [], borderColor: 'rgb(192,132,252)', backgroundColor: 'rgb(192,132,252)', borderWidth: 1.5, tension: 0.3, pointRadius: 0 },
      { label: '音訊', data: [], borderColor: 'rgb(34,211,238)', backgroundColor: 'rgb(34,211,238)', borderWidth: 1.5, tension: 0.3, pointRadius: 0 },
    ]},
    options: { ...chartCommon, parsing: false, scales: { x: timeX, y: chartCommon.scales.y } },
  });
  packetChart = new Chart(document.getElementById('packetChart'), {
    type: 'scatter',
    data: { datasets: [
      { label: '封包', data: [], borderColor: 'rgb(251,146,60)', backgroundColor: 'rgb(251,146,60)', pointRadius: 1.5 },
      { label: '關鍵影格', data: [], borderColor: 'rgb(239,68,68)', backgroundColor: 'rgb(239,68,68)', pointRadius: 3 },
      // Rollbacks sit on the same timeline as the packets, so the cause and the following gap are
      // visible together.
      { label: '影片 DTS 倒退', data: [], borderColor: 'rgb(248,113,113)', backgroundColor: 'rgb(248,113,113)', pointStyle: 'triangle', pointRadius: 7, showLine: false },
      { label: '音訊 PTS 回退', data: [], borderColor: 'rgb(250,204,21)', backgroundColor: 'rgb(250,204,21)', pointStyle: 'rectRot', pointRadius: 7, showLine: false },
    ]},
    options: { ...chartCommon, parsing: false, scales: { x: timeX, y: chartCommon.scales.y } },
  });
  // +/-50ms is under two AAC frames and far below a visible desync; +/-100ms keeps a 200ms fault
  // visibly outside the plot instead of silently rescaling the axis.
  syncChart = new Chart(document.getElementById('syncChart'), {
    type: 'line',
    data: { datasets: [
      { label: '偏移', data: [], borderColor: 'rgb(52,211,153)', backgroundColor: 'rgb(52,211,153)', borderWidth: 1.5, tension: 0.3, pointRadius: 0 },
    ]},
    options: {
      ...chartCommon, parsing: false,
      plugins: {
        ...chartCommon.plugins,
        healthBand: true,
        legend: chartCommon.plugins.legend,
      },
      scales: { x: timeX, y: { ...chartCommon.scales.y, min: -100, max: 100, title: { display: true, text: 'ms（綠帶 ±50ms）', color: '#94a3b8' } } },
    },
    plugins: [bandPlugin(function () { return { min: -50, max: 50 }; }), zeroLinePlugin()],
  });
  // The healthy GOP band is relative to the stream's own median: a 2s GOP is normal for one source
  // and a fault for another, so a fixed band would be wrong.
  gopChart = new Chart(document.getElementById('gopChart'), {
    type: 'line',
    data: { datasets: [
      { label: 'GOP', data: [], borderColor: 'rgb(251,146,60)', backgroundColor: 'rgb(251,146,60)', borderWidth: 1.5, tension: 0.3, pointRadius: 1.5 },
    ]},
    options: { ...chartCommon, parsing: false, scales: { x: timeX, y: { ...chartCommon.scales.y, min: 0, title: { display: true, text: 'ms', color: '#94a3b8' } } } },
    plugins: [bandPlugin(function () {
      if (!state.keyGaps.length) return null;
      var med = median(state.keyGaps);
      return { min: med * 0.8, max: med * 1.2 };
    })],
  });
  driftChart = new Chart(document.getElementById('driftChart'), {
    type: 'line',
    data: { datasets: [
      { label: 'ppm', data: [], borderColor: 'rgb(52,211,153)', backgroundColor: 'rgb(52,211,153)', borderWidth: 1.5, tension: 0.2, pointRadius: 0 },
    ]},
    options: {
      ...chartCommon, parsing: false,
      scales: { x: timeX, y: { ...chartCommon.scales.y, min: -1000, max: 1000, title: { display: true, text: 'ppm（綠帶 ±500）', color: '#94a3b8' } } },
    },
    plugins: [bandPlugin(function () { return { min: -500, max: 500 }; }), zeroLinePlugin()],
  });
}

function esc(s) {
  return String(s ?? '').replace(/[&<>"']/g, function (c) {
    return { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c];
  });
}

function fmtBytes(n) {
  if (n >= 1048576) return (n / 1048576).toFixed(2) + ' MB';
  if (n >= 1024) return (n / 1024).toFixed(1) + ' KB';
  return n + ' B';
}

function fmtNum(n) {
  return (n ?? 0).toLocaleString('en-US');
}

// ── BitReader (Exp-Golomb) ──
function BitReader(data) { this.data = data; this.pos = 0; }
BitReader.prototype.readBits = function (n) {
  var val = 0;
  for (var i = 0; i < n; i++) {
    val = (val << 1) | ((this.data[this.pos >> 3] >> (7 - (this.pos & 7))) & 1);
    this.pos++;
  }
  return val;
};
BitReader.prototype.ue = function () {
  var z = 0;
  while (this.readBits(1) === 0) z++;
  return z ? ((1 << z) - 1) + this.readBits(z) : 0;
};
BitReader.prototype.se = function () {
  var k = this.ue();
  return k % 2 ? (k + 1) / 2 : -(k / 2);
};

// ── SPS 解析 → 解析度 / profile / level / fps ──
function parseSPS(sps) {
  try {
    var br = new BitReader(sps);
    br.readBits(8);
    var profileIdc = br.readBits(8);
    br.readBits(8);
    var levelIdc = br.readBits(8);
    br.ue();

    var highProfiles = [100, 110, 122, 244, 44, 83, 86, 118, 128, 138, 139, 134, 135];
    var isHighProfile = highProfiles.indexOf(profileIdc) >= 0;
    // chroma_format_idc: default 1 (4:2:0) for non-High profiles; High profiles
    // carry it in the bitstream, so it must be read. It feeds the scaling-list
    // count below and is also returned for display (4:2:0/4:2:2/4:4:4).
    var chromaFormatIdc = isHighProfile ? br.ue() : 1;
    if (isHighProfile) {
      if (chromaFormatIdc === 3) br.readBits(1);
      br.ue(); br.ue(); br.readBits(1);
      if (br.readBits(1)) {
        var lists = chromaFormatIdc !== 3 ? 8 : 12;
        for (var i = 0; i < lists; i++) {
          if (!br.readBits(1)) continue;
          var size = i < 6 ? 16 : 64;
          var last = 8, next = 8;
          for (var j = 0; j < size; j++) {
            if (next !== 0) {
              var d = br.se();
              next = (last + d + 256) % 256;
            }
            last = next === 0 ? last : next;
          }
        }
      }
    }
    br.ue();
    var pocType = br.ue();
    if (pocType === 0) br.ue();
    else if (pocType === 1) {
      br.readBits(1); br.se(); br.se();
      var n = br.ue();
      for (var k = 0; k < n; k++) br.se();
    }
    br.ue();
    br.readBits(1);
    var wMbs = br.ue() + 1;
    var hMbs = br.ue() + 1;
    var frameMbsOnly = br.readBits(1);
    if (!frameMbsOnly) br.readBits(1);
    br.readBits(1);
    var cropL = 0, cropR = 0, cropT = 0, cropB = 0;
    if (br.readBits(1)) { cropL = br.ue(); cropR = br.ue(); cropT = br.ue(); cropB = br.ue(); }
    var width = wMbs * 16 - cropL * 2 - cropR * 2;
    var height = hMbs * 16 * (frameMbsOnly ? 1 : 2) - cropT * 2 - cropB * 2;

    var fps = null;
    if (br.readBits(1)) {
      if (br.readBits(1)) {
        var idc = br.readBits(8);
        if (idc === 255) { br.readBits(16); br.readBits(16); }
      }
      if (br.readBits(1)) br.readBits(1);
      if (br.readBits(1)) {
        br.readBits(3); br.readBits(1);
        if (br.readBits(1)) { br.readBits(8); br.readBits(8); br.readBits(8); }
      }
      if (br.readBits(1)) { br.ue(); br.ue(); }
      if (br.readBits(1)) {
        var numUnits = br.readBits(32);
        var timeScale = br.readBits(32);
        br.readBits(1);
        if (numUnits) fps = timeScale / (2 * numUnits);
      }
    }
    return { width: width, height: height, profileIdc: profileIdc, levelIdc: levelIdc, fps: fps, chromaFormatIdc: chromaFormatIdc };
  } catch (e) {
    return null;
  }
}

// ── AAC AudioSpecificConfig 解析 ──
function parseAudioSpecificConfig(data) {
  try {
    var br = new BitReader(data);
    var aot = br.readBits(5);
    if (aot === 31) aot = 32 + br.readBits(6);
    var sampleRate = null;
    var sfIndex = br.readBits(4);
    if (sfIndex === 15) sampleRate = br.readBits(24);
    else sampleRate = [96000, 88200, 64000, 48000, 44100, 32000, 24000, 22050, 16000, 12000, 11025, 8000, 7350][sfIndex];
    var channels = br.readBits(4);
    return { aot: aot, sampleRate: sampleRate, channels: channels };
  } catch (e) {
    return null;
  }
}

var AOT_NAMES = { 1: 'AAC Main', 2: 'AAC LC', 3: 'AAC SSR', 4: 'AAC LTP', 5: 'SBR (HE-AAC)', 29: 'PS (HE-AACv2)' };

// ── AMF0 解析 ──
function readAMFValue(buf, off) {
  var type = buf[off++];
  if (type === 0) {
    var dv = new DataView(buf.buffer, buf.byteOffset + off, 8);
    return { type: type, value: dv.getFloat64(0, false), next: off + 8 };
  }
  if (type === 1) return { type: type, value: buf[off] !== 0, next: off + 1 };
  if (type === 2 || type === 12) {
    var lenBytes = type === 2 ? 2 : 4;
    var len = lenBytes === 2 ? ((buf[off] << 8) | buf[off + 1]) : new DataView(buf.buffer, buf.byteOffset + off).getUint32(0, false);
    var str = new TextDecoder().decode(buf.subarray(off + lenBytes, off + lenBytes + len));
    return { type: type, value: str, next: off + lenBytes + len };
  }
  return { type: type, value: undefined, next: off };
}

function parseOnMetaData(payload) {
  var meta = {};
  if (!payload || payload.length < 2) return meta;
  var rootType = payload[0];
  var off = 1;
  if (rootType === 8) {
    off += 4;
    for (;;) {
      var len = (payload[off] << 8) | payload[off + 1];
      off += 2;
      if (len === 9 && payload[off] === 0x09) break;
      var key = new TextDecoder().decode(payload.subarray(off, off + len));
      off += len;
      var r = readAMFValue(payload, off);
      off = r.next;
      if (typeof r.value !== 'undefined') meta[key] = r.value;
      if (off >= payload.length) break;
    }
  } else if (rootType === 3) {
    for (;;) {
      if (off + 2 > payload.length) break;
      var len2 = (payload[off] << 8) | payload[off + 1];
      off += 2;
      if (len2 === 0) { off += 1; break; }
      var key2 = new TextDecoder().decode(payload.subarray(off, off + len2));
      off += len2;
      var r2 = readAMFValue(payload, off);
      off = r2.next;
      if (typeof r2.value !== 'undefined') meta[key2] = r2.value;
      if (off >= payload.length) break;
    }
  }
  return meta;
}

// ── FLV tag 解析 ──
function parseTags() {
  var off = state.bufOff;

  if (!state.headerOk) {
    var buf = state.buffer;
    if (buf.length - off < 13) return;
    if (String.fromCharCode.apply(null, buf.subarray(off, off + 3)) !== 'FLV') {
      state.headerErr = true;
      state.diag.flvHeaderErr = true;
      return;
    }
    // FLV header: [0..2]="FLV", [3]=version, [4]=type flags, [5..8]=header size.
    state.diag.flvVersion = buf[off + 3];
    state.diag.flvHasVideo = !!(buf[off + 4] & 0x01);
    state.diag.flvHasAudio = !!(buf[off + 4] & 0x04);
    var headerSize = (buf[off + 5] << 24) | (buf[off + 6] << 16) | (buf[off + 7] << 8) | buf[off + 8];
    state.diag.flvHeaderSize = headerSize;
    off += headerSize + 4;
    state.headerOk = true;
    state.bufOff = off;
  }
  if (state.headerErr) return;

  var buf2 = state.buffer;
  var budgetEnd = performance.now() + 50;
  var guard = 0;
  while (buf2.length - off >= 11 && guard++ < 2000) {
    var tagType = buf2[off];
    var dataSize = (buf2[off + 1] << 16) | (buf2[off + 2] << 8) | buf2[off + 3];
    var timestamp = ((buf2[off + 4] << 16) | (buf2[off + 5] << 8) | buf2[off + 6]) | (buf2[off + 7] << 24);
    var total = 11 + dataSize + 4;
    if (buf2.length - off < total) break;

    var data = buf2.subarray(off + 11, off + 11 + dataSize);
    handleTag(tagType, timestamp, data);
    off += total;
    if (performance.now() > budgetEnd) break;
  }

  if (off > state.bufOff) {
    state.buffer = state.buffer.slice(off);
    state.bufOff = 0;
  }
}

var audioSeqInfo = null;

function kindName(kind) {
  if (kind === 'seq') return 'avcPacketType=0 (sequence header)';
  if (kind === 'frame') return 'avcPacketType=1 (frame)';
  if (kind === 'short') return 'codecId=7 但長度不足 5 bytes';
  return String(kind);
}

// Record a persistent AVC sequence-header anomaly (increment the counter only when it
// transitions from healthy to broken, so a recurring bad header is not double counted).
function setSeqError(title, checks) {
  if (!state.diag.seqError) state.diag.seqAnomalies++;
  state.diag.seqError = { title: title, checks: checks, at: state.seq };
}

// Record the very first video tag, so the AVC layer can report whether the stream
// started with a proper sequence header or jumped straight into frames/IDR.
function recordFirstVideoTag(kind) {
  if (state.diag.firstVideoKind !== null) return;
  state.diag.firstVideoKind = kind;
  state.diag.firstVideoSeq = state.seq;
  if (kind !== 'seq') {
    setSeqError('AVC sequence header 缺失', [{
      name: '首個 video tag', expected: 'avcPacketType=0 (sequence header)', actual: kindName(kind), ok: false,
    }]);
  }
}

// Parse the AVCDecoderConfigurationRecord of an AVC sequence header and return a
// per-field expected->actual report, so a malformed SPS/PPS is pinpointed instead of
// silently producing a null state.sps.
function inspectAvcSeqHeader(data) {
  var checks = [];
  function check(name, expected, actual, ok) { checks.push({ name: name, expected: expected, actual: actual, ok: !!ok }); }
  function fail() { return { ok: false, checks: checks, record: null }; }

  if (data.length < 5) { check('AVC sequence header 長度', '>= 5 bytes', data.length + ' bytes', false); return fail(); }
  var cfg = data.subarray(5);
  if (cfg.length < 7) { check('AVCDecoderConfigurationRecord', '>= 7 bytes', cfg.length + ' bytes', false); return fail(); }

  var version = cfg[0];
  check('configurationVersion', '1', String(version), version === 1);
  var lengthSizeMinusOne = cfg[4] & 0x03;
  check('lengthSizeMinusOne', '3 (4-byte NALU length)', String(lengthSizeMinusOne), lengthSizeMinusOne === 3);
  var numSps = cfg[5] & 0x1f;
  check('numOfSequenceParameterSets', '>= 1', String(numSps), numSps >= 1);

  var off = 6;
  if (off + 2 > cfg.length) { check('SPS 長度欄位', '2 bytes', '缺少', false); return fail(); }
  var spsLen = (cfg[off] << 8) | cfg[off + 1]; off += 2;
  check('SPS 長度', '> 0', String(spsLen), spsLen > 0);
  if (spsLen <= 0 || off + spsLen > cfg.length) { check('SPS 內容', spsLen + ' bytes', (cfg.length - off) + ' bytes (截斷)', false); return fail(); }
  var sps = cfg.subarray(off, off + spsLen); off += spsLen;

  if (off >= cfg.length) { check('numOfPictureParameterSets', '>= 1', '缺少', false); return fail(); }
  var numPps = cfg[off++];
  check('numOfPictureParameterSets', '>= 1', String(numPps), numPps >= 1);
  var ppsLens = [];
  for (var i = 0; i < numPps; i++) {
    if (off + 2 > cfg.length) { check('PPS[' + i + '] 長度', '2 bytes', '缺少', false); return fail(); }
    var ppsLen = (cfg[off] << 8) | cfg[off + 1]; off += 2;
    if (ppsLen <= 0 || off + ppsLen > cfg.length) { check('PPS[' + i + '] 內容', ppsLen + ' bytes', (cfg.length - off) + ' bytes (截斷)', false); return fail(); }
    ppsLens.push(ppsLen); off += ppsLen;
  }
  return { ok: true, checks: checks, record: { version: version, lengthSizeMinusOne: lengthSizeMinusOne, numSps: numSps, spsLen: spsLen, numPps: numPps, ppsLens: ppsLens, sps: sps } };
}

function handleTag(type, ts, data) {
  if (type === 9 && (state.firstVideoPts === undefined || state.firstVideoPts === null)) {
    state.firstVideoPts = ts;
  }
  state.seq++;
  var now = performance.now();
  var delta = state.lastTs !== null ? ts - state.lastTs : null;
  state.lastTs = ts;

  var secKey = Math.floor((now - state.startTime) / 1000);
  var bucket = state.perSec.get(secKey);
  if (!bucket) { bucket = { video: 0, audio: 0, videoPkts: 0, audioPkts: 0, packets: 0, ts: secKey }; state.perSec.set(secKey, bucket); }
  bucket.packets++;

  var row = { seq: state.seq, type: type, size: data.length, ts: ts, delta: delta, detail: '' };

  if (type === 18) {
    state.scriptTags++;
    state.meta = parseOnMetaData(data);
    row.typeName = 'SCRIPT';
    row.frame = '—';
    row.detail = Object.keys(state.meta).slice(0, 4).map(function (k) { return k + '=' + state.meta[k]; }).join(' ');
  } else if (type === 9) {
    state.videoTags++;
    bucket.video += data.length;
    bucket.videoPkts++;
    var frameType = data[0] >> 4;
    var codecId = data[0] & 0x0f;
    var avcInfo = '';
    var naluType = null;
    var avcPacketType = null;
    if (codecId === 7 && data.length >= 5) {
      avcPacketType = data[1];
      var cts = (data[2] << 16) | (data[3] << 8) | data[4];
      if (avcPacketType === 0) {
        recordFirstVideoTag('seq');
        state.diag.seqHeaders++;
        var insp = inspectAvcSeqHeader(data);
        if (!insp.ok) {
          setSeqError('AVC sequence header 結構錯誤', insp.checks);
          row.detail = '⚠ SPS/PPS 結構錯誤';
        } else {
          var rec = insp.record;
          state.naluLenSize = rec.lengthSizeMinusOne + 1;
          state.diag.naluLenSize = state.naluLenSize;
          state.sps = parseSPS(rec.sps);
          if (!state.sps) {
            setSeqError('SPS 解析失敗', insp.checks.concat([{ name: 'SPS RBSP 解析', expected: '可解析', actual: '失敗', ok: false }]));
            row.detail = '⚠ SPS 解析失敗';
          } else {
            var spsKey = state.sps.width + 'x' + state.sps.height + '/' + state.sps.profileIdc + '/' + state.sps.levelIdc;
            if (state.diag.lastSpsKey && state.diag.lastSpsKey !== spsKey) state.diag.seqChanged++;
            state.diag.lastSpsKey = spsKey;
            // A valid sequence header means the stream is decodable again.
            state.diag.seqError = null;
            row.detail = 'SPS/PPS';
            var profileName = ({ 66: 'Baseline', 77: 'Main', 100: 'High' })[state.sps.profileIdc] || ('Profile ' + state.sps.profileIdc);
            row.detail += ' ' + state.sps.width + '×' + state.sps.height + ' ' + profileName + ' L' + (state.sps.levelIdc / 10).toFixed(1);
          }
        }
      } else if (avcPacketType === 1) {
        recordFirstVideoTag('frame');
        var nalLenSize = state.naluLenSize || 4;
        var nalOff = 5 + nalLenSize;
        naluType = data.length > nalOff ? data[nalOff] & 0x1f : null;
        var nalNames = { 1: '非IDR', 5: 'IDR', 6: 'SEI', 7: 'SPS', 8: 'PPS' };
        avcInfo = 'AVC NALU=' + naluType + '(' + (nalNames[naluType] || '其他') + ') cts=' + cts;
        row.detail = avcInfo;
      } else {
        recordFirstVideoTag('type' + avcPacketType);
        setSeqError('未知的 avcPacketType', [{
          name: 'avcPacketType', expected: '0 (sequence header) 或 1 (frame)', actual: String(avcPacketType), ok: false,
        }]);
        row.detail = '未知 avcPacketType=' + avcPacketType;
      }
    } else {
      recordFirstVideoTag(codecId === 7 ? 'short' : ('codec' + codecId));
      row.detail = 'codec=' + codecId;
    }
    // AVC configuration/end tags also carry frameType=1, but are not pictures.
    // Counting them would move the GOP boundary away from the encoded keyframe.
    if (frameType === 1 && (codecId !== 7 || (data.length > 5 && data[1] === 1))) {
      state.keyframes++;
      if (state.lastKeyTs !== null) {
        var gap = ts - state.lastKeyTs;
        if (gap > 0 && gap < 600000) {
          if (gap < 100) {
            // Same boundary: an encoder that emits several IDRs in a row must not be reported as a
            // 0.02s GOP when its real interval is 2s.
            state.keyBurstRun += 1;
          } else {
            if (state.keyBurstRun > 1) {
              state.keyBursts.push(state.keyBurstRun);
              if (state.keyBursts.length > 200) state.keyBursts.shift();
            }
            state.keyBurstRun = 1;
            // GOP is measured boundary-start to boundary-start: a burst of IDRs at one boundary
            // must not shorten the reported interval.
            if (state.lastBoundaryTs !== null) {
              var boundaryGap = ts - state.lastBoundaryTs;
              if (boundaryGap > 0 && boundaryGap < 600000) {
                state.keyGaps.push(boundaryGap);
                state.keyGapTimes.push(elapsedSec());
                retainKeyGaps(300);
              }
            }
            state.lastBoundaryTs = ts;
          }
        }
      }
      state.lastKeyTs = ts;
      if (state.lastBoundaryTs === null) state.lastBoundaryTs = ts;
      row.frame = 'KEY';
      row.detail = '🔴 ' + (row.detail || '關鍵影格');
      // A keyframe that precedes any AVC sequence header cannot be decoded by a player.
      if (codecId === 7 && state.diag.seqHeaders === 0 && !state.diag.seqError) {
        setSeqError('關鍵影格早於 AVC sequence header', [{
          name: 'IDR 前的 sequence header', expected: '已收到', actual: '未收到', ok: false,
        }]);
      }
    } else {
      row.frame = 'INTER';
    }
    row.typeName = 'VIDEO';
    if (state.videoLastTs !== null) {
      var vdelta = ts - state.videoLastTs;
      if (vdelta > 5000) row.detail = (row.detail ? row.detail + ' | ' : '') + '⚠ 間距 ' + (vdelta / 1000).toFixed(1) + 's';
    }
    // Sample the A/V offset when a video frame arrives, comparing it with the newest audio PTS:
    // both then describe the same instant. Audio PTS advances continuously, so sampling on audio
    // tags against a stale video PTS made a healthy VFR (low-fps) source look like it was
    // oscillating by hundreds of ms. Skip the sample when audio has just stalled.
    if (state.audioLastTs !== null && state.audioLastTs !== undefined &&
        (performance.now() - (state.audioWall || 0)) < 1000) {
      var syncOff = state.audioLastTs - ts;
      var lastSync = state.syncSeries[state.syncSeries.length - 1];
      if (!lastSync || state.seq - lastSync.i > 10) {
        state.syncSeries.push({ i: state.seq, offset: syncOff, t: elapsedSec() });
        retainByTime(state.syncSeries, 180, 3000);
      }
    }
    state.videoLastTs = ts;
    state.packetSeries.push({ i: state.seq, size: data.length, key: frameType === 1, t: elapsedSec() });
    retainByTime(state.packetSeries, 180, 15000);

    state.videoBlocks = state.videoBlocks || [];
    state.videoBlocks.push({
      seq: state.seq, ts: ts, size: data.length,
      frame: frameType === 1 ? 'KEY' : 'INTER',
      codec: codecId === 7 ? 'H.264' : 'codec' + codecId,
      nalu: naluType,
      sps: state.sps ? state.sps.width + '×' + state.sps.height : null,
    });
    if (state.videoBlocks.length > 50) state.videoBlocks.shift();

    // Only actual frames feed the fps measurement; an AVC sequence header is not a
    // frame and used to inflate the measured fps (and jitter) by one tag per header.
    if (avcPacketType !== 0) {
      // A non-increasing video timestamp is a real DTS anomaly; an irregular interval is not.
      // Compare against the previous FRAME (history), because videoLastTs is already this tag.
      var prevFrame = state.videoTsHistory.length ? state.videoTsHistory[state.videoTsHistory.length - 1].ts : null;
      if (prevFrame !== null && prevFrame !== undefined && ts <= prevFrame) {
        state.videoRollbackCount = (state.videoRollbackCount || 0) + 1;
        state.dtsMarks.push({ t: elapsedSec(), kind: 'video', ts: ts, prev: prevFrame });
        retainByTime(state.dtsMarks, 300, 2000);
      }
      state.videoTsHistory.push({ ts: ts, wall: performance.now() });
      if (state.videoTsHistory.length > 600) state.videoTsHistory.shift();
    }
  } else if (type === 8) {
    state.audioTags++;
    bucket.audio += data.length;
    bucket.audioPkts++;
    var soundFormat = data[0] >> 4;
    var soundRateIdx = (data[0] >> 2) & 0x03;
    var channels = (data[0] & 0x01) + 1;
    var rateNames = [5500, 11025, 22050, 44100];
    var rate = soundFormat === 10 ? null : rateNames[soundRateIdx];
    row.typeName = 'AUDIO';
    row.frame = ({ 0: 'LPCM', 2: 'MP3', 10: 'AAC', 14: 'MP3 8kHz', 15: 'AAC' })[soundFormat] || ('FMT' + soundFormat);

    var aacTypeName = '—', aot = null, srate = rate, ch = channels;
    if (soundFormat === 10 && data.length >= 2) {
      var aacPacketType = data[1];
      if (aacPacketType === 0) {
        if (state.diag.firstAudioKind === null) { state.diag.firstAudioKind = 'seq'; state.diag.firstAudioSeq = state.seq; }
        state.diag.aacSeqHeaders++;
        audioSeqInfo = parseAudioSpecificConfig(data.subarray(2));
        aacTypeName = '序列頭 (ASC)';
        if (audioSeqInfo) {
          aot = audioSeqInfo.aot;
          srate = audioSeqInfo.sampleRate;
          ch = audioSeqInfo.channels;
          state.aacCfg = audioSeqInfo;
          state.diag.aacSeqError = null;
        } else {
          state.diag.aacSeqError = {
            title: 'AAC sequence header 解析失敗',
            checks: [{ name: 'AudioSpecificConfig', expected: '可解析 (5+4+4 bits)', actual: '解析失敗', ok: false }],
            at: state.seq,
          };
        }
        row.detail = 'AAC sequence header';
      } else if (aacPacketType === 1) {
        if (state.diag.firstAudioKind === null) {
          state.diag.firstAudioKind = 'frame';
          state.diag.firstAudioSeq = state.seq;
          state.diag.aacSeqError = {
            title: 'AAC sequence header 缺失',
            checks: [{ name: '首個 audio tag', expected: 'aacPacketType=0 (ASC)', actual: 'aacPacketType=1 (frame)', ok: false }],
            at: state.seq,
          };
        }
        aacTypeName = 'RAW frame';
        aot = state.aacCfg ? state.aacCfg.aot : null;
        srate = state.aacCfg ? state.aacCfg.sampleRate : null;
        ch = state.aacCfg ? state.aacCfg.channels : null;
        row.detail = 'AAC frame ' + data.length + ' B';
      }
    } else {
      if (state.diag.firstAudioKind === null) { state.diag.firstAudioKind = 'fmt' + soundFormat; state.diag.firstAudioSeq = state.seq; }
      row.detail = 'format=' + soundFormat;
    }

    // Only a real audio frame carries a media timestamp. The ASC tag's timestamp is meaningless,
    // so counting it made a republish (new ASC at ts=0) look like a PTS rollback.
    var isAudioFrame = !(soundFormat === 10 && data.length >= 2 && aacPacketType === 0);
    if (isAudioFrame && state.audioLastTs !== null && state.audioLastTs !== undefined) {
      var audioDelta = ts - state.audioLastTs;
      if (audioDelta <= -1000) {
        // A new timeline (publisher reconnected): not a defect, and it must not stay in the
        // warning count forever like the old single counter did.
        state.audioRestartCount = (state.audioRestartCount || 0) + 1;
      } else if (audioDelta <= -2) {
        state.audioDisorderCount = (state.audioDisorderCount || 0) + 1;
        state.lastAudioDisorder = { delta: audioDelta, at: elapsedSec(), ts: ts, prev: state.audioLastTs };
        state.dtsMarks.push({ t: elapsedSec(), kind: 'audio', ts: ts, prev: state.audioLastTs });
        retainByTime(state.dtsMarks, 300, 2000);
      } else if (audioDelta <= 0) {
        // Same millisecond: duplicate tag or millisecond rounding, not an audible defect.
        state.audioMicroCount = (state.audioMicroCount || 0) + 1;
      }
    }
    if (isAudioFrame) {
      if (state.firstAudioPts === undefined || state.firstAudioPts === null) {
        state.firstAudioPts = ts;
        state.firstAudioWall = performance.now();
      }
      state.lastAudioWall = performance.now();
      state.audioTsHistory.push({ ts: ts, wall: performance.now() });
      if (state.audioTsHistory.length > 600) state.audioTsHistory.shift();
      state.audioLastTs = ts;
    }
    state.audioWall = performance.now();
    state.audioBlocks = state.audioBlocks || [];
    state.audioBlocks.push({
      seq: state.seq, ts: ts, size: data.length,
      aacType: aacTypeName, srate: srate, channels: ch, aot: aot,
    });
    if (state.audioBlocks.length > 50) state.audioBlocks.shift();
  } else {
    row.typeName = 'TYPE' + type;
    row.frame = '—';
    row.detail = '';
  }

  state.bytes += 11 + data.length + 4;
  state.pendingRows.push(row);
  if (state.pendingRows.length > 800) state.pendingRows.shift();

  // The raw view only needs a prefix of each packet; copying up to 256KB per packet on the hot path
  // (and keeping 300 of them) cost tens of MB and stalled the player.
  var rawCap = 65536;
  state.rawCache.set(state.seq, data.slice(0, rawCap));
  state.rawMeta.set(state.seq, { typeName: row.typeName, ts: ts });
  state.rawCacheBytes += Math.min(data.length, rawCap);
  if (state.rawCache.size > 150) {
    var old = state.rawCache.keys().next().value;
    state.rawCacheBytes -= state.rawCache.get(old).length;
    state.rawCache.delete(old);
    state.rawMeta.delete(old);
  }
  // Track the raw cache size with a counter instead of re-scanning all entries on
  // every packet, which keeps the per-tag hot path O(1).
  while (state.rawCacheBytes > 4 * 1024 * 1024 && state.rawCache.size > 1) {
    var k2 = state.rawCache.keys().next().value;
    state.rawCacheBytes -= state.rawCache.get(k2).length;
    state.rawCache.delete(k2);
    state.rawMeta.delete(k2);
  }
}

// ── 指標計算 ──
function median(arr) {
  if (!arr.length) return 0;
  var a = arr.slice().sort(function (x, y) { return x - y; });
  var m = Math.floor(a.length / 2);
  return a.length % 2 ? a[m] : (a[m - 1] + a[m]) / 2;
}

// Linear-interpolated percentile, used to describe the offset sample distribution.
function percentile(arr, p) {
  if (!arr.length) return 0;
  var a = arr.slice().sort(function (x, y) { return x - y; });
  var pos = (a.length - 1) * p;
  var lo = Math.floor(pos), hi = Math.ceil(pos);
  if (lo === hi) return a[lo];
  return a[lo] + (a[hi] - a[lo]) * (pos - lo);
}

function measureFps() {
  var h = state.videoTsHistory;
  if (h.length < 10) return null;
  var wallSpan = h[h.length - 1].wall - h[0].wall;
  var tsSpan = h[h.length - 1].ts - h[0].ts;
  if (tsSpan <= 0 || wallSpan <= 0) return null;
  return (h.length - 1) / Math.max(tsSpan, 1) * 1000;
}

// Measure fps and frame-interval jitter over a recent window (last ~3s, falling back
// to the most recent 150 frames). measureFps() averages the whole 600-frame history,
// which hides a source that changes its rate; this recent window makes it visible.
function recentFpsStats() {
  var h = state.videoTsHistory;
  if (h.length < 10) return null;
  var lastTs = h[h.length - 1].ts;
  var win = h.filter(function (x) { return x.ts >= lastTs - 3000; });
  if (win.length < 10) win = h.slice(-Math.min(h.length, 150));
  if (win.length < 2) return null;

  var count = win.length - 1;
  var span = win[win.length - 1].ts - win[0].ts;
  var fps = span > 0 ? count / span * 1000 : 0;

  var gaps = [], sum = 0;
  for (var i = 1; i < win.length; i++) {
    var g = win[i].ts - win[i - 1].ts;
    if (g > 0) { gaps.push(g); sum += g; }
  }
  var mean = gaps.length ? sum / gaps.length : 0;
  var vsum = 0;
  for (var j = 0; j < gaps.length; j++) vsum += (gaps[j] - mean) * (gaps[j] - mean);
  var jitter = gaps.length ? Math.sqrt(vsum / gaps.length) : 0;
  return {
    fps: fps, jitterMs: jitter, count: win.length,
    minGap: gaps.length ? Math.min.apply(null, gaps) : 0,
    maxGap: gaps.length ? Math.max.apply(null, gaps) : 0,
  };
}

// Measure the media-tag rate of one stream over the last 3 seconds of media time. The previous
// version ignored its `kind` argument and always read the VIDEO history, so the audio check was
// comparing the video rate against the expected AAC frame rate (a 25 fps stream then looked like
// "audio dropping frames").
function recentMediaRates(kind) {
  var audio = kind === 'audio';
  var hist = audio ? (state.audioTsHistory || []) : state.videoTsHistory;
  var anchor = audio ? state.audioLastTs : state.videoLastTs;
  if (anchor === null || anchor === undefined) return { rate: 0, sent: 0, ts: 0 };
  var h = hist.filter(function (x) { return x.ts >= anchor - 3000; });
  if (h.length < 3) return { rate: 0, sent: 0, ts: 0 };
  // Count only positive gaps: a duplicate tag in the same millisecond must not inflate the rate,
  // which previously divided (frames-1) by the sum of the remaining gaps.
  var sumGaps = 0, gapCount = 0;
  var lastTs = null;
  for (var i = 0; i < h.length; i++) {
    if (lastTs !== null) {
      var gap = h[i].ts - lastTs;
      if (gap > 0) { sumGaps += gap; gapCount += 1; }
    }
    lastTs = h[i].ts;
  }
  var rate = sumGaps > 0 ? gapCount / sumGaps * 1000 : 0;
  return { rate: rate, sent: gapCount, ts: h[h.length - 1].ts };
}

// recentArrivalRates measures how fast tags are actually arriving at this reader. A fresh HTTP-FLV
// consumer first drains SRS's GOP cache and consumer queue, so it can read more media seconds than
// wall seconds; that is the reader catching up, not a fast source. Without this number the page
// blamed the source for its own read-ahead (2026-12-13).
function recentArrivalRates(kind) {
  var audio = kind === 'audio';
  var hist = audio ? (state.audioTsHistory || []) : (state.videoTsHistory || []);
  var now = performance.now();
  var h = hist.filter(function (x) { return x.wall >= now - 3000; });
  if (h.length < 3) return { rate: 0, samples: h.length };
  var span = (h[h.length - 1].wall - h[0].wall) / 1000;
  if (span <= 0) return { rate: 0, samples: h.length };
  return { rate: (h.length - 1) / span, samples: h.length };
}

// deliveryContentRatio > 1.05 means the reader is consuming faster than the media it carries, i.e.
// it is draining a buffer. In that state media/wall says nothing about the source.
function deliveryContentRatio(kind) {
  var delivery = recentArrivalRates(kind).rate;
  var content = recentMediaRates(kind).rate;
  if (!delivery || !content) return null;
  return delivery / content;
}

// recentTimelineRate is the sliding-window version of computeTimelineRate. The first-ever version
// kept the initial cache offset forever, so a reader that attached mid-stream showed a permanently
// faster timeline. Judging the last 10 seconds of arrivals removes that artifact.
function recentTimelineRate(kind) {
  var audio = kind === 'audio';
  var hist = audio ? (state.audioTsHistory || []) : (state.videoTsHistory || []);
  var now = performance.now();
  var h = hist.filter(function (x) { return x.wall >= now - 10000; });
  if (h.length < 4) return null;
  var wall = (h[h.length - 1].wall - h[0].wall) / 1000;
  if (wall < 5) return null;
  var media = (h[h.length - 1].ts - h[0].ts) / 1000;
  if (media <= 0) return null;
  return media / wall;
}

function audioFrameRate() {
  if (!state.aacCfg) return 0;
  var divisor = (state.aacCfg.aot === 5 || state.aacCfg.aot === 29) ? 2048 : 1024;
  return state.aacCfg.sampleRate / divisor;
}

// Audio bitrate over the last 5 seconds (or as many seconds as exist), from the same per-second
// buckets the bitrate chart uses. Returning the per-second spread makes "碼率穩定" measurable
// instead of a claim: a fixed 5s divisor under-reported the first seconds of a stream.
function recentAudioKbps() {
  if (!state.startTime) return { mean: 0, min: 0, max: 0, sd: 0, samples: 0 };
  var cur = Math.floor((performance.now() - state.startTime) / 1000);
  var start = Math.max(0, cur - 4);
  var series = [];
  for (var s = start; s <= cur; s++) {
    var b = state.perSec.get(s);
    series.push(b ? b.audio * 8 / 1024 : 0);
  }
  if (!series.length) return { mean: 0, min: 0, max: 0, sd: 0, samples: 0, zeros: 0 };
  var sum = 0, i, zeros = 0;
  for (i = 0; i < series.length; i++) { sum += series[i]; if (series[i] === 0) zeros++; }
  var mean = sum / series.length;
  var vsum = 0;
  for (i = 0; i < series.length; i++) vsum += (series[i] - mean) * (series[i] - mean);
  return {
    mean: Math.round(mean),
    min: Math.round(Math.min.apply(null, series)),
    max: Math.round(Math.max.apply(null, series)),
    sd: Math.sqrt(vsum / series.length),
    samples: series.length,
    zeros: zeros,
  };
}

// computeTimelineRate compares the media span between the first and last audio tags with the wall
// span between their arrivals, so startup latency and render lag cannot dilute it. It must be >= 10s
// of wall time: a short window is dominated by jitter.
function computeTimelineRate(firstTs, lastTs, firstWall, lastWall) {
  if (firstTs === null || firstTs === undefined || lastTs === null || lastTs === undefined ||
      firstWall === null || firstWall === undefined || lastWall === null || lastWall === undefined) {
    return null;
  }
  var wall = (lastWall - firstWall) / 1000;
  if (wall < 10) return null;
  var media = (lastTs - firstTs) / 1000;
  if (media <= 0) return null;
  return media / wall;
}

// silenceSecondsFromGap turns the largest observed audio-tag gap into seconds of missing audio.
// Byte-per-second buckets were noisy (a healthy CFR source produced 10 fake 3s "silences" because
// interleaving leaves some wall seconds without an audio tag); a media-time gap is the actual
// condition a viewer hears.
function silenceSecondsFromGap(maxGapMs) {
  if (!maxGapMs || maxGapMs < 1000) return 0;
  return Math.round(maxGapMs / 1000);
}

// audioSilenceText keeps the "silent seconds" row honest over time. The 5s window used to make the
// row appear and disappear as the window slid, so the layout jumped and the value vanished before it
// could be read. The row is now always rendered: current window plus the last occurrence and count.
function audioSilenceText(zeros, samples, now) {
  // Before the first audio tag the stream legitimately has no audio; counting those windows would
  // fabricate an outage history at every start (observed: 11 events right after 開始分析).
  if (state.firstAudioPts === null || state.firstAudioPts === undefined) return '尚未取得音訊';
  // The 5s window still holds the seconds before the first audio tag; counting those would report a
  // synthetic outage at every start (observed: 4 秒 / 累計 1 次 immediately after connect).
  var nowMs = now || Date.now();
  if (state.firstAudioWall !== null && state.firstAudioWall !== undefined &&
      nowMs - state.firstAudioWall < 5000) {
    return '量測中（近 5 秒）';
  }
  var s = state.audioSilence || (state.audioSilence = {events: 0, lastAt: null, active: false, lastSeconds: 0});
  if (zeros > 0) {
    if (!s.active) s.events++;
    s.active = true;
    s.lastAt = now || Date.now();
    if (zeros > s.lastSeconds) s.lastSeconds = zeros;
  } else {
    s.active = false;
  }
  var window = '（近 ' + (samples || 5) + ' 秒）';
  if (zeros > 0) return zeros + ' 秒' + window + ' ⚠';
  if (s.events > 0) {
    var at = s.lastAt ? new Date(s.lastAt).toLocaleTimeString() : '—';
    return '0 秒' + window + ' · 最近 ' + at + '（' + s.lastSeconds + ' 秒，累計 ' + s.events + ' 次）';
  }
  return '0 秒' + window;
}

// Audio tag interval distribution over the last 3 seconds of media time. The average rate hides a
// gap: 46.9/s over 3s still passes with one 500ms hole. Drops are counted against 1.5x the frame
// duration implied by the AAC sample rate.
function audioIntervalStats(expectedFps) {
  var h = state.audioTsHistory;
  if (!h || h.length < 5) return null;
  var anchor = state.audioLastTs;
  var win = h.filter(function (x) { return x.ts >= anchor - 3000; });
  if (win.length < 5) win = h.slice(-Math.min(h.length, 200));
  if (win.length < 5) return null;
  var gaps = [];
  for (var i = 1; i < win.length; i++) {
    var g = win[i].ts - win[i - 1].ts;
    if (g > 0) gaps.push(g);
  }
  if (!gaps.length) return null;
  var frameDur = expectedFps > 0 ? 1000 / expectedFps : 0;
  var drops = 0, longGaps = 0;
  for (i = 0; i < gaps.length; i++) {
    if (frameDur > 0 && gaps[i] > frameDur * 1.5) drops++;
    if (gaps[i] > 500) longGaps++;
  }
  gaps.sort(function (a, b) { return a - b; });
  return {
    median: gaps[Math.floor(gaps.length / 2)],
    p95: gaps[Math.min(gaps.length - 1, Math.floor(gaps.length * 0.95))],
    max: gaps[gaps.length - 1],
    drops: drops, longGaps: longGaps, count: gaps.length,
  };
}

// ── 資訊卡 ──
function renderMetaCard() {
  var el = document.getElementById('metaInfo');
  if (!state.meta) { el.innerHTML = '<span class="text-dim">尚未擷取</span>'; return; }
  var rows = Object.keys(state.meta).map(function (k) {
    return '<div  class="flex-between"><span class="text-dim">' + esc(k) + '</span><span>' + esc(state.meta[k]) + '</span></div>';
  }).join('');
  el.innerHTML = rows;
}

function renderVideoCard() {
  var el = document.getElementById('videoInfo');
  if (!state.videoTags) { el.innerHTML = '<span class="text-dim">尚未擷取</span>'; return; }
  var rows = [];
  if (state.sps) {
    rows.push(infoRow('解析度', state.sps.width + ' × ' + state.sps.height));
    rows.push(infoRow('Profile', ({ 66: 'Baseline', 77: 'Main', 100: 'High' })[state.sps.profileIdc] || state.sps.profileIdc));
    rows.push(infoRow('色彩格式', ({ 0: '4:0:0', 1: '4:2:0', 2: '4:2:2', 3: '4:4:4' })[state.sps.chromaFormatIdc] || ('choma=' + state.sps.chromaFormatIdc)));
    rows.push(infoRow('Level', (state.sps.levelIdc / 10).toFixed(1)));
    if (state.sps.fps) rows.push(infoRow('FPS (VUI)', state.sps.fps.toFixed(2)));
  }
  var fps = measureFps();
  if (fps) rows.push(infoRow('量測 FPS', fps.toFixed(1)));
  rows.push(infoRow('關鍵影格', state.keyframes));
  if (state.keyGaps.length) {
    rows.push(infoRow('GOP 中位數', (median(state.keyGaps) / 1000).toFixed(2) + 's'));
    rows.push(infoRow('GOP 最近一次', (state.keyGaps[state.keyGaps.length - 1] / 1000).toFixed(2) + 's'));
    rows.push(infoRow('GOP 最大', (Math.max.apply(null, state.keyGaps) / 1000).toFixed(2) + 's'));
    var bursts = state.keyBursts.concat(state.keyBurstRun > 1 ? [state.keyBurstRun] : []);
    if (bursts.length) {
      rows.push(infoRow('關鍵影格群組', median(bursts) + ' 幀／邊界（' + bursts.length + ' 組）'));
    }
  }
  el.innerHTML = rows.join('');
}

function renderAudioCard() {
  var el = document.getElementById('audioInfo');
  if (!state.audioTags) { el.innerHTML = '<span class="text-dim">尚未擷取</span>'; return; }
  var rows = [];
  if (state.aacCfg) {
    rows.push(infoRow('AOT', AOT_NAMES[state.aacCfg.aot] || state.aacCfg.aot));
    rows.push(infoRow('取樣率', state.aacCfg.sampleRate + ' Hz'));
    rows.push(infoRow('頻道', state.aacCfg.channels + ' ch'));

    // The card used to stop here, which hid every timing problem inside an expandable diagnostic
    // layer. The measured rate, gaps, bitrate spread and PTS counters belong on the summary card.
    var targetFps = audioFrameRate();
    var frameDurMs = 1000 / targetFps;
    var samplesPerFrame = (state.aacCfg.aot === 5 || state.aacCfg.aot === 29) ? 2048 : 1024;
    rows.push(infoRow('每影格樣本', samplesPerFrame + '（' + frameDurMs.toFixed(1) + 'ms）'));

    var measured = recentMediaRates('audio').rate;
    var dev = targetFps > 0 && measured > 0 ? (measured / targetFps - 1) : 0;
    rows.push(infoRow('量測幀率', measured > 0
      ? measured.toFixed(1) + ' / 秒（目標 ' + targetFps.toFixed(1) + '，' +
        (dev > 0 ? '+' : '') + (dev * 100).toFixed(1) + '%）' + (Math.abs(dev) > 0.10 ? ' ⚠' : '')
      : '—'));

    var br = recentAudioKbps();
    rows.push(infoRow('位元率', br.mean > 0
      ? br.mean + ' kbps（近 ' + br.samples + ' 秒 ' + br.min + '–' + br.max + '，σ ' + br.sd.toFixed(1) + '）'
      : '—'));
    var audioIv = audioIntervalStats();
    var silenceSec = audioIv ? silenceSecondsFromGap(audioIv.max) : 0;
    rows.push(infoRow('無音訊秒數', audioSilenceText(silenceSec, 3)));

    var ist = audioIntervalStats(targetFps);
    if (ist) {
      rows.push(infoRow('音訊間隔', '中位 ' + ist.median.toFixed(1) + ' / p95 ' + ist.p95.toFixed(1) +
        ' / 最大 ' + ist.max.toFixed(1) + ' ms'));
      rows.push(infoRow('間隔異常', '>1.5× 影格 ' + ist.drops + ' 次' +
        (ist.longGaps ? '、>500ms ' + ist.longGaps + ' 次' : '') +
        (ist.drops > 0 || ist.longGaps > 0 ? ' ⚠' : '')));
    } else {
      rows.push(infoRow('音訊間隔', '樣本不足'));
    }

    var disorder = state.audioDisorderCount || 0;
    var restart = state.audioRestartCount || 0;
    var micro = state.audioMicroCount || 0;
    rows.push(infoRow('PTS 異常', '亂序 ' + disorder + ' 次（重連 ' + restart + '、重複 ' + micro + '）' +
      (disorder ? ' ⚠' : '')));
  } else {
    rows.push(infoRow('格式', '未偵測到 AAC 序列頭'));
  }
  if (state.audioLastTs !== null && state.audioLastTs !== undefined) {
    rows.push(infoRow('目前 PTS', state.audioLastTs + ' ms'));
  }
  el.innerHTML = rows.join('');
}

function infoRow(k, v) {
  return '<div  class="flex-between"><span class="text-dim">' + esc(k) + '</span><span>' + esc(v) + '</span></div>';
}

// ── 健康診斷 ──
function badge(cls, text) {
  // Escape any HTML metacharacters in the text so user/stats-derived values
  // can never inject markup (CodeQL js/xss-through-dom).
  var esc = String(text).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;').replace(/'/g, '&#39;');
  return '<span class="badge ' + cls + '">' + esc + '</span> ';
}

function renderHealth() {
  var el = document.getElementById('healthFlags');
  var elapsed = (performance.now() - state.startTime) / 1000;
  var flags = [];
  var videoOnly = state.videoTags > 0 && state.audioTags === 0;
  var audioOnly = state.audioTags > 0 && state.videoTags === 0;

  if (elapsed > 3) {
    // Only judge the timeline once the reader has stopped draining its initial buffer. A fresh
    // consumer reads faster than real time until SRS's cache is empty, which is not a source fault.
    var dc = deliveryContentRatio('audio');
    var tl = recentTimelineRate('audio');
    if (dc !== null && dc > 1.05) {
      flags.push(badge('badge-info', '讀取端追趕緩衝 ' + dc.toFixed(2) + '×'));
    } else if (tl !== null && tl > 1.05) {
      flags.push(badge('badge-warn', '交付時間軸 ' + tl.toFixed(2) + '×'));
    }
    if (state.videoTags === 0 && state.audioTags === 0) flags.push(badge('badge-err', '無媒體封包'));
    else if (videoOnly) flags.push(badge('badge-warn', '只有影片'));
    else if (audioOnly) flags.push(badge('badge-warn', '只有音訊'));
    else flags.push(badge('badge-ok', '已收到影音封包'));
  }

  if (elapsed > 10) {
    if (!state.keyframes) flags.push(badge('badge-err', '10 秒無關鍵影格'));
    else if (!state.keyGaps.length) {
      flags.push(badge('badge-warn', 'GOP 樣本不足'));
    } else {
      var maxGap = Math.max.apply(null, state.keyGaps);
      var gopWindow = '最近 ' + state.keyGaps.length + ' 個 GOP 最大 ';
      if (maxGap > 10000) flags.push(badge('badge-err', gopWindow + (maxGap / 1000).toFixed(1) + 's'));
      else if (maxGap > 5000) flags.push(badge('badge-warn', gopWindow + (maxGap / 1000).toFixed(1) + 's（偏大）'));
      else flags.push(badge('badge-ok', gopWindow + (maxGap / 1000).toFixed(1) + 's（≤5s）'));
    var burstList = state.keyBursts.concat(state.keyBurstRun > 1 ? [state.keyBurstRun] : []);
    if (burstList.length >= 2 && median(burstList) > 1.5) {
      flags.push(badge('badge-warn', '關鍵影格連續 ' + median(burstList) + ' 幀／邊界'));
    }
    }

    var kbps = state.bytes * 8 / 1024 / Math.max(elapsed, 0.001);
    if (kbps < 100) flags.push(badge('badge-warn', '位元率偏低 ' + kbps.toFixed(0) + ' kbps'));
    else if (kbps > 20000) flags.push(badge('badge-warn', '位元率偏高 ' + kbps.toFixed(0) + ' kbps'));
  }

  if (elapsed > 30) {
    var fps = measureFps();
    var recent = recentMediaRates();
    if (fps && state.sps && state.sps.fps) {
      var ratio = fps / state.sps.fps;
      if (ratio < 0.9) flags.push(badge('badge-err', '影片疑似掉幀 (量測 ' + fps.toFixed(1) + '/' + state.sps.fps.toFixed(1) + ')'));
    }

    if (state.offsetSamples.length > 40) {
      var offsets = state.offsetSamples.map(function (o) { return o.offset; });
      var start = median(offsets.slice(0, 20));
      var end = median(offsets.slice(-20));
      var drift = end - start;
      if (drift > 800) flags.push(badge('badge-err', '音訊掉幀 (偏移 +' + drift.toFixed(0) + 'ms)'));
      else if (drift < -800) flags.push(badge('badge-err', '影片掉幀 (偏移 ' + drift.toFixed(0) + 'ms)'));
    }
  }

  if (state.videoLastTs !== null && state.audioLastTs !== null) {
    var sync = state.audioLastTs - state.videoLastTs;
    if (Math.abs(sync) > 3000) flags.push(badge('badge-warn', '影音偏移 ' + sync + 'ms'));
  }

  if (!flags.length) flags.push(badge('badge-ok', '正常'));
  el.innerHTML = flags.join('');
}

// ── 分層診斷 ──
// Render each layer of the RTMP/FLV pipeline as expected -> actual, so the abnormal
// layer is obvious. The AVC sequence header layer gets a prominent banner when broken.
// GOP distribution: percentiles plus a coarse histogram, so an irregular keyframe interval (a source
// encoder that inserts extra I-frames, or scene-cut bursts) is visible instead of hidden by the
// single "median" number.
function updateGopDistribution() {
  var el = document.getElementById('gopDist');
  if (!el) return;
  var gaps = state.keyGaps || [];
  if (gaps.length < 4) {
    el.textContent = 'GOP 分布會在累積幾個關鍵影格後顯示。';
    return;
  }
  var sorted = gaps.slice().sort(function (a, b) { return a - b; });
  var pct = function (p) { return sorted[Math.min(sorted.length - 1, Math.floor(sorted.length * p))]; };
  // 4 buckets by absolute gap so the shape is interpretable without knowing the nominal GOP.
  var edges = [1000, 2000, 5000, 10000];
  var counts = [0, 0, 0, 0, 0];
  gaps.forEach(function (g) {
    var i = 0;
    while (i < edges.length && g > edges[i]) i++;
    counts[i]++;
  });
  var buckets = [
    '≤1s ' + counts[0], '1-2s ' + counts[1], '2-5s ' + counts[2], '5-10s ' + counts[3], '>10s ' + counts[4],
  ];
  el.textContent = 'p50 ' + (pct(0.5) / 1000).toFixed(2) + 's / p90 ' + (pct(0.9) / 1000).toFixed(2) +
    's / p99 ' + (pct(0.99) / 1000).toFixed(2) + 's　分布：' + buckets.join('、');
}

// The first video PTS of this session, i.e. the FLV timeline origin used by the preview player.
function startPtsMs() {
  return state.firstVideoPts === undefined || state.firstVideoPts === null ? 0 : state.firstVideoPts;
}

// One compact chip per layer in a single row, so the overall health is scannable at a glance; the
// expected -> actual detail is nested and only visible when the layer is opened (or is not ok).
// A layer that was ever in warn/err stays open (and keeps a "recovered" mark) even after it turns
// ok, so a flapping condition cannot hide the anomaly before it has been read. The operator's own
// expand/collapse choice wins over both rules and survives re-renders.
function layerRow(layer, idx) {
  var cls = layer.status === 'ok' ? 'badge-ok' : layer.status === 'warn' ? 'badge-warn'
    : layer.status === 'err' ? 'badge-err' : 'badge-info';
  var label = layer.status === 'ok' ? '正常' : layer.status === 'warn' ? '注意'
    : layer.status === 'err' ? '異常' : '待測';
  var key = layer.name;
  var isBad = layer.status === 'warn' || layer.status === 'err';
  state.layerSeenBad = state.layerSeenBad || {};
  state.layerOpen = state.layerOpen || {};
  if (isBad) state.layerSeenBad[key] = true;
  var seenBad = !!state.layerSeenBad[key];
  var userOpen = state.layerOpen[key];
  var open = userOpen !== undefined ? userOpen : (isBad || seenBad);
  // "Recovered" marker: the layer was bad at some point in this session and is ok now.
  var recovered = seenBad && !isBad && layer.status !== 'pending'
    ? '<span class="badge-recovered" data-clear="' + esc(key) + '" title="點擊清除標記">已恢復</span>' : '';
  var detailId = 'layerDetail' + idx;
  return '<div class="diag-layer">' +
    '<div class="diag-layer-head" style="cursor:pointer" data-target="' + detailId + '" data-key="' + esc(key) + '">' +
      badge(cls, label) +
      '<span class="diag-layer-name">' + esc(layer.name) + '</span>' + recovered +
      '<span class="diag-layer-toggle text-dim fs-12">' + (open ? '▾' : '▸') + '</span></div>' +
    '<div class="diag-layer-body' + (open ? '' : ' hidden') + '" id="' + detailId + '">' +
      '<span class="diag-layer-exp">預期</span> ' + esc(layer.expected) +
      ' <span class="diag-layer-exp">→ 實際</span> ' + esc(layer.actual) +
      (layer.details && layer.details.length ? layer.details.map(function (line) {
        return '<div class="diag-layer-detail fs-12 text-dim">' + esc(line) + '</div>';
      }).join('') : '') + '</div>' +
    '</div>';
}

function avcLayer() {
  var d = state.diag;
  var status = d.seqError ? 'err' : d.firstVideoKind === null ? 'pending'
    : (d.seqAnomalies > 0 || d.seqChanged > 0 ? 'warn' : 'ok');
  var actual;
  if (d.firstVideoKind === null) {
    actual = '尚未收到 video tag';
  } else {
    actual = '首個 video tag #' + d.firstVideoSeq + ' = ' + kindName(d.firstVideoKind) +
      '；seq header x' + d.seqHeaders + (d.naluLenSize ? ('；NALU length=' + d.naluLenSize) : '');
    if (d.seqChanged) actual += '；SPS 變更 x' + d.seqChanged;
    if (!d.seqError && d.seqAnomalies) actual += '；曾異常 x' + d.seqAnomalies + '（已恢復）';
  }
  return {
    name: 'AVC 序列標頭 (SPS/PPS)', status: status,
    expected: '首個 video tag 為 avcPacketType=0，含有效 SPS+PPS', actual: actual,
  };
}

function buildLayerDiag() {
  var d = state.diag;
  var layers = [];

  // Layer 0: SRS source-side snapshot (SRS stream API). recv_30s is the ingest
  // bitrate; comparing it with the FLV-measured bitrate isolates source vs delivery.
  var a = resolveAnalysis();
  var src = findSrsStream(a.app, a.stream);
  var l0status = 'pending', l0actual = '尚未取得來源端資料（需登入且流在線）';
  if (src) {
    var recv = src.kbps && src.kbps.recv_30s;
    var send = src.kbps && src.kbps.send_30s;
    var pub = src.publish && src.publish.active;
    var vd = src.video ? (src.video.codec + ' ' + (src.video.profile || '') + ' ' + (src.video.width || '?') + 'x' + (src.video.height || '?')).trim() : '無';
    var ad = src.audio ? (src.audio.codec + ' ' + (src.audio.sample_rate || '?') + 'Hz ' + (src.audio.channel || src.audio.channels || '?') + 'ch').trim() : '無';
    var measured = state.running ? (state.bytes * 8 / 1024 / Math.max((performance.now() - state.startTime) / 1000, 0.001)) : null;
    var ingest = ingestRateOf(a.app, a.stream);
    var expectedAudio = expectedAacFramesPerSec(src.audio && src.audio.sample_rate, src.audio && src.audio.profile);
    var outputAudio = recentMediaRates('audio').rate;
    var rate = ingest && ingest.rate ? ingest.rate : null;
    var verdict = judgeIngestRate(expectedAudio, rate ? rate.audio : null, outputAudio);
    l0status = (pub === false) ? 'err' : verdict.status;
    l0actual = '推流=' + (pub ? '是' : '否') + '、clients=' + (src.clients || 0) +
      '、recv=' + (recv != null ? recv : '—') + 'kbps、send=' + (send != null ? send : '—') + 'kbps' +
      (measured != null ? ('、FLV 實測=' + measured.toFixed(0) + 'kbps') : '') +
      '；video=' + vd + '；audio=' + ad +
      '；接收音訊=' + (rate ? rate.audio.toFixed(1) : '—') + '/秒' +
      (expectedAudio > 0 ? ('（預期 ' + expectedAudio.toFixed(1) + '，' +
        (rate ? Math.round(rate.audio / expectedAudio * 100) : '—') + '%）') : '') +
      (verdict.note ? '；⚠ ' + verdict.note : '');
    if (pub !== false && verdict.status === 'ok' && state.running && recv > 0 && measured != null && measured < recv * 0.8) {
      l0status = 'warn';
      l0actual += '（FLV 位元率明顯低於來源，交付層可能掉包）';
    }
  }
  var l0details = [];
  if (src) {
    var ing = ingestRateOf(a.app, a.stream);
    if (ing && ing.rate) {
      l0details.push('接收（近 ' + Math.round(ing.rate.window) + ' 秒）：音訊 ' + ing.rate.audio.toFixed(1) +
        '/秒、視訊 ' + ing.rate.video.toFixed(1) + '/秒、' + Math.round(ing.rate.kbps) + ' kbps');
      l0details.push('本頁量測音訊：' + (recentMediaRates('audio').rate > 0
        ? recentMediaRates('audio').rate.toFixed(1) + '/秒' : '—') +
        '（與接收比較即可分辨來源少送或後段掉包）');
      if (ing.resets) l0details.push('來源重新推流 ' + ing.resets + ' 次（計數器重置，重新累積 60 秒）');
    } else {
      l0details.push('接收速率量測中：SRS 累積計數器需累積 60 秒；短窗會把成批送出誤判成掉包');
    }
  }
  layers.push({ name: '來源接收 (SRS API)', status: l0status,
    expected: 'publish active；60 秒窗接收音訊 ≈ 取樣率/1024；本頁量測 ≈ 接收',
    actual: l0actual, details: l0details });

  // Layer 0b: delivery timeline. It is NOT the source timeline: a fresh HTTP-FLV consumer starts
  // with SRS's GOP cache and consumer queue, so it can read more media seconds than wall seconds
  // until it catches up. When delivery/content > 1.05 the window is marked as catch-up and the
  // timing verdict is withheld instead of blaming the publisher.
  var dcRatio = deliveryContentRatio('audio');
  var tlRate = recentTimelineRate('audio');
  var tlVerdict = timelineVerdict(tlRate);
  var tlExpected = expectedAacFramesPerSec(state.aacCfg && state.aacCfg.sampleRate,
    (state.aacCfg && (state.aacCfg.aot === 5 || state.aacCfg.aot === 29)) ? 'HE' : 'LC');
  var tlAudioRate = recentMediaRates('audio').rate;
  var tlDelivery = recentArrivalRates('audio').rate;
  var catchingUp = dcRatio !== null && dcRatio > 1.05;
  layers.push({
    name: '交付時間軸', status: catchingUp ? 'pending' : (tlRate === null ? 'pending' : tlVerdict.status),
    expected: '交付的媒體秒數 / 實際秒數 ≈ 1.00（±5%）；追趕緩衝時不判定',
    actual: catchingUp
      ? ('讀取端追趕緩衝：交付 ' + tlDelivery.toFixed(1) + '/秒 > 內容 ' +
         (tlAudioRate > 0 ? tlAudioRate.toFixed(1) : '—') + '/秒，暫不判定來源')
      : (tlRate === null ? '累積中（需 10 秒）'
        : ('時間軸 ' + tlRate.toFixed(2) + '×、音訊 ' +
           (tlAudioRate > 0 ? tlAudioRate.toFixed(1) : '—') + ' 個/媒體秒（應 ' +
           (tlExpected > 0 ? tlExpected.toFixed(1) : '—') + '）' +
           (tlVerdict.note ? '；⚠ ' + tlVerdict.note : ''))),
    details: catchingUp
      ? ['新連線會先讀 SRS 的 GOP cache／consumer queue；交付速率高於內容速率時，media/wall 不代表來源。']
      : (tlRate === null ? [] : [
        '每個媒體秒只有 ' + (tlAudioRate > 0 ? tlAudioRate.toFixed(1) : '—') +
          ' 個音訊封包，交付時間軸卻前進 ' + tlRate.toFixed(2) + ' 秒/實際秒' +
          (tlRate > 1.05 ? '：下游會因為音訊內容不足而斷音' : ''),
      ]),
  });

  // Layer 1: HTTP-FLV transport. The receive buffer is also shown: if it keeps growing,
  // the parser cannot keep up and the server-side consumer queue may overflow (GOP drops).
  var bufKB = state.buffer ? Math.round(state.buffer.length / 1024) : 0;
  var bufLag = state.buffer && state.buffer.length > 2 * 1024 * 1024;
  var l1status = d.httpError ? 'err' : d.httpStatus === null ? 'pending'
    : (d.httpStatus === 200 ? (/flv/i.test(d.httpType || '') ? (bufLag ? 'warn' : 'ok') : 'warn') : 'err');
  layers.push({
    name: 'HTTP-FLV 連線', status: l1status,
    expected: 'HTTP 200 + Content-Type video/x-flv',
    actual: d.httpError ? ('連線失敗：' + d.httpError)
      : d.httpStatus === null ? '尚未連線'
      : ('HTTP ' + d.httpStatus + ' / ' + (d.httpType || '(無 Content-Type)') +
         '；接收緩衝 ' + bufKB + ' KB' + (bufLag ? '（解析落後，可能造成伺服器丟 GOP）' : '')),
  });

  // Layer 2: FLV container.
  var l2status = d.flvHeaderErr ? 'err' : d.flvVersion === null ? 'pending' : 'ok';
  layers.push({
    name: 'FLV 容器', status: l2status,
    expected: '簽章 FLV、version 1、hasVideo=1',
    actual: d.flvVersion === null ? (d.flvHeaderErr ? 'header 簽章損毀' : '尚未收到 header')
      : ('version=' + d.flvVersion + '、video=' + (d.flvHasVideo ? 1 : 0) +
         '、audio=' + (d.flvHasAudio ? 1 : 0) + '、headerSize=' + d.flvHeaderSize),
  });

  // Layer 3: AVC sequence header.
  layers.push(avcLayer());

  // Layer 4: video timestamps (recent window vs the encoder's declared VUI rate).
  var stats = recentFpsStats();
  var vui = state.sps && state.sps.fps ? state.sps.fps : null;
  var l4status = 'pending', l4actual = '尚未累積足夠影格';
  if (stats) {
    // A variable frame rate (phone screen recording while idle, screen share) legitimately has
    // uneven intervals and a low average fps, so only non-monotonic timestamps count as a fault.
    // Comparing the average against VUI there would flag a healthy VFR source.
    var vfr = stats.jitterMs > 100 || stats.maxGap > 500;
    var rolls = state.videoRollbackCount || 0;
    l4status = rolls > 0 ? 'warn' : 'ok';
    l4actual = stats.fps.toFixed(1) + ' fps（近 ' + stats.count + ' 幀）、jitter ' + stats.jitterMs.toFixed(1) +
      'ms、間距 ' + stats.minGap + '-' + stats.maxGap + 'ms';
    if (vui) l4actual += '；VUI ' + vui.toFixed(1);
    if (vfr) l4actual += '；VFR／低幀率來源，間距不固定屬正常';
    if (rolls > 0) l4actual += '；⚠ 時間戳回退 ' + rolls + ' 次';
  }
  layers.push({
    name: '視訊時間戳 (DTS)', status: l4status,
    expected: '單調遞增（VFR 來源允許間距不固定）', actual: l4actual,
  });

  // Layer 5: AAC sequence header. Judged by whether an ASC has been parsed, not by the FIRST audio
  // tag: a stream that started mid-GOP (or lost the cached header) used to stay "missing" forever
  // even after the audio was fine again.
  var l5status, l5actual;
  if (state.aacCfg) {
    l5status = 'ok';
    l5actual = 'ASC x' + d.aacSeqHeaders + '；AOT=' + state.aacCfg.aot + ' SR=' + state.aacCfg.sampleRate +
      ' ch=' + state.aacCfg.channels + (d.firstAudioSeq ? '；首個 audio tag #' + d.firstAudioSeq + ' = ' + kindName(d.firstAudioKind) : '');
  } else if (state.audioTags > 0) {
    // Audio is flowing but the header never arrived: it plays as data but a decoder cannot start.
    l5status = 'warn';
    l5actual = '已收到 ' + state.audioTags + ' 個音訊 tag，但未收到 ASC（播放器可能無聲）；若之後收到 ASC 會自動恢復';
  } else {
    l5status = 'pending';
    l5actual = '尚未收到 audio tag';
  }
  layers.push({
    name: 'AAC 序列標頭 (ASC)', status: l5status,
    expected: '首個 audio tag 為 aacPacketType=0 (ASC)', actual: l5actual,
  });

  // Layer: audio stream health. Format alone is not health: the tag rate must match the AAC frame
  // duration implied by the sample rate, the interval distribution must show no holes, and the
  // bitrate must be plausible AND stable. A single averaged line could not tell those apart.
  var lAudioStatus = 'pending', lAudioActual = '尚未收到音訊封包';
  var lAudioDetails = [];
  if (!state.aacCfg && state.audioTags > 0) {
    // Frames are arriving without a header: report what IS measurable (frame rate/bitrate) instead
    // of a permanent "waiting for ASC" state.
    var fallbackKbps = recentAudioKbps();
    lAudioStatus = 'warn';
    lAudioActual = '已收到 ' + state.audioTags + ' 個音訊 tag' +
      (fallbackKbps.mean > 0 ? '、約 ' + fallbackKbps.mean + ' kbps' : '') +
      '；缺 ASC，無法判定取樣率與目標幀率（收到 ASC 後會自動恢復）';
  } else if (state.aacCfg) {
    var afr = audioFrameRate();
    var aRate = recentMediaRates('audio').rate;
    var aBr = recentAudioKbps();
    var ist = audioIntervalStats(afr);
    var notes = [];
    var st = 'ok';
    var rateDev = (afr > 0 && aRate > 0) ? (aRate / afr - 1) : 0;
    // Symmetric tolerance: a rate far ABOVE the AAC frame rate is also wrong (duplicated tags),
    // and the old check only caught a low rate.
    if (afr > 0 && aRate > 0 && Math.abs(rateDev) > 0.10) {
      st = 'warn';
      notes.push('幀率偏差 ' + (rateDev > 0 ? '+' : '') + (rateDev * 100).toFixed(1) + '%');
    }
    if (ist && ist.drops > 0) {
      st = 'warn';
      notes.push('間隔 >1.5× 影格 ' + ist.drops + ' 次');
    }
    if (state.audioDisorderCount > 0) {
      st = 'warn';
      var lastDisorder = state.lastAudioDisorder;
      notes.push('PTS 亂序 ' + state.audioDisorderCount + ' 次' +
        (lastDisorder ? '（最近 ' + lastDisorder.delta.toFixed(0) + 'ms）' : ''));
    }
    if (aBr.mean > 0 && (aBr.mean < 16 || aBr.mean > 512)) {
      if (st === 'ok') st = 'warn';
      notes.push('碼率異常');
    }
    lAudioStatus = st;
    lAudioActual = (aRate > 0 ? aRate.toFixed(1) : '—') + ' 幀/秒（目標 ' + (afr > 0 ? afr.toFixed(1) : '—') +
      (afr > 0 && aRate > 0 ? '，偏差 ' + (rateDev * 100).toFixed(1) + '%' : '') + '）、' +
      (aBr.mean > 0 ? aBr.mean + ' kbps' : '碼率 —') +
      '、AOT=' + state.aacCfg.aot + ' ' + state.aacCfg.sampleRate + 'Hz ' + state.aacCfg.channels + 'ch' +
      (notes.length ? '；⚠ ' + notes.join('、') : '');

    if (aBr.mean > 0) {
      lAudioDetails.push(aBr.samples >= 2
        ? '碼率近 ' + aBr.samples + ' 秒：' + aBr.min + '–' + aBr.max + ' kbps，σ ' + aBr.sd.toFixed(1)
        : '碼率：只有 1 秒樣本，仍需累積');
    }
    if (ist) {
      lAudioDetails.push('音訊間隔：中位 ' + ist.median.toFixed(1) + 'ms、p95 ' + ist.p95.toFixed(1) +
        'ms、最大 ' + ist.max.toFixed(1) + 'ms（影格 ' + (1000 / afr).toFixed(1) + 'ms）' +
        (ist.longGaps > 0 ? '，>500ms ' + ist.longGaps + ' 次' : ''));
    } else {
      lAudioDetails.push('音訊間隔：樣本不足（需累積 5 個間隔）');
    }
    if (state.audioRestartCount) {
      lAudioDetails.push('時間戳重置 ' + state.audioRestartCount + ' 次（推流端重連，不列入警告）');
    }
    if (state.audioMicroCount) {
      lAudioDetails.push('同毫秒重複 ' + state.audioMicroCount + ' 次（毫秒量化，不列入警告）');
    }
    if (state.audioDisorderCount && state.lastAudioDisorder) {
      var lad = state.lastAudioDisorder;
      lAudioDetails.push('最後亂序：' + lad.prev + ' → ' + lad.ts + 'ms（' + lad.delta.toFixed(0) +
        'ms，於 ' + lad.at.toFixed(0) + 's）');
    }
  }
  layers.push({
    name: '音訊串流', status: lAudioStatus,
    expected: '音訊 tag 率 ≈ 取樣率/1024（48kHz → 46.9/秒，容許 ±10%），碼率穩定，PTS 單調遞增',
    actual: lAudioActual, details: lAudioDetails,
  });

  // Layer 6: A/V sync, with the raw PTS of each stream and which side is ahead. "offset" is
  // audio - video: positive means audio is ahead of the last video frame, negative means the
  // picture is ahead of the audio. Samples are taken at video-frame instants, so a VFR source
  // (iOS idle screen recording, variable frame rate) is judged only on meaningful samples.
  var sync = state.syncSeries;
  var syncStats = recentFpsStats();
  var lowFps = syncStats && syncStats.fps > 0 &&
    (syncStats.fps < 8 || syncStats.jitterMs > 100 || syncStats.maxGap > 500);
  var l6status = 'pending', l6actual = '尚未累積足夠樣本';
  if (sync.length >= 10) {
    var offs = sync.map(function (s) { return s.offset; });
    // Judge the SAMPLE DISTRIBUTION, not the last sample: a single spike or a stale sample must
    // not flip the layer to a warning, and a real desync shows up as a shifted centre or a wide
    // spread. Percentiles are robust to the occasional outlier a VFR source produces.
    var center = median(offs);
    var p10 = percentile(offs, 0.10);
    var p90 = percentile(offs, 0.90);
    var spread = p90 - p10;
    var outliers = 0;
    for (var oi = 0; oi < offs.length; oi++) {
      if (Math.abs(offs[oi] - center) > 500) outliers++;
    }
    var outlierRatio = offs.length ? outliers / offs.length : 0;
    // Sustained offset (centre) or unstable timing (spread / outliers) are the two failure modes.
    var offsetBad = Math.abs(center) > 200;
    var unstable = spread > 400 || outlierRatio > 0.2;
    l6status = (offsetBad || unstable) ? 'warn' : 'ok';
    var lagDir = Math.abs(center) < 40 ? '持平'
      : (center > 0 ? '音訊領先 ' + center.toFixed(0) + 'ms' : '畫面領先 ' + (-center).toFixed(0) + 'ms');
    l6actual = lagDir + '（中位）、範圍 p10–p90 ' + p10.toFixed(0) + '~' + p90.toFixed(0) + 'ms' +
      (outlierRatio > 0 ? '、離群 ' + Math.round(outlierRatio * 100) + '%' : '') +
      (offsetBad ? '；⚠ 持續偏移' : '') + (unstable ? '；⚠ 偏移不穩定' : '');
  }
  var vPts = state.videoLastTs === null || state.videoLastTs === undefined ? '—' : state.videoLastTs + 'ms';
  var aPts = state.audioLastTs === null || state.audioLastTs === undefined ? '—' : state.audioLastTs + 'ms';
  // Audio disorder is a real timestamp problem; a republish restart is a new timeline and is
  // reported separately so it cannot keep the layer amber for the rest of the session.
  var rollback = '';
  if (state.audioDisorderCount) rollback += '，音訊亂序 ' + state.audioDisorderCount + ' 次';
  if (state.audioRestartCount) rollback += '，音訊時間戳重置 ' + state.audioRestartCount + ' 次（重連）';

  // Clock drift rate in ppm: (drift ms / elapsed s) is a fraction; x1e6 gives parts-per-million.
  // A stable ~0 ppm is a healthy lock; a sustained non-zero ppm means the two clocks run at
  // different rates (long-run A/V desync even if the current offset looks acceptable).
  // Require enough samples and elapsed time: a millisecond-quantized offset measured over a few
  // seconds produces a large, meaningless ppm number (e.g. one 10ms step in 20s = 500 ppm).
  var ppm = null;
  if (state.syncSeries.length >= 20 && state.startTime) {
    var elapsedSec = (performance.now() - state.startTime) / 1000;
    if (elapsedSec >= 30) ppm = syncPpm(0);
  }

  // Frame lag: how far the displayed frame trails the newest decoded PTS. A persistent large gap
  // means the player (not the encoder) is behind, e.g. a stalling decode path or a long buffer.
  // startPtsMs() is the first video PTS seen this session, the origin of the FLV timeline.
  var frameLag = null;
  var videoEl = document.getElementById('previewVideo');
  if (videoEl && state.videoLastTs !== null && state.videoLastTs !== undefined && videoEl.currentTime > 0) {
    var displayedMs = startPtsMs() + videoEl.currentTime * 1000;
    frameLag = state.videoLastTs - displayedMs;
  }

  var extra = [];
  if (lowFps) extra.push('低幀率／VFR 來源（' + syncStats.fps.toFixed(1) + ' fps），偏移為取樣值');
  if (frameLag !== null && !lowFps) extra.push('畫面落後 ' + frameLag.toFixed(0) + 'ms');
  if (ppm !== null) extra.push('時鐘漂移 ' + ppm.toFixed(1) + 'ppm');
  layers.push({
    name: '影音同步 (audio - video)', status: l6status,
    expected: '中位 |偏移| < 200ms、p10–p90 < 400ms、離群 < 20%',
    actual: l6actual + '；目前影片 PTS ' + vPts + '、音訊 PTS ' + aPts + rollback +
      (extra.length ? '；' + extra.join('、') : ''),
  });

  return layers;
}

function renderDiagnostics() {
  var d = state.diag;
  var layers = buildLayerDiag();

  var errN = layers.filter(function (l) { return l.status === 'err'; }).length;
  var warnN = layers.filter(function (l) { return l.status === 'warn'; }).length;
  var pendingN = layers.filter(function (l) { return l.status === 'pending'; }).length;
  var summary;
  if (errN) summary = errN + ' 層異常' + (warnN ? '、' + warnN + ' 層注意' : '');
  else if (warnN) summary = warnN + ' 層注意';
  else if (pendingN === layers.length) summary = '尚未開始分析';
  else summary = '全部正常';
  document.getElementById('diagSummary').textContent = summary;
  document.getElementById('layerDiag').innerHTML = layers.map(layerRow).join('');
  bindLayerToggles();

  // Prominent AVC sequence header banner (the most actionable error), showing the
  // expected -> actual of every field that was inspected.
  var banner = document.getElementById('diagBanner');
  var titleEl = document.getElementById('diagBannerTitle');
  var bodyEl = document.getElementById('diagBannerBody');
  if (d.seqError) {
    banner.className = 'alert alert-danger';
    titleEl.textContent = '⚠ ' + d.seqError.title + '（tag #' + d.seqError.at + '）';
    bodyEl.innerHTML = d.seqError.checks.map(function (c) {
      return '<div class="diag-check"><span class="diag-check-name">' + esc(c.name) + '</span>' +
        '<span class="diag-check-exp">' + esc(c.expected) + '</span>' +
        '<span class="diag-check-arrow">→</span>' +
        '<span class="diag-check-act ' + (c.ok ? 'text-ok' : 'text-err') + '">' + esc(c.actual) + '</span></div>';
    }).join('');
  } else if (d.seqAnomalies > 0 || d.seqChanged > 0) {
    banner.className = 'alert alert-info';
    titleEl.textContent = 'AVC sequence header 曾異常但已恢復';
    bodyEl.textContent = 'seq header 異常 x' + d.seqAnomalies + '、SPS 變更 x' + d.seqChanged +
      '；目前首個 video tag = ' + kindName(d.firstVideoKind);
  } else {
    banner.className = 'alert alert-danger hidden';
  }
}

// Wire the layer expand/collapse once per re-render (the row markup is rebuilt every stats tick).
function bindLayerToggles() {
  var heads = document.querySelectorAll('#layerDiag .diag-layer-head[data-target]');
  for (var i = 0; i < heads.length; i++) {
    (function (head) {
      head.addEventListener('click', function (ev) {
        // Let the "recovered" chip dismiss the mark without toggling the row.
        var clearKey = ev.target && ev.target.getAttribute && ev.target.getAttribute('data-clear');
        if (clearKey) {
          if (state.layerSeenBad) delete state.layerSeenBad[clearKey];
          ev.stopPropagation();
          renderDiagnostics();
          return;
        }
        var body = document.getElementById(head.getAttribute('data-target'));
        if (!body) return;
        var hidden = body.classList.toggle('hidden');
        // Persist the operator's choice so the periodic re-render does not undo it.
        state.layerOpen = state.layerOpen || {};
        state.layerOpen[head.getAttribute('data-key')] = !hidden;
        var tog = head.querySelector('.diag-layer-toggle');
        if (tog) tog.textContent = hidden ? '▸' : '▾';
      });
    })(heads[i]);
  }
}

// retainByTime keeps a series for a time span instead of a fixed number of samples. The counters
// used to be capped by count (400 packets, 120 sync samples), which at 60fps held only ~7s and ~22s
// while the charts draw a 60s window - so the left part of the window was always empty and the
// panels looked like they "replaced" their data.
function retainByTime(arr, maxAgeSec, hardCap) {
  var cutoff = elapsedSec() - maxAgeSec;
  var drop = 0;
  while (drop < arr.length && arr[drop].t < cutoff) drop++;
  if (hardCap && arr.length - drop > hardCap) drop = arr.length - hardCap;
  if (drop > 0) arr.splice(0, drop);
}

// retainKeyGaps prunes the GOP arrays, which keep durations and times in parallel arrays.
function retainKeyGaps(maxAgeSec) {
  var cutoff = elapsedSec() - maxAgeSec;
  var drop = 0;
  while (drop < state.keyGapTimes.length && state.keyGapTimes[drop] < cutoff) drop++;
  if (state.keyGaps.length - drop > 400) drop = state.keyGaps.length - 400;
  if (drop > 0) {
    state.keyGaps.splice(0, drop);
    state.keyGapTimes.splice(0, drop);
  }
}

// bandPlugin paints the healthy value range behind the data. Without it a chart shows a line with
// no reference, so a 10ms wobble looks the same as a 10s one.
function bandPlugin(getBand) {
  return {
    id: 'healthBand',
    beforeDatasetsDraw: function (chart) {
      var band = getBand();
      if (!band) return;
      var y = chart.scales.y;
      var top = y.getPixelForValue(band.max);
      var bottom = y.getPixelForValue(band.min);
      var area = chart.chartArea;
      var ctx = chart.ctx;
      ctx.save();
      ctx.fillStyle = band.color || 'rgba(25,135,84,0.12)';
      ctx.fillRect(area.left, Math.min(top, bottom), area.right - area.left, Math.abs(bottom - top));
      ctx.restore();
    },
  };
}

// zeroLinePlugin marks 0: for offset and drift, "how far from zero" is the whole point.
function zeroLinePlugin() {
  return {
    id: 'zeroLine',
    afterDatasetsDraw: function (chart) {
      var y = chart.scales.y;
      if (0 < y.min || 0 > y.max) return;
      var area = chart.chartArea;
      var ctx = chart.ctx;
      ctx.save();
      ctx.strokeStyle = 'rgba(226,232,240,0.45)';
      ctx.setLineDash([4, 4]);
      ctx.beginPath();
      ctx.moveTo(area.left, y.getPixelForValue(0));
      ctx.lineTo(area.right, y.getPixelForValue(0));
      ctx.stroke();
      ctx.restore();
    },
  };
}

// elapsedSec is the shared time base for every chart: one run, one clock.
function elapsedSec() {
  if (!state.startTime) return 0;
  return Math.round(((performance.now() - state.startTime) / 1000) * 100) / 100;
}

// chartWindow is the x range every chart uses, so a spike in one panel lines up vertically with
// the same instant in the others. Without this each chart had its own domain (seconds, packet
// index, sample index) and alignment was impossible.
function chartWindow() {
  var cur = Math.max(elapsedSec(), 60);
  return { min: Math.max(0, cur - 60), max: cur };
}

// timeAxisOptions makes the four diagnostics charts share one linear time axis.
function timeAxisOptions(extra) {
  var win = chartWindow();
  var opts = {
    type: 'linear',
    min: win.min,
    max: win.max,
    ticks: {
      color: '#94a3b8',
      maxTicksLimit: 8,
      callback: function (v) { return Math.round(v) + 's'; },
    },
    grid: { color: 'rgba(148,163,184,0.1)' },
  };
  if (extra) Object.assign(opts, extra);
  return opts;
}

// syncPpm computes the audio-video clock drift rate over the last windowSec of samples. A stable
// ~0 ppm is a healthy lock; a sustained non-zero value accumulates into A/V desync even when the
// current offset looks fine. Millisecond-quantised offsets need a long enough window, hence the
// minimum sample count and span.
function syncPpm(windowSec) {
  var series = state.syncSeries || [];
  if (!state.startTime || series.length < 5) return null;
  var cur = elapsedSec();
  var from = windowSec ? Math.max(0, cur - windowSec) : 0;
  var win = series.filter(function (s) { return s.t >= from; });
  if (win.length < 5) return null;
  var span = win[win.length - 1].t - win[0].t;
  if (span < 10) return null;
  return ((win[win.length - 1].offset - win[0].offset) / 1000) / span * 1e6;
}

// updateChartSums writes the absolute figures beside each title. A sparkline shows shape but not
// magnitude, and "is 8,000 kbps or 800 normal here" was exactly the question the charts could not
// answer.
function updateChartSums(win) {
  var inWin = function (t) { return t >= win.min && t <= win.max; };
  var set = function (id, text) {
    var el = document.getElementById(id);
    if (el) el.textContent = text;
  };

  var lastBucket = null;
  var cur = Math.floor(elapsedSec());
  for (var s = cur; s >= Math.max(0, cur - 60); s--) {
    if (state.perSec.has(s)) { lastBucket = state.perSec.get(s); break; }
  }
  set('bitrateSum', lastBucket
    ? '影片 ' + Math.round(lastBucket.video * 8 / 1024) + ' / 音訊 ' + Math.round(lastBucket.audio * 8 / 1024) + ' kbps'
    : '');

  var sizes = state.packetSeries.filter(function (p) { return inWin(p.t); }).map(function (p) { return p.size; });
  var keys = state.packetSeries.filter(function (p) { return p.key && inWin(p.t); }).length;
  set('packetSum', sizes.length
    ? '中位 ' + (median(sizes) / 1024).toFixed(1) + ' KB / 最大 ' + (Math.max.apply(null, sizes) / 1024).toFixed(1) +
      ' KB · 關鍵影格 ' + keys + ' / ' + sizes.length
    : '');

  var offs = state.syncSeries.filter(function (s) { return inWin(s.t); }).map(function (s) { return s.offset; });
  set('syncSum', offs.length >= 3
    ? '中位 ' + median(offs).toFixed(0) + ' ms · p10–p90 ' + percentile(offs, 0.1).toFixed(0) + '~' +
      percentile(offs, 0.9).toFixed(0) + ' ms'
    : '');

  var drift = state.driftSeries.filter(function (d) { return inWin(d.t); });
  set('driftSum', drift.length
    ? '現在 ' + drift[drift.length - 1].v.toFixed(0) + ' ppm'
    : '');

  var gops = state.keyGaps.slice();
  set('gopSum', gops.length
    ? '中位 ' + (median(gops) / 1000).toFixed(2) + 's / 最大 ' + (Math.max.apply(null, gops) / 1000).toFixed(2) + 's'
    : '');
}

// ── UI 更新 ──
function updateBitrateBuckets() {
  var now = performance.now();
  var elapsedSec = (now - state.startTime) / 1000;
  var cur = Math.floor(elapsedSec);
  for (var s of state.perSec.keys()) {
    if (s < cur - 600) state.perSec.delete(s);
  }
  // Every series is plotted against elapsed seconds, so the four panels share a vertical grid:
  // a bitrate dip, a packet gap and a sync spike at the same moment sit in the same column.
  var win = chartWindow();
  var inWindow = function (t) { return t >= win.min && t <= win.max; };

  bitrateChart.data.datasets[0].data = [];
  bitrateChart.data.datasets[1].data = [];
  var windowStart = Math.max(0, Math.floor(win.min));
  for (var s2 = windowStart; s2 <= Math.floor(win.max); s2++) {
    var b = state.perSec.get(s2);
    if (!b) continue;
    bitrateChart.data.datasets[0].data.push({ x: s2, y: +(b.video * 8 / 1024).toFixed(1) });
    bitrateChart.data.datasets[1].data.push({ x: s2, y: +(b.audio * 8 / 1024).toFixed(1) });
  }
  bitrateChart.options.scales.x.min = win.min;
  bitrateChart.options.scales.x.max = win.max;
  bitrateChart.update('none');

  packetChart.data.datasets[0].data = state.packetSeries.filter(function (p) { return !p.key && inWindow(p.t); }).map(function (p) { return { x: p.t, y: p.size }; });
  packetChart.data.datasets[1].data = state.packetSeries.filter(function (p) { return p.key && inWindow(p.t); }).map(function (p) { return { x: p.t, y: p.size }; });

  // Marks are drawn at the top of the panel so they are not hidden behind the packet cloud.
  var maxSize = 0;
  state.packetSeries.forEach(function (p) { if (p.size > maxSize) maxSize = p.size; });
  var markY = maxSize || 1;
  packetChart.data.datasets[2].data = state.dtsMarks.filter(function (m) { return m.kind === 'video' && inWindow(m.t); }).map(function (m) { return { x: m.t, y: markY }; });
  packetChart.data.datasets[3].data = state.dtsMarks.filter(function (m) { return m.kind === 'audio' && inWindow(m.t); }).map(function (m) { return { x: m.t, y: markY }; });
  packetChart.options.scales.x.min = win.min;
  packetChart.options.scales.x.max = win.max;
  packetChart.update('none');

  syncChart.data.datasets[0].data = state.syncSeries.filter(function (s) { return inWindow(s.t); }).map(function (s) { return { x: s.t, y: s.offset }; });
  syncChart.options.scales.x.min = win.min;
  syncChart.options.scales.x.max = win.max;
  syncChart.update('none');

  // GOP points keep the shared time axis while the stored values stay plain durations.
  gopChart.data.datasets[0].data = state.keyGaps.map(function (g, i) {
    return { x: state.keyGapTimes[i], y: g / 1000 };
  }).filter(function (p) { return inWindow(p.x); });
  gopChart.options.scales.x.min = win.min;
  gopChart.options.scales.x.max = win.max;
  updateGopDistribution();
  var nowSec = elapsedSec;
  if (nowSec - (state.lastDriftAt || 0) >= 5) {
    var driftPpm = syncPpm(30);
    if (driftPpm !== null) {
      state.lastDriftAt = nowSec;
      state.driftSeries.push({ t: nowSec, v: Math.round(driftPpm * 10) / 10 });
      if (state.driftSeries.length > 200) state.driftSeries.shift();
    }
  }
  driftChart.data.datasets[0].data = state.driftSeries.filter(function (d) { return inWindow(d.t); }).map(function (d) { return { x: d.t, y: d.v }; });
  driftChart.options.scales.x.min = win.min;
  driftChart.options.scales.x.max = win.max;
  driftChart.update('none');
  gopChart.update('none');
  updateChartSums(win);

  var kbps = state.bytes * 8 / 1024 / Math.max(elapsedSec, 0.001);
  document.getElementById('statBytes').textContent = fmtBytes(state.bytes);
  document.getElementById('statBytesSub').textContent = '歷時 ' + elapsedSec.toFixed(1) + 's';
  document.getElementById('statBitrate').textContent = kbps.toFixed(0) + ' kbps';
  document.getElementById('statBitrateSub').textContent = '即時 ' + (state.videoTags + state.audioTags) + ' pkts';
  document.getElementById('statTags').textContent = fmtNum(state.videoTags);
  document.getElementById('statTagsSub').textContent = 'video ' + fmtNum(state.videoTags) + ' / audio ' + fmtNum(state.audioTags);

  renderMetaCard();
  renderVideoCard();
  renderAudioCard();
  renderHealth();
  renderDiagnostics();
}

var rowColor = { VIDEO: 'text-info', AUDIO: 'text-ok', SCRIPT: 'text-warn' };

function flushPacketRows() {
  if (!state.pendingRows.length || state.paused) return;
  var tbody = document.getElementById('pktTable');
  var frag = document.createDocumentFragment();
  // Only the newest rows are appended (the table keeps the latest anyway); rendering every queued
  // row competed with the MSE player for the main thread.
  var pending = state.pendingRows.length > 120 ? state.pendingRows.slice(-120) : state.pendingRows;
  for (var row of pending) {
    var tr = document.createElement('tr');
    tr.className = rowColor[row.typeName] || 'text-dim';
    tr.innerHTML = '<td>' + row.seq + '</td><td>' + row.typeName + '</td><td>' + row.size + '</td><td>' + (row.frame === 'KEY' ? '<span class="text-err">KEY</span>' : row.frame) + '</td><td>' + row.ts + '</td><td>' + (row.delta !== null ? row.delta : '') + '</td><td>' + esc(row.detail) + '</td><td><button data-seq="' + row.seq + '" class="btn btn-secondary btn-sm viewBtn">🔍</button></td>';
    frag.appendChild(tr);
  }
  tbody.appendChild(frag);
  while (tbody.children.length > 300) tbody.removeChild(tbody.firstChild);
  tbody.parentElement.scrollTop = tbody.parentElement.scrollHeight;
  state.pendingRows = [];
}

// Delegate the 🔍 view buttons on the packet table: each flush used to re-bind a
// listener on every existing row, so the listeners accumulated on each 250ms tick.
document.getElementById('pktTable').addEventListener('click', function (e) {
  var btn = e.target && e.target.closest ? e.target.closest('button.viewBtn') : null;
  if (btn && btn.dataset.seq) openRawView(Number(btn.dataset.seq));
});

function renderVideoBlocks() {
  var tbody = document.getElementById('videoTable');
  var rows = state.videoBlocks.map(function (b) {
    return '<tr><td>' + b.seq + '</td><td>' + b.ts + '</td><td>' + b.size + '</td><td>' + (b.frame === 'KEY' ? '<span class="text-err">KEY</span>' : 'INTER') + '</td><td>' + b.codec + '</td><td>' + (b.nalu != null ? b.nalu : '') + '</td><td>' + (b.sps || '') + '</td></tr>';
  }).join('');
  tbody.innerHTML = rows;
}

function renderAudioBlocks() {
  var tbody = document.getElementById('audioTable');
  var rows = state.audioBlocks.map(function (b) {
    return '<tr><td>' + b.seq + '</td><td>' + b.ts + '</td><td>' + b.size + '</td><td>' + b.aacType + '</td><td>' + (b.srate || '') + '</td><td>' + (b.channels || '') + '</td><td>' + (b.aot || '') + '</td></tr>';
  }).join('');
  tbody.innerHTML = rows;
}

// ── 原文檢視 ──
var rawViewTab = 'hex';

function hexDump(data) {
  var lines = [];
  for (var i = 0; i < data.length; i += 16) {
    var slice = data.subarray(i, i + 16);
    var hex = Array.from(slice).map(function (b) { return b.toString(16).padStart(2, '0'); }).join(' ');
    var ascii = Array.from(slice).map(function (b) { return (b >= 32 && b < 127 ? String.fromCharCode(b) : '.'); }).join('');
    lines.push(i.toString(16).padStart(8, '0') + '  ' + hex.padEnd(47, ' ') + '  |' + ascii + '|');
  }
  return lines.join('\n');
}

function utf8Readable(data) {
  var out = '';
  var i = 0;
  var n = data.length;
  while (i < n) {
    var b = data[i];
    if (b === 0x0a || b === 0x0d || b === 0x09 || (b >= 32 && b <= 126)) {
      out += String.fromCharCode(b);
      i++;
      continue;
    }
    var len = 0, valid = true;
    if (b >= 0xc2 && b <= 0xdf) len = 2;
    else if (b >= 0xe0 && b <= 0xef) {
      len = 3;
      if (b === 0xe0) valid = data[i + 1] >= 0xa0;
      else if (b === 0xed) valid = data[i + 1] <= 0x9f;
    }
    else if (b >= 0xf0 && b <= 0xf4) {
      len = 4;
      if (b === 0xf0) valid = data[i + 1] >= 0x90;
      else if (b === 0xf4) valid = data[i + 1] <= 0x8f;
    }
    if (len > 1 && valid) {
      for (var j = 1; j < len; j++) {
        if (i + j >= n) { valid = false; break; }
        var cb = data[i + j];
        if (cb < 0x80 || cb > 0xbf) { valid = false; break; }
      }
      if (valid) {
        out += new TextDecoder('utf-8').decode(data.subarray(i, i + len));
        i += len;
        continue;
      }
    }
    out += '·';
    i++;
  }
  return out;
}

function openRawView(seq) {
  var data = state.rawCache.get(seq);
  var modal = document.getElementById('rawModal');
  var title = document.getElementById('rawModalTitle');
  var hex = document.getElementById('rawModalHex');
  var text = document.getElementById('rawModalText');
  var parsed = document.getElementById('rawModalParsed');
  var meta = document.getElementById('rawModalMeta');
  if (!data) {
    title.textContent = '序號 ' + seq + '：原始資料已過期（僅保留最近 300 個封包）';
    hex.textContent = '';
    text.textContent = '';
    parsed.innerHTML = '';
    meta.textContent = '';
  } else {
    title.textContent = '序號 ' + seq + ' — 原始資料 ' + data.length + ' bytes';
    hex.textContent = hexDump(data);
    text.textContent = utf8Readable(data);
    parsed.innerHTML = parseTagStructure(seq, data);
    var rm = state.rawMeta.get(seq);
    meta.textContent = '型別 ' + (rm ? rm.typeName : '?') + ' | timestamp ' + (rm ? rm.ts : '?') + ' | 前 16 bytes 為 tag payload 內容（不含 FLV 檔頭）';
  }
  setRawTab(rawViewTab);
  modal.classList.add('open');
}

function parseTagStructure(seq, data) {
  var rm = state.rawMeta.get(seq);
  var type = rm ? rm.typeName : '?';
  var box = function (title, rows) {
    return '<div class="parse-box"><div class="text-dim fs-12 mb-4">' + title + '</div>' + rows.join('') + '</div>';
  };
  var row = function (k, v, cls) {
    return '<div class="parse-row"><span class="parse-key">' + esc(k) + '</span><span class="parse-val ' + (cls || '') + '">' + v + '</span></div>';
  };

  if (type === 'VIDEO') {
    var rows = [];
    var frameType = data[0] >> 4;
    var codecId = data[0] & 0x0f;
    var frameNames = { 1: '關鍵影格 (Key)', 2: '中間影格 (Inter)', 3: '可丟棄中間影格', 4: '產生的影格' };
    rows.push(row('幀型別', frameType + ' — ' + (frameNames[frameType] || '未知'), frameType === 1 ? 'text-err' : ''));
    rows.push(row('編碼 ID', codecId === 7 ? '7 — H.264 (AVC)' : codecId === 12 ? '12 — HEVC (H.265)' : codecId + ' — 未知', codecId === 7 ? 'text-ok' : ''));

    if (codecId === 7 && data.length >= 5) {
      var avcPacketType = data[1];
      var cts = (data[2] << 16) | (data[3] << 8) | data[4];
      var ctsSigned = cts > 0x7fffff ? cts - 0x1000000 : cts;
      rows.push(row('AVC 封包型別', avcPacketType === 0 ? '0 — 序列頭 (SPS/PPS)' : avcPacketType === 1 ? '1 — NALU' : avcPacketType + ' — 未知'));
      rows.push(row('合成時間 (cts)', ctsSigned + ' ms', ctsSigned !== 0 ? 'text-warn' : ''));

      if (avcPacketType === 0) {
        rows.push(row('組態版本', String(data[5])));
        rows.push(row('Profile', data[6] + ' (' + (({ 66: 'Baseline', 77: 'Main', 100: 'High', 110: 'High 10' })[data[6]] || '未知') + ')'));
        rows.push(row('Level', (data[8] / 10).toFixed(1)));
        rows.push(row('NAL 長度大小', ((data[9] & 0x03) + 1) + ' bytes'));
        var numSps = data[10] & 0x1f;
        var spsLen = (data[11] << 8) | data[12];
        rows.push(row('SPS 數量 / 長度', numSps + ' / ' + spsLen + ' bytes'));
        if (data.length >= 13 + spsLen) {
          var sps = parseSPS(data.subarray(13, 13 + spsLen));
          if (sps) {
            rows.push(row('→ 解析度', sps.width + ' × ' + sps.height, 'text-info'));
            rows.push(row('→ Profile/Level', (({ 66: 'Baseline', 77: 'Main', 100: 'High' })[sps.profileIdc] || sps.profileIdc) + ' / ' + (sps.levelIdc / 10).toFixed(1)));
            rows.push(row('→ FPS (VUI)', sps.fps ? sps.fps.toFixed(2) : '無 (由量測估算)'));
          }
        }
      } else if (avcPacketType === 1) {
        var off = 5;
        var nals = [];
        var naluLenSize = state.naluLenSize || 4;
        while (off + naluLenSize <= data.length) {
          var len = 0;
          for (var li = 0; li < naluLenSize; li++) len = (len << 8) | data[off + li];
          off += naluLenSize;
          if (off + len > data.length) break;
          var nt = data[off] & 0x1f;
          var ntNames = { 1: 'Slice 非IDR', 5: 'IDR', 6: 'SEI', 7: 'SPS', 8: 'PPS', 9: 'AUD', 24: 'Stap-A' };
          nals.push({ type: nt, name: ntNames[nt] || '其他', len: len });
          off += len;
          if (nals.length > 8) break;
        }
        rows.push(row('NAL 單位', nals.map(function (n) { return n.name + '(' + n.type + ')' + n.len + 'B'; }).join(' + ') || '無法解析'));
        var counts = {};
        for (var ni = 0; ni < nals.length; ni++) counts[nals[ni].name] = (counts[nals[ni].name] || 0) + 1;
        rows.push(row('NAL 統計', Object.keys(counts).map(function (k) { return k + '×' + counts[k]; }).join(' ')));
      }
    }
    return box('影片 Tag 解析', rows);
  }

  if (type === 'AUDIO') {
    var rows2 = [];
    var soundFormat = data[0] >> 4;
    var soundRate = (data[0] >> 2) & 0x03;
    var soundSize = (data[0] >> 1) & 0x01;
    var soundType = data[0] & 0x01;
    var fmtNames = { 0: 'LPCM', 2: 'MP3', 10: 'AAC', 14: 'MP3 8kHz', 15: 'AAC (無位元率)' };
    rows2.push(row('音訊格式', soundFormat + ' — ' + (fmtNames[soundFormat] || '未知'), soundFormat === 10 ? 'text-ok' : ''));
    rows2.push(row('取樣率索引', soundRate + ' — ' + [5500, 11025, 22050, 44100][soundRate] + ' Hz'));
    rows2.push(row('位元深度', soundSize ? '16-bit' : '8-bit'));
    rows2.push(row('頻道', soundType ? '立體聲 (stereo)' : '單聲道 (mono)'));

    if (soundFormat === 10 && data.length >= 2) {
      var aacPacketType2 = data[1];
      rows2.push(row('AAC 封包型別', aacPacketType2 === 0 ? '0 — 序列頭 (AudioSpecificConfig)' : aacPacketType2 === 1 ? '1 — RAW AAC frame' : aacPacketType2 + ' — 未知'));
      if (aacPacketType2 === 0) {
        var asc = parseAudioSpecificConfig(data.subarray(2));
        if (asc) {
          rows2.push(row('→ AOT', asc.aot + ' — ' + (AOT_NAMES[asc.aot] || '未知'), 'text-info'));
          rows2.push(row('→ 取樣率', asc.sampleRate + ' Hz'));
          rows2.push(row('→ 頻道', asc.channels + ' ch'));
        }
      } else if (aacPacketType2 === 1) {
        rows2.push(row('AAC frame 大小', (data.length - 2) + ' bytes', 'text-info'));
        rows2.push(row('推估取樣數', '~' + Math.round((data.length - 2) / 2) + ' samples/ch (AAC LC @44.1k 約 1024)'));
      }
    }
    return box('音訊 Tag 解析', rows2);
  }

  if (type === 'SCRIPT') {
    var meta = parseOnMetaData(data);
    var keys = Object.keys(meta);
    if (keys.length) {
      var rows3 = keys.map(function (k) { return row(k, typeof meta[k] === 'object' ? JSON.stringify(meta[k]) : String(meta[k])); });
      return box('onMetaData 解析', rows3);
    }
    return box('SCRIPT Tag', [row('內容', '無法解析為 AMF0 metadata，請看 UTF-8 / Hex 分頁')]);
  }

  return box('Tag 型別 ' + type, [row('內容', '無結構化解析，請看 Hex / UTF-8 分頁')]);
}

function setRawTab(tab) {
  rawViewTab = tab;
  var hex = document.getElementById('rawModalHex');
  var text = document.getElementById('rawModalText');
  var parsed = document.getElementById('rawModalParsed');
  var tabHex = document.getElementById('rawTabHex');
  var tabText = document.getElementById('rawTabText');
  var tabParsed = document.getElementById('rawTabParsed');
  tabHex.classList.remove('active');
  tabText.classList.remove('active');
  tabParsed.classList.remove('active');
  if (tab === 'text') {
    hex.classList.add('hidden'); text.classList.remove('hidden'); parsed.classList.add('hidden');
    tabText.classList.add('active');
  } else if (tab === 'parsed') {
    hex.classList.add('hidden'); text.classList.add('hidden'); parsed.classList.remove('hidden');
    tabParsed.classList.add('active');
  } else {
    hex.classList.remove('hidden'); text.classList.add('hidden'); parsed.classList.add('hidden');
    tabHex.classList.add('active');
  }
}

function closeRawView() {
  document.getElementById('rawModal').classList.remove('open');
}

// ── 即時預覽 ──
var previewPlayer = null;

function sanitizeUrl(url) {
  try {
    var u = new URL(url, window.location.origin);
    if (u.protocol === 'http:' || u.protocol === 'https:') {
      return u.href;
    }
  } catch (e) {
    // ignore invalid URL
  }
  return 'about:blank';
}

function reportFlvPreviewUnavailable(reason) {
  document.getElementById('previewStatus').textContent = '僅分析 FLV 封包';
  document.getElementById('previewStatus').className = 'text-warn';
  var overlay = document.getElementById('previewOverlay');
  overlay.style.display = '';
  overlay.textContent = reason + '；FLV 原始封包分析不受影響，可繼續檢查時間戳、GOP 與封包異常。';
}

function startPreview(url) {
  url = sanitizeUrl(url);
  stopPreview();
  var video = document.getElementById('previewVideo');
  video.muted = true;
  video.playsInline = true;
  video.disableRemotePlayback = true;
  document.getElementById('previewOverlay').style.display = 'none';
  document.getElementById('previewStatus').textContent = '播放中';
  document.getElementById('previewStatus').className = 'text-ok';
  video.classList.remove('hidden');
  try {
    if (typeof mpegts === 'undefined' || !mpegts.getFeatureList().mseLivePlayback) throw new Error('此環境不支援 FLV 預覽');
    previewPlayer = mpegts.createPlayer({ type: 'flv', isLive: true, url: url }, {
      // A stash buffer absorbs main-thread jitter; without it a single hiccup underruns the MSE
      // buffer and the picture freezes. Latency chasing trims the backlog so it stays near live.
      enableStashBuffer: true,
      stashInitialSize: 384,
      autoCleanupSourceBuffer: true,
      liveBufferLatencyChasing: true,
      liveBufferLatencyMaxLatency: 3.0,
      liveBufferLatencyMinRemain: 0.5,
    });
    var player = previewPlayer;
    previewPlayer.on(mpegts.Events.ERROR, function () {
      if (previewPlayer !== player) return;
      stopPreview();
      reportFlvPreviewUnavailable('FLV 預覽失敗');
    });
    previewPlayer.attachMediaElement(video);
    previewPlayer.load();
    var pending = previewPlayer.play();
    if (pending && pending.catch) pending.catch(function (err) {
      if (previewPlayer !== player) return;
      if (err.name === 'AbortError') return;
      if (err.name === 'NotAllowedError') {
        document.getElementById('previewStatus').textContent = '請點影片播放按鈕';
      } else {
        stopPreview();
        reportFlvPreviewUnavailable('此環境無法解碼 FLV 畫面');
      }
    });
  } catch (err) {
    stopPreview();
    reportFlvPreviewUnavailable('此環境不支援 FLV 預覽');
  }
}

function stopPreview() {
  if (previewPlayer) {
    try { previewPlayer.destroy(); } catch (e) {}
    previewPlayer = null;
  }
  var video = document.getElementById('previewVideo');
  video.pause();
  video.removeAttribute('src');
  video.load();
  document.getElementById('previewStatus').textContent = '已停止';
  document.getElementById('previewStatus').className = 'text-dim';
}

// The preview used to have no stall handling at all: a frozen picture stayed frozen until the user
// pressed stop. Detect a non-advancing currentTime and first jump to the live edge, then rebuild
// the player if that does not help.
var previewStall = { at: 0, ct: -1, recoveredAt: 0 };
function checkPreviewStall() {
  if (!previewPlayer || !state.running) return;
  var video = document.getElementById('previewVideo');
  if (!video) return;
  if (document.getElementById('hudEnabled').checked) updatePreviewHud();

  var now = performance.now();
  var ct = video.currentTime;
  if (ct !== previewStall.ct) {
    previewStall.ct = ct;
    previewStall.at = now;
    return;
  }
  if (video.paused || video.ended || !isFinite(ct)) return;
  var stalledFor = (now - previewStall.at) / 1000;
  if (stalledFor < 4) return;

  // Jump to the newest buffered position (live edge) before paying for a full restart.
  var b = video.buffered;
  if (b && b.length > 0) {
    var end = b.end(b.length - 1);
    if (end - ct > 0.3) {
      try { video.currentTime = Math.max(0, end - 0.3); } catch (e) { /* ignore */ }
      previewStall.at = now;
      previewStall.ct = video.currentTime;
      setPreviewStatus('落後，已跳到最新畫面', 'warn');
      return;
    }
  }
  // Still stuck: rebuild the player (new connection) once per 15s.
  if (now - previewStall.recoveredAt > 15000) {
    previewStall.recoveredAt = now;
    previewStall.at = now;
    previewStall.ct = -1;
    var url = document.getElementById('flvUrl').textContent;
    if (url && url.indexOf('http') === 0) {
      setPreviewStatus('預覽停住，重新連線', 'warn');
      startPreview(url);
    }
  }
}

function setPreviewStatus(text, kind) {
  var el = document.getElementById('previewStatus');
  if (!el) return;
  el.textContent = text;
  el.className = kind === 'warn' ? 'text-warn' : 'text-dim fs-12';
}

function updatePreviewHud() {
  if (!state.running) return;
  var hud = document.getElementById('previewHud');
  if (document.getElementById('hudEnabled').checked) {
    hud.classList.remove('hidden');
  } else {
    hud.classList.add('hidden');
  }
  var fps = measureFps();
  var sps = state.sps;
  var kbps = state.bytes * 8 / 1024 / Math.max((performance.now() - state.startTime) / 1000, 0.001);
  var gop = state.keyGaps.length ? (median(state.keyGaps) / 1000).toFixed(2) + 's' : '—';
  var sync = (state.videoLastTs !== null && state.audioLastTs !== null) ? (state.audioLastTs - state.videoLastTs) + 'ms' : '—';
  document.getElementById('hudFps').textContent = fps ? fps.toFixed(1) : '—';
  document.getElementById('hudRes').textContent = sps ? sps.width + '×' + sps.height : '—';
  document.getElementById('hudBitrate').textContent = kbps.toFixed(0) + 'k';
  document.getElementById('hudGop').textContent = gop;
  document.getElementById('hudPkts').textContent = state.videoTags + 'v/' + state.audioTags + 'a';
  document.getElementById('hudSync').textContent = sync;
}

// applyStreamParam lets a link point at a specific stream: ?app=live&stream=obs[&autostart=1].
// Before this the page only read the input boxes, so a shared link silently analysed "livestream".
// It selects 手動輸入 because the stream name is the whole point of the link; the source list would
// otherwise override it with "follow the newest stream".
function applyStreamParam(search) {
  var qs;
  try { qs = new URLSearchParams(search === undefined ? window.location.search : search); } catch (e) { return null; }
  var stream = (qs.get('stream') || '').trim();
  if (!stream) return null;
  var app = (qs.get('app') || '').trim() || 'live';

  var appEl = document.getElementById('appInput');
  var streamEl = document.getElementById('streamInput');
  var sel = document.getElementById('analysisSelect');
  if (!streamEl || !sel) return null;

  if (appEl) appEl.value = app;
  streamEl.value = stream;
  // The option only exists after the stream list renders; create it now so the selection sticks
  // (renderSourceSelects restores the previous value when the option is present).
  if (!Array.prototype.some.call(sel.options, function (o) { return o.value === 'manual'; })) {
    sel.appendChild(new Option('手動輸入', 'manual'));
  }
  sel.value = 'manual';
  state.deepLink = { app: app, stream: stream };

  // Never leave a publish secret in the address bar if a caller pasted one.
  if (qs.get('autostart') === '1' && typeof startAnalysis === 'function') {
    try { startAnalysis(); } catch (e) { /* the button still works */ }
  }
  return state.deepLink;
}

// ── 分析流程 ──
async function startAnalysis() {
  syncManualFields();
  var host = document.getElementById('hostInput').value.trim().replace(/\/+$/, '');
  var a = resolveAnalysis();
  var url = buildFlvUrl(host, a.app, a.stream);
  document.getElementById('flvUrl').textContent = url;
  // Make the address bar describe what is being analysed, so copying it reproduces this view.
  try {
    var q = new URLSearchParams(window.location.search);
    q.set('app', a.app || 'live');
    q.set('stream', a.stream || '');
    window.history.replaceState(null, '', window.location.pathname + '?' + q.toString());
  } catch (e) { /* history is unavailable in some embeds */ }

  stopAnalysis();
  resetState();
  document.getElementById('fallbackNotice').classList.add('hidden');
  if (typeof fetch === 'undefined' || typeof AbortController === 'undefined') {
    offerHlsFallback('此瀏覽器缺少 FLV 串流分析能力，請改用 HLS 檢查。', url);
    return;
  }

  document.getElementById('startBtn').classList.add('hidden');
  document.getElementById('stopBtn').classList.remove('hidden');
  var cs = document.getElementById('connStatus');
  cs.textContent = '連線中…';
  cs.className = 'stat-value text-warn';
  document.getElementById('connDetail').textContent = url;

  if (document.getElementById('previewEnabled').checked) {
    var p = resolvePreview();
    startPreview(buildFlvUrl(host, p.app, p.stream));
  }

  state.running = true;
  state.controller = new AbortController();
  state.startTime = performance.now();

  try {
    var res = await fetch(url, { signal: state.controller.signal });
    state.diag.httpStatus = res.status;
    state.diag.httpType = res.headers.get('content-type') || '';
    if (!res.ok) {
      cs.textContent = 'HTTP ' + res.status;
      cs.className = 'stat-value text-err';
      document.getElementById('connDetail').textContent = res.statusText || '';
      stopAnalysis();
      return;
    }
    cs.textContent = '✓ 已連線';
    cs.className = 'stat-value text-ok';
    document.getElementById('connDetail').textContent = res.headers.get('content-type') || '';

    if (!res.body || typeof res.body.getReader !== 'function') {
      offerHlsFallback('此瀏覽器不支援串流讀取，請改用 HLS 檢查。', url);
      return;
    }
    var reader = res.body.getReader();
    while (state.running) {
      var chunk = await reader.read();
      if (chunk.done) break;
      var value = chunk.value;
      if (state.buffer.length === 0) {
        state.buffer = value;
      } else {
        var merged = new Uint8Array(state.buffer.length + value.length);
        merged.set(state.buffer);
        merged.set(value, state.buffer.length);
        state.buffer = merged;
      }
      try { parseTags(); } catch (e) { console.warn('parseTags error:', e); }
      if (state.buffer.length > 16 * 1024 * 1024) {
        console.warn('buffer overflow, dropping to resync');
        state.buffer = state.buffer.slice(-(1 << 16));
        state.bufOff = 0;
        state.headerOk = false;
      }
    }
    if (state.running) {
      cs.textContent = '串流結束';
      cs.className = 'stat-value text-dim';
    }
  } catch (err) {
    if (err.name === 'AbortError') return;
    state.diag.httpError = err.message;
    cs.textContent = '連線失敗';
    cs.className = 'stat-value text-err';
    document.getElementById('connDetail').textContent = err.message;
    offerHlsFallback('FLV 連線失敗，可確認 HLS 網址後改用相容檢查。', url);
  } finally {
    stopAnalysis();
  }
}

function stopAnalysis() {
  state.running = false;
  if (state.controller) state.controller.abort();
  state.controller = null;
  stopPreview();
  document.getElementById('startBtn').classList.remove('hidden');
  document.getElementById('stopBtn').classList.add('hidden');
}

function resetState() {
  state.buffer = new Uint8Array(0);
  state.bufOff = 0;
  state.headerOk = false;
  state.headerErr = false;
  state.bytes = 0;
  state.seq = 0;
  state.videoTags = 0;
  state.audioTags = 0;
  state.scriptTags = 0;
  state.keyframes = 0;
  state.lastKeyTs = null;
  state.keyGaps = [];
  state.keyBursts = [];
  state.keyBurstRun = 1;
  state.lastBoundaryTs = null;
  state.keyGapTimes = [];
  state.dtsMarks = [];
  state.driftSeries = [];
  state.lastDriftAt = 0;
  state.lastTs = null;
  state.videoLastTs = null;
  state.audioLastTs = null;
  state.meta = null;
  state.sps = null;
  state.naluLenSize = 4;
  state.aacCfg = null;
  audioSeqInfo = null;
  state.perSec = new Map();
  state.packetSeries = [];
  state.syncSeries = [];
    state.audioRestartCount = 0;
    state.audioDisorderCount = 0;
    state.audioMicroCount = 0;
    state.lastAudioDisorder = null;
    state.videoRollbackCount = 0;
    state.layerOpen = {};
    state.layerSeenBad = {};
    state.firstVideoPts = null;
  state.audioBlocks = [];
  state.videoBlocks = [];
  state.videoTsHistory = [];
    state.audioTsHistory = [];
  state.firstAudioPts = null;
  state.firstAudioWall = null;
  state.lastAudioWall = null;
  state.audioSilence = {events: 0, lastAt: null, active: false, lastSeconds: 0};
  state.fpsSamples = [];
  state.offsetSamples = [];
  state._lastVct = null;
  state._stallCount = 0;
  state.diag = {
    httpStatus: null, httpType: null, httpError: null,
    flvVersion: null, flvHasVideo: null, flvHasAudio: null, flvHeaderSize: null, flvHeaderErr: false,
    firstVideoSeq: null, firstVideoKind: null, seqHeaders: 0, seqError: null, seqAnomalies: 0,
    seqChanged: 0, lastSpsKey: null, naluLenSize: null,
    firstAudioSeq: null, firstAudioKind: null, aacSeqHeaders: 0, aacSeqError: null,
  };
  state.pendingRows = [];
  state.rawCache = new Map();
  state.rawMeta = new Map();
  state.rawCacheBytes = 0;
  document.getElementById('pktTable').innerHTML = '';
  document.getElementById('audioTable').innerHTML = '';
  document.getElementById('videoTable').innerHTML = '';
  document.getElementById('healthFlags').innerHTML = '<span class="text-dim">尚未開始分析</span>';
  document.getElementById('diagSummary').textContent = '尚未開始分析';
  document.getElementById('layerDiag').innerHTML = '尚未開始分析';
  document.getElementById('diagBanner').className = 'alert alert-danger hidden';
  document.getElementById('diagBannerTitle').textContent = '';
  document.getElementById('diagBannerBody').innerHTML = '';
  document.getElementById('metaInfo').innerHTML = '<span class="text-dim">尚未擷取</span>';
  document.getElementById('videoInfo').innerHTML = '<span class="text-dim">尚未擷取</span>';
  document.getElementById('audioInfo').innerHTML = '<span class="text-dim">尚未擷取</span>';
  document.getElementById('statBytes').textContent = '0';
  document.getElementById('statBytesSub').textContent = '';
  document.getElementById('statBitrate').textContent = '0';
  document.getElementById('statBitrateSub').textContent = '';
  document.getElementById('statTags').textContent = '0';
  document.getElementById('statTagsSub').textContent = '';
  var cs = document.getElementById('connStatus');
  cs.textContent = '未連線';
  cs.className = 'stat-value text-dim';
  document.getElementById('connDetail').textContent = '';
  bitrateChart && bitrateChart.data.datasets.forEach(function (d) { d.data = []; });
  packetChart && packetChart.data.datasets.forEach(function (d) { d.data = []; });
  syncChart && syncChart.data.datasets.forEach(function (d) { d.data = []; });
  gopChart && gopChart.data.datasets.forEach(function (d) { d.data = []; });
  driftChart && driftChart.data.datasets.forEach(function (d) { d.data = []; });
  bitrateChart && bitrateChart.update('none');
  packetChart && packetChart.update('none');
  syncChart && syncChart.update('none');
  gopChart && gopChart.update('none');
}

// ── stream key 保護 ──
var streamRevealed = false;

function maskStreamKey(key) {
  if (!key) return '';
  if (key.length <= 2) return '*'.repeat(key.length);
  var head = Math.min(2, key.length);
  var tail = Math.min(2, key.length - head);
  return key.slice(0, head) + '*'.repeat(Math.max(0, key.length - head - tail)) + key.slice(key.length - tail);
}

// ── 串流來源選單（配合平台 API）──
// Lists the active streams from the platform mgmt API and lets the user pin the
// analysis source and pick an independent preview source. "Follow" pins the current
// stream: it does not auto-switch when the list changes. If there is no bearer token
// (not logged into the console) or the API fails, it falls back to manual input.
var sourceState = {
  streams: [],
  signature: null,
  pinnedAnalysis: null,   // {vhost, app, stream} or null
  pinnedPreview: null,    // {vhost, app, stream} or null (unused; preview resolves live)
  timer: null,
};

// Ingest packet-rate sampler. The SRS stream API exposes cumulative counters; the App's own log
// cannot be trusted to describe what arrived. Sampling the counters over 60 seconds is the only
// stable window: on one healthy 48kHz stream a 10s window read 70/s, 30s read 54.8/s and 60s read
// 46.88/s, matching the consumer exactly. Shorter windows turn the publisher's bursty flush into a
// fake packet loss.
var ingestState = {samples: {}};

// expectedAacFramesPerSec derives the target audio tag rate from the stream's own config.
function expectedAacFramesPerSec(sampleRate, profile) {
  if (!sampleRate) return 0;
  var p = String(profile || '').toUpperCase();
  var frame = (p.indexOf('HE') >= 0 || p.indexOf('SBR') >= 0 || p.indexOf('PS') >= 0) ? 2048 : 1024;
  return sampleRate / frame;
}

// updateIngestSamples advances the per-stream baselines and computes a 60s rate when possible.
function updateIngestSamples(list) {
  var now = Date.now();
  var seen = {};
  (list || []).forEach(function (s) {
    var key = (s.app || 'live') + '/' + s.stream;
    seen[key] = true;
    var cur = {
      at: now,
      audio: Number(s.audio_frames || 0),
      video: Number(s.video_frames || 0),
      bytes: Number(s.recv_bytes || 0),
    };
    var st = ingestState.samples[key];
    if (!st) {
      ingestState.samples[key] = {base: cur, rate: null, resets: 0};
      return;
    }
    // A republish restarts the SRS counters; restart the baseline instead of reporting a negative rate.
    if (cur.audio < st.base.audio || cur.video < st.base.video) {
      st.base = cur;
      st.rate = null;
      st.resets = (st.resets || 0) + 1;
      return;
    }
    var dt = (now - st.base.at) / 1000;
    if (dt >= 60) {
      st.rate = {
        audio: (cur.audio - st.base.audio) / dt,
        video: (cur.video - st.base.video) / dt,
        kbps: (cur.bytes - st.base.bytes) * 8 / 1024 / dt,
        window: dt,
        at: now,
      };
      st.base = cur;
    }
  });
  Object.keys(ingestState.samples).forEach(function (k) {
    if (!seen[k]) delete ingestState.samples[k];
  });
}

function ingestRateOf(app, stream) {
  return ingestState.samples[(app || 'live') + '/' + stream] || null;
}

// timelineVerdict turns the discrepancy between media seconds and wall seconds into a reason.
// Measured 2026-12-13: audio tags arrived at 50/s (1.07x of the audio content a 48kHz AAC stream
// should carry) while the timestamps advanced 1.32x wall. Per media second that is 38 tags instead of
// 46.9, so the player underruns and the audio sounds choppy - not a packet drop, a pacing mismatch.
// The pushdiag "rate" is per media second, which is why it looked like 38/s while Oryx's wall-based
// ingest counter read a healthy 46/s.
function timelineVerdict(rate) {
  if (!rate || !Number.isFinite(rate)) return {status: 'pending', note: '需累積 10 秒'};
  if (rate > 1.05) {
    return {status: 'warn', note: '時間軸比實際快 ' + ((rate - 1) * 100).toFixed(0) + '%：每媒體秒的音訊封包會少於應有值，下游會斷音'};
  }
  if (rate < 0.95) {
    return {status: 'warn', note: '時間軸比實際慢 ' + ((1 - rate) * 100).toFixed(0) + '%'};
  }
  return {status: 'ok', note: ''};
}

// judgeIngestRate is the attribution rule: expected vs received vs what this page measured.
function judgeIngestRate(expected, ingestAudio, outputAudio) {
  if (!expected || ingestAudio == null) return {status: 'pending', note: '需累積 60 秒'};
  var ratio = ingestAudio / expected;
  if (ratio < 0.95) return {status: 'warn', note: '來源音訊少送（' + Math.round(ratio * 100) + '%）'};
  if (outputAudio > 0 && outputAudio < ingestAudio * 0.95) {
    return {status: 'warn', note: 'FLV 量測低於接收，後段可能掉包'};
  }
  return {status: 'ok', note: ''};
}


function sourceKey(s) { return (s.vhost || '') + '|' + (s.app || '') + '|' + (s.stream || ''); }
function sourceLabel(s) { return (s.app || 'live') + '/' + (s.stream || ''); }
function sourceByKey(key) {
  for (var i = 0; i < sourceState.streams.length; i++) {
    if (sourceKey(sourceState.streams[i]) === key) return sourceState.streams[i];
  }
  return null;
}

function findSrsStream(app, stream) {
  for (var i = 0; i < sourceState.streams.length; i++) {
    var s = sourceState.streams[i];
    if ((s.app || 'live') === (app || 'live') && s.stream === stream) return s;
  }
  return null;
}

function loadPlatformBearer() {
  try {
    var o = JSON.parse(localStorage.getItem('SRS_TERRAFORM_TOKEN') || '{}');
    return o && o.bearer ? o.bearer : '';
  } catch (e) { return ''; }
}

// Server-side diagnostic session. The server owns the two read-only FLV taps, so this panel only
// starts/stops it and shows the derived numbers; the packet-level charts below stay the client view.
var serverSessionState = {timer: null, active: '', err: ''};

function serverSessionRequest(body) {
  var bearer = loadPlatformBearer();
  if (!bearer) return Promise.reject(new Error('需要平台登入'));
  return fetch('/terraform/v1/mgmt/diag/session', {
    method: 'POST',
    headers: {'Content-Type': 'application/json', 'Authorization': 'Bearer ' + bearer},
    body: JSON.stringify(body),
  }).then(function (r) { return r.json(); }).then(function (res) {
    if (!res || res.code !== 0) throw new Error((res && res.message) || '請求失敗');
    return res.data;
  });
}

function serverSessionStatus(text) {
  var el = document.getElementById('serverSessionStatus');
  if (el) el.textContent = text;
}

function serverSessionDurationText(sec) {
  if (sec >= 60 && sec % 60 === 0) return (sec / 60) + ' 分鐘';
  return sec + ' 秒';
}

function serverSessionJoinText(sec) {
  if (sec >= 60 && sec % 60 === 0) return '第 ' + (sec / 60) + ' 分鐘';
  return '第 ' + sec + ' 秒';
}

function serverSessionPreset() {
  var sel = document.getElementById('serverSessionPreset');
  if (sel && sel.value !== 'custom') {
    var parts = sel.value.split(':');
    return {totalSec: parseInt(parts[0], 10), freshSec: parseInt(parts[1], 10)};
  }
  var total = parseInt(document.getElementById('serverSessionTotal').value, 10) || 9;
  var fresh = parseInt(document.getElementById('serverSessionFresh').value, 10) || 0;
  return {totalSec: total * 60, freshSec: fresh * 60};
}

function updateServerSessionPlan() {
  var sel = document.getElementById('serverSessionPreset');
  var adv = document.getElementById('serverSessionAdvanced');
  var plan = document.getElementById('serverSessionPlan');
  if (!sel || !adv || !plan) return;
  adv.classList.toggle('hidden', sel.value !== 'custom');
  if (serverSessionState.active) return;
  var p = serverSessionPreset();
  plan.textContent = '將監測 ' + serverSessionDurationText(p.totalSec) + '；' +
    serverSessionJoinText(p.freshSec) + '加開新連線，比對是否只是追上 SRS 快取。';
}

function serverSessionVerdictText(v) {
  return {
    'cache-catchup': '新連線追上 SRS 快取（來源正常）',
    'source-low': '來源內容偏低',
    'normal': '全程與新連線都正常',
    'incomplete': '資料不足',
  }[v] || '';
}

function serverSessionVerdictDetail(latest, running) {
  if (running) return '全程與新連線 reader 正在收集窗口；結束後才給出最終判讀。';
  var avg = latest.longAvgContent || 0;
  var expected = latest.expectedPerSec || 0;
  var pct = expected > 0 ? Math.round(avg / expected * 100) : 0;
  var fresh = latest.freshFirstRatio || 0;
  if (latest.verdict === 'cache-catchup') {
    var prefix = expected > 0
      ? '全程平均 ' + avg.toFixed(1) + '/秒符合預期（' + expected.toFixed(1) + '）'
      : '全程平均 ' + avg.toFixed(1) + '/秒';
    return prefix + '，新連線首窗 ' + fresh.toFixed(2) +
      ' 只是追上 SRS 快取；不能當成來源時間軸變快。';
  }
  if (latest.verdict === 'source-low') {
    var low = expected > 0
      ? '全程平均 ' + avg.toFixed(1) + '/秒低於預期 ' + expected.toFixed(1) + '（' + pct + '%）'
      : '全程平均 ' + avg.toFixed(1) + '/秒';
    return low + '，異常窗 ' + (latest.anomalyWindows || 0) + ' 個；判斷是來源真的少送。';
  }
  if (latest.verdict === 'normal') {
    var okPrefix = expected > 0 ? '全程平均符合預期' : '全程平均 ' + avg.toFixed(1) + '/秒';
    return okPrefix + '，新連線首窗 ' + fresh.toFixed(2) +
      ' 也沒有追上快取；若播放端仍有缺口，要往播放端或網路查。';
  }
  return '尚未取得足夠窗口；可延長監測長度後再跑一次。';
}

function renderServerSession(sessions, active) {
  var summary = document.getElementById('serverSessionSummary');
  var verdictEl = document.getElementById('serverSessionVerdict');
  var verdictDetailEl = document.getElementById('serverSessionVerdictDetail');
  var start = document.getElementById('serverSessionStart');
  var stop = document.getElementById('serverSessionStop');
  var plan = document.getElementById('serverSessionPlan');
  if (!summary || !start || !stop) return;
  var app = getAppKey() || 'live';
  var stream = getStreamKey() || '';
  var mine = (sessions || []).filter(function (s) { return s.stream === app + '/' + stream; });
  var latest = mine.length ? mine[0] : null;
  var running = active && latest && latest.id === active;
  start.classList.toggle('hidden', !!running);
  stop.classList.toggle('hidden', !running);
  serverSessionStatus(loadPlatformBearer() ? (running ? '進行中' : '待命') : '需要平台登入');
  start.disabled = !loadPlatformBearer();
  stop.disabled = !loadPlatformBearer();
  if (running && latest && plan) {
    plan.textContent = '正在監測：全程 ' + serverSessionDurationText(latest.totalSec || 0) +
      '；' + serverSessionJoinText(latest.freshAfterSec || 0) + '加開新連線。';
  } else {
    updateServerSessionPlan();
  }
  if (!latest) {
    if (verdictEl) verdictEl.textContent = '';
    if (verdictDetailEl) verdictDetailEl.textContent = '';
    summary.textContent = '此串流尚無診斷紀錄；按「開始診斷」即可在伺服器端同時開全程與新連線兩路唯讀 reader。';
    refreshServerSessionDetail(null);
    return;
  }
  var statusText = {running: '進行中', done: '完成', stopped: '已停止', error: '失敗', interrupted: '中斷'}[latest.status] || latest.status;
  var freshFirst = latest.freshFirstRatio;
  var avg = latest.longAvgContent ? latest.longAvgContent.toFixed(1) : '—';
  var expected = latest.expectedPerSec ? latest.expectedPerSec.toFixed(1) : '—';
  var verdict = running ? '尚未結束，先看即時窗口' : serverSessionVerdictText(latest.verdict);
  if (verdictEl) verdictEl.textContent = '判讀：' + (verdict || '—');
  if (verdictDetailEl) verdictDetailEl.textContent = serverSessionVerdictDetail(latest, !!running);
  var metrics = [
    '全程平均 ' + avg + '/秒（預期 ' + expected + '）',
    '新連線首窗 ' + (freshFirst ? freshFirst.toFixed(2) : '—') +
      (freshFirst > 1.05 ? '（追上 SRS 快取，非來源異常）' : ''),
    '最大音訊間隔 ' + (latest.maxGapMs || 0) + ' ms',
    'PTS 回退 ' + (latest.ptsRollbacks || 0),
    '異常窗 ' + (latest.anomalyWindows || 0),
    '窗口 ' + (latest.longWindows || 0) + '/' + (latest.freshWindows || 0),
  ];
  summary.textContent = '上次：' + statusText + ' · ' + metrics.join(' · ');
  refreshServerSessionDetail(latest);
}

function refreshServerSessionDetail(latest) {
  var details = document.getElementById('serverSessionDetails');
  var wrap = document.getElementById('serverSessionWindows');
  if (!details || !wrap) return;
  if (!latest) {
    details.classList.add('hidden');
    wrap.textContent = '';
    serverSessionState.detailSig = '';
    return;
  }
  var sig = latest.id + ':' + latest.status + ':' + (latest.longWindows || 0) + ':' + (latest.freshWindows || 0);
  if (serverSessionState.detailSig === sig) return;
  serverSessionState.detailSig = sig;
  serverSessionRequest({action: 'get', id: latest.id}).then(function (s) {
    if (serverSessionState.detailSig !== sig) return;
    renderServerSessionWindows(s);
  }).catch(function () {});
}

function renderServerSessionWindows(s) {
  var details = document.getElementById('serverSessionDetails');
  var wrap = document.getElementById('serverSessionWindows');
  if (!details || !wrap) return;
  var rows = [];
  ((s.long && s.long.windows) || []).forEach(function (w) { rows.push({w: w, tap: '全程'}); });
  ((s.fresh && s.fresh.windows) || []).forEach(function (w) { rows.push({w: w, tap: '新連線'}); });
  rows.sort(function (a, b) { return a.w.start < b.w.start ? -1 : 1; });
  if (!rows.length) {
    details.classList.add('hidden');
    wrap.textContent = '';
    return;
  }
  var table = document.createElement('table');
  table.className = 'diag-table';
  var head = document.createElement('thead');
  head.innerHTML = '<tr><th>Reader</th><th>時間</th><th>內容/秒</th><th>交付/秒</th><th>交付/內容</th><th>間隔 ms</th><th>PTS 回退</th><th>標記</th></tr>';
  table.appendChild(head);
  var body = document.createElement('tbody');
  rows.forEach(function (r) {
    var w = r.w;
    var tr = document.createElement('tr');
    var flags = [];
    if (w.backlog) flags.push('追趕');
    (w.anomalies || []).forEach(function (a) { flags.push(a); });
    var cells = [
      r.tap,
      w.start ? new Date(w.start).toLocaleTimeString() : '—',
      w.contentPerSec ? w.contentPerSec.toFixed(1) : '—',
      w.deliveryPerSec ? w.deliveryPerSec.toFixed(1) : '—',
      w.deliveryContentRatio ? w.deliveryContentRatio.toFixed(2) : '—',
      String(w.maxGapMs || 0),
      String(w.ptsRollbacks || 0),
      flags.join('、') || '—',
    ];
    cells.forEach(function (text) {
      var td = document.createElement('td');
      td.textContent = text;
      tr.appendChild(td);
    });
    body.appendChild(tr);
  });
  table.appendChild(body);
  wrap.textContent = '';
  wrap.appendChild(table);
  var summary = details.querySelector('summary');
  if (summary) summary.textContent = '窗口明細（' + rows.length + ' 筆）';
  details.classList.remove('hidden');
}

function refreshServerSession() {
  if (!loadPlatformBearer()) {
    serverSessionStatus('需要平台登入');
    updateServerSessionPlan();
    return;
  }
  serverSessionRequest({action: 'list'}).then(function (data) {
    serverSessionState.active = data.active || '';
    serverSessionState.err = '';
    renderServerSession(data.sessions || [], data.active || '');
  }).catch(function (e) {
    serverSessionState.err = e.message || String(e);
    serverSessionStatus('讀取失敗');
    var summary = document.getElementById('serverSessionSummary');
    if (summary) summary.textContent = serverSessionState.err;
  });
}

function startServerSession() {
  var p = serverSessionPreset();
  var summary = document.getElementById('serverSessionSummary');
  if (p.totalSec < 60 || p.totalSec > 1800) {
    if (summary) summary.textContent = '監測總長需介於 1–30 分鐘。';
    return;
  }
  if (p.freshSec < 0 || p.freshSec >= p.totalSec - 30) {
    if (summary) summary.textContent = '新連線加入時間需比監測結束至少早 30 秒。';
    return;
  }
  serverSessionRequest({
    action: 'start', stream: (getAppKey() || 'live') + '/' + (getStreamKey() || ''),
    totalSec: p.totalSec, freshAfterSec: p.freshSec,
  }).then(function () { refreshServerSession(); }).catch(function (e) {
    if (summary) summary.textContent = '啟動失敗：' + e.message;
  });
}

function stopServerSession() {
  serverSessionRequest({action: 'stop', id: serverSessionState.active}).then(function () {
    refreshServerSession();
  }).catch(function (e) {
    var summary = document.getElementById('serverSessionSummary');
    if (summary) summary.textContent = '停止失敗：' + e.message;
  });
}

// Resolve the analysis source: "manual" uses the app/stream inputs; a stream key pins
// that stream; "follow" pins the first active stream once and then stays pinned.
function resolveAnalysis() {
  var v = document.getElementById('analysisSelect').value;
  if (v === 'manual') return { app: getAppKey(), stream: getStreamKey(), manual: true };
  if (v && v !== 'follow') {
    var s = sourceByKey(v);
    if (s) { sourceState.pinnedAnalysis = s; return s; }
  }
  if (sourceState.pinnedAnalysis) return sourceState.pinnedAnalysis;
  if (sourceState.streams.length) {
    sourceState.pinnedAnalysis = sourceState.streams[0];
    return sourceState.pinnedAnalysis;
  }
  return { app: getAppKey(), stream: getStreamKey(), manual: true };
}

// Resolve the preview source: follow the analysis, or an independent active stream.
function resolvePreview() {
  var v = document.getElementById('previewSelect').value;
  if (v && v !== 'follow') {
    var s = sourceByKey(v);
    if (s) return s;
  }
  return resolveAnalysis();
}

// Keep the manual app/stream inputs in sync with the selected list source, so the URL
// builder, masking and summary keep working unchanged.
function syncManualFields() {
  var a = resolveAnalysis();
  if (!a.manual) {
    document.getElementById('appInput').value = a.app || 'live';
    document.getElementById('streamInput').value = a.stream || '';
  }
}

function renderSourceSelects(errorText) {
  var streams = sourceState.streams;
  var asel = document.getElementById('analysisSelect');
  var aPrev = asel.value;
  var psel = document.getElementById('previewSelect');
  var pPrev = psel.value;

  asel.innerHTML = '';
  asel.appendChild(new Option('跟隨來源（釘選目前這一路）', 'follow'));
  streams.forEach(function (s) { asel.appendChild(new Option(sourceLabel(s), sourceKey(s))); });
  asel.appendChild(new Option('手動輸入', 'manual'));

  psel.innerHTML = '';
  psel.appendChild(new Option('跟隨分析串流', 'follow'));
  streams.forEach(function (s) { psel.appendChild(new Option(sourceLabel(s), sourceKey(s))); });

  asel.value = Array.prototype.some.call(asel.options, function (o) { return o.value === aPrev; }) ? aPrev : 'follow';
  psel.value = Array.prototype.some.call(psel.options, function (o) { return o.value === pPrev; }) ? pPrev : 'follow';

  document.getElementById('analysisSelectHint').textContent = errorText || (streams.length ? '' : '目前沒有活躍流');
  document.getElementById('previewSelectHint').textContent = errorText || '';
}

function refreshSourceSelects(errorText) {
  var sig = sourceState.streams.map(sourceKey).sort().join(',');
  if (sig === sourceState.signature && !errorText) return;
  sourceState.signature = sig;
  renderSourceSelects(errorText);
  syncManualFields();
  renderStreamVisibility();
}

function fetchStreamList() {
  var bearer = loadPlatformBearer();
  if (!bearer) {
    sourceState.streams = [];
    refreshSourceSelects('未登入管理後台，無法取得流清單（可手動輸入）');
    return;
  }
  // The SRS stream API is richer than the platform mgmt query: besides the stream
  // identity it reports the source-side snapshot (publish/clients/kbps/video/audio)
  // that feeds the 來源端 diagnostic layer.
  fetch('/api/v1/streams/', { headers: { 'Authorization': 'Bearer ' + bearer } })
    .then(function (r) { return r.json(); }).then(function (res) {
      if (!res || res.code !== 0) throw new Error('code ' + (res && res.code));
      sourceState.streams = (res.streams || []).map(function (s) {
        return {
          vhost: s.vhost, app: s.app, stream: s.name,
          kbps: s.kbps, video: s.video, audio: s.audio,
          publish: s.publish, clients: s.clients,
          audio_frames: s.audio_frames, video_frames: s.video_frames, recv_bytes: s.recv_bytes,
        };
      });
      updateIngestSamples(sourceState.streams);
      refreshSourceSelects('');
    }).catch(function (e) {
      sourceState.streams = [];
      refreshSourceSelects('取得流清單失敗：' + (e && e.message ? e.message : e));
    });
}

function startSourcePolling() {
  fetchStreamList();
  sourceState.timer = setInterval(function () {
    if (document.visibilityState !== 'visible') return;
    fetchStreamList();
  }, 5000);
}

function getAppKey() {
  return document.getElementById('appInput').value.trim() || 'live';
}

function getStreamKey() {
  return document.getElementById('streamInput').value.trim();
}

function buildFlvUrl(host, app, stream) {
  return host + '/' + (app || 'live') + '/' + stream + '.flv';
}

function getFlvUrl() {
  var host = document.getElementById('hostInput').value.trim().replace(/\/+$/, '');
  return buildFlvUrl(host, getAppKey(), getStreamKey());
}

function renderStreamVisibility() {
  syncManualFields();
  var stream = getStreamKey();
  var masked = maskStreamKey(stream);
  document.getElementById('streamInput').type = streamRevealed ? 'text' : 'password';
  document.getElementById('streamEye').textContent = streamRevealed ? '隱藏' : '顯示';
  var host = document.getElementById('hostInput').value.trim().replace(/\/+$/, '');
  var app = getAppKey();
  document.getElementById('connSummary').textContent = streamRevealed ? buildFlvUrl(host, app, stream) : host + '/' + app + '/' + masked + '.flv';
  var stateEl = document.getElementById('connStateSummary');
  if (stateEl) {
    var d = state.diag || {};
    var running = !document.getElementById('startBtn').classList.contains('hidden');
    var errs = (state.syncSeries.length >= 10 && Math.abs((state.syncSeries[state.syncSeries.length - 1] || {}).offset || 0) > 1000) ? ' · 影音偏移過大' : '';
    stateEl.textContent = running ? ('分析中' + errs) : '未啟動';
  }
  var flvEl = document.getElementById('flvUrl');
  flvEl.textContent = streamRevealed ? getFlvUrl() : host + '/' + app + '/' + masked + '.flv';
}

function toggleStreamReveal() {
  streamRevealed = !streamRevealed;
  renderStreamVisibility();
}

/* ══════════════ WebRTC 分析 ══════════════ */

var rtcState = {
  running: false,
  connected: false,
  sdk: null,
  prevStats: null,
  prevTime: 0,
  frameSamples: [],
  // The RTC tab has its own clock: its stats come from a separate WebRTC session, not from the
  // FLV analysis, so it cannot share the main toolbar's startTime.
  startTime: 0,
  rttSeries: [],
  bitrateSeries: [],
  jitterSeries: [],
  vStats: null,
  aStats: null,
};

var rtcRttChart, rtcBitrateChart, rtcJitterChart;

// rtcElapsedSec / rtcChartWindow mirror the main charts so the RTC tab reads the same way: seconds
// since the session started, one sliding 60s window shared by all three panels.
function rtcElapsedSec() {
  if (!rtcState.startTime) return 0;
  return Math.round(((performance.now() - rtcState.startTime) / 1000) * 100) / 100;
}

function rtcChartWindow() {
  var cur = Math.max(rtcElapsedSec(), 60);
  return { min: Math.max(0, cur - 60), max: cur };
}

function rtcTimeAxisOptions() {
  var win = rtcChartWindow();
  return {
    type: 'linear',
    min: win.min,
    max: win.max,
    ticks: {
      color: '#94a3b8',
      maxTicksLimit: 8,
      callback: function (v) { return Math.round(v) + 's'; },
    },
    grid: { color: 'rgba(148,163,184,0.1)' },
  };
}

function buildRtcCharts() {
  var timeX = rtcTimeAxisOptions();
  rtcRttChart = new Chart(document.getElementById('rtcRttChart'), {
    type: 'line',
    data: { datasets: [
      { label: 'RTT', data: [], borderColor: 'rgb(192,132,252)', backgroundColor: 'rgb(192,132,252)', borderWidth: 1.5, tension: 0.3, pointRadius: 0 },
    ]},
    options: { ...chartCommon, parsing: false, scales: { x: timeX, y: chartCommon.scales.y } },
  });
  rtcBitrateChart = new Chart(document.getElementById('rtcBitrateChart'), {
    type: 'line',
    data: { datasets: [
      { label: '影片', data: [], borderColor: 'rgb(192,132,252)', backgroundColor: 'rgb(192,132,252)', borderWidth: 1.5, tension: 0.3, pointRadius: 0 },
      { label: '音訊', data: [], borderColor: 'rgb(34,211,238)', backgroundColor: 'rgb(34,211,238)', borderWidth: 1.5, tension: 0.3, pointRadius: 0 },
    ]},
    options: { ...chartCommon, parsing: false, scales: { x: timeX, y: chartCommon.scales.y } },
  });
  rtcJitterChart = new Chart(document.getElementById('rtcJitterChart'), {
    type: 'line',
    data: { datasets: [
      { label: 'jitter', data: [], borderColor: 'rgb(52,211,153)', backgroundColor: 'rgb(52,211,153)', borderWidth: 1.5, tension: 0.3, pointRadius: 0 },
    ]},
    options: { ...chartCommon, parsing: false, scales: { x: timeX, y: chartCommon.scales.y } },
  });
}

// The getStats poll runs every 250ms, far too short for a frame-drop rate: at 30fps
// that window holds ~7 frames, so one drop reads as 14%. Compute the "recent" rate over
// a rolling window instead (and expose the cumulative rate for context).
var rtcFrameDropWindowMs = 3000;
var rtcFrameDropMinWindowMs = 1500;

// Compute frame-drop rates from cumulative getStats samples. `recent` uses a rolling
// window (the newest sample that is at least windowMs old) so a single dropped frame is
// not amplified; it stays null until the window spans minWindowMs. `cumulative` is since
// the stream started, for context.
function computeFrameDropRates(samples, now, windowMs, minWindowMs) {
  if (!samples || !samples.length) return { recent: null, cumulative: null };
  var newest = samples[samples.length - 1];
  var cumTotal = newest.decoded + newest.dropped;
  var cumulative = cumTotal > 0 ? newest.dropped / cumTotal * 100 : null;

  var oldest = samples[0];
  for (var i = 0; i < samples.length; i++) {
    if (now - samples[i].t >= windowMs) oldest = samples[i];
    else break;
  }
  var recent = null;
  if (now - oldest.t >= minWindowMs) {
    var dDec = newest.decoded - oldest.decoded;
    var dDrop = newest.dropped - oldest.dropped;
    if (dDec + dDrop > 0) recent = dDrop / (dDec + dDrop) * 100;
  }
  return { recent: recent, cumulative: cumulative };
}

async function pollRtcStats() {
  if (!rtcState.running || !rtcState.sdk || !rtcState.sdk.pc) return;
  try {
    var stats = await rtcState.sdk.pc.getStats();
    var v = null, a = null, cp = null, transport = null, localCand = null, remoteCand = null;
    var candidates = {};
    var codecs = {};
    stats.forEach(function (r) {
      if (r.type === 'inbound-rtp') {
        if (r.kind === 'video' && !v) v = r;
        else if (r.kind === 'audio' && !a) a = r;
      } else if (r.type === 'candidate-pair' && r.nominated && r.state === 'succeeded') {
        cp = r;
      } else if (r.type === 'transport') {
        transport = r;
      } else if (r.type === 'local-candidate') {
        candidates[r.id] = r;
      } else if (r.type === 'remote-candidate') {
        candidates[r.id] = r;
      } else if (r.type === 'codec') {
        codecs[r.id] = r;
      }
    });
    if (cp && candidates[cp.localCandidateId]) localCand = candidates[cp.localCandidateId];
    if (cp && candidates[cp.remoteCandidateId]) remoteCand = candidates[cp.remoteCandidateId];

    var now = performance.now();
    var dt = (now - rtcState.prevTime) / 1000;
    rtcState.prevTime = now;
    var prev = rtcState.prevStats || {};
    rtcState.prevStats = { vBytes: v ? v.bytesReceived : 0, aBytes: a ? a.bytesReceived : 0 };

    var rtt = cp && cp.currentRoundTripTime ? cp.currentRoundTripTime * 1000 : null;
    if (rtt !== null) {
      rtcState.rttSeries.push({ t: rtcElapsedSec(), v: rtt });
      if (rtcState.rttSeries.length > 120) rtcState.rttSeries.shift();
    }

    var vBitrate = v && prev && dt > 0 ? (v.bytesReceived - prev.vBytes) * 8 / 1024 / dt : 0;
    var aBitrate = a && prev && dt > 0 ? (a.bytesReceived - prev.aBytes) * 8 / 1024 / dt : 0;
    if (dt > 0) {
      rtcState.bitrateSeries.push({ t: rtcElapsedSec(), v: Math.max(0, vBitrate), a: Math.max(0, aBitrate) });
      if (rtcState.bitrateSeries.length > 120) rtcState.bitrateSeries.shift();
    }

    var jitter = v && v.jitter ? v.jitter * 1000 : null;
    if (jitter !== null) {
      rtcState.jitterSeries.push({ t: rtcElapsedSec(), v: jitter });
      if (rtcState.jitterSeries.length > 120) rtcState.jitterSeries.shift();
    }

    renderRtcCharts();
    var dropRate = null;     // recent rate over the rolling window
    var dropRateCum = null;  // rate since the stream started
    if (v && v.framesDecoded != null && v.framesDropped != null) {
      var nowFrame = performance.now();
      rtcState.frameSamples.push({ t: nowFrame, decoded: v.framesDecoded, dropped: v.framesDropped });
      while (rtcState.frameSamples.length > 2 && nowFrame - rtcState.frameSamples[0].t > rtcFrameDropWindowMs + 2000) {
        rtcState.frameSamples.shift();
      }
      var rates = computeFrameDropRates(rtcState.frameSamples, nowFrame, rtcFrameDropWindowMs, rtcFrameDropMinWindowMs);
      dropRate = rates.recent;
      dropRateCum = rates.cumulative;
    }
    renderRtcStats(v, a, cp, transport, rtt, vBitrate, aBitrate, localCand, remoteCand, codecs, dropRate, dropRateCum);
    renderRtcHealth(v, a, cp, rtt, dropRate, dropRateCum);
  } catch (e) {
    console.warn('getStats error:', e);
  }
}

function renderRtcCharts() {
  var win = rtcChartWindow();
  for (const ch of [rtcRttChart, rtcBitrateChart, rtcJitterChart]) {
    ch.options.scales.x.min = win.min;
    ch.options.scales.x.max = win.max;
  }
  rtcRttChart.data.datasets[0].data = rtcState.rttSeries.map(function (p) { return { x: p.t, y: p.v }; });
  rtcRttChart.update('none');

  rtcBitrateChart.data.datasets[0].data = rtcState.bitrateSeries.map(function (b) { return { x: b.t, y: b.v }; });
  rtcBitrateChart.data.datasets[1].data = rtcState.bitrateSeries.map(function (b) { return { x: b.t, y: b.a }; });
  rtcBitrateChart.update('none');

  rtcJitterChart.data.datasets[0].data = rtcState.jitterSeries.map(function (p) { return { x: p.t, y: p.v }; });
  rtcJitterChart.update('none');
}

function renderRtcStats(v, a, cp, transport, rtt, vBitrate, aBitrate, localCand, remoteCand, codecs, dropRate, dropRateCum) {
  var conn = document.getElementById('rtcConnState');
  if (rtcState.connected) {
    conn.textContent = transport ? (transport.iceState || '—') : '—';
    conn.className = 'stat-value ' + (transport && transport.iceState === 'connected' ? 'text-ok' : 'text-warn');
  }

  var candTypeNames = { host: 'host', srflx: 'srflx', prflx: 'prflx', relay: 'relay' };
  var localType = localCand ? candTypeNames[localCand.candidateType] || localCand.candidateType : null;
  var remoteType = remoteCand ? candTypeNames[remoteCand.candidateType] || remoteCand.candidateType : null;
  document.getElementById('rtcIceCandidate').textContent = localType && remoteType ? localType + ' ⇄ ' + remoteType : (localType || remoteType || '—');
  document.getElementById('rtcIcePair').textContent = (localCand && remoteCand)
    ? (localCand.protocol || '') + ' ' + (remoteCand.address || remoteCand.ip || '') + ':' + (remoteCand.port || '')
    : '';

  document.getElementById('rtcRtt').textContent = rtt !== null ? rtt.toFixed(0) : '—';
  document.getElementById('rtcRttSub').textContent = cp ? 'via ' + (cp.nominated ? 'nominated' : '') + ' pair' : '';

  var lossV = v && v.packetsLost != null ? v.packetsLost : 0;
  var pktsV = v ? v.packetsReceived : 0;
  var lossRate = pktsV > 0 ? (lossV / (pktsV + lossV) * 100) : 0;
  document.getElementById('rtcLoss').textContent = lossRate.toFixed(2) + '%';
  document.getElementById('rtcLossSub').textContent = lossV + ' / ' + pktsV + ' pkts';

  document.getElementById('rtcBitrate').textContent = vBitrate.toFixed(0) + ' kbps';
  document.getElementById('rtcBitrateSub').textContent = 'audio ' + aBitrate.toFixed(0) + ' kbps';

  var res = v ? ((v.frameWidth || '?') + '×' + (v.frameHeight || '?')) : '—';
  var fps = v && v.framesPerSecond ? v.framesPerSecond.toFixed(0) : '—';
  document.getElementById('rtcRes').textContent = res;
  document.getElementById('rtcResSub').textContent = fps + ' fps' + (v && v.framesDecoded != null ? ' | decoded ' + v.framesDecoded : '');

  var tbody = document.getElementById('rtcStatsTable');
  var rows = [];
  var codecName = function (id) {
    var c = codecs && codecs[id];
    return c ? (c.mimeType || '—') : (id || '—');
  };
  if (v) {
    var dropCell = '—';
    if (dropRate !== null || dropRateCum !== null) {
      var recentTxt = dropRate !== null ? dropRate.toFixed(1) + '%' : '—';
      var cumTxt = dropRateCum !== null ? dropRateCum.toFixed(1) + '%' : '—';
      var dropCls = dropRate !== null && dropRate > 5 ? 'text-err' : (dropRate !== null && dropRate > 1 ? 'text-warn' : 'text-ok');
      dropCell = '<span class="' + dropCls + '">' + recentTxt + '</span> <span class="text-dim">/ ' + cumTxt + '</span>';
    }
    rows.push('<tr><td>video</td><td>' + v.packetsReceived + '</td><td>' + v.packetsLost + '</td><td>' + lossRate.toFixed(2) + '%</td><td>' + (v.jitter ? (v.jitter * 1000).toFixed(1) : '—') + '</td><td>' + fmtBytes(v.bytesReceived) + '</td><td>' + (v.framesDecoded != null ? v.framesDecoded : '—') + '</td><td>' + (v.framesDropped != null ? v.framesDropped : '—') + '</td><td>' + dropCell + '</td><td>' + res + '</td><td>' + codecName(v.codecId) + '</td></tr>');
  }
  if (a) {
    var aLoss = a.packetsLost || 0;
    var aPkts = a.packetsReceived || 0;
    var aLossRate = aPkts > 0 ? (aLoss / (aPkts + aLoss) * 100) : 0;
    rows.push('<tr><td>audio</td><td>' + a.packetsReceived + '</td><td>' + a.packetsLost + '</td><td>' + aLossRate.toFixed(2) + '%</td><td>' + (a.jitter ? (a.jitter * 1000).toFixed(1) : '—') + '</td><td>' + fmtBytes(a.bytesReceived) + '</td><td>—</td><td>—</td><td>—</td><td>—</td><td>' + codecName(a.codecId) + '</td></tr>');
  }
  if (!v && !a) rows.push('<tr><td colspan="11" class="text-dim">等待接收媒體…</td></tr>');
  tbody.innerHTML = rows.join('');

  // HUD
  document.getElementById('rtcHudFps').textContent = fps;
  document.getElementById('rtcHudRes').textContent = res;
  document.getElementById('rtcHudBitrate').textContent = vBitrate.toFixed(0) + 'k';
  document.getElementById('rtcHudLoss').textContent = lossRate.toFixed(1) + '%';
  document.getElementById('rtcHudJitter').textContent = v && v.jitter ? (v.jitter * 1000).toFixed(1) + 'ms' : '—';
  document.getElementById('rtcHudRtt').textContent = rtt !== null ? rtt.toFixed(0) + 'ms' : '—';
}

function renderRtcHealth(v, a, cp, rtt, dropRate, dropRateCum) {
  var el = document.getElementById('rtcHealthFlags');
  var flags = [];

  var conn = document.getElementById('rtcConnState').textContent;
  if (conn === 'connected' || conn === 'completed') flags.push(badge('badge-ok', '已連線'));
  else if (conn === 'checking' || conn === 'connecting') flags.push(badge('badge-warn', 'ICE 檢查中'));
  else if (conn !== '—') flags.push(badge('badge-err', 'ICE ' + conn));

  if (rtt !== null) {
    if (rtt > 500) flags.push(badge('badge-err', 'RTT 過高 ' + rtt.toFixed(0) + 'ms'));
    else if (rtt > 200) flags.push(badge('badge-warn', 'RTT 偏高 ' + rtt.toFixed(0) + 'ms'));
    else flags.push(badge('badge-ok', 'RTT 正常 ' + rtt.toFixed(0) + 'ms'));
  }

  if (v) {
    var loss = v.packetsLost || 0;
    var pkts = v.packetsReceived || 0;
    var rate = pkts > 0 ? (loss / (pkts + loss) * 100) : 0;
    if (rate > 5) flags.push(badge('badge-err', '封包遺失 ' + rate.toFixed(1) + '%'));
    else if (rate > 1) flags.push(badge('badge-warn', '封包遺失 ' + rate.toFixed(1) + '%'));
    else flags.push(badge('badge-ok', '封包遺失正常'));

    if (v.jitter) {
      var j = v.jitter * 1000;
      if (j > 100) flags.push(badge('badge-err', 'jitter 過高 ' + j.toFixed(0) + 'ms'));
      else if (j > 30) flags.push(badge('badge-warn', 'jitter 偏高 ' + j.toFixed(0) + 'ms'));
      else flags.push(badge('badge-ok', 'jitter 正常'));
    }

    if (dropRate !== null) {
      var cumTxt = dropRateCum !== null ? '（累積 ' + dropRateCum.toFixed(1) + '%）' : '';
      if (dropRate > 10) flags.push(badge('badge-err', '近 3 秒掉幀 ' + dropRate.toFixed(1) + '%' + cumTxt));
      else if (dropRate > 2) flags.push(badge('badge-warn', '近 3 秒掉幀 ' + dropRate.toFixed(1) + '%' + cumTxt));
      else flags.push(badge('badge-ok', '掉幀正常' + cumTxt));
    } else if (v.freezeCount != null && v.freezeCount > 0) {
      flags.push(badge('badge-warn', '卡頓 ' + v.freezeCount + ' 次'));
    }
  }

  if (!flags.length) flags.push(badge('badge-info', '等待統計…'));
  el.innerHTML = flags.join('');
}

var rtcGeneration = 0;
async function startRtcAnalysis() {
  stopRtcAnalysis();
  var generation = rtcGeneration;
  var connectionTimer;
  resetRtcState();
  document.getElementById('fallbackNotice').classList.add('hidden');

  document.getElementById('rtcStartBtn').classList.add('hidden');
  document.getElementById('rtcStopBtn').classList.remove('hidden');
  var cs = document.getElementById('rtcConnState');
  cs.textContent = '連線中…';
  cs.className = 'stat-value text-warn';

  var url = document.getElementById('rtcUrlInput').value.trim();
  var video = document.getElementById('rtcPreviewVideo');
  var overlay = document.getElementById('rtcPreviewOverlay');

  try {
    if (typeof RTCPeerConnection === 'undefined') throw new Error('此環境不支援 WebRTC');
    rtcState.sdk = new SrsRtcWhipWhepAsync();
    rtcState.running = true;
  // Fresh axis per session: an RTC session is not comparable to the previous one.
  rtcState.startTime = performance.now();
    rtcState.prevTime = performance.now();

    var options = {};
    if (document.getElementById('rtcVideoOnly').checked) options.videoOnly = true;
    if (document.getElementById('rtcAudioOnly').checked) options.audioOnly = true;

    await Promise.race([
      rtcState.sdk.play(url, options),
      new Promise(function (_, reject) {
        connectionTimer = setTimeout(function () { reject(new Error('連線逾時 (10s)')); }, 10000);
      })
    ]);

    if (generation !== rtcGeneration) return;

    video.srcObject = rtcState.sdk.stream;
    video.classList.remove('hidden');
    overlay.style.display = 'none';
    video.muted = true;
    video.playsInline = true;
    var playResult = video.play();
    if (playResult && playResult.catch) playResult.catch(function (err) {
      if (generation !== rtcGeneration || err.name === 'AbortError') return;
      if (err.name === 'NotAllowedError') document.getElementById('rtcPreviewStatus').textContent = '請點影片播放按鈕';
      else offerHlsFallback('WebRTC 畫面無法播放，可改用 HLS 檢查。', url);
    });
    document.getElementById('rtcPreviewStatus').textContent = '播放中';
    document.getElementById('rtcPreviewStatus').className = 'text-ok';
    cs.textContent = '已連線';
    cs.className = 'stat-value text-ok';
    rtcState.connected = true;
    document.getElementById('rtcIceCandidate').textContent = 'candidate 彙整中…';
  } catch (err) {
    if (generation !== rtcGeneration) return;
    stopRtcAnalysis();
    cs.textContent = '連線失敗';
    cs.className = 'stat-value text-err';
    document.getElementById('rtcPreviewStatus').textContent = '失敗';
    document.getElementById('rtcPreviewStatus').className = 'text-err';
    console.error('RTC connect error:', err);
    offerHlsFallback('WebRTC 無法連線或此環境不支援，可改用 HLS 檢查（不提供 RTC 統計）。', url);
  } finally {
    clearTimeout(connectionTimer);
  }
}

function stopRtcAnalysis() {
  rtcGeneration++;
  rtcState.running = false;
  rtcState.connected = false;
  if (rtcState.sdk) {
    try { rtcState.sdk.close(); } catch (e) {}
    rtcState.sdk = null;
  }
  var video = document.getElementById('rtcPreviewVideo');
  video.pause();
  video.srcObject = null;
  document.getElementById('rtcStartBtn').classList.remove('hidden');
  document.getElementById('rtcStopBtn').classList.add('hidden');
}

function resetRtcState() {
  rtcState.prevStats = null;
  rtcState.prevTime = 0;
  rtcState.startTime = 0;
  rtcState.frameSamples = [];
  rtcState.rttSeries = [];
  rtcState.bitrateSeries = [];
  rtcState.jitterSeries = [];
  rtcState.vStats = null;
  rtcState.aStats = null;
  document.getElementById('rtcStatsTable').innerHTML = '';
  document.getElementById('rtcHealthFlags').innerHTML = '<span class="text-dim">尚未開始分析</span>';
  document.getElementById('rtcConnState').textContent = '未連線';
  document.getElementById('rtcConnState').className = 'stat-value text-dim';
  document.getElementById('rtcIceCandidate').textContent = '—';
  document.getElementById('rtcRtt').textContent = '—';
  document.getElementById('rtcRttSub').textContent = '';
  document.getElementById('rtcLoss').textContent = '—';
  document.getElementById('rtcLossSub').textContent = '';
  document.getElementById('rtcBitrate').textContent = '—';
  document.getElementById('rtcBitrateSub').textContent = '';
  document.getElementById('rtcRes').textContent = '—';
  document.getElementById('rtcResSub').textContent = '';
  rtcRttChart && rtcRttChart.data.datasets.forEach(function (d) { d.data = []; });
  rtcBitrateChart && rtcBitrateChart.data.datasets.forEach(function (d) { d.data = []; });
  rtcJitterChart && rtcJitterChart.data.datasets.forEach(function (d) { d.data = []; });
  rtcRttChart && rtcRttChart.update('none');
  rtcBitrateChart && rtcBitrateChart.update('none');
  rtcJitterChart && rtcJitterChart.update('none');
}

// ── 事件綁定 ──
document.getElementById('startBtn').addEventListener('click', startAnalysis);
document.getElementById('stopBtn').addEventListener('click', stopAnalysis);
document.getElementById('pauseBtn').addEventListener('click', function () {
  state.paused = !state.paused;
  this.textContent = state.paused ? '▶ 繼續列表' : '暫停列表';
});
document.getElementById('clearPktsBtn').addEventListener('click', function () {
  document.getElementById('pktTable').innerHTML = '';
});

// Remember each collapsible card's state so a reload does not re-expand a card the user closed.
function bindPersistedCollapse(toggleId, bodyId, label) {
  var toggle = document.getElementById(toggleId);
  var body = document.getElementById(bodyId);
  if (!toggle || !body) return;
  var key = 'SRS_PUSH_DIAG_COLLAPSE_' + bodyId;
  var collapsed = localStorage.getItem(key) === '1';
  function render() {
    body.classList.toggle('hidden', collapsed);
    toggle.textContent = collapsed ? '▸ ' + label : '▾ ' + label;
  }
  render();
  toggle.addEventListener('click', function () {
    collapsed = !collapsed;
    try { localStorage.setItem(key, collapsed ? '1' : '0'); } catch (e) { /* private mode */ }
    render();
  });
}
bindPersistedCollapse('connToggle', 'connBody', '連線設定');
bindPersistedCollapse('rtcConnToggle', 'rtcConnBody', 'WebRTC 連線設定');

document.getElementById('streamEye').addEventListener('click', toggleStreamReveal);
document.getElementById('flvUrl').addEventListener('click', toggleStreamReveal);
document.getElementById('hostInput').addEventListener('input', renderStreamVisibility);
document.getElementById('appInput').addEventListener('input', renderStreamVisibility);
document.getElementById('streamInput').addEventListener('input', renderStreamVisibility);
document.getElementById('analysisSelect').addEventListener('change', function () {
  syncManualFields();
  renderStreamVisibility();
});
document.getElementById('previewSelect').addEventListener('change', function () {
  // Apply the new preview source to a running preview immediately.
  if (!state.running || !document.getElementById('previewEnabled').checked) return;
  var host = document.getElementById('hostInput').value.trim().replace(/\/+$/, '');
  var p = resolvePreview();
  startPreview(buildFlvUrl(host, p.app, p.stream));
});
renderStreamVisibility();
startSourcePolling();

document.getElementById('hudEnabled').addEventListener('change', function () {
  var hud = document.getElementById('previewHud');
  if (this.checked) {
    hud.classList.remove('hidden');
    updatePreviewHud();
  } else {
    hud.classList.add('hidden');
  }
});

// raw modal
document.getElementById('rawTabHex').addEventListener('click', function () { setRawTab('hex'); });
document.getElementById('rawTabText').addEventListener('click', function () { setRawTab('text'); });
document.getElementById('rawTabParsed').addEventListener('click', function () { setRawTab('parsed'); });
document.getElementById('rawModalClose').addEventListener('click', closeRawView);
document.getElementById('rawModal').addEventListener('click', function (e) {
  if (e.target === this) closeRawView();
});

// WebRTC
document.getElementById('rtcStartBtn').addEventListener('click', startRtcAnalysis);
document.getElementById('rtcStopBtn').addEventListener('click', stopRtcAnalysis);

// Server-side diagnostic session: same page as the player diagnostics, one shared session.
document.getElementById('serverSessionStart').addEventListener('click', startServerSession);
document.getElementById('serverSessionStop').addEventListener('click', stopServerSession);
document.getElementById('serverSessionPreset').addEventListener('change', updateServerSessionPlan);
document.getElementById('serverSessionTotal').addEventListener('input', updateServerSessionPlan);
document.getElementById('serverSessionFresh').addEventListener('input', updateServerSessionPlan);
setInterval(function () {
  if (document.visibilityState === 'visible') refreshServerSession();
}, 5000);
refreshServerSession();

// ── 定期更新 ──
setInterval(function () {
  if (state.running) {
    flushPacketRows();
    renderAudioBlocks();
    renderVideoBlocks();
    updateBitrateBuckets();
    checkPreviewStall();
  }
  if (rtcState.running) {
    pollRtcStats();
  }
}, 250);

buildCharts();
buildRtcCharts();
// Deep links (?app=&stream=) must win over the input defaults; the stream list may re-render later.
applyStreamParam();
