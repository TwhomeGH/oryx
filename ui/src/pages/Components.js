//
// Copyright (c) 2022-2024 Winlin
//
// SPDX-License-Identifier: MIT
//
import Container from "react-bootstrap/Container";
import React from "react";
import {Token} from "../utils";
import axios from "axios";
import {Row, Col, Card, Badge, Button, Table} from "react-bootstrap";
import moment from "moment";
import {SrsErrorBoundary} from "../components/SrsErrorBoundary";
import {useTranslation} from "react-i18next";
import {SrsEnvContext} from "../components/SrsEnvContext";

export default function Components() {
  return (
    <SrsErrorBoundary>
      <ComponentsImpl />
    </SrsErrorBoundary>
  );
}

function ComponentsImpl() {
  const [status, setStatus] = React.useState();
  const [caps, setCaps] = React.useState();
  const {t} = useTranslation();
  const env = React.useContext(SrsEnvContext)[0];

  React.useEffect(() => {
    const refreshMgmtStatus = () => {
      axios.post('/terraform/v1/mgmt/status', {
      }, {
        headers: Token.loadBearerHeader(),
      }).then(res => {
        const status = res.data.data;

        // Normally state.
        setStatus(status);

        console.log(`${moment().format()}: Status: Query ok, status=${JSON.stringify(status)}`);
      }).catch(e => {
        console.log('ignore any error during status', e);
      });
    };

    refreshMgmtStatus();
    const timer = setInterval(() => refreshMgmtStatus(), 10 * 1000);
    return () => clearInterval(timer);
  }, [setStatus, env]);

  // Probe the SRS core capabilities once on mount; manual refresh by button,
  // because each probe spawns several srs -t processes.
  const refreshCapabilities = React.useCallback(() => {
    axios.post('/terraform/v1/mgmt/core/capabilities', {}, {
      headers: Token.loadBearerHeader(),
    }).then(res => {
      setCaps(res.data.data);
      console.log(`Capabilities: Query ok ${JSON.stringify(res.data.data)}`);
    }).catch(e => {
      console.log('ignore error during capabilities', e);
      setCaps(null);
    });
  }, []);

  React.useEffect(() => {
  refreshCapabilities();
  // eslint-disable-next-line react-hooks/exhaustive-deps
}, []);

// Probe ffmpeg encoders; the server caches the result, so this is cheap.
const [ffCaps, setFfCaps] = React.useState();
const refreshFfCaps = React.useCallback((force) => {
  axios.post('/terraform/v1/mgmt/ffmpeg/capabilities', {refresh: !!force}, {
    headers: Token.loadBearerHeader(),
  }).then(res => {
    setFfCaps(res.data.data);
  }).catch(e => {
    console.log('ignore error during ffmpeg capabilities', e);
  });
}, []);
  React.useEffect(() => {
    refreshFfCaps(false);
  }, [refreshFfCaps]);

  const [selftest, setSelftest] = React.useState(null);
  const [selftestBusy, setSelftestBusy] = React.useState(false);
  const refreshSelftest = React.useCallback(() => {
    axios.post('/terraform/v1/mgmt/core/selftest', {action: 'status'}, {
      headers: Token.loadBearerHeader(),
    }).then(res => {
      setSelftest(res.data?.data || null);
    }).catch(e => {
      console.log('ignore error during core selftest status', e);
    });
  }, []);
  const startSelftest = React.useCallback(() => {
    setSelftestBusy(true);
    axios.post('/terraform/v1/mgmt/core/selftest', {action: 'start'}, {
      headers: Token.loadBearerHeader(),
    }).then(res => {
      setSelftest(res.data?.data || null);
    }).catch(e => {
      console.log('core selftest start failed', e);
    }).finally(() => {
      setSelftestBusy(false);
    });
  }, []);
  React.useEffect(() => {
    refreshSelftest();
  }, [refreshSelftest]);
  React.useEffect(() => {
    if (!selftest?.running) return;
    const timer = setInterval(() => refreshSelftest(), 1000);
    return () => clearInterval(timer);
  }, [selftest?.running, refreshSelftest]);

  const selftestStepKeys = {
    'identity.versions': 'coms.stVersions',
    'identity.summaries': 'coms.stSummaries',
    'identity.binary': 'coms.stBinary',
    'config.http_hooks': 'coms.stConfigHooks',
    'config.http_remux': 'coms.stConfigRemux',
    'config.rtc_server': 'coms.stConfigRtcServer',
    'config.srt_server': 'coms.stConfigSrtServer',
    'config.min_latency': 'coms.stConfigMinLatency',
    'config.publish': 'coms.stConfigPublish',
    'config.play': 'coms.stConfigPlay',
    'publish.secret': 'coms.stPublishSecret',
    'publish.start': 'coms.stPublishStart',
    'publish.stream_listed': 'coms.stStreamListed',
    'publish.hook_active': 'coms.stHookActive',
    'publish.client_listed': 'coms.stClientListed',
    'publish.client_fields': 'coms.stClientFields',
    'play.http_flv': 'coms.stHttpFlv',
    'hls.segments': 'coms.stHlsSegments',
    'rtc.rtmp_to_rtc': 'coms.stRtcRtmpToRtc',
    'rtc.candidate': 'coms.stRtcCandidate',
    'teardown.kick': 'coms.stKick',
  };
  const selftestStepLabel = (id) => (selftestStepKeys[id] ? t(selftestStepKeys[id]) : id);
  const selftestVerdictMeta = {
    passed: {bg: 'success', key: 'coms.selftestVerdictPassed'},
    failed: {bg: 'danger', key: 'coms.selftestVerdictFailed'},
    running: {bg: 'info', key: 'coms.selftestVerdictRunning'},
  };
  const selftestVerdict = selftestVerdictMeta[selftest?.verdict] || null;

  const capabilityMeta = {
    rtmp: {label: 'coms.capRtmp', impact: 'coms.capRtmpImpact'},
    http_api: {label: 'coms.capHttpApi', impact: 'coms.capHttpApiImpact'},
    hooks: {label: 'coms.capHooks', impact: 'coms.capHooksImpact'},
    hls: {label: 'coms.capHls', impact: 'coms.capHlsImpact'},
    webrtc: {label: 'coms.capWebrtc', impact: 'coms.capWebrtcImpact'},
    srt: {label: 'coms.capSrt', impact: 'coms.capSrtImpact'},
    forward: {label: 'coms.capForward', impact: 'coms.capForwardImpact'},
  };
  const verdictMeta = {
    compatible: {bg: 'success', key: 'coms.verdictCompatible'},
    partial: {bg: 'warning', key: 'coms.verdictPartial'},
    incompatible: {bg: 'danger', key: 'coms.verdictIncompatible'},
  };
  const verdict = verdictMeta[caps?.verdict] || null;
  const capabilities = Array.isArray(caps?.capabilities) ? caps.capabilities : [];

  return (
    <>
      <Container fluid className="pt-3">
        <Row className="g-3">
          <Col xs={12} md={6} xl={3}>
            <Card className="h-100">
              <Card.Header>{t('coms.host')}</Card.Header>
              <Card.Body>
                <Card.Text as="div">
                  {t('coms.version')}: {status?.version} <br/>
                  {t('coms.stable')}: {status?.version}<br/>
                  {t('coms.latest')}: <a href={t('coms.versionLink')} target='_blank' rel='noreferrer'>{status?.version}</a>
                </Card.Text>
              </Card.Body>
            </Card>
          </Col>
          <Col xs={12} xl={6}>
            <Card className="h-100">
              <Card.Header className="d-flex align-items-center justify-content-between">
                <span>{t('coms.coreTitle')}</span>
                {verdict && <Badge bg={verdict.bg}>{t(verdict.key)}</Badge>}
              </Card.Header>
              <Card.Body className="d-flex flex-column">
                <Card.Text as="div" className="mb-2">
                  <div><strong>{caps?.coreLabel || 'SRS'}</strong> · {t('coms.srsVersion')}: {caps?.version || caps?.versionError || '-'}</div>
                  {caps?.image && (
                    <div className="small text-muted">
                      {t('coms.coreImage')}: {caps.image}{caps.source ? ` (${caps.source})` : ''}
                    </div>
                  )}
                  {verdict === 'partial' && <div className="small text-warning mt-1">{t('coms.verdictPartialHint')}</div>}
                  {caps?.verdict === 'incompatible' && <div className="small text-danger mt-1">{t('coms.verdictIncompatibleHint')}</div>}
                  {capabilities.length > 0 && (
                    <Table size="sm" borderless className="small mt-2 mb-1 align-middle">
                      <tbody>
                        {capabilities.map(c => {
                          const meta = capabilityMeta[c.id] || {};
                          return (
                            <tr key={c.id}>
                              <td className="ps-0">
                                <strong>{meta.label ? t(meta.label) : c.id}</strong>
                                {meta.impact && <div className="text-muted">{t(meta.impact)}</div>}
                              </td>
                              <td className="text-end text-nowrap">
                                <Badge bg={c.required ? 'danger' : 'secondary'}>{t(c.required ? 'coms.capRequired' : 'coms.capOptional')}</Badge>{' '}
                                <Badge bg={c.supported ? 'success' : (c.required ? 'danger' : 'warning')}>{t(c.supported ? 'coms.capSupported' : 'coms.capUnsupported')}</Badge>
                              </td>
                            </tr>
                          );
                        })}
                      </tbody>
                    </Table>
                  )}
                  {capabilities.some(c => !c.supported) && (
                    <div style={{fontSize: '0.8em', wordBreak: 'break-all'}}>
                      {capabilities.filter(c => !c.supported).map(c => `${c.id}: ${c.detail || '-'}`).join('; ')}
                    </div>
                  )}
                  {caps?.checkedAt && <div className="small text-muted mt-1">{t('coms.coreCheckedAt', {at: caps.checkedAt})}</div>}
                </Card.Text>
                <Button className="mt-auto align-self-start" size="sm" variant="outline-primary" onClick={refreshCapabilities}>{t('coms.refresh')}</Button>
              </Card.Body>
            </Card>
          </Col>
          <Col xs={12} xl={3}>
            <Card className="h-100">
              <Card.Header>{t('coms.ffTitle')}</Card.Header>
              <Card.Body className="d-flex flex-column">
                <Card.Text as="div" className="mb-2">
                  {t('coms.ffVersion')}: <span style={{wordBreak: 'break-all'}}>{ffCaps?.version || '-'}</span>
                  {ffCaps?.probing && <div style={{fontSize: '0.8em', marginTop: '4px'}}>{t('coms.ffProbing')}</div>}
                  {!!ffCaps?.devices?.length && (
                    <div className="d-flex flex-wrap gap-1 mt-1">
                      {ffCaps.devices.map(d => (
                        <Badge key={d.path} bg="info">{d.name}:{d.path}</Badge>
                      ))}
                    </div>
                  )}
                  <div className="d-flex flex-wrap gap-1 mt-1">
                    {(ffCaps?.encoders || []).map(c => (
                      <Badge key={c.name} bg={c.ok ? 'success' : 'danger'}>{c.name}</Badge>
                    ))}
                    {!ffCaps && <>-</>}
                  </div>
                  {!!ffCaps?.encoders?.some(c => !c.ok) && (
                    <div style={{fontSize: '0.8em', marginTop: '4px', wordBreak: 'break-all'}}>
                      {ffCaps.encoders.filter(c => !c.ok).map(c => `${c.name}: ${c.detail}`).join('; ')}
                    </div>
                  )}
                </Card.Text>
                <Button className="mt-auto align-self-start" size="sm" variant="outline-primary"
                  onClick={() => refreshFfCaps(true)}>{t('coms.refresh')}</Button>
              </Card.Body>
            </Card>
          </Col>
        </Row>
        <Row className="g-3 mt-1">
          <Col xs={12}>
            <Card>
              <Card.Header className="d-flex align-items-center justify-content-between">
                <span>{t('coms.selftestTitle')}</span>
                <div className="d-flex align-items-center gap-2">
                  {selftestVerdict && <Badge bg={selftestVerdict.bg}>{t(selftestVerdict.key)}</Badge>}
                  <Button size="sm" variant="outline-primary" disabled={!!selftest?.running || selftestBusy} onClick={startSelftest}>
                    {selftest?.running ? t('coms.selftestRunning') : t('coms.selftestStart')}
                  </Button>
                </div>
              </Card.Header>
              <Card.Body>
                <div className="text-muted small mb-2">{t('coms.selftestHint')}</div>
                {selftest?.running && <div className="small mb-2">{t('coms.selftestRunningHint')}</div>}
                {selftest && selftest.verdict !== 'none' && !selftest.running && (
                  <div className="small mb-2">
                    {t('coms.selftestSummary', {passed: selftest.passed || 0, failed: selftest.failed || 0, skipped: selftest.skipped || 0})}
                    {selftest.finishedAt && <> · {t('coms.selftestFinishedAt', {at: selftest.finishedAt})}</>}
                  </div>
                )}
                {Array.isArray(selftest?.steps) && selftest.steps.length > 0 && (
                  <Table size="sm" borderless responsive className="small mb-0 align-middle">
                    <tbody>
                      {selftest.steps.map((s, idx) => (
                        <tr key={`${s.id}-${idx}`}>
                          <td className="ps-0 text-nowrap" style={{width: '7rem'}}>
                            <Badge bg={s.skipped ? 'secondary' : (s.ok ? 'success' : 'danger')}>
                              {t(s.skipped ? 'coms.selftestStepSkipped' : (s.ok ? 'coms.selftestStepPassed' : 'coms.selftestStepFailed'))}
                            </Badge>
                          </td>
                          <td>
                            <strong>{selftestStepLabel(s.id)}</strong>
                            {s.detail && <div className="text-muted" style={{wordBreak: 'break-all'}}>{s.detail}</div>}
                          </td>
                          <td className="text-end text-muted text-nowrap">
                            {typeof s.durationMs === 'number' && s.durationMs > 0 ? `${s.durationMs} ms` : ''}
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </Table>
                )}
              </Card.Body>
            </Card>
          </Col>
        </Row>
      </Container>
    </>
  );
}

