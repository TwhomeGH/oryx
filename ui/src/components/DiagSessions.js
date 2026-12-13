import React from "react";
import axios from "axios";
import { Alert, Badge, Button, Table } from "react-bootstrap";
import { useTranslation } from "react-i18next";
import { Token } from "../utils";

// Server-side diagnostic sessions are started from the 推流診斷 page, which already owns the stream
// selection and the player context. This card is the console-side history: it lists past sessions,
// shows the derived numbers, and links to the deep-diagnosis page that can start a new one.
export default function DiagSessions({activeStreams = []}) {
  const {t} = useTranslation();
  const [data, setData] = React.useState({sessions: []});
  const [err, setErr] = React.useState("");
  const [selected, setSelected] = React.useState(null);

  const load = React.useCallback(() => {
    axios.post('/terraform/v1/mgmt/diag/session', {action: 'list'}, {headers: Token.loadBearerHeader()})
      .then(res => setData(res.data?.data || {sessions: []}))
      .catch(() => {});
  }, []);
  React.useEffect(() => {
    load();
    const timer = setInterval(load, 5000);
    return () => clearInterval(timer);
  }, [load]);

  const view = (id) => {
    axios.post('/terraform/v1/mgmt/diag/session', {action: 'get', id}, {headers: Token.loadBearerHeader()})
      .then(res => setSelected(res.data?.data || null))
      .catch(e => setErr(e?.response?.data?.message || e?.message || String(e)));
  };
  const download = (id) => {
    axios.post('/terraform/v1/mgmt/diag/session', {action: 'get', id}, {headers: Token.loadBearerHeader()})
      .then(res => {
        const blob = new Blob([JSON.stringify(res.data.data, null, 2)], {type: 'application/json'});
        const a = document.createElement('a');
        a.href = URL.createObjectURL(blob);
        a.download = id + '.json';
        a.click();
        URL.revokeObjectURL(a.href);
      })
      .catch(e => setErr(e?.response?.data?.message || e?.message || String(e)));
  };
  const openPushdiag = (stream) => {
    const i = stream.indexOf('/');
    const app = i >= 0 ? stream.slice(0, i) : 'live';
    const name = i >= 0 ? stream.slice(i + 1) : stream;
    const q = new URLSearchParams({app, stream: name, autostart: '1'});
    window.open('/players/pushdiag.html?' + q.toString(), '_blank', 'noopener');
  };

  const statusBadge = (status) => {
    const map = {
      running: ['primary', t('console.diagSessionRunning')],
      done: ['success', t('console.diagSessionDone')],
      stopped: ['secondary', t('console.diagSessionStopped')],
      error: ['danger', t('console.diagSessionError')],
      interrupted: ['warning', t('console.diagSessionInterrupted')],
    };
    const [bg, label] = map[status] || ['secondary', status];
    return <Badge bg={bg}>{label}</Badge>;
  };
  const num = (v, digits = 2) => (typeof v === 'number' && Number.isFinite(v) ? v.toFixed(digits) : '—');

  const windows = selected ? [
    ...((selected.long?.windows || []).map(w => ({...w, tap: t('console.diagSessionLong')}))),
    ...((selected.fresh?.windows || []).map(w => ({...w, tap: t('console.diagSessionFreshTap')}))),
  ].sort((a, b) => (a.start < b.start ? -1 : 1)) : [];

  return (<>
    <div className="text-muted small mb-2">{t('console.diagSessionHint')}</div>
    <div className="d-flex flex-wrap align-items-center gap-2 mb-2">
      <Button size="sm" variant="outline-primary" onClick={() => openPushdiag(activeStreams[0] || 'live/livestream')}>
        {t('console.diagSessionOpen')}
      </Button>
      <span className="text-muted small">{t('console.diagSessionMoveHint')}</span>
    </div>
    {err && <Alert variant="danger" className="py-1 mb-2">{err}</Alert>}
    {data.sessions.length === 0 && <div className="text-muted small mb-2">{t('console.diagSessionEmpty')}</div>}
    {data.sessions.length > 0 && <Table size="sm" borderless responsive className="mb-0 align-middle">
      <thead><tr>
        <th className="small">{t('console.diagSessionColTime')}</th>
        <th className="small">{t('console.diagSessionColStream')}</th>
        <th className="small">{t('console.diagSessionColStatus')}</th>
        <th className="small text-end">{t('console.diagSessionColLong')}</th>
        <th className="small text-end">{t('console.diagSessionColFresh')}</th>
        <th></th>
      </tr></thead>
      <tbody>
        {data.sessions.map(s => (
          <tr key={s.id} className="small">
            <td className="text-muted text-nowrap">{new Date(s.startedAt).toLocaleString()}</td>
            <td><code>{s.stream}</code></td>
            <td>{statusBadge(s.status)}</td>
            <td className="text-end">{num(s.longAvgContent, 1)}</td>
            <td className="text-end">{num(s.freshFirstRatio, 2)}</td>
            <td className="text-nowrap text-end">
              <Button size="sm" variant="outline-secondary" className="me-1" onClick={() => view(s.id)}>
                {t('console.diagSessionView')}
              </Button>
              <Button size="sm" variant="outline-secondary" className="me-1" onClick={() => openPushdiag(s.stream)}>
                {t('console.diagSessionOpenShort')}
              </Button>
              <Button size="sm" variant="outline-secondary" onClick={() => download(s.id)}>
                {t('console.diagSessionDownload')}
              </Button>
            </td>
          </tr>
        ))}
      </tbody>
    </Table>}
    {selected && <>
      <div className="small fw-bold mt-3 mb-1">
        {t('console.diagSessionDetail', {id: selected.id})}
        <span className="text-muted ms-2">
          {t('console.diagSessionFreshNote', {ratio: num(selected.fresh?.windows?.[0]?.deliveryContentRatio ?? selected.freshFirstRatio, 2)})}
        </span>
      </div>
      <div style={{maxHeight: 260, overflowY: 'auto'}}>
        <Table size="sm" borderless className="mb-0">
          <thead><tr>
            <th className="small">{t('console.diagSessionColTap')}</th>
            <th className="small">{t('console.diagSessionColTime')}</th>
            <th className="small text-end">{t('console.diagSessionContent')}</th>
            <th className="small text-end">{t('console.diagSessionDelivery')}</th>
            <th className="small text-end">{t('console.diagSessionRatio')}</th>
            <th className="small">{t('console.diagSessionColFlags')}</th>
          </tr></thead>
          <tbody>
            {windows.map((w, i) => (
              <tr key={`${w.tap}-${w.start}-${i}`} className="small">
                <td className="text-nowrap">{w.tap}</td>
                <td className="text-muted text-nowrap">{new Date(w.start).toLocaleTimeString()}</td>
                <td className="text-end">{num(w.contentPerSec, 1)}</td>
                <td className="text-end">{num(w.deliveryPerSec, 1)}</td>
                <td className="text-end">{num(w.deliveryContentRatio, 2)}</td>
                <td>
                  {w.backlog && <Badge bg="info" className="me-1">{t('console.diagSessionBacklog')}</Badge>}
                  {(w.anomalies || []).map(a => <Badge key={a} bg="warning" className="me-1">{a}</Badge>)}
                </td>
              </tr>
            ))}
          </tbody>
        </Table>
      </div>
    </>}
  </>);
}
