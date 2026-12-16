//
// Copyright (c) 2022-2024 Winlin
//
// SPDX-License-Identifier: MIT
//
// SRS Console: real-time monitoring of the SRS core (summaries, vhosts,
// streams, clients, configs). Replaces the legacy AngularJS console
// under /console/. Talks to the SRS HTTP API via the platform /api/ proxy.
//
import Container from "react-bootstrap/Container";
import React from "react";
import {Token} from "../utils";
import {InfoCircle, StopCircle, ArrowCounterclockwise, PlayFill, PauseFill, CameraVideo} from 'react-bootstrap-icons';
import axios from "axios";
import {Row, Col, Card, Table, Tab, Tabs, Button, Badge, Alert, Accordion, Form} from "react-bootstrap";
import moment from "moment";
import {useTranslation} from "react-i18next";
import {SrsErrorBoundary} from "../components/SrsErrorBoundary";
import ForwardProgress from "../components/ForwardProgress";
import ForwardHistory from "../components/ForwardHistory";
import DiagSessions from "../components/DiagSessions";
import ReleaseNotes from "../components/ReleaseNotes";
import ForwardSessions from "../components/ForwardSessions";
import ForwardTiming from "../components/ForwardTiming";
import ForwardAlerts from "../components/ForwardAlerts";
import {LineChart, Line, XAxis, YAxis, CartesianGrid, Tooltip, Legend, ResponsiveContainer} from "recharts";
import { useApiErrorHandler } from "../useApiErrorHandler.js";

export default function SrsConsole() {
  return (
    <SrsErrorBoundary>
      <SrsConsoleImpl />
    </SrsErrorBoundary>
  );
}

// Call the SRS HTTP API via the platform /api/ proxy. No auth on
// /api/v1/versions; everything else requires the bearer token.
//
// SRS HTTP API responses have inconsistent shapes:
//   /api/v1/summaries -> {code:0, data:{self, system, ...}}
//   /api/v1/vhosts/   -> {code:0, vhosts:[...]}
//   /api/v1/streams/  -> {code:0, streams:[...]}
//   /api/v1/clients/  -> {code:0, clients:[...]}
//   /api/v1/raw       -> {code:0, http_api:{...}}
// So we return the full envelope and let callers pick the field.
function srsApi(path, params) {
  const url = `/api/v1${path}`;
  const headers = Token.loadBearerHeader();
  return axios.get(url, {
    params: params || {},
    headers,
  }).then(res => {
    if (res.data.code !== 0) {
      throw new Error(`SRS API error ${res.data.code}: ${res.data.server || ''}`);
    }
    return res.data;
  });
}

function SrsConsoleImpl() {
  const {t} = useTranslation();
  const handleError = useApiErrorHandler();
  const [key, setKey] = React.useState('overview');

  return (
    <>
      <Container fluid className="pt-3">
        <Tabs activeKey={key} onSelect={(k) => setKey(k)} className="mb-3">
          <Tab eventKey="diagnostics" title={t('console.diagnostics')}>
            <SrsDiagnostics {...{handleError}} />
          </Tab>
          <Tab eventKey="forwards" title={t('console.forwards')}>
            <SrsForwards {...{handleError}} />
          </Tab>
          <Tab eventKey="overview" title={t('console.overview')}>
            <SrsOverview {...{handleError}} />
          </Tab>
          <Tab eventKey="releases" title={t('console.releases')}>
            <ReleaseNotes />
          </Tab>
          <Tab eventKey="vhosts" title={t('console.vhosts')}>
            <SrsVhosts {...{handleError}} />
          </Tab>
          <Tab eventKey="streams" title={t('console.streams')}>
            <SrsStreams {...{handleError}} active={key === 'streams'} />
          </Tab>
          <Tab eventKey="redis" title={t('console.redisTab')}>
            <SrsRedisMetrics {...{handleError}} active={key === 'redis'} />
          </Tab>
          <Tab eventKey="clients" title={t('console.clients')}>
            <SrsClients {...{handleError}} />
          </Tab>
          <Tab eventKey="configs" title={t('console.configs')}>
            <SrsConfigs {...{handleError}} />
          </Tab>
        </Tabs>
      </Container>
    </>
  );
}

// ── Helpers ──
// SRS's self.mem_kbyte is the SRS process's USED memory, so show it directly.
function srsMemDetail(pct, usedKbyte) {
  const p = finiteNumber(pct);
  const kb = finiteNumber(usedKbyte);
  if (p === null || kb === null) return fmtPercent(pct);
  return `${p.toFixed(2)}% (${fmtBytes(kb * 1024)})`;
}

// The OS reports mem_ram_kbyte as the TOTAL RAM and mem_ram_percent as the used ratio, so the
// used bytes must be derived from the total.
function osMemDetail(pct, totalKbyte) {
  const p = finiteNumber(pct);
  const kb = finiteNumber(totalKbyte);
  if (p === null || kb === null) return fmtPercent(pct);
  const total = kb * 1024;
  return `${p.toFixed(1)}% (${fmtBytes(total * (p / 100))} / ${fmtBytes(total)})`;
}

function finiteNumber(n) {
  if (n === null || n === undefined || n === '') return null;
  const value = Number(n);
  return Number.isFinite(value) ? value : null;
}

function fmtUptime(sec) {
  if (!sec && sec !== 0) return '-';
  sec = Math.floor(sec);
  const d = Math.floor(sec / 86400);
  const h = Math.floor((sec % 86400) / 3600);
  const m = Math.floor((sec % 3600) / 60);
  const s = sec % 60;
  const pad = (n) => String(n).padStart(2, '0');
  let out = `${pad(h)}:${pad(m)}:${pad(s)}`;
  if (d > 0) out = `${d}d ${out}`;
  return out;
}

function fmtBytes(n) {
  const value = finiteNumber(n);
  if (value === null) return '-';
  const units = ['B', 'KB', 'MB', 'GB', 'TB', 'PB'];
  let i = 0;
  let v = value;
  while (v >= 1024 && i < units.length - 1) { v /= 1024; i++; }
  return `${v.toFixed(i === 0 ? 0 : 1)} ${units[i]}`;
}

function fmtBitrate(bps) {
  const value = finiteNumber(bps);
  if (value === null) return '-';
  const units = ['bps', 'Kbps', 'Mbps', 'Gbps'];
  let i = 0;
  let v = value;
  while (v >= 1000 && i < units.length - 1) { v /= 1000; i++; }
  return `${v.toFixed(i === 0 ? 0 : 1)} ${units[i]}`;
}

// SRS API reports bitrates in kbps (e.g. recv_30s=1934), while fmtBitrate() takes bps.
function fmtSrsKbps(kbps) {
  const value = finiteNumber(kbps);
  if (value === null) return '-';
  return fmtBitrate(value * 1000);
}

function fmtPercent(n, digits = 2) {
  const value = finiteNumber(n);
  if (value === null) return '-';
  return `${(value * 100).toFixed(digits)}%`;
}

// Precise, language-neutral duration (e.g. 132s -> 2m12s). A humanized "2 minutes" loses the
// precision that matters when judging whether a publisher is still alive.
function fmtSec(sec) {
  const value = finiteNumber(sec);
  if (value === null) return '-';
  const total = Math.max(0, Math.round(value));
  const h = Math.floor(total / 3600);
  const m = Math.floor((total % 3600) / 60);
  const s = total % 60;
  if (h > 0) return `${h}h${m}m`;
  if (m > 0) return `${m}m${s}s`;
  return `${s}s`;
}

function fmtFixed(n, digits = 1) {
  const value = finiteNumber(n);
  if (value === null) return '-';
  return value.toFixed(digits);
}

const fpsBaselineAlpha = 0.2;
const fpsBaselineDriftRatio = 0.2;

function fmtFPSIntervalRange(fps, driftRatio = fpsBaselineDriftRatio) {
  const value = finiteNumber(fps);
  if (value === null || value <= 0) return '-';
  const minFPS = value * (1 + driftRatio);
  const maxFPS = value * Math.max(0.01, 1 - driftRatio);
  return `${fmtFixed(1000 / minFPS)}-${fmtFixed(1000 / maxFPS)}`;
}

function fmtFPSInterval(fps) {
  const value = finiteNumber(fps);
  if (value === null || value <= 0) return '-';
  return fmtFixed(1000 / value);
}

function fmtClock(ms) {
  const value = finiteNumber(ms);
  if (value === null || value <= 0) return '-';
  return moment(value).format('HH:mm:ss');
}

// mergeFPSProbe folds one probe answer into the per-stream state. A failed sample is stored, not
// dropped: the column shows the failure with its reason while the last good value stays visible
// and marked as stale, so a probe problem is never mistaken for "no data".
function mergeFPSProbe(prev, next, now = Date.now()) {
  if (!next) return prev;
  if (next.available === false) {
    return {
      ...prev,
      probeError: {
        reason: next.reason || 'failed',
        error: next.error || '',
        at: next.attemptedAt || new Date(now).toISOString(),
      },
    };
  }
  const fps = finiteNumber(next.fps);
  const jitterMs = finiteNumber(next.jitter_ms ?? next.jitterMs);
  const prevBaseline = finiteNumber(prev?.baselineFps);
  const baselineDrift = fps === null || prevBaseline === null || prevBaseline <= 0 ? 0 : Math.abs(fps - prevBaseline) / prevBaseline;
  return {
    ...next,
    jitterMs,
    baselineFps: fps === null ? prevBaseline : prevBaseline === null ? fps : prevBaseline * (1 - fpsBaselineAlpha) + fps * fpsBaselineAlpha,
    baselineDrift,
    updatedAt: now,
    fpsAt: now,
    probeError: undefined,
    variable: !!next.abnormal || baselineDrift > fpsBaselineDriftRatio,
  };
}

// The stream URL, derived from tcUrl + name.
function buildStreamUrl(owner, stream) {
  let tcUrl = stream.tcUrl || stream.url || '';
  const qIdx = tcUrl.indexOf('?');
  let query = '';
  if (qIdx >= 0) {
    query = tcUrl.slice(qIdx);
    tcUrl = tcUrl.slice(0, qIdx);
  }
  // Drop default vhost query params.
  query = query.replace(/[?&](vhost|domain)=__defaultVhost__/g, '');
  const name = stream.name || tcUrl.slice(tcUrl.lastIndexOf('/') + 1);
  let url = `${tcUrl}/${name}${query}`;
  if (url.startsWith('?')) url = url.slice(1);
  return url;
}

function fmtVideo(v) {
  if (!v) return '-';
  return `${v.codec || ''} ${v.profile || ''} ${v.level || ''} ${v.width}x${v.height}`.trim() || '-';
}

function fmtAudio(a) {
  if (!a) return '-';
  // SRS 7 streams API reports the channel count as "channel" (singular);
  // keep "channels" as a fallback for older SRS versions. "stereo" is never
  // sent by SRS, so it must not be used to decide mono/stereo.
  const chans = a.channels !== undefined ? a.channels : a.channel;
  const ch = chans === 2 ? 'stereo' : chans === 1 ? 'mono' : (chans ? `${chans}ch` : '?');
  return `${a.codec || ''} ${a.sample_rate || ''} ${ch} ${a.profile || ''}`.trim() || '-';
}

