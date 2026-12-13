import React from "react";
import axios from "axios";
import { Alert, Badge, Button, Col, Form, Row, Table } from "react-bootstrap";
import { useTranslation } from "react-i18next";
import { Token } from "../utils";

// Diagnostic session: one long-lived and one fresh HTTP-FLV tap over the same wall clock. It exists
// because a fresh consumer drains SRS's GOP cache first, so its media/wall ratio is not the source
// rate; comparing the two taps separates "reader catching up" from an actual stream problem.
export default function DiagSessions({activeStreams}) {
  const {t} = useTranslation();
  const [data, setData] = React.useState({sessions: []});
  const [stream, setStream] = React.useState("");
  const [totalMin, setTotalMin] = React.useState(9);
  const [freshMin, setFreshMin] = React.useState(4);
  const [busy, setBusy] = React.useState(false);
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

  React.useEffect(() => {
    if (activeStreams.length === 0) {
      setStream("");
      return;
    }
    if (!activeStreams.includes(stream)) setStream(activeStreams[0]);
  }, [activeStreams, stream]);

  const start = () => {
    setBusy(true);
    setErr("");
    axios.post('/terraform/v1/mgmt/diag/session', {
      action: 'start', stream, totalSec: Math.round(totalMin * 60), freshAfterSec: Math.round(freshMin * 60),
    }, {headers: Token.loadBearerHeader()})
      .then(() => load())
      .catch(e => setErr(e?.response?.data?.message || e?.message || String(e)))
      .finally(() => setBusy(false));
  };
  const stop = () => {
    setBusy(true);
    setErr("");
    axios.post('/terraform/v1/mgmt/diag/session', {action: 'stop', id: data.active},
      {headers: Token.loadBearerHeader()})
      .then(() => load())
      .catch(e => setErr(e?.response?.data?.message || e?.message || String(e)))
      .finally(() => setBusy(false));
  };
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
    <Row className="g-2 align-items-end mb-2">
      <Col md={4}>
        <Form.Label className="small mb-1">{t('console.diagSessionStream')}</Form.Label>
        <Form.Select size="sm" value={stream} onChange={e => setStream(e.target.value)}
          disabled={!!data.active || activeStreams.length === 0}>
          {activeStreams.length === 0 && <option value="">{t('console.diagSessionNoStream')}</option>}
          {activeStreams.map(s => <option key={s} value={s}>{s}</option>)}
        </Form.Select>
      </Col>
      <Col xs="auto">
        <Form.Label className="small mb-1">{t('console.diagSessionTotal')}</Form.Label>
        <Form.Control size="sm" type="number" min="1" max="30" value={totalMin}
          onChange={e => setTotalMin(Number(e.target.value))} disabled={!!data.active} />
      </Col>
      <Col xs="auto">
        <Form.Label className="small mb-1">{t('console.diagSessionAfter')}</Form.Label>
        <Form.Control size="sm" type="number" min="0" max="29" value={freshMin}
          onChange={e => setFreshMin(Number(e.target.value))} disabled={!!data.active} />
      </Col>
      <Col xs="auto">
        {data.active
          ? <Button size="sm" variant="outline-danger" disabled={busy} onClick={stop}>{t('console.diagSessionStop')}</Button>
          : <Button size="sm" variant="primary" disabled={busy || !stream} onClick={start}>
            {busy ? t('console.diagSessionStarting') : t('console.diagSessionStart')}
          </Button>}
      </Col>
    </Row>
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
              <Button size="sm" variant="outline-secondary" className="ms-1" onClick={() => download(s.id)}>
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
