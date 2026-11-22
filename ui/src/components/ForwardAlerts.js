import React, { useCallback, useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import axios from 'axios';
import { Token } from '../utils';

/**
 * Forward alert history: the durable record of problems that happened while nobody was watching.
 * A desktop notification is only a nudge on top of it - it exists while this page is open, while the
 * history survives restarts.
 *
 * @param {{handleError?: Function}} props Error sink supplied by the console page.
 */
export default function ForwardAlerts({ handleError }) {
  const { t } = useTranslation();
  const [state, setState] = useState({ alerts: [], unread: 0, ackAt: '' });
  const [error, setError] = useState('');
  const [notifyState, setNotifyState] = useState(
    typeof Notification === 'undefined' ? 'unsupported' : Notification.permission,
  );

  // The console hands down an inline handler, whose identity changes on every render. Keeping it in
  // a ref stops the polling effect from re-arming itself on each render (that loop never idles).
  const handleErrorRef = useRef(handleError);
  useEffect(() => { handleErrorRef.current = handleError; }, [handleError]);
  // Same for the translator: it is not guaranteed to keep its identity (the test mock recreates it
  // every render), and a changing dependency here re-arms the polling effect endlessly.
  const tRef = useRef(t);
  useEffect(() => { tRef.current = t; }, [t]);

  const alertTime = (a) => new Date(a.lastAt || a.at).getTime() || 0;

  const notifyNew = (alerts) => {
    if (typeof Notification === 'undefined' || Notification.permission !== 'granted') return;
    const key = 'oryx.forwardAlerts.notifiedAt';
    const seen = Number(localStorage.getItem(key) || 0);
    const fresh = alerts.filter((a) => alertTime(a) > seen).slice(0, 3);
    if (fresh.length === 0) return;
    fresh.forEach((a) => {
      try {
        // eslint-disable-next-line no-new
        new Notification(tRef.current('console.alertNotifyTitle', {target: a.label || a.platform || tRef.current('console.alertProgram')}),
          {body: a.message || tRef.current(`forward.alertKind.${a.kind}`, {defaultValue: a.kind}), tag: a.id});
      } catch {
        return;
      }
    });
    localStorage.setItem(key, String(Math.max(...fresh.map(alertTime))));
  };

  const load = useCallback(() => {
    axios.post('/terraform/v1/ffmpeg/forward/secret', { action: 'alerts', limit: 200 }, {
      headers: Token.loadBearerHeader(),
    }).then((res) => {
      const data = res.data.data || {};
      setState({ alerts: data.alerts || [], unread: data.unread || 0, ackAt: data.ackAt || '' });
      setError('');
      notifyNew(data.alerts || []);
    }).catch((e) => {
      if (handleErrorRef.current) handleErrorRef.current(e);
      else setError(e?.response?.data?.error || e.message);
    });
  }, []);

  useEffect(() => {
    load();
    const timer = setInterval(load, 30000);
    return () => clearInterval(timer);
  }, [load]);

  const ack = () => {
    axios.post('/terraform/v1/ffmpeg/forward/secret', { action: 'alerts-ack' }, {
      headers: Token.loadBearerHeader(),
    }).then(load).catch((e) => (handleErrorRef.current ? handleErrorRef.current(e) : setError(e.message)));
  };

  const enableNotify = () => {
    Notification.requestPermission().then((p) => setNotifyState(p));
  };

  const kind = (k) => t(`forward.alertKind.${k}`, {defaultValue: k});
  // Plain bootstrap classes: the component is rendered by the console page but imported by tests
  // without reactstrap available, and every other diagnostics component follows the same rule.
  const badge = (cls, text) => <span className={`badge bg-${cls}`}>{text}</span>;
  const severity = (s) => ({
    critical: badge('danger', t('console.alertSeverityCritical')),
    warning: badge('warning text-dark', t('console.alertSeverityWarning')),
    info: badge('secondary', t('console.alertSeverityInfo')),
  }[s] || badge('secondary', s));

  return <>
    <div className="d-flex align-items-center gap-2 mb-2 flex-wrap">
      {badge(state.unread > 0 ? 'danger' : 'success', t('console.alertUnread', {count: state.unread}))}
      {notifyState === 'granted'
        ? <span className="small text-muted">{t('console.alertNotifyOn')}</span>
        : notifyState === 'unsupported'
          ? <span className="small text-muted">{t('console.alertNotifyUnsupported')}</span>
          : <button type="button" className="btn btn-sm btn-outline-secondary" onClick={enableNotify}>{t('console.alertEnableNotify')}</button>}
      <button type="button" className="btn btn-sm btn-outline-primary" onClick={load}>{t('console.alertRefresh')}</button>
      <button type="button" className="btn btn-sm btn-outline-secondary" onClick={ack} disabled={state.unread === 0}>
        {t('console.alertAck')}
      </button>
      <span className="small text-muted">{t('console.alertNotifyHint')}</span>
    </div>
    {error && <div className="small text-danger">{error}</div>}
    {state.alerts.length === 0
      ? <div className="text-center text-muted small py-2">{t('console.alertEmpty')}</div>
      : <div className="table-responsive"><table className="table table-sm mb-1">
        <thead>
          <tr className="small text-muted">
            <th>{t('console.alertTime')}</th>
            <th>{t('console.alertTarget')}</th>
            <th>{t('console.alertKind')}</th>
            <th>{t('console.alertSeverity')}</th>
            <th>{t('console.alertMessage')}</th>
            <th className="text-end">{t('console.alertCount')}</th>
          </tr>
        </thead>
        <tbody>
          {state.alerts.map((a) => (
            <tr key={a.id || `${a.platform}-${a.kind}-${a.at}`} className="small">
              <td className="text-nowrap text-muted">{(a.lastAt || a.at) ? new Date(a.lastAt || a.at).toLocaleString() : ''}</td>
              <td className="text-nowrap">{a.label || a.platform || t('console.alertProgram')}</td>
              <td className="text-nowrap">{kind(a.kind)}</td>
              <td className="text-nowrap">{severity(a.severity)}</td>
              <td>{a.message}</td>
              <td className="text-end">{a.count || 1}</td>
            </tr>
          ))}
        </tbody>
      </table></div>}
  </>;
}