// ── Overview (summaries) ──
function SrsOverview({handleError}) {
  const {t} = useTranslation();
  const [data, setData] = React.useState();
  const [kbps, setKbps] = React.useState();
  const prev = React.useRef();

  React.useEffect(() => {
    let cancelled = false;
    let timer;

    const refresh = () => {
      srsApi('/summaries').then((env) => {
        if (cancelled) return;
        const d = env.data;
        setData(d);

        // Compute network/srs kbps deltas between polls.
        if (prev.current) {
          const p = prev.current;
          const diffSys = d.system.net_sample_time - p.system.net_sample_time;
          const diffSrs = d.system.srs_sample_time - p.system.srs_sample_time;
          const k = {
            inSrs: diffSrs > 0 ? (d.system.srs_recv_bytes - p.system.srs_recv_bytes) * 8 / diffSrs : 0,
            outSrs: diffSrs > 0 ? (d.system.srs_send_bytes - p.system.srs_send_bytes) * 8 / diffSrs : 0,
            inSys: diffSys > 0 ? (d.system.net_recv_bytes - p.system.net_recv_bytes) * 8 / diffSys : 0,
            outSys: diffSys > 0 ? (d.system.net_send_bytes - p.system.net_send_bytes) * 8 / diffSys : 0,
            inInner: diffSys > 0 ? (d.system.net_recvi_bytes - p.system.net_recvi_bytes) * 8 / diffSys : 0,
            outInner: diffSys > 0 ? (d.system.net_sendi_bytes - p.system.net_sendi_bytes) * 8 / diffSys : 0,
          };
          setKbps(k);
        }
        prev.current = d;
        timer = setTimeout(refresh, 3000);
      }).catch((e) => {
        if (!cancelled) handleError(e);
      });
    };

    refresh();
    return () => { cancelled = true; if (timer) clearTimeout(timer); };
  }, [handleError]);

  if (!data) {
    return <Alert variant="info">{t('console.loading')}</Alert>;
  }

  const infoRow = (label, value) => (
    <tr>
      <td style={{color: 'var(--bs-secondary-color)'}}>{label}</td>
      <td>{value}</td>
    </tr>
  );

  return (
    <Row className="g-3">
      <Col xs={12} md={6} xl={3}>
        <Card>
          <Card.Header>SRS {data.self?.version}</Card.Header>
          <Table size="sm" striped hover className="mb-0">
            <tbody>
              {infoRow(t('console.uptime'), fmtUptime(data.self?.srs_uptime))}
              {infoRow(t('console.cpu'), fmtPercent(data.self?.cpu_percent))}
              {infoRow(t('console.mem'), srsMemDetail(data.self?.mem_percent, data.self?.mem_kbyte))}
              {infoRow(t('console.conn'), data.system?.conn_srs)}
              {infoRow(t('console.in'), kbps ? fmtBitrate(kbps.inSrs) : '-')}
              {infoRow(t('console.out'), kbps ? fmtBitrate(kbps.outSrs) : '-')}
            </tbody>
          </Table>
        </Card>
      </Col>
      <Col xs={12} md={6} xl={3}>
        <Card>
          <Card.Header>{t('console.osSystem')}</Card.Header>
          <Table size="sm" striped hover className="mb-0">
            <tbody>
              {infoRow(t('console.uptime'), fmtUptime(data.system?.uptime))}
              {infoRow(t('console.cpu'), fmtPercent(data.system?.cpu_percent * (data.system?.cpus_online || 1)))}
              {infoRow(t('console.mem'), osMemDetail(data.system?.mem_ram_percent, data.system?.mem_ram_kbyte))}
              {infoRow(t('console.load'), [
                `${t('console.load1m')} ${fmtFixed(data.system?.load_1m)}`,
                `${t('console.load5m')} ${fmtFixed(data.system?.load_5m)}`,
                `${t('console.load15m')} ${fmtFixed(data.system?.load_15m)}`,
              ].join(' / '))}
              {infoRow(t('console.cpus'), `${data.system?.cpus} (${data.system?.cpus_online} ${t('console.online')})`)}
            </tbody>
          </Table>
        </Card>
      </Col>
      <Col xs={12} md={6} xl={3}>
        <Card>
          <Card.Header>{t('console.ioLoad')}</Card.Header>
          <Table size="sm" striped hover className="mb-0">
            <tbody>
              {infoRow(t('console.inSys'), kbps ? fmtBitrate(kbps.inSys) : '-')}
              {infoRow(t('console.outSys'), kbps ? fmtBitrate(kbps.outSys) : '-')}
              {infoRow(t('console.inInner'), kbps ? fmtBitrate(kbps.inInner) : '-')}
              {infoRow(t('console.outInner'), kbps ? fmtBitrate(kbps.outInner) : '-')}
              {infoRow(t('console.connSys'), data.system?.conn_sys)}
              {infoRow(t('console.diskBusy'), fmtPercent(data.system?.disk_busy_percent))}
              {infoRow(t('console.diskRead'), data.system?.disk_read_KBps ? `${data.system.disk_read_KBps} KB/s` : '-')}
              {infoRow(t('console.diskWrite'), data.system?.disk_write_KBps ? `${data.system.disk_write_KBps} KB/s` : '-')}
            </tbody>
          </Table>
        </Card>
      </Col>
      <Col xs={12} md={6} xl={3}>
        <Card>
          <Card.Header>{t('console.others')}</Card.Header>
          <Table size="sm" striped hover className="mb-0">
            <tbody>
              {infoRow(t('console.pid'), data.self?.pid)}
              {infoRow(t('console.ppid'), data.self?.ppid)}
              {infoRow(t('console.ok'), data.ok ? <Badge bg="success">{t('console.yes')}</Badge> : <Badge bg="danger">{t('console.no')}</Badge>)}
              {infoRow(t('console.srsConn'), data.system?.conn_srs)}
              {infoRow(t('console.sysConn'), data.system?.conn_sys)}
            </tbody>
          </Table>
        </Card>
      </Col>
    </Row>
  );
}

// ── Vhosts ──
function SrsVhosts({handleError}) {
  const {t} = useTranslation();
  const [vhosts, setVhosts] = React.useState();

  React.useEffect(() => {
    let cancelled = false;
    let timer;

    const refresh = () => {
      srsApi('/vhosts/').then((d) => {
        if (cancelled) return;
        setVhosts(d.vhosts || []);
        timer = setTimeout(refresh, 3000);
      }).catch((e) => {
        if (!cancelled) handleError(e);
      });
    };

    refresh();
    return () => { cancelled = true; if (timer) clearTimeout(timer); };
  }, [handleError]);

  if (!vhosts) return <Alert variant="info">{t('console.loading')}</Alert>;

  return (
    <Table responsive size="sm" striped bordered hover>
      <thead>
        <tr>
          <th>ID</th>
          <th>{t('console.name')}</th>
          <th>{t('console.status')}</th>
          <th>{t('console.streams')}</th>
          <th>{t('console.clients')}</th>
          <th>{t('console.in')}</th>
          <th>{t('console.out')}</th>
          <th>HLS</th>
        </tr>
      </thead>
      <tbody>
        {vhosts.map(v => (
          <tr key={v.id}>
            <td><code>{v.id}</code></td>
            <td>{v.name}</td>
            <td>{v.enabled ? <Badge bg="success">{t('console.yes')}</Badge> : <Badge bg="secondary">{t('console.no')}</Badge>}</td>
            <td>{v.streams}</td>
            <td>{v.clients}</td>
            <td>{fmtSrsKbps(v.kbps?.recv_30s)}</td>
            <td>{fmtSrsKbps(v.kbps?.send_30s)}</td>
            <td>{v.hls?.enabled ? <Badge bg="success">{t('console.yes')}</Badge> : <Badge bg="secondary">{t('console.no')}</Badge>}</td>
          </tr>
        ))}
      </tbody>
    </Table>
  );
}

// ── Streams ──
function SrsStreams({handleError, initialFps, active}) {
  const {t} = useTranslation();
  const [streams, setStreams] = React.useState();
  const [clients, setClients] = React.useState([]);
  const [fps, setFps] = React.useState(initialFps || {});
  const [openId, setOpenId] = React.useState('');
  // Continuous stream time comes from the platform's lifecycle events, because SRS clients[].alive
  // restarts on every republish (a 1s reconnect would otherwise look like a brand new stream).
  const [uptimes, setUptimes] = React.useState({});
  // Ingest rates come from the platform (SRS counters sampled over a window), so a source that
  // sends fewer AAC frames than its own log claims is visible at the ingress boundary.
  const [ingests, setIngests] = React.useState({});
  // Ingest history is loaded per opened stream: the list view must not carry a chart for every
  // stream, and a past dip (source short at 21:58) is only diagnosable afterwards.
  const [ingestHist, setIngestHist] = React.useState({});
  const streamsRef = React.useRef([]);
  // Tracks the last time each stream's video_frames counter advanced. A publisher can stay
  // connected while producing no frames at all (paused encoder, stalled app), which looks
  // identical to "publishing" in the table unless we watch the counter.
  const frameRef = React.useRef({});

  React.useEffect(() => {
    if (!openId) return;
    const s = streamsRef.current.find((x) => x.id === openId);
    if (!s) return;
    axios.post('/terraform/v1/mgmt/streams/query', {app: s.app, stream: s.name},
      {headers: Token.loadBearerHeader()})
      .then((res) => {
        const points = res.data?.data?.ingestHistory || [];
        setIngestHist((prev) => ({...prev, [openId]: points}));
      })
      .catch(() => {});
  }, [openId]);

  // A compact trend: enough to see a dip and when it happened, without another chart library.
  const renderIngestHistory = (points) => {
    if (!points || points.length < 2) return null;
    const values = points.map((p) => Number(p.audioPerSec || 0));
    const max = Math.max(...values, 1);
    const min = Math.min(...values);
    const width = 240;
    const height = 28;
    const poly = values.map((v, i) => `${(i / (values.length - 1)) * width},${height - (v / max) * height}`).join(' ');
    const worst = points.reduce((a, b) => (b.audioPerSec < a.audioPerSec ? b : a));
    return <div className="mt-1">
      <div className="text-muted small">{t('console.ingestHistory')}</div>
      <div className="d-flex align-items-center gap-2">
        <svg width={width} height={height} role="img" aria-label="ingest audio trend">
          <polyline points={poly} fill="none" stroke="currentColor" strokeWidth="1" />
        </svg>
        <span className="small text-muted">
          {t('console.ingestHistoryRange', {
            min: min.toFixed(1), max: max.toFixed(1),
            at: new Date(worst.time).toLocaleTimeString(),
          })}
        </span>
      </div>
    </div>;
  };

  React.useEffect(() => {
    let cancelled = false;
    let timer;
    let vhosts = [];

    const refresh = () => {
      // First fetch vhosts to join owner names, then streams.
      srsApi('/vhosts/').then((vd) => {
        vhosts = vd.vhosts || [];
        return srsApi('/streams/');
      }).then((sd) => srsApi('/clients/').then((cd) => ({sd, cd}))
        .catch(() => ({sd, cd: {clients: []}}))
      ).then(({sd, cd}) => {
        if (cancelled) return;
        const ownerOf = (vhostId) => {
          const v = vhosts.find(x => x.id === vhostId);
          return v ? v.name : vhostId;
        };
        const mapped = (sd.streams || []).map(s => ({...s, ownerName: ownerOf(s.vhost)}));
        streamsRef.current = mapped;
        setStreams(mapped);
        setClients(cd.clients || []);

        axios.post('/terraform/v1/mgmt/streams/query', {}, {headers: Token.loadBearerHeader()})
          .then((res) => {
            if (cancelled) return;
            const map = {};
            (res.data?.data?.uptime || []).forEach((u) => { map[u.stream] = u; });
            setUptimes(map);
            const ing = {};
            (res.data?.data?.ingest || []).forEach((i) => { ing[i.stream] = i; });
            setIngests(ing);
          })
          // Uptime is an enhancement: a failure must not break the stream table.
          .catch(() => {});

        const now = Date.now();
        const seen = new Set();
        mapped.forEach(s => {
          seen.add(s.id);
          const frames = Number(s.video_frames || 0);
          const bytes = Number(s.recv_bytes || 0);
          const prev = frameRef.current[s.id];
          if (!prev || !s.publish?.active) {
            frameRef.current[s.id] = {frames, bytes, since: now, bytesSince: now};
            return;
          }
          // Keep the timestamp of the last advance; a frozen counter means that quantity stalled.
          frameRef.current[s.id] = {
            frames,
            bytes,
            since: frames > prev.frames ? now : prev.since,
            bytesSince: bytes > prev.bytes ? now : prev.bytesSince,
          };
        });
        Object.keys(frameRef.current).forEach(id => { if (!seen.has(id)) delete frameRef.current[id]; });

        timer = setTimeout(refresh, 3000);
      }).catch((e) => {
        if (!cancelled) handleError(e);
      });
    };

    refresh();

    return () => { cancelled = true; if (timer) clearTimeout(timer); };
  }, [handleError]);

  const kickoff = React.useCallback((cid) => {
    axios.delete(`/api/v1/clients/${cid}`, {
      headers: Token.loadBearerHeader(),
    }).then(() => {
      // The next poll will refresh the list.
    }).catch(handleError);
  }, [handleError]);

  // Sample the fps of each publishing stream via the platform, throttled to once per
  // 10s, so the potentially abnormal streams (variable frame rate) are marked. Each
  // sample opens a real RTMP player (ffprobe) on the server, which the server caches
  // and serializes; here we also pause probing entirely while the streams tab is not
  // active or the page is hidden, so the probe never runs in the background.
  const fpsCacheRef = React.useRef({});
  React.useEffect(() => {
    if (!active) return undefined;
    let cancelled = false;
    const timer = setInterval(() => {
      if (document.visibilityState !== 'visible') return;
      const now = Date.now();
      (streamsRef.current || []).filter(s => s.publish?.active).forEach(s => {
        const cachedAt = fpsCacheRef.current[s.id] || 0;
        if (now - cachedAt < 10000) return;
        fpsCacheRef.current[s.id] = now;
        axios.post('/terraform/v1/mgmt/streams/fps', {
          app: s.app, stream: s.name,
        }, {
          headers: Token.loadBearerHeader(),
        }).then(res => {
          if (cancelled) return;
          setFps(prev => ({...prev, [s.id]: mergeFPSProbe(prev[s.id], res.data.data)}));
        }).catch((e) => {
          // A request-level failure is also a probe failure; record it with its reason instead
          // of silently keeping the previous value.
          if (cancelled) return;
          setFps(prev => ({...prev, [s.id]: mergeFPSProbe(prev[s.id], {
            available: false, reason: 'request', error: e?.message || String(e),
          })}));
        });
      });
    }, 3000);
    return () => { cancelled = true; clearInterval(timer); };
  }, [handleError, active]);

  const abnormalCount = Object.values(fps).filter(f => f?.variable ?? f?.abnormal).length;
  const stalledCount = (streams || []).filter(s => {
    const {noVideo, noData} = stallOf(s);
    return noVideo >= 30 || noData >= 10;
  }).length;

  // Stall state per stream. "noVideo" means data is still arriving but no video frame has been
  // seen for a while (audio-only or a broken video track); "noData" means nothing arrives at all
  // (SRS will unpublish it shortly). Both are 0 while healthy.
  // Declared as a function so the derived counts above can use it without a TDZ error.
  function stallOf(s) {
    const e = frameRef.current[s.id];
    if (!s.publish?.active || !e) return {noVideo: 0, noData: 0};
    const now = Date.now();
    const noVideo = Math.floor((now - e.since) / 1000);
    const noData = Math.floor((now - e.bytesSince) / 1000);
    return {noVideo: noData < 5 ? noVideo : 0, noData};
  }
  const publisherOf = (s) => (clients || []).find(x => x.id === s.publish?.cid);
  const consumersOf = (s) => (clients || []).filter(x => !x.publish && x.stream === s.id);
  const maskUrl = (u) => String(u || '').replace(/([?&]secret=)[^&]*/i, '$1***');

  // Probe failures are reported with a machine reason; map it to copy that says what happened.
  const probeReasonText = (probeError) => ({
    timeout: t('console.fpsProbeTimeout'),
    'no-frames': t('console.fpsProbeNoFrames'),
    failed: t('console.fpsProbeFailedReason'),
    request: t('console.fpsProbeRequest'),
  }[probeError?.reason] || t('console.fpsProbeFailedReason'));

  const preview = React.useCallback((s) => {
    const schema = window.location.protocol.replace(':', '');
    const port = window.location.port || (schema === 'https' ? '443' : '80');
    const query = `schema=${schema}&port=${port}&vhost=${encodeURIComponent(s.ownerName)}&app=${encodeURIComponent(s.app)}&stream=${encodeURIComponent(s.name)}.flv&server=${window.location.hostname}&autostart=true`;
    window.open(`/players/srs_player.html?${query}`, '_blank');
  }, []);

  if (!streams) return <Alert variant="info">{t('console.loading')}</Alert>;

  return (
    <>
      {streams.length === 0 && <Alert variant="info">{t('console.noStreams')}</Alert>}
      {stalledCount > 0 && (
        <Alert variant="warning">{t('console.stalledAlert', {count: stalledCount})}</Alert>
      )}
      {abnormalCount > 0 && (
        <Alert variant="warning">
          {t('console.fpsAbnormalAlert', {count: abnormalCount})}
        </Alert>
      )}
      <Table responsive size="sm" striped bordered hover>
        <thead>
          <tr>
            <th>ID</th>
            <th>{t('console.name')}</th>
            <th>URL</th>
            <th>{t('console.vhosts')}</th>
            <th>{t('console.status')}</th>
            <th>{t('console.clients')}</th>
            <th>{t('console.in')}</th>
            <th>{t('console.out')}</th>
            <th>{t('console.video')}</th>
            <th>{t('console.audio')}</th>
            <th>{t('console.fps')}</th>
            <th>{t('console.manage')}</th>
          </tr>
        </thead>
        <tbody>
          {streams.map(s => {
            const fpsInfo = fps[s.id];
            const streamName = String(s.name || '');
            const fpsValue = fmtFixed(fpsInfo?.fps);
            const jitterValue = fmtFixed(fpsInfo?.jitterMs);
            const baselineValue = fmtFixed(fpsInfo?.baselineFps);
            const measuredInterval = fmtFPSInterval(fpsInfo?.fps);
            const intervalRange = fmtFPSIntervalRange(fpsInfo?.baselineFps);
            const updatedAt = fmtClock(fpsInfo?.updatedAt);
            const fpsTitle = t('console.fpsTooltip', {
              fps: fpsValue, baseline: baselineValue, measuredInterval, interval: intervalRange, jitter: jitterValue, updatedAt,
            });
            const fpsVariable = fpsInfo?.variable ?? fpsInfo?.abnormal;
            return (
            <>
            <tr key={s.id} className={fpsVariable ? 'table-warning' : ''}>
              <td><code>{s.id}</code></td>
              <td>{streamName.length > 15 ? `${streamName.slice(0, 15)}…` : streamName}</td>
              <td style={{wordBreak: 'break-all'}}><code>{buildStreamUrl(s.ownerName, s)}</code></td>
              <td>{s.ownerName}</td>
              <td>
                {(() => {
                  if (!s.publish?.active) return <Badge bg="secondary">{t('console.no')}</Badge>;
                  const {noVideo, noData} = stallOf(s);
                  if (noData >= 10) {
                    return <Badge bg="danger" title={t('console.noDataHint')}>{t('console.noDataFor', {count: noData})}</Badge>;
                  }
                  if (noVideo >= 30) {
                    return <Badge bg="warning" text="dark" title={t('console.noFrameHint')}>{t('console.noFrameFor', {count: noVideo})}</Badge>;
                  }
                  return <Badge bg="success">{t('console.publishing')}</Badge>;
                })()}
              </td>
              <td>{s.clients}</td>
              <td>{fmtSrsKbps(s.kbps?.recv_30s)}</td>
              <td>{fmtSrsKbps(s.kbps?.send_30s)}</td>
              <td style={{fontSize: '0.8em'}}>{fmtVideo(s.video)}</td>
              <td style={{fontSize: '0.8em'}}>{fmtAudio(s.audio)}</td>
              <td>
                {fpsInfo?.probeError ? (
                  <span title={`${probeReasonText(fpsInfo.probeError)}${fpsInfo.probeError.error ? ` — ${fpsInfo.probeError.error}` : ''}`}>
                    {fpsValue !== '-' && (
                      <span className="text-muted me-1">{fpsValue} fps（{t('console.fpsProbeStale')}）</span>
                    )}
                    <Badge bg="warning" text="dark">{t('console.fpsProbeFailed')}</Badge>
                    <span className="text-muted ms-1">{probeReasonText(fpsInfo.probeError)}</span>
                  </span>
                ) : fpsInfo ? (
                  fpsValue !== '-' ? (
                    <span title={fpsTitle}>
                      {fpsValue} fps
                      {fpsVariable && (
                        <Badge bg="warning" text="dark" className="ms-1">
                          {t('console.fpsAbnormal')}
                        </Badge>
                      )}
                    </span>
                  ) : (
                    '-'
                  )
                ) : '-'}
              </td>
              <td>
                <Button size="sm" variant="outline-secondary" className="me-1"
                  onClick={() => setOpenId(openId === s.id ? '' : s.id)}>{t('console.detail')}</Button>
                <Button size="sm" variant="outline-primary" className="me-1" onClick={() => preview(s)}>{t('console.preview')}</Button>
                <Button size="sm" variant="outline-danger" onClick={() => kickoff(s.publish?.cid)}>{t('console.kickoff')}</Button>
              </td>
            </tr>
            {openId === s.id && (() => {
              const pub = publisherOf(s);
              const consumers = consumersOf(s);
              return (
                <tr>
                  <td colSpan={12} className="small">
                    <div className="d-flex flex-wrap gap-3 mb-2">
                      <span>{t('console.publisher')}: <b>{pub ? `${pub.ip} / ${pub.id}` : (s.publish?.cid || '—')}</b></span>
                      <span title={t('console.publishForHint')}>{t('console.publishFor')}: {pub ? fmtSec(pub.alive) : '—'}</span>
                      {(() => {
                        const up = uptimes[`${s.app}/${s.name}`];
                        if (!up?.continuousSince) return null;
                        const sec = Math.max(0, (Date.now() - Date.parse(up.continuousSince)) / 1000);
                        return (
                          <span title={t('console.streamForHint')}>
                            {t('console.streamFor')}: {fmtSec(sec)}
                            {up.reconnects > 0 && `（${t('console.reconnectTimes', {count: up.reconnects})}）`}
                          </span>
                        );
                      })()}
                      {(() => {
                        const ing = ingests[`${s.app}/${s.name}`];
                        if (!ing || (!ing.audioPerSec && !ing.videoPerSec)) return null;
                        const low = ing.expectedAudioPerSec > 0 && ing.audioRatio > 0 && ing.audioRatio < 0.95;
                        return (
                          <span className={low ? 'text-warning' : ''}>
                            {t('console.ingestAudio', {
                              rate: Number(ing.audioPerSec || 0).toFixed(1),
                              expected: Number(ing.expectedAudioPerSec || 0).toFixed(1),
                              pct: Math.round((ing.audioRatio || 0) * 100),
                            })}
                            {' · '}
                            {t('console.ingestVideo', {rate: Number(ing.videoPerSec || 0).toFixed(1)})}
                            {' · '}
                            {t('console.ingestKbps', {kbps: Math.round(ing.recvKbps || 0)})}
                            {low && ' ⚠'}
                          </span>
                        );
                      })()}
                      <span>{t('console.totalFrames')}: {s.frames ?? 0}（V {s.video_frames ?? 0} / A {s.audio_frames ?? 0}）</span>
                      <span>{t('console.traffic')}: ↓ {fmtBytes(s.recv_bytes)} / ↑ {fmtBytes(s.send_bytes)}</span>
                      {stallOf(s).noVideo >= 30 && <span className="text-warning">{t('console.noFrameFor', {count: stallOf(s).noVideo})}</span>}
                      {stallOf(s).noData >= 10 && <span className="text-danger">{t('console.noDataFor', {count: stallOf(s).noData})}</span>}
                    </div>
                    {renderIngestHistory(ingestHist[s.id])}
                    <div className="text-muted mb-2" style={{wordBreak: 'break-all'}}>{t('console.sourceUrl')}: <code>{maskUrl(s.tcUrl)}</code></div>
                    <div className="text-muted mb-1">{t('console.consumers')}（{consumers.length}）</div>
                    {consumers.length === 0
                      ? <div className="text-muted">{t('console.noConsumers')}</div>
                      : <table className="w-100">
                          <tbody>
                            {consumers.map((cu) => (
                              <tr key={cu.id}>
                                <td className="text-nowrap">{cu.type}</td>
                                <td className="text-nowrap">{cu.ip}</td>
                                <td className="text-nowrap">{fmtSec(cu.alive)}</td>
                                <td className="text-nowrap text-end">{fmtSrsKbps(cu.kbps?.send_30s)}</td>
                                <td className="text-truncate text-muted" style={{maxWidth: 280}}>{cu.pageUrl || '—'}</td>
                              </tr>
                            ))}
                          </tbody>
                        </table>}
                  </td>
                </tr>
              );
            })()}
            </>
            );
          })}
        </tbody>
      </Table>
    </>
  );
}

// ── Redis / API ──

// Given the previous absolute Redis counters and the current snapshot, compute the
// per-second rates over the wall-clock span since the last poll. All counters in
// INFO are cumulative, so the console derives rates from the deltas.
export function calcRedisRates(prev, snap, dtMs) {
  if (!prev || !snap || !(dtMs > 0)) {
    return {cmdRate: 0, inRate: 0, outRate: 0, hitRate: 0, hitCount: 0, missCount: 0};
  }
  const dt = dtMs / 1000;
  const cmd = Math.max(0, snap.total_commands_processed - prev.total_commands_processed);
  const inB = Math.max(0, snap.total_net_input_bytes - prev.total_net_input_bytes);
  const outB = Math.max(0, snap.total_net_output_bytes - prev.total_net_output_bytes);
  const hits = Math.max(0, snap.keyspace_hits - prev.keyspace_hits);
  const misses = Math.max(0, snap.keyspace_misses - prev.keyspace_misses);
  const total = hits + misses;
  return {
    cmdRate: cmd / dt,
    inRate: inB * 8 / dt,
    outRate: outB * 8 / dt,
    hitRate: total > 0 ? hits / total * 100 : 0,
    hitCount: hits,
    missCount: misses,
  };
}

const redisSeriesWindow = 240; // ~12 minutes at a 3s poll

function RedisLineChart({data, points}) {
  const fmtTick = (v) => {
    if (v === null || v === undefined || Number.isNaN(v)) return '';
    return Math.abs(v) >= 1000 ? `${Math.round(v / 1000)}k` : (Number.isInteger(v) ? v : v.toFixed(1));
  };
  return (
    <ResponsiveContainer width="100%" height={120}>
      <LineChart data={data} margin={{top: 4, right: 4, bottom: 0, left: -8}}>
        <CartesianGrid strokeDasharray="3 3" stroke="rgba(148,163,184,0.15)" />
        <XAxis dataKey="t" type="number" domain={['dataMin', 'dataMax']}
          tickFormatter={(t) => moment(t).format('HH:mm')}
          tick={{fontSize: 10, fill: '#94a3b8'}} minTickGap={40} />
        <YAxis tick={{fontSize: 10, fill: '#94a3b8'}} tickFormatter={fmtTick} />
        <Tooltip labelFormatter={(t) => moment(t).format('HH:mm:ss')}
          contentStyle={{fontSize: 12, background: '#1e293b', border: '1px solid #334155', borderRadius: 6}} />
        <Legend wrapperStyle={{fontSize: 11}} />
        {points.map(p => (
          <Line key={p.key} type="monotone" dataKey={p.key} name={p.name} stroke={p.color}
            dot={false} strokeWidth={1.5} isAnimationActive={false} />
        ))}
      </LineChart>
    </ResponsiveContainer>
  );
}

function SrsRedisMetrics({active}) {
  const {t} = useTranslation();
  const [snap, setSnap] = React.useState();
  const [rates, setRates] = React.useState();
  const [routes, setRoutes] = React.useState([]);
  const [series, setSeries] = React.useState([]);
  const [down, setDown] = React.useState(false);
  const prevRef = React.useRef();
  const fmtInt = (v) => {
    const x = finiteNumber(v);
    return x === null ? '-' : Math.round(x).toLocaleString();
  };

  React.useEffect(() => {
    if (!active) return undefined;
    let cancelled = false;

    const refresh = () => {
      if (document.visibilityState !== 'visible') return;
      const now = Date.now();
      axios.get('/terraform/v1/mgmt/redis/info', {
        headers: Token.loadBearerHeader(),
      }).then((r) => {
        if (cancelled) return;
        const s = r.data && r.data.data;
        if (!s) return;
        const p = prevRef.current;
        const dt = p ? now - p.at : 0;
        const rt = calcRedisRates(p, s, dt);
        prevRef.current = {
          at: now,
          total_commands_processed: s.total_commands_processed,
          total_net_input_bytes: s.total_net_input_bytes,
          total_net_output_bytes: s.total_net_output_bytes,
          keyspace_hits: s.keyspace_hits,
          keyspace_misses: s.keyspace_misses,
        };
        setSnap(s);
        setRates(rt);
        setDown(false);
        setSeries(cur => {
          const next = [...cur, {
            t: now,
            ops: s.instantaneous_ops_per_sec,
            cmdRate: rt.cmdRate,
            memMB: s.used_memory / 1048576,
            rssMB: s.used_memory_rss / 1048576,
            hitRate: rt.hitRate,
            clients: s.connected_clients,
          }];
          return next.length > redisSeriesWindow ? next.slice(next.length - redisSeriesWindow) : next;
        });
      }).catch(() => {
        if (!cancelled) setDown(true);
      });

      axios.get('/terraform/v1/mgmt/http/metrics', {
        headers: Token.loadBearerHeader(),
      }).then((r) => {
        if (cancelled) return;
        setRoutes((r.data && r.data.data && r.data.data.routes) || []);
      }).catch(() => {
        // Keep the previous endpoint list; the platform may be transiently busy.
      });
    };

    refresh();
    const timer = setInterval(refresh, 3000);
    return () => { cancelled = true; clearInterval(timer); };
  }, [active]);

  const line = (v) => (
    <span style={{whiteSpace: 'nowrap'}}>{v}</span>
  );
  const infoRow = (label, value, cls) => (
    <tr>
      <td style={{color: 'var(--bs-secondary-color)'}}>{label}</td>
      <td className={cls || ''}>{value}</td>
    </tr>
  );

  const hitRate = rates ? rates.hitRate : (snap && snap.keyspace_hits + snap.keyspace_misses > 0
    ? snap.keyspace_hits / (snap.keyspace_hits + snap.keyspace_misses) * 100 : 0);

  return (
    <>
      {down && !snap && <Alert variant="danger">{t('console.redisDown')}</Alert>}
      {!down && !snap && <Alert variant="info">{t('console.loading')}</Alert>}

      {snap && (
        <Row className="g-3 mb-3">
          <Col xs={12} md={6} xl={4}>
            <Card>
              <Card.Header>{t('console.redisServerCard')}</Card.Header>
              <Table size="sm" striped hover className="mb-0">
                <tbody>
                  {infoRow(t('console.redisVersion'), snap.server_name === 'valkey'
                    ? `Valkey ${snap.server_version}` : snap.server_version || snap.redis_version)}
                  {infoRow(t('console.redisRole'), snap.role)}
                  {infoRow(t('console.redisUptime'), fmtUptime(snap.uptime_sec))}
                  {infoRow(t('console.redisKeys'), fmtInt(snap.db0_keys))}
                  {infoRow(t('console.redisExpires'), fmtInt(snap.db0_expires))}
                  {infoRow(t('console.redisPersistence'),
                    `${snap.rdb_last_bgsave_status || '-'}${snap.aof_enabled ? ' / AOF' : ''} (${t('console.redisChanges')} ${fmtInt(snap.rdb_changes_since_last_save)})`)}
                </tbody>
              </Table>
            </Card>
          </Col>
          <Col xs={12} md={6} xl={4}>
            <Card>
              <Card.Header>{t('console.redisMemCard')}</Card.Header>
              <Table size="sm" striped hover className="mb-0">
                <tbody>
                  {infoRow(t('console.redisMemUsed'), fmtBytes(snap.used_memory))}
                  {infoRow(t('console.redisMemPeak'), fmtBytes(snap.used_memory_peak))}
                  {infoRow(t('console.redisMemRss'), fmtBytes(snap.used_memory_rss))}
                  {infoRow(t('console.redisFragRatio'), fmtFixed(snap.mem_fragmentation_ratio, 2))}
                  {infoRow(t('console.redisPolicy'), `${snap.maxmemory_policy || '-'} (${fmtBytes(snap.maxmemory)})`)}
                  {infoRow(t('console.redisEvicted'), fmtInt(snap.evicted_keys))}
                </tbody>
              </Table>
            </Card>
          </Col>
          <Col xs={12} md={6} xl={4}>
            <Card>
              <Card.Header>{t('console.redisTrafficCard')}</Card.Header>
              <Table size="sm" striped hover className="mb-0">
                <tbody>
                  {infoRow(t('console.redisOps'), line(`${fmtInt(snap.instantaneous_ops_per_sec)} ops/s`))}
                  {infoRow(t('console.redisCmdRate'), rates ? line(`${fmtFixed(rates.cmdRate, 1)} cmd/s`) : '-')}
                  {infoRow(t('console.redisNet'), rates
                    ? line(`${fmtBitrate(rates.inRate)} ↓ / ${fmtBitrate(rates.outRate)} ↑`) : '-')}
                  {infoRow(t('console.redisHitRate'), line(`${fmtFixed(hitRate, 1)}%`))}
                  {infoRow(t('console.redisClients'), line(`${fmtInt(snap.connected_clients)} / ${t('console.redisBlocked')} ${fmtInt(snap.blocked_clients)}`))}
                  {infoRow(t('console.redisRejected'), fmtInt(snap.rejected_connections))}
                </tbody>
              </Table>
            </Card>
          </Col>
        </Row>
      )}

      {series.length > 1 && (
        <Row className="g-3 mb-3">
          <Col xs={12} md={6} xl={3}>
            <Card>
              <Card.Header>{t('console.redisChartOps')}</Card.Header>
              <Card.Body>
                <RedisLineChart data={series}
                  points={[{key: 'ops', name: t('console.redisOps'), color: '#22d3ee'}]} />
              </Card.Body>
            </Card>
          </Col>
          <Col xs={12} md={6} xl={3}>
            <Card>
              <Card.Header>{t('console.redisChartMem')}</Card.Header>
              <Card.Body>
                <RedisLineChart data={series}
                  points={[
                    {key: 'memMB', name: t('console.redisMemUsed'), color: '#f472b6'},
                    {key: 'rssMB', name: t('console.redisMemRss'), color: '#c084fc'},
                  ]} />
              </Card.Body>
            </Card>
          </Col>
          <Col xs={12} md={6} xl={3}>
            <Card>
              <Card.Header>{t('console.redisChartHit')}</Card.Header>
              <Card.Body>
                <RedisLineChart data={series}
                  points={[{key: 'hitRate', name: t('console.redisHitRate'), color: '#4ade80'}]} />
              </Card.Body>
            </Card>
          </Col>
          <Col xs={12} md={6} xl={3}>
            <Card>
              <Card.Header>{t('console.redisChartClients')}</Card.Header>
              <Card.Body>
                <RedisLineChart data={series}
                  points={[{key: 'clients', name: t('console.redisClients'), color: '#fbbf24'}]} />
              </Card.Body>
            </Card>
          </Col>
        </Row>
      )}

      <Card className="mb-3">
        <Card.Header>{t('console.apiTitle')}</Card.Header>
        <Card.Body>
          {routes.length === 0 ? (
            <div className="text-dim">{t('console.apiEmpty')}</div>
          ) : (
            <div className="diag-table-wrap">
              <Table responsive size="sm" striped bordered hover className="mb-0">
                <thead>
                  <tr>
                    <th>{t('console.apiMethod')}</th>
                    <th>{t('console.apiRoute')}</th>
                    <th className="text-end">{t('console.apiCount')}</th>
                    <th className="text-end">{t('console.apiRps')}</th>
                    <th className="text-end">{t('console.apiAvgMs')}</th>
                    <th className="text-end">{t('console.apiMaxMs')}</th>
                    <th className="text-end">{t('console.apiP95Ms')}</th>
                    <th className="text-end">{t('console.api5xx')}</th>
                    <th className="text-end">{t('console.apiSlow')}</th>
                  </tr>
                </thead>
                <tbody>
                  {routes.slice(0, 120).map((r) => (
                    <tr key={r.method + ' ' + r.route}>
                      <td><code>{r.method}</code></td>
                      <td style={{wordBreak: 'break-all'}}><code>{r.route}</code></td>
                      <td className="text-end">{fmtInt(r.count)}</td>
                      <td className="text-end">{fmtFixed(r.rate_per_sec, 1)}</td>
                      <td className="text-end">{fmtFixed(r.avg_ms, 1)}</td>
                      <td className="text-end">{fmtFixed(r.max_ms, 1)}</td>
                      <td className="text-end">{fmtFixed(r.p95_ms, 1)}</td>
                      <td className="text-end">{r.error_count > 0
                        ? <Badge bg="danger">{r.error_count}</Badge> : 0}</td>
                      <td className="text-end">{r.slow_count > 0
                        ? <Badge bg="warning" text="dark">{r.slow_count}</Badge> : 0}</td>
                    </tr>
                  ))}
                </tbody>
              </Table>
            </div>
          )}
        </Card.Body>
      </Card>
    </>
  );
}

// ── Clients ──
function SrsClients({handleError}) {
  const {t} = useTranslation();
  const [clients, setClients] = React.useState();

  React.useEffect(() => {
    let cancelled = false;
    let timer;

    const refresh = () => {
      srsApi('/clients/').then((d) => {
        if (cancelled) return;
        setClients(d.clients || []);
        timer = setTimeout(refresh, 3000);
      }).catch((e) => {
        if (!cancelled) handleError(e);
      });
    };

    refresh();
    return () => { cancelled = true; if (timer) clearTimeout(timer); };
  }, [handleError]);

  const kickoff = React.useCallback((cid) => {
    axios.delete(`/api/v1/clients/${cid}`, {
      headers: Token.loadBearerHeader(),
    }).then(() => {}).catch(handleError);
  }, [handleError]);

  if (!clients) return <Alert variant="info">{t('console.loading')}</Alert>;

  return (
    <>
      {clients.length === 0 && <Alert variant="info">{t('console.noClients')}</Alert>}
      <Table responsive size="sm" striped bordered hover>
        <thead>
          <tr>
            <th>ID</th>
            <th>IP</th>
            <th>{t('console.vhosts')}</th>
            <th>{t('console.streams')}</th>
            <th>{t('console.type')}</th>
            <th>{t('console.duration')}</th>
            <th>URL</th>
            <th>{t('console.category')}</th>
            <th>{t('console.manage')}</th>
          </tr>
        </thead>
        <tbody>
          {clients.map(c => (
            <tr key={c.id}>
              <td><code>{c.id}</code></td>
              <td>{c.ip}</td>
              <td>{c.vhost}</td>
              <td>{c.stream}</td>
              <td>{c.publish ? <Badge bg="danger">{t('console.publish')}</Badge> : <Badge bg="info">{t('console.play')}</Badge>}</td>
              <td>{fmtSec(c.alive)}</td>
              <td style={{wordBreak: 'break-all'}}><code>{buildStreamUrl(c.vhost, c)}</code></td>
              <td>{c.type}</td>
              <td>
                <Button size="sm" variant="outline-danger" onClick={() => kickoff(c.id)}>{t('console.kickoff')}</Button>
              </td>
            </tr>
          ))}
        </tbody>
      </Table>
    </>
  );
}

// ── Configs ──
function SrsConfigs({handleError}) {
  const {t} = useTranslation();
  const [cfg, setCfg] = React.useState();

  React.useEffect(() => {
    srsApi('/raw', {rpc: 'raw'}).then((d) => {
      setCfg(d.http_api);
    }).catch(handleError);
  }, [handleError]);

  if (!cfg) return <Alert variant="info">{t('console.loading')}</Alert>;

  const rows = [
    {key: 'http_api.enabled', value: cfg.enabled, desc: t('console.cfgEnabled')},
    {key: 'http_api.listen', value: cfg.listen, desc: t('console.cfgListen')},
    {key: 'http_api.crossdomain', value: cfg.crossdomain, desc: t('console.cfgCrossdomain')},
    {key: 'http_api.raw_api.enabled', value: cfg.raw_api?.enabled, desc: t('console.cfgRawEnabled')},
    {key: 'http_api.raw_api.allow_reload', value: cfg.raw_api?.allow_reload, desc: t('console.cfgRawReload')},
    {key: 'http_api.raw_api.allow_query', value: cfg.raw_api?.allow_query, desc: t('console.cfgRawQuery')},
    {key: 'http_api.raw_api.allow_update', value: cfg.raw_api?.allow_update, desc: t('console.cfgRawUpdate')},
  ];

  return (
    <>
      <Alert variant="warning">
        {t('console.rawApiRemoved')} <a href="https://github.com/ossrs/srs/issues/2653" target="_blank" rel="noreferrer">#2653</a>
      </Alert>
      <Table responsive size="sm" striped bordered hover>
        <thead>
          <tr>
            <th>{t('console.key')}</th>
            <th>{t('console.value')}</th>
            <th>{t('console.desc')}</th>
            <th>{t('console.opt')}</th>
          </tr>
        </thead>
        <tbody>
          {rows.map(r => (
            <tr key={r.key}>
              <td><code>{r.key}</code></td>
              <td>{typeof r.value === 'boolean' ? (r.value ? <Badge bg="success">{t('console.yes')}</Badge> : <Badge bg="secondary">{t('console.no')}</Badge>) : String(r.value)}</td>
              <td style={{color: 'var(--bs-secondary-color)'}}>{r.desc}</td>
              <td><Badge bg="secondary">{t('console.readonly')}</Badge></td>
            </tr>
          ))}
        </tbody>
      </Table>
    </>
  );
}

export {SrsStreams, fmtBitrate, fmtBytes, fmtClock, fmtFixed, fmtFPSInterval, fmtFPSIntervalRange, fmtPercent, fmtSec, mergeFPSProbe};

// Multi-platform forward control: the compact status of every target with a per-target
// enable/disable and the global switch, instead of digging through scenario cards.
function SrsForwards({handleError}) {
  const {t} = useTranslation();
  const [list, setList] = React.useState([]);
  const [master, setMaster] = React.useState(true);
  const [expanded, setExpanded] = React.useState(String());

  const refresh = React.useCallback(() => {
    axios.post('/terraform/v1/ffmpeg/forward/streams', {}, {headers: Token.loadBearerHeader()})
      .then(res => setList(res.data.data || [])).catch(handleError);
    axios.post('/terraform/v1/ffmpeg/forward/enabled', {action: 'query'}, {headers: Token.loadBearerHeader()})
      .then(res => setMaster(res.data.data?.enabled !== false)).catch(handleError);
  }, [handleError]);
  React.useEffect(() => { refresh(); const tm = setInterval(refresh, 5000); return () => clearInterval(tm); }, [refresh]);

  const name = (e) => e.custom ? (e.label || t('plat.com.custom')) : (e.platform || '');
  const toggleMaster = (enabled) => {
    axios.post('/terraform/v1/ffmpeg/forward/enabled', {action: 'update', enabled}, {headers: Token.loadBearerHeader()})
      .then(refresh).catch(handleError);
  };
  const toggleTarget = (e) => {
    axios.post('/terraform/v1/ffmpeg/forward/secret', {action: 'toggle', platform: e.platform, enabled: !e.enabled}, {headers: Token.loadBearerHeader()})
      .then(refresh).catch(handleError);
  };
  const endTarget = (e) => {
    axios.post('/terraform/v1/ffmpeg/forward/secret', {action: e.ended ? 'cancel-end' : 'end', platform: e.platform}, {headers: Token.loadBearerHeader()})
      .then(refresh).catch(handleError);
  };

  return (<>
    <div className="d-flex align-items-center mb-3">
      <Badge bg={master ? 'success' : 'danger'} className="me-2">{t('forward.master')}: {master ? t('forward.statusOn') : t('forward.statusOff')}</Badge>
      <Button size="sm" variant={master ? 'outline-danger' : 'outline-success'} onClick={() => toggleMaster(!master)}>
        {master ? t('forward.stopAll') : t('forward.startAll')}
      </Button>
    </div>
    <Table size="sm" striped hover className="mb-0">
      <thead><tr>
        <th>{t('console.fwPlatform')}</th><th>{t('console.fwStatus')}</th><th>{t('console.fwEnabled')}</th>
        <th>{t('console.fwFps')}</th><th className="text-end"></th>
      </tr></thead>
      <tbody>
        {list.length === 0 ? <tr><td colSpan="5" className="text-muted">{t('forward.statusNone')}</td></tr> : list.map((e, i) => (
          <React.Fragment key={i}>
            <tr>
              <td>{name(e)}{(e.label || '').startsWith('TEST ') && <Badge bg="warning" text="dark" className="ms-1">{t('console.fwTest')}</Badge>}</td>
              <td>
                <Badge bg={e.status === 'running' ? 'success' : 'secondary'}>{e.status || '-'}</Badge>
                {e.programScreen === 'ending'
                  ? <Badge bg="warning" text="dark" className="ms-1"
                      title={t('console.fwEndCountdownHint')}>
                      {e.endSecondsLeft
                        ? t('console.fwEndCountdown', {sec: e.endSecondsLeft})
                        : t('console.fwScreenEnding')}
                    </Badge>
                  : (e.programScreen === 'source-lost'
                    ? <Badge bg="dark" className="ms-1">{t('console.fwScreenSourceLost')}</Badge>
                    : (e.fallback && <Badge bg="dark" className="ms-1">{t('forward.fallback')}</Badge>))}
                {e.ended && <Badge bg="warning" text="dark" className="ms-1">{t('console.fwEnded')}</Badge>}
              </td>
              <td><Badge bg={e.enabled ? 'success' : 'secondary'} pill>{e.enabled ? t('console.fwOn') : t('console.fwOff')}</Badge></td>
              <td>{e.metrics && e.metrics.avgFps ? e.metrics.avgFps.toFixed(1) : '-'}</td>
              <td className="text-end">
                {e.ownStream && <a className="btn btn-sm btn-outline-secondary me-1" href={`/players/srs_player.html?stream=${e.ownStream}.flv`} target="_blank" rel="noreferrer"><CameraVideo className="me-1" />{t('console.fwWatch')}</a>}
                <Button size="sm" variant="outline-primary" className="me-1" onClick={() => setExpanded(expanded === e.platform ? '' : e.platform)}><InfoCircle className="me-1" />{t('console.fwDetail')}</Button>
                <Button size="sm" variant={e.ended ? 'outline-secondary' : 'outline-warning'} className="me-1" onClick={() => endTarget(e)}>
                  {e.ended ? <><ArrowCounterclockwise className="me-1" />{t('console.fwCancelEnd')}</> : <><StopCircle className="me-1" />{t('console.fwEnd')}</>}
                </Button>
                <Button size="sm" variant={e.enabled ? 'outline-danger' : 'outline-success'} onClick={() => toggleTarget(e)}>
                  {e.enabled ? <><PauseFill className="me-1" />{t('console.fwStop')}</> : <><PlayFill className="me-1" />{t('console.fwStart')}</>}
                </Button>
              </td>
            </tr>
            {expanded === e.platform && (
              <tr><td colSpan="5" className="p-4 border-top">
                <ForwardProgress log={''} metrics={e.metrics} events={e.events} logs={e.logs} encoder={e.encoder} ffmpegArgs={e.ffmpegArgs} programSourceRate={e.programSourceRate} programSourceCFR={e.programSourceCFR} programSourceJitterMS={e.programSourceJitterMS} programSourceMaxGapMS={e.programSourceMaxGapMS} programSourceSparse={e.programSourceSparse} programSourceP90GapMS={e.programSourceP90GapMS} programSourceLongGaps={e.programSourceLongGaps} programSourceSparseFrom={e.programSourceSparseFrom} programPlan={e.programPlan} programPlanReason={e.programPlanReason} programLastError={e.programLastError} programLogs={e.programLogs} programArgs={e.programArgs} programMetrics={e.programMetrics} programAVOffsetMS={e.programAVOffsetMS} programAVSkewPerMin={e.programAVSkewPerMin} programAVSamples={e.programAVSamples} programRescaleMode={e.programRescaleMode} programRescaleFactor={e.programRescaleFactor} programRescaleSourceRate={e.programRescaleSourceRate} rejections={e.rejections} fanoutRestarts={e.fanoutRestarts} lastFanoutRestartReason={e.lastFanoutRestartReason} lastFanoutRestartAt={e.lastFanoutRestartAt} /><ForwardHistory platform={e.platform} /><ForwardSessions platform={e.platform} /><ForwardTiming platform={e.platform} />
              </td></tr>
            )}
          </React.Fragment>
        ))}
      </tbody>
    </Table>
    <div className="small text-muted mt-2">{t('console.fwHint')}</div>
  </>);
}
// Consolidated diagnostics: GPU, per-target forward state, and the SRS streams on one page, so
// a failure can be traced without switching between Settings and the console tabs.
// FlashStat shows a labelled value and briefly tints the background when the value changes,
// so an auto-refreshing panel reads like a market ticker instead of a static page.
function FlashStat({label, value}) {
  const [flash, setFlash] = React.useState(false);
  const prev = React.useRef(value);
  React.useEffect(() => {
    if (prev.current !== value) {
      prev.current = value;
      setFlash(true);
      const timer = setTimeout(() => setFlash(false), 600);
      return () => clearTimeout(timer);
    }
  }, [value]);
  return (
    <span className={`small px-2 py-1 rounded ${flash ? 'bg-warning text-dark' : 'text-muted'}`}>
      {label}: {String(value)}
    </span>
  );
}

// FlashCell is the table variant of FlashStat: a number that briefly tints when it changes.
function FlashCell({value, className}) {
  const [flash, setFlash] = React.useState(false);
  const prev = React.useRef(value);
  React.useEffect(() => {
    if (prev.current !== value) {
      prev.current = value;
      setFlash(true);
      const timer = setTimeout(() => setFlash(false), 600);
      return () => clearTimeout(timer);
    }
  }, [value]);
  return (
    <td className="small text-end">
      <span className={`px-1 rounded ${className || ''}`}
        style={flash ? {backgroundColor: 'rgba(13,110,253,0.35)', transition: 'background-color 300ms'} : {transition: 'background-color 300ms'}}>
        {value}
      </span>
    </td>
  );
}

// ── Platform callback (outbound) ──
// The callback is fire-and-forget: without this card a partner rejecting every event is only
// visible in the container log. Shows the configured target, the aggregate counters and the last
// attempts, plus a one-click test that goes through the real send path.
function CallbackDiag({handleError}) {
  const {t} = useTranslation();
  const [data, setData] = React.useState();
  const [err, setErr] = React.useState('');
  const [testing, setTesting] = React.useState(false);
  const [testResult, setTestResult] = React.useState();

  React.useEffect(() => {
    const refresh = () => {
      axios.post('/terraform/v1/mgmt/callback/query', {}, {headers: Token.loadBearerHeader()})
        .then(res => { setData(res.data.data); setErr(''); })
        .catch((e) => setErr(e?.message || String(e)));
    };
    refresh();
    const timer = setInterval(refresh, 10000);
    return () => clearInterval(timer);
  }, []);

  const runTest = () => {
    setTesting(true);
    setTestResult(undefined);
    axios.post('/terraform/v1/mgmt/callback/test', {}, {headers: Token.loadBearerHeader()})
      .then(res => setTestResult(res.data.data))
      .catch((e) => handleError(e))
      .finally(() => setTesting(false));
  };

  const resultBadge = (result) => {
    const map = {
      ok: {bg: 'success', label: t('console.diagCallbackOk')},
      'http-error': {bg: 'danger', label: t('console.diagCallbackHttpError')},
      'code-error': {bg: 'warning', label: t('console.diagCallbackCodeError')},
      'send-error': {bg: 'danger', label: t('console.diagCallbackSendError')},
    };
    const m = map[result] || {bg: 'secondary', label: result || '-'};
    return <Badge bg={m.bg} text={m.bg === 'warning' ? 'dark' : undefined}>{m.label}</Badge>;
  };

  if (err) return <Alert variant="warning">{t('console.diagCallbackError')}: {err}</Alert>;
  if (!data) return <div className="text-muted small">{t('console.loading')}</div>;

  return <>
    <div className="d-flex flex-wrap gap-3 mb-2 small align-items-center">
      <span>{t('console.diagCallbackState')}: <b>{data.enabled ? t('console.diagCallbackEnabled') : t('console.diagCallbackDisabled')}</b></span>
      {data.target && <span className="text-muted"><code>{data.target}</code></span>}
      <span className="text-muted">
        {t('console.diagCallbackTotals', {total: data.stats?.total || 0, failed: data.stats?.failed || 0})}
      </span>
      <Button size="sm" variant="outline-primary" disabled={testing || !data.enabled} onClick={runTest}>
        {testing ? t('console.diagCallbackTesting') : t('console.diagCallbackTest')}
      </Button>
    </div>
    {!data.enabled && <div className="text-muted small mb-2">{t('console.diagCallbackHint')}</div>}
    {testResult && (
      <Alert variant={testResult.result === 'ok' ? 'success' : 'warning'} className="small py-2">
        {resultBadge(testResult.result)} {testResult.status ? `HTTP ${testResult.status} · ` : ''}
        {testResult.latencyMS}ms{testResult.error ? ` · ${testResult.error}` : ''}
      </Alert>
    )}
    {(data.events || []).length === 0
      ? <div className="text-center text-muted small py-2">{t('console.diagCallbackEmpty')}</div>
      : (
        <Table size="sm" borderless className="mb-0">
          <tbody>
            {(data.events || []).map((e, i) => (
              <tr key={i}>
                <td className="small text-nowrap text-muted">{new Date(e.time).toLocaleString()}</td>
                <td className="small text-nowrap">{e.action}{e.stream ? ` ${e.stream}` : ''}</td>
                <td className="small text-nowrap">{resultBadge(e.result)}{e.status ? ` ${e.status}` : ''}</td>
                <td className="small text-nowrap text-muted">{e.latencyMS}ms</td>
                <td className="small text-muted text-truncate" style={{maxWidth: 320}}>{e.error || ''}</td>
              </tr>
            ))}
          </tbody>
        </Table>
      )}
  </>;
}

// ── SRS health (log-derived) ──
// SRS's HTTP API reports live resource usage only: publish timeout, kickoff and queue overflow
// exist only in its log. Since the container writes that log to a file, this card groups the
// recent ERROR/WARN lines so the reason behind a dropped stream is visible without docker logs.
function SrsHealthDiag({handleError}) {
  const {t} = useTranslation();
  const [data, setData] = React.useState();
  const [err, setErr] = React.useState('');

  React.useEffect(() => {
    const refresh = () => {
      axios.post('/terraform/v1/mgmt/srs/health/query', {}, {headers: Token.loadBearerHeader()})
        .then(res => { setData(res.data.data); setErr(''); })
        .catch((e) => setErr(e?.message || String(e)));
    };
    refresh();
    const timer = setInterval(refresh, 10000);
    return () => clearInterval(timer);
  }, []);

  if (err) return <Alert variant="warning">{t('console.diagSrsHealthError')}: {err}</Alert>;
  if (!data) return <div className="text-muted small">{t('console.loading')}</div>;

  const chip = (label, count, danger) => (
    <Badge bg={count > 0 ? (danger ? 'danger' : 'warning') : 'secondary'}
      text={count > 0 && !danger ? 'dark' : undefined}>
      {label} {count}
    </Badge>
  );

  return <>
    <div className="d-flex flex-wrap gap-3 mb-2 small align-items-center">
      <span className="text-muted"><code>{data.logPath}</code></span>
      <span className="text-muted">{t('console.diagSrsHealthWindow', {kb: Math.round((data.windowBytes || 0) / 1024), lines: data.lines || 0})}</span>
      <Badge bg={data.errorCount > 0 ? 'danger' : 'success'}>{t('console.diagSrsHealthErrors', {count: data.errorCount || 0})}</Badge>
      <Badge bg={data.warnCount > 0 ? 'warning' : 'secondary'} text={data.warnCount > 0 ? 'dark' : undefined}>
        {t('console.diagSrsHealthWarns', {count: data.warnCount || 0})}
      </Badge>
    </div>
    <div className="d-flex flex-wrap gap-2 mb-2">
      {chip(t('console.diagSrsPublishTimeout'), data.publishTimeout || 0, true)}
      {chip(t('console.diagSrsKickoff'), data.kickoff || 0, true)}
      {chip(t('console.diagSrsOverflow'), data.overflow || 0, true)}
      {chip(t('console.diagSrsTimestamp'), data.timestampIssue || 0, true)}
    </div>
    {(data.groups || []).length === 0
      ? <div className="text-center text-muted small py-2">{t('console.diagSrsHealthClean')}</div>
      : (
        <Table size="sm" borderless className="mb-0">
          <tbody>
            {(data.groups || []).map((g, i) => (
              <tr key={i}>
                <td className="small text-nowrap">
                  <Badge bg={g.level === 'ERROR' ? 'danger' : 'warning'} text={g.level === 'ERROR' ? undefined : 'dark'}>{g.level}</Badge>
                </td>
                <td className="small text-nowrap text-muted">{g.lastAt}</td>
                <td className="small text-nowrap">{g.count}×</td>
                <td className="small text-muted text-truncate" style={{maxWidth: 420}}>{g.sample}</td>
              </tr>
            ))}
          </tbody>
        </Table>
      )}
  </>;
}

function SrsDiagnostics({handleError}) {
  const {t} = useTranslation();
  const [gpu, setGpu] = React.useState();
  const [redis, setRedis] = React.useState();
  const [familyDelta, setFamilyDelta] = React.useState({});
  const prevFamilies = React.useRef({});
  const refreshRedis = () => {
    axios.post('/terraform/v1/mgmt/redis/query', {}, {headers: Token.loadBearerHeader()})
      .then(res => {
        const data = res.data.data || {};
        const next = {};
        (data.families || []).forEach(f => { next[f.name] = f.count; });
        const delta = {};
        Object.keys(next).forEach(name => {
          delta[name] = next[name] - (prevFamilies.current[name] || 0);
        });
        prevFamilies.current = next;
        setFamilyDelta(delta);
        setRedis(data);
      }).catch(() => {});
  };
  React.useEffect(() => {
    refreshRedis();
    const timer = setInterval(refreshRedis, 10000);
    return () => clearInterval(timer);
  }, []);
  const [events, setEvents] = React.useState([]);
  const [activeStreams, setActiveStreams] = React.useState([]);
  // Viewer play/stop churn is kept apart: it would otherwise push the publish/unpublish history out.
  const [viewerEvents, setViewerEvents] = React.useState([]);
  // Notes come from the backend as stable English keys; localise them for display.
  const noteText = (n) => ({
    'publisher connected': t('console.diagNotePublish'),
    'viewer started': t('console.diagNoteViewer'),
  }[n] || n);
  const [showViewers, setShowViewers] = React.useState(false);
  React.useEffect(() => {
    const refreshEvents = () => {
      axios.post('/terraform/v1/mgmt/streams/query', {}, {headers: Token.loadBearerHeader()})
        .then(res => {
          setEvents((res.data.data && res.data.data.events) || []);
          setViewerEvents((res.data.data && res.data.data.viewerEvents) || []);
          setActiveStreams(((res.data.data && res.data.data.streams) || []).map(s => `${s.app}/${s.stream}`));
        }).catch(() => {});
    };
    refreshEvents();
    const timer = setInterval(refreshEvents, 10000);
    return () => clearInterval(timer);
  }, []);
  React.useEffect(() => {
    const refresh = () => {
      axios.post('/terraform/v1/mgmt/gpu/query', {}, {headers: Token.loadBearerHeader()})
        .then(res => setGpu(res.data.data)).catch(handleError);
    };
    refresh();
    const timer = setInterval(refresh, 10000);
    return () => clearInterval(timer);
  }, [handleError]);

  // Build identity. The product version is a source constant, so revision and channel are the only
  // way to tell which build a running container actually is.
  const [versions, setVersions] = React.useState();
  React.useEffect(() => {
    axios.get('/terraform/v1/mgmt/versions').then(res => setVersions(res.data.data)).catch(() => {});
  }, []);
  const channelBadge = (channel) => {
    const cls = channel === 'release' ? 'success' : channel === 'local' ? 'warning' : 'secondary';
    const label = channel === 'release' ? t('console.buildChannelRelease')
      : channel === 'local' ? t('console.buildChannelLocal') : t('console.buildChannelDev');
    return <Badge bg={cls}>{label}</Badge>;
  };
  const uptimeText = (sec) => {
    if (!Number.isFinite(sec)) return '—';
    const d = Math.floor(sec / 86400);
    const h = Math.floor((sec % 86400) / 3600);
    const m = Math.floor((sec % 3600) / 60);
    if (d) return `${d}d ${h}h`;
    if (h) return `${h}h ${m}m`;
    return `${m}m`;
  };

  // Recording states come from the backend as codes plus an age; compose the sentence here so the
  // card reads consistently in every locale instead of echoing backend English.
  const recordReason = (r) => {
    if (r.state === 'stalled') return t('console.diagRecordStalledFor', {count: r.ageSec || 0});
    if (r.state === 'finalizing') return t('console.diagRecordFinalizing', {count: r.ageSec || 0});
    if (r.state === 'recording' && r.ageSec) return t('console.diagRecordLastSeg', {count: r.ageSec});
    return t(`console.diagRecordReason_${r.state}`);
  };

  // Recording (DVR) state. A failed query is surfaced, not hidden: an empty list must never be
  // indistinguishable from "the endpoint is broken".
  const [record, setRecord] = React.useState();
  const [recordErr, setRecordErr] = React.useState('');
  // WebRTC state. The interesting failure is an unreachable ICE candidate, which the browser
  // reports only as "connecting forever", so it has to be diagnosed server-side.
  const [rtc, setRtc] = React.useState();
  const [rtcErr, setRtcErr] = React.useState('');
  React.useEffect(() => {
    const refresh = () => {
      axios.post('/terraform/v1/mgmt/rtc/query', {}, {headers: Token.loadBearerHeader()})
        .then(res => { setRtc(res.data.data); setRtcErr(''); })
        .catch((e) => setRtcErr(e?.message || String(e)));
    };
    refresh();
    const timer = setInterval(refresh, 10000);
    return () => clearInterval(timer);
  }, []);

  React.useEffect(() => {
    const refresh = () => {
      axios.post('/terraform/v1/mgmt/record/query', {}, {headers: Token.loadBearerHeader()})
        .then(res => { setRecord(res.data.data); setRecordErr(''); })
        .catch((e) => setRecordErr(e?.message || String(e)));
    };
    refresh();
    const timer = setInterval(refresh, 10000);
    return () => clearInterval(timer);
  }, []);

  const gpuVariant = (u) => (u >= 90 ? 'danger' : u >= 70 ? 'warning' : 'success');

  return (<>
    <Accordion defaultActiveKey="build" alwaysOpen>
      <Accordion.Item eventKey="build">
        <Accordion.Header>{t('console.diagBuild')}</Accordion.Header>
        <Accordion.Body>
          {!versions && <div className="text-muted small">{t('console.buildLoading')}</div>}
          {versions && <Table size="sm" borderless responsive className="mb-0">
            <tbody>
              <tr><td className="text-muted" style={{width: 160}}>{t('console.buildVersion')}</td>
                <td><code>v{versions.version}</code> {channelBadge(versions.buildChannel)}
                  {versions.revision && versions.revision.startsWith('dev-') &&
                    <span className="text-warning small ms-2">{t('console.buildUnstamped')}</span>}</td></tr>
              <tr><td className="text-muted">{t('console.buildRevision')}</td>
                <td><code>{versions.revision || '—'}</code></td></tr>
              <tr><td className="text-muted">{t('console.buildBuildTime')}</td>
                <td>{versions.buildTime
                  ? <span title={versions.buildTime}>{new Date(versions.buildTime).toLocaleString()}</span>
                  : '—'}</td></tr>
              <tr><td className="text-muted">{t('console.buildStarted')}</td>
                <td>{versions.startedAt} <span className="text-muted">（{uptimeText(versions.uptimeSec)}）</span></td></tr>
              <tr><td className="text-muted">{t('console.buildRuntime')}</td>
                <td>{versions.goVersion} · {versions.os}/{versions.arch}</td></tr>
              <tr><td className="text-muted">{t('console.buildTimezone')}</td>
                <td>{versions.timezone || '—'}</td></tr>
              <tr><td className="text-muted">{t('console.buildSrs')}</td>
                <td>{versions.srsVersion || '—'}{versions.srsSource && versions.srsSource !== 'upstream' ? ` (${versions.srsSource})` : ''}
                  {versions.srsImage && <span className="text-muted small"> · {versions.srsImage}</span>}</td></tr>
            </tbody>
          </Table>}
        </Accordion.Body>
      </Accordion.Item>
      <Accordion.Item eventKey="session">
        <Accordion.Header>{t('console.diagSessions')}</Accordion.Header>
        <Accordion.Body>
          <DiagSessions activeStreams={activeStreams} />
        </Accordion.Body>
      </Accordion.Item>
      <Accordion.Item eventKey="gpu">
        <Accordion.Header>{t('console.diagGpu')}</Accordion.Header>
        <Accordion.Body>
          {!gpu && <div className="text-muted small">{t('settings.gpuLoading')}</div>}
          {gpu && !gpu.available && <div className="text-muted small">{t('settings.gpuNone')}</div>}
          {gpu && gpu.available && <>
            <div className="mb-2 d-flex flex-wrap align-items-center gap-2">
              <b>{gpu.name}</b>
              <Badge bg={gpuVariant(gpu.utilPct)}>{t('settings.gpuUtil')}: {gpu.utilPct}%</Badge>
              <Badge bg={gpuVariant(gpu.encUtilPct)}>{t('settings.gpuEnc')}: {gpu.encUtilPct}%</Badge>
              <Badge bg={gpuVariant(gpu.decUtilPct)}>{t('settings.gpuDec')}: {gpu.decUtilPct}%</Badge>
            </div>
            {gpu.wsl && <div className="text-muted small mb-2">{t('settings.gpuWslHint')}</div>}
            <Table size="sm" borderless className="mb-2">
              <tbody>
                <tr>
                  <td className="text-muted small">{t('settings.gpuMem')}</td>
                  <td className="small">{gpu.memUsedMB} / {gpu.memTotalMB} MB</td>
                  <td className="text-muted small">{t('settings.gpuMemUtil')}</td>
                  <td className="small">{gpu.memUtilPct}%</td>
                </tr>
                <tr>
                  <td className="text-muted small">{t('settings.gpuSessions')}</td>
                  <td className="small">{t('settings.gpuEncSessions')}: {gpu.encSessions}</td>
                  <td className="text-muted small">{t('settings.gpuDecSessions')}</td>
                  <td className="small">{gpu.decSessions}</td>
                </tr>
                <tr>
                  <td className="text-muted small">{t('settings.gpuTemp')}</td>
                  <td className="small">{gpu.tempC}°C</td>
                  <td className="text-muted small">{t('settings.gpuPower')}</td>
                  <td className="small">{gpu.powerW} / {gpu.powerLimitW} W</td>
                </tr>
                <tr>
                  <td className="text-muted small">{t('settings.gpuClock')}</td>
                  <td className="small">{gpu.clockMhz} MHz</td>
                  <td className="text-muted small">{t('settings.gpuVramNote')}</td>
                  <td className="small">{t('settings.gpuVramHint')}</td>
                </tr>
              </tbody>
            </Table>
            {gpu.processes && gpu.processes.length > 0 && <Table size="sm" borderless className="mb-0">
              <tbody>
                {gpu.processes.map((proc) => (
                  <tr key={`${proc.pid}-${proc.name}`}>
                    <td className="text-muted small">{proc.pid}</td>
                    <td className="small text-truncate" style={{maxWidth: 320}}>{proc.name}</td>
                    <td className="small text-end">{proc.usedMB} MB</td>
                  </tr>
                ))}
              </tbody>
            </Table>}
          </>}
        </Accordion.Body>
      </Accordion.Item>
      <Accordion.Item eventKey="redis">
        <Accordion.Header>{t('console.diagRedis')}</Accordion.Header>
        <Accordion.Body>
          {!redis && <div className="text-muted small">{t('console.diagRedisLoading')}</div>}
          {redis && (
            <>
              <div className="d-flex flex-wrap align-items-center gap-2 mb-2">
                <FlashStat label={t('console.diagRedisKeys')} value={redis.keys} />
              <FlashStat label={t('console.diagRedisMem')} value={(redis.info || {}).used_memory_human} />
                <FlashStat label={t('console.diagRedisClients')} value={(redis.info || {}).connected_clients} />
                <FlashStat label={t('console.diagRedisHits')} value={`${(redis.info || {}).keyspace_hits} / ${(redis.info || {}).keyspace_misses}`} />
                <FlashStat label={t('console.diagRedisSlow')} value={redis.slowlogCount} />
                <Button size="sm" variant="outline-secondary" className="ms-auto" onClick={refreshRedis}>{t('console.diagRefresh')}</Button>
              </div>
              <div className="small fw-bold mt-2 mb-1">{t('console.diagRedisFamilies')}</div>
              <Table size="sm" borderless className="mb-0">
                <thead><tr>
                  <th className="small">{t('console.diagRedisCommand')}</th>
                  <th className="small text-end">{t('console.diagRedisDelta')}</th>
                  <th className="small text-end">{t('console.diagRedisTotal')}</th>
                </tr></thead>
                <tbody>
                  {(redis.families || []).slice(0, 10).map((f, i) => {
                    const d = (familyDelta[f.name] || 0);
                    return (
                      <tr key={`${f.name}-${i}`}>
                        <td className="small">{f.name}</td>
                        <FlashCell className={d > 0 ? 'fw-bold' : 'text-muted'} value={d > 0 ? `+${d}` : '—'} />
                        <FlashCell className="text-muted" value={f.count} />
                      </tr>
                    );
                  })}
                </tbody>
              </Table>
            </>
          )}
        </Accordion.Body>
      </Accordion.Item>
      <Accordion.Item eventKey="events">
        <Accordion.Header>{t('console.diagEvents')}</Accordion.Header>
        <Accordion.Body>
          {events.length === 0 && !showViewers && <div className="text-center text-muted small py-3">{t('console.diagNoEvents')}</div>}
          {events.length > 0 && <div className="d-flex justify-content-between align-items-center mb-1">
            <span className="text-muted small">
              {t('console.diagEventsNote')}
              <Form.Check inline type="checkbox" className="ms-2 small" label={t('console.diagShowViewers', {count: viewerEvents.length})}
                checked={showViewers} onChange={(ev) => setShowViewers(ev.target.checked)} />
            </span>
            <Button size="sm" variant="outline-secondary"
              onClick={() => axios.post('/terraform/v1/mgmt/streams/events/clear', {}, {headers: Token.loadBearerHeader()})
                .then(() => setEvents([])).catch(() => {})}>
              {t('console.diagClear')}
            </Button>
          </div>}
          <div style={{maxHeight: 240, overflowY: 'auto'}}>
            <Table size="sm" borderless className="mb-0">
              <tbody>
                {(showViewers ? [...events, ...viewerEvents].sort((a, b) => (a.time < b.time ? 1 : -1)) : events).slice(0, 50).map((e, i) => (
                  <tr key={`${e.time}-${e.stream}-${i}`}>
                    <td className="small text-muted" style={{whiteSpace: 'nowrap'}}>
                      {(() => { const d = new Date(e.time); return isNaN(d) ? e.time : d.toLocaleString(); })()}
                    </td>
                    <td className="small">
                      <Badge bg={e.event === 'on_publish' ? 'success' : (e.event === 'on_unpublish' || e.event === 'kick' ? 'warning' : 'secondary')}>{e.event}</Badge>
                    </td>
                    <td className="small text-truncate" style={{maxWidth: 320}}>
                      {e.stream}
                      {(e.reason || e.durationSec || e.ip || e.affected || e.note) && (
                        <div className="text-muted" style={{fontSize: '0.85em'}}>
                          {[
                            e.reason,
                            e.durationSec ? t('console.diagSessionSec', {count: e.durationSec}) : '',
                            e.ip ? `${t('console.diagFrom')} ${e.ip}` : '',
                            e.affected ? `${t('console.diagAffected')}: ${e.affected}` : '',
                            noteText(e.note),
                          ].filter(Boolean).join(' · ')}
                        </div>
                      )}
                    </td>
                  </tr>
                ))}
              </tbody>
            </Table>
          </div>
        </Accordion.Body>
      </Accordion.Item>
      <Accordion.Item eventKey="rtc">
        <Accordion.Header>{t('console.diagRtc')}</Accordion.Header>
        <Accordion.Body>
          {rtcErr && <Alert variant="warning">{t('console.diagRtcError')}: {rtcErr}</Alert>}
          {!rtc && !rtcErr && <div className="text-muted small">{t('console.loading')}</div>}
          {rtc && <>
            <div className="d-flex flex-wrap gap-3 mb-2 small">
              <span>{t('console.diagRtcState')}: <b>{rtc.enabled ? t('console.diagRtcOn') : t('console.diagRtcOff')}</b></span>
              {rtc.enabled && <span className="text-muted">UDP {rtc.udpPort}</span>}
              <span>{t('console.diagRtcCandidate')}: <code>{rtc.effectiveCandidate || '—'}</code></span>
              <span className="text-muted">{t('console.diagRtcRequestHost')}: <code>{rtc.requestHost || '—'}</code></span>
              {rtc.enabled && <span className="text-muted">
                {t('console.diagRtcRtmpToRtc', {state: rtc.rtmpToRtc ? t('console.diagRtcEnabled') : t('console.diagRtcDisabled')})}
                {' · '}
                {t('console.diagRtcRtcToRtmp', {state: rtc.rtcToRtmp ? t('console.diagRtcEnabled') : t('console.diagRtcDisabled')})}
              </span>}
            </div>
            {(rtc.warnings || []).map((w) => <Alert key={w} variant={w === 'candidate-mismatch' || w === 'candidate-auto' ? 'warning' : 'secondary'} className="small py-2 mb-2">
              {t(`console.diagRtcWarn_${w}`, {candidate: rtc.effectiveCandidate, host: rtc.requestHost, port: rtc.udpPort})}
            </Alert>)}
            {(rtc.clients || []).length === 0
              ? <div className="text-muted small py-2">{t('console.diagRtcNoClients')}</div>
              : <Table size="sm" borderless className="mb-0">
                  <tbody>
                    {(rtc.clients || []).map((cl) => (
                      <tr key={cl.id}>
                        <td className="small text-nowrap"><Badge bg={cl.type === 'rtc-publish' ? 'success' : 'secondary'}>{cl.type}</Badge></td>
                        <td className="small text-nowrap">{cl.ip}</td>
                        <td className="small text-truncate" style={{maxWidth: 200}}>{cl.app ? `${cl.app}/${cl.stream}` : '—'}</td>
                        <td className="small text-nowrap text-muted">{fmtSec(cl.aliveSec)}</td>
                        <td className="small text-nowrap text-muted text-end">{fmtSrsKbps(cl.recvKbps)} ↓ / {fmtSrsKbps(cl.sendKbps)} ↑</td>
                      </tr>
                    ))}
                  </tbody>
                </Table>}
            <div className="small mt-2">
              <a href={`/players/rtc_player.html?stream=${encodeURIComponent(((rtc.clients || [])[0]?.stream) || 'livestream')}.flv`} target="_blank" rel="noreferrer">
                {t('console.diagRtcOpenPlayer')}
              </a>
            </div>
          </>}
        </Accordion.Body>
      </Accordion.Item>
      <Accordion.Item eventKey="record">
        <Accordion.Header>{t('console.diagRecord')}</Accordion.Header>
        <Accordion.Body>
          {recordErr && <Alert variant="warning">{t('console.diagRecordError')}: {recordErr}</Alert>}
          {!record && !recordErr && <div className="text-muted small">{t('console.loading')}</div>}
          {record && <>
            {record.blocked === 'hls-disabled' && (
              <Alert variant="danger" className="small py-2">{t('console.diagRecordHlsOff')}</Alert>
            )}
            <div className="d-flex flex-wrap gap-3 mb-2 small">
              <span>{t('console.diagRecordEnabled')}: <b>{
                record.config?.all ? t('console.diagRecordAll')
                  : ((record.config?.globs || []).length > 0 ? t('console.diagRecordGlobs') : t('console.diagRecordOff'))
              }</b></span>
              {(record.config?.globs || []).length > 0 && <span className="text-muted">{record.config.globs.join(', ')}</span>}
              <span className="text-muted">{record.home}</span>
            </div>
            {(record.working || []).length === 0 && (record.finished || []).length === 0 && (
              <div className="text-center text-muted small py-2">{t('console.diagRecordEmpty')}</div>
            )}
            <Table size="sm" borderless className="mb-0">
              <tbody>
                {(record.working || []).map((r) => (
                  <tr key={`w-${r.uuid}`}>
                    <td className="small text-nowrap">
                      {r.state === 'recording'
                        ? <Badge bg="success">{t('console.diagRecordRecording')}</Badge>
                        : <Badge bg={r.state === 'stalled' || r.state === 'missing' ? 'danger' : (r.state === 'finalizing' ? 'secondary' : 'warning')} text={r.state === 'stalled' || r.state === 'missing' ? undefined : 'dark'}>
                            {t(`console.diagRecordState_${r.state}`)}
                          </Badge>}
                    </td>
                    <td className="small text-truncate" style={{maxWidth: 260}}>{r.m3u8Url}</td>
                    <td className="small text-nowrap text-muted">
                      {t('console.diagRecordSegments', {count: r.segments})}
                      {r.sizeBytes > 0 ? ` · ${fmtBytes(r.sizeBytes)}` : ''}
                    </td>
                    <td className="small text-muted">{recordReason(r)}</td>
                  </tr>
                ))}
                {(record.finished || []).map((r) => (
                  <tr key={`f-${r.uuid}`}>
                    <td className="small text-nowrap">
                      <Badge bg={r.state === 'missing' ? 'danger' : 'secondary'}>{t(`console.diagRecordState_${r.state}`)}</Badge>
                    </td>
                    <td className="small text-truncate" style={{maxWidth: 260}}>
                      {r.app ? `${r.app}/${r.stream}` : r.m3u8Url}
                    </td>
                    <td className="small text-nowrap text-muted">
                      {r.durationSec > 0 ? fmtSec(r.durationSec) : ''}
                      {r.sizeBytes > 0 ? ` · ${fmtBytes(r.sizeBytes)}` : ''}
                      {r.state === 'missing' ? ` · ${t('console.diagRecordMissingFile')}` : ''}
                    </td>
                    <td className="small text-muted text-nowrap">
                      {r.done ? (new Date(r.done).toLocaleString()) : ''}
                    </td>
                  </tr>
                ))}
              </tbody>
            </Table>
            {(record.config?.processCpDir || '') !== '' && (
              <div className="small text-muted mt-1">{t('console.diagRecordCopyTo')}: <code>{record.config.processCpDir}</code></div>
            )}
          </>}
        </Accordion.Body>
      </Accordion.Item>
      <Accordion.Item eventKey="alerts">
        <Accordion.Header>{t('console.diagAlerts')}</Accordion.Header>
        <Accordion.Body><ForwardAlerts {...{handleError}} /></Accordion.Body>
      </Accordion.Item>
      <Accordion.Item eventKey="srshealth">
        <Accordion.Header>{t('console.diagSrsHealth')}</Accordion.Header>
        <Accordion.Body><SrsHealthDiag {...{handleError}} /></Accordion.Body>
      </Accordion.Item>
      <Accordion.Item eventKey="callback">
        <Accordion.Header>{t('console.diagCallback')}</Accordion.Header>
        <Accordion.Body><CallbackDiag {...{handleError}} /></Accordion.Body>
      </Accordion.Item>
      <Accordion.Item eventKey="forwards">
        <Accordion.Header>{t('console.diagForwards')}</Accordion.Header>
        <Accordion.Body><SrsForwards {...{handleError}} /></Accordion.Body>
      </Accordion.Item>
    </Accordion>
  </>);
}
