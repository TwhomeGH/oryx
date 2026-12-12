//
// Copyright (c) 2022-2024 Winlin
//
// SPDX-License-Identifier: MIT
//
import React from "react";
import { Accordion, Alert, Container, Form, Button, Tab, Row, Col, Nav, Spinner, Stack, Badge, Table } from "react-bootstrap";
import { Clipboard, Token } from "../utils";
import axios from "axios";

import { useSearchParams } from "react-router-dom";
import { SecretInput } from "../components/SecretInput";
import TipText from "../components/TipText";

import { SrsErrorBoundary } from "../components/SrsErrorBoundary";
import { useTranslation } from "react-i18next";
import { TutorialsButton, useTutorials } from "../components/TutorialsButton";
import moment from "moment";
import PopoverConfirm from "../components/PopoverConfirm";
import { OpenAISecretSettings } from "../components/OpenAISettings";
import { useApiErrorHandler } from "../useApiErrorHandler.js";

export default function Systems() {
  return (
    <SrsErrorBoundary>
      <SystemsImpl />
    </SrsErrorBoundary>
  );
}

function SystemsImpl() {
  const [searchParams] = useSearchParams();
  const [defaultActiveTab, setDefaultActiveTab] = React.useState();

  React.useEffect(() => {
    const tab = searchParams.get('tab') || 'auth';
    console.log(`?tab=auth|https|hls|beian|limits|llm|streams|callback|api, current=${tab}, Select the tab to render`);
    setDefaultActiveTab(tab);
  }, [searchParams]);

  return (<>
    {
      defaultActiveTab &&
      <SettingsImpl2 defaultActiveTab={defaultActiveTab} />
    }
  </>);
}

// Disk capacity of the platform data dir, to correlate "out of space" with failures.
function SettingDisk() {
  const [disk, setDisk] = React.useState();
  const handleError = useApiErrorHandler();
  const { t } = useTranslation();

  const refresh = React.useCallback(() => {
    axios.post('/terraform/v1/mgmt/disk/query', {
    }, {
      headers: Token.loadBearerHeader(),
    }).then(res => {
      setDisk(res.data.data);
      console.log(`Disk: query ok, ${JSON.stringify(res.data.data)}`);
    }).catch(handleError);
  }, [handleError]);

  React.useEffect(() => { refresh(); }, [refresh]);

  const gb = (b) => (Number.isFinite(b) ? (b / 1024 / 1024 / 1024).toFixed(1) : '—');
  const variant = (p) => (p >= 95 ? 'danger' : p >= 85 ? 'warning' : 'success');

  return (
    <Accordion defaultActiveKey={["1"]} alwaysOpen>
      <Accordion.Item eventKey="1">
        <Accordion.Header>{t('settings.diskTitle')}</Accordion.Header>
        <Accordion.Body>
          {!disk && <div className="text-muted">{t('settings.diskLoading')}</div>}
          {disk && <>
            <Table size="sm" borderless>
              <tbody>
                {(disk.filesystems || []).map((fs) => (
                  <tr key={fs.name}>
                    <td>
                      {t(`settings.diskFs.${fs.name}`)} {fs.virtual && <Badge bg="secondary">{t('settings.diskVirtualBadge')}</Badge>}
                      <div className="text-muted small">{fs.path}</div>
                    </td>
                    <td><Badge bg={variant(fs.percent)}>{fs.percent.toFixed(1)}%</Badge></td>
                    <td>
                      {t('settings.diskFree')}: <b>{gb(fs.effectiveFreeBytes)} GB</b> / {gb(fs.totalBytes)} GB
                      {fs.virtual && <div className="text-muted small">{t('settings.diskVirtual')}</div>}
                    </td>
                  </tr>
                ))}
              </tbody>
            </Table>
            <div className="text-muted small mt-2">{t('settings.diskNote')}</div>
            <Button className="mt-2" variant="secondary" size="sm" onClick={() => refresh()}>
              {t('settings.diskRefresh')}
            </Button>
          </>}
        </Accordion.Body>
      </Accordion.Item>
    </Accordion>
  );
}

// GPU state, to tell whether the encoder is actually working (and which engine is busy).
function SettingGPU() {
  const [gpu, setGpu] = React.useState();
  const handleError = useApiErrorHandler();
  const { t } = useTranslation();

  const refreshGpu = React.useCallback(() => {
    axios.post('/terraform/v1/mgmt/gpu/query', {}, {headers: Token.loadBearerHeader()})
      .then(res => setGpu(res.data.data)).catch(handleError);
  }, [handleError]);

  React.useEffect(() => {
    refreshGpu();
    const timer = setInterval(refreshGpu, 10000);
    return () => clearInterval(timer);
  }, [refreshGpu]);

  return (
    <Accordion defaultActiveKey={["1"]} alwaysOpen>
      <Accordion.Item eventKey="1">
        <Accordion.Header>{t('settings.gpuTitle')}</Accordion.Header>
        <Accordion.Body>
          {!gpu && <div className="text-muted">{t('settings.gpuLoading')}</div>}
          {gpu && !gpu.available && <div className="text-muted">{t('settings.gpuNone')}</div>}
          {gpu && gpu.available && <>
            <div>{gpu.name}</div>
            <div className="my-2 d-flex flex-wrap gap-2">
              <Badge bg={gpu.utilPct >= 90 ? 'danger' : gpu.utilPct >= 70 ? 'warning' : 'success'}>
                {t('settings.gpuUtil')}: {gpu.utilPct}%
              </Badge>
              <Badge bg={gpu.encUtilPct >= 90 ? 'danger' : gpu.encUtilPct >= 70 ? 'warning' : 'secondary'}>
                {t('settings.gpuEnc')}: {gpu.encUtilPct}%
              </Badge>
              <Badge bg={gpu.decUtilPct >= 90 ? 'danger' : gpu.decUtilPct >= 70 ? 'warning' : 'secondary'}>
                {t('settings.gpuDec')}: {gpu.decUtilPct}%
              </Badge>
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
            {gpu.processes && gpu.processes.length > 0 && <>
              <div className="small mt-2">{t('settings.gpuProcs')}</div>
              <Table size="sm" borderless className="mb-0">
                <tbody>
                  {gpu.processes.map((p) => (
                    <tr key={`${p.pid}-${p.name}`}>
                      <td className="text-muted small">{p.pid}</td>
                      <td className="small text-truncate" style={{maxWidth: 320}}>{p.name}</td>
                      <td className="small text-end">{p.usedMB} MB</td>
                    </tr>
                  ))}
                </tbody>
              </Table>
            </>}
            <Button className="mt-2" variant="secondary" size="sm" onClick={() => refreshGpu()}>{t('settings.diskRefresh')}</Button>
          </>}
        </Accordion.Body>
      </Accordion.Item>
    </Accordion>
  );
}
// A non-clickable section header for the settings navigation.
function GroupLabel({ children }) {
  return <span className="text-muted small fw-bold text-uppercase d-block mt-3 px-3">{children}</span>;
}

function SettingsImpl2({ defaultActiveTab }) {
  const [activeTab, setActiveTab] = React.useState(defaultActiveTab);
  const setSearchParams = useSearchParams()[1];
  const { t } = useTranslation();

  const onSelectTab = React.useCallback((k) => {
    setSearchParams({ 'tab': k });
    setActiveTab(k);
  }, [setSearchParams]);

  const copyToClipboard = React.useCallback((e, text) => {
    e.preventDefault();

    Clipboard.copy(text).then(() => {
      alert(t('helper.copyOk'));
    }).catch((err) => {
      alert(`${t('helper.copyFail')} ${err}`);
    });
  }, [t]);

  return (
    <>
      <p></p>
      <Container fluid>
        <Tab.Container activeKey={activeTab} onSelect={(k) => onSelectTab(k)}>
          <Row>
            <Col xs={12} md={3} lg={2} className="mb-3">
              <Nav variant="pills" className="flex-column">
                <GroupLabel>{t('settings.groupAccount')}</GroupLabel>
                <Nav.Link eventKey="auth">{t('settings.tabAuth')}</Nav.Link>
                <Nav.Link eventKey="https">HTTPS</Nav.Link>
                <Nav.Link eventKey="api">OpenAPI</Nav.Link>

                <GroupLabel>{t('settings.groupEngine')}</GroupLabel>
                <Nav.Link eventKey="hls">HLS</Nav.Link>
                <Nav.Link eventKey="disk">{t('settings.tabDisk')}</Nav.Link>
          <Nav.Link eventKey="gpu">{t('settings.tabGpu')}</Nav.Link>
                <Nav.Link eventKey="streams">{t('settings.tabStreams')}</Nav.Link>
              <Nav.Link eventKey="slate">{t('settings.tabSlate')}</Nav.Link>

                <GroupLabel>{t('settings.groupIntegrations')}</GroupLabel>
                <Nav.Link eventKey="callback">{t('settings.tabCallback')}</Nav.Link>
                <Nav.Link eventKey="llm">{t('settings.tabLLM')}</Nav.Link>
                <Nav.Link eventKey="limits">{t('settings.tabLimits')}</Nav.Link>

                <GroupLabel>{t('settings.groupSite')}</GroupLabel>
                <Nav.Link eventKey="beian">{t('settings.tabFooter')}</Nav.Link>
              </Nav>
            </Col>
            <Col xs={12} md={9} lg={10}>
              <Tab.Content>
                <Tab.Pane eventKey="auth"><SettingAuth /></Tab.Pane>
                <Tab.Pane eventKey="https"><SettingHttps /></Tab.Pane>
                <Tab.Pane eventKey="hls"><SettingHighPerformanceHLS /></Tab.Pane>
                <Tab.Pane eventKey="disk"><SettingDisk /></Tab.Pane>
          <Tab.Pane eventKey="gpu"><SettingGPU /></Tab.Pane>
                <Tab.Pane eventKey="beian"><SettingBeian /></Tab.Pane>
                <Tab.Pane eventKey="limits"><SettingLimits /></Tab.Pane>
                <Tab.Pane eventKey="llm"><SettingLLM /></Tab.Pane>
                <Tab.Pane eventKey="streams"><SettingStreams /></Tab.Pane>
          <Tab.Pane eventKey="slate"><SettingForwardSlate /></Tab.Pane>
                <Tab.Pane eventKey="callback"><SettingCallback /></Tab.Pane>
                <Tab.Pane eventKey="api"><SettingOpenApi {...{ copyToClipboard }} /></Tab.Pane>
              </Tab.Content>
            </Col>
          </Row>
        </Tab.Container>
      </Container>
    </>
  );
}

function SettingHighPerformanceHLS() {
  const [noHlsCtx, setNoHlsCtx] = React.useState();
  const [hlsLL, setHlsLL] = React.useState();
  const [latencyMode, setLatencyMode] = React.useState('compat');
  const [hlsMaster, setHlsMaster] = React.useState();
  const handleError = useApiErrorHandler();
  const { t } = useTranslation();

  React.useEffect(() => {
    axios.post('/terraform/v1/mgmt/hphls/query', {
    }, {
      headers: Token.loadBearerHeader(),
    }).then(res => {
      setNoHlsCtx(res.data.data.noHlsCtx === true);
      console.log(`Status: Query ok, hlsDelivery=${JSON.stringify(res.data.data)}`);
    }).catch(handleError);
  }, [handleError, setNoHlsCtx]);

  const updateHlsDelivery = React.useCallback((e) => {
    e.preventDefault();

    axios.post('/terraform/v1/mgmt/hphls/update', {
      noHlsCtx: noHlsCtx,
    }, {
      headers: Token.loadBearerHeader(),
    }).then(res => {
      alert(t('helper.setOk'));
    }).catch(handleError);
  }, [handleError, noHlsCtx, t]);

  React.useEffect(() => {
    axios.post('/terraform/v1/mgmt/hlsll/query', {
    }, {
      headers: Token.loadBearerHeader(),
    }).then(res => {
      setHlsLL(res.data.data.hlsLowLatency === true);
      console.log(`Status: Query ok, hlsLowLatency=${JSON.stringify(res.data.data)}`);
    }).catch(handleError);
  }, [handleError, setHlsLL]);

  const updateHlsLL = React.useCallback((e) => {
    e.preventDefault();

    axios.post('/terraform/v1/mgmt/hlsll/update', {
      hlsLowLatency: hlsLL,
    }, {
      headers: Token.loadBearerHeader(),
    }).then(res => {
      alert(t('helper.setOk'));
    }).catch(handleError);
  }, [handleError, hlsLL, t]);

  React.useEffect(() => {
    axios.post('/terraform/v1/mgmt/srs/latency/query', {
    }, {
      headers: Token.loadBearerHeader(),
    }).then(res => {
      setLatencyMode(res.data.data.mode === 'low' ? 'low' : 'compat');
      console.log(`Status: Query ok, latencyMode=${JSON.stringify(res.data.data)}`);
    }).catch(handleError);
  }, [handleError]);

  const updateLatency = React.useCallback((e) => {
    e.preventDefault();

    axios.post('/terraform/v1/mgmt/srs/latency/update', {
      mode: latencyMode,
    }, {
      headers: Token.loadBearerHeader(),
    }).then(res => {
      alert(t('helper.setOk'));
    }).catch(handleError);
  }, [handleError, latencyMode, t]);

  React.useEffect(() => {
    axios.post('/terraform/v1/mgmt/srs/hls/query', {
    }, {
      headers: Token.loadBearerHeader(),
    }).then(res => {
      setHlsMaster(res.data.data.enabled === true);
      console.log(`Status: Query ok, hlsMaster=${JSON.stringify(res.data.data)}`);
    }).catch(handleError);
  }, [handleError]);

  const updateHlsMaster = React.useCallback((e) => {
    e.preventDefault();

    axios.post('/terraform/v1/mgmt/srs/hls/update', {
      enabled: hlsMaster,
    }, {
      headers: Token.loadBearerHeader(),
    }).then(res => {
      alert(t('helper.setOk'));
    }).catch(handleError);
  }, [handleError, hlsMaster, t]);

  return (
    <Accordion defaultActiveKey={['hlsMaster', '0', '1', '2']} alwaysOpen>
      <Accordion.Item eventKey="hlsMaster">
        <Accordion.Header>{t('settings.hlsMasterTitle')}</Accordion.Header>
        <Accordion.Body>
          <Form>
            <Form.Text className="text-muted d-block mb-2">{t('settings.hlsMasterDesc')}</Form.Text>
            <Form.Group className="mb-3" controlId="formHlsMasterCheckbox">
              <Form.Check type="checkbox" label={t('settings.hlsMasterTip')} checked={!!hlsMaster} onChange={(e) => setHlsMaster(e.target.checked)} />
            </Form.Group>
            <div className="text-muted small mb-2">{t('settings.reloadHint')}</div>
            <Button variant="primary" type="submit" onClick={(e) => updateHlsMaster(e)}>
              {t('helper.submit')}
            </Button>
          </Form>
        </Accordion.Body>
      </Accordion.Item>
      <Accordion.Item eventKey="0">
        <Accordion.Header>{t('settings.latencyTitle')}</Accordion.Header>
        <Accordion.Body>
          <Form>
            <Form.Text className="text-muted d-block mb-2">{t('settings.latencyTip')}</Form.Text>
            <Form.Check type="radio" id="latencyCompat" name="latencyMode" className="mb-1"
              label={t('settings.latencyCompat')} checked={latencyMode === 'compat'} onChange={() => setLatencyMode('compat')} />
            <Form.Check type="radio" id="latencyLow" name="latencyMode" className="mb-1"
              label={t('settings.latencyLow')} checked={latencyMode === 'low'} onChange={() => setLatencyMode('low')} />
            <div className="text-muted small mb-2">{t('settings.reloadHint')}</div>
            <Button variant="primary" type="submit" onClick={(e) => updateLatency(e)}>
              {t('helper.submit')}
            </Button>
          </Form>
        </Accordion.Body>
      </Accordion.Item>
      <Accordion.Item eventKey="1">
        <Accordion.Header>{t('settings.nginxHlsTitle')}</Accordion.Header>
        <Accordion.Body>
          <Form>
            <Form.Text className="text-muted d-block mb-2">{t('settings.nginxHlsDesc')}</Form.Text>
            <Form.Group className="mb-3" controlId="formNginxHlsCheckbox">
              <Form.Check type="checkbox" label={t('settings.nginxHlsTip')} checked={!!noHlsCtx} onChange={(e) => setNoHlsCtx(e.target.checked)} />
            </Form.Group>
            <div className="text-muted small mb-2">{t('settings.reloadHint')}</div>
            <Button variant="primary" type="submit" onClick={(e) => updateHlsDelivery(e)}>
              {t('helper.submit')}
            </Button>
          </Form>
        </Accordion.Body>
      </Accordion.Item>
      <Accordion.Item eventKey="2">
        <Accordion.Header>{t('settings.hlsLL')}</Accordion.Header>
        <Accordion.Body>
          <Form>
            <Form.Text className="text-muted d-block mb-2">{t('settings.hlsLLDesc')}</Form.Text>
            <Form.Group className="mb-3" controlId="formHlsLLCheckbox">
              <Form.Check type="checkbox" label={t('settings.hlsLLTip')} checked={!!hlsLL} onChange={(e) => setHlsLL(e.target.checked)} />
            </Form.Group>
            <div className="text-muted small mb-2">{t('settings.reloadHint')}</div>
            <Button variant="primary" type="submit" onClick={(e) => updateHlsLL(e)}>
              {t('helper.submit')}
            </Button>
          </Form>
        </Accordion.Body>
      </Accordion.Item>
    </Accordion>
  );
}

function SettingOpenApi({ copyToClipboard }) {
  const [apiSecret, setAPISecret] = React.useState();
  const handleError = useApiErrorHandler();
  const { t } = useTranslation();

  React.useEffect(() => {
    axios.post('/terraform/v1/mgmt/secret/query', {
    }, {
      headers: Token.loadBearerHeader(),
    }).then(res => {
      setAPISecret(res.data.data);
      console.log(`Status: Query ok, apiSecret=${JSON.stringify(res.data.data)}`);
    }).catch(handleError);
  }, [handleError]);

  const copyApiSecret = React.useCallback((e, apiSecret) => {
    copyToClipboard(e, apiSecret);
  }, [copyToClipboard]);

  // Rotating the platform API secret invalidates every existing bearer token, including this
  // browser's. The new value is written back to local storage in the same step so the operator is
  // not locked out, but other integrations must be updated by hand.
  // Diagnostic tokens: short-lived, read-only credentials for local scripts and other agents, so
  // the root secret does not have to be handed out for an investigation.
  const [diagTokens, setDiagTokens] = React.useState([]);
  const [diagToken, setDiagToken] = React.useState('');
  const [diagTTL, setDiagTTL] = React.useState('30');
  const [diagNote, setDiagNote] = React.useState('');
  const [diagBusy, setDiagBusy] = React.useState(false);
  const [diagError, setDiagError] = React.useState('');
  const loadDiagTokens = () => {
    axios.post('/terraform/v1/mgmt/diag/token/list', {}, {headers: Token.loadBearerHeader()})
      .then(res => setDiagTokens(res.data?.data?.tokens || []))
      .catch(() => {});
  };
  React.useEffect(() => { loadDiagTokens(); }, []);
  const createDiagToken = () => {
    setDiagBusy(true);
    setDiagError('');
    setDiagToken('');
    axios.post('/terraform/v1/mgmt/diag/token',
      {ttlMinutes: Number(diagTTL), note: diagNote}, {headers: Token.loadBearerHeader()})
      .then(res => {
        setDiagToken(res.data?.data?.token || '');
        setDiagNote('');
        loadDiagTokens();
      })
      .catch(e => setDiagError(e?.response?.data?.message || e?.message || String(e)))
      .finally(() => setDiagBusy(false));
  };
  const revokeDiagToken = (id) => {
    const body = id ? {id} : {all: true};
    if (!window.confirm(id ? t('openapi.diagRevokeConfirm') : t('openapi.diagRevokeAllConfirm'))) return;
    axios.post('/terraform/v1/mgmt/diag/token/revoke', body, {headers: Token.loadBearerHeader()})
      .then(() => loadDiagTokens())
      .catch(e => setDiagError(e?.response?.data?.message || e?.message || String(e)));
  };

  const [rotating, setRotating] = React.useState(false);
  const [resetDone, setResetDone] = React.useState(false);
  const [resetError, setResetError] = React.useState('');
  const resetApiSecret = () => {
    if (!window.confirm(t('openapi.secretResetConfirm'))) return;
    setRotating(true);
    setResetDone(false);
    setResetError('');
    axios.post('/terraform/v1/mgmt/secret/update', {}, {headers: Token.loadBearerHeader()})
      .then(res => {
        const next = res.data.data;
        setAPISecret(next);
        Token.updateBearer(next);
        setResetDone(true);
      })
      .catch(e => setResetError(e?.response?.data?.message || e?.message || String(e)))
      .finally(() => setRotating(false));
  };

  const curlCode = `
curl ${window.location.protocol}//${window.location.host}/terraform/v1/hooks/srs/secret/query \\
  -X POST -H 'Authorization: Bearer ${apiSecret}' \\
  -H 'Content-Type: application/json' --data '{}'
  `;

  const jQueryCode = `
$.ajax({
  url: '${window.location.protocol}//${window.location.host}/terraform/v1/hooks/srs/secret/query',
  type: 'POST',
  headers: {
    "Authorization": "Bearer ${apiSecret}",
  },
  dataType: 'json',
  contentType: "application/json",
  data: {}, 
  success: function () {},
  error: function () {},
});
  `;

  return (
    <Accordion defaultActiveKey={["0", "1", "2", "3", "4"]} alwaysOpen>
      <Accordion.Item eventKey="0">
        <Accordion.Header>{t('openapi.title')}</Accordion.Header>
        <Accordion.Body>
          <div>
            {t('openapi.summary')}
          </div>
          <ul>
            <li> {t('openapi.usage1')} </li>
            <li> {t('openapi.usage2')} </li>
            <li> {t('openapi.usage3')} </li>
          </ul>
        </Accordion.Body>
      </Accordion.Item>
      <Accordion.Item eventKey="1">
        <Accordion.Header>{t('openapi.secret')}</Accordion.Header>
        <Accordion.Body>
          <Form>
            <Form.Group className="mb-3">
              <Form.Label>ApiSecret</Form.Label>
              <Form.Text> * {t('openapi.secretTip')}</Form.Text>
              <Form.Control as="input" type='input' rows={1} defaultValue={apiSecret} readOnly={true} />
            </Form.Group>
            <Button variant="primary" type="submit" className="me-2" onClick={(e) => copyApiSecret(e, apiSecret)}>
              {t('openapi.secretCopy')}
            </Button>
            <Button variant="outline-danger" type="button" disabled={rotating}
              onClick={() => resetApiSecret()}>
              {rotating ? t('openapi.secretResetting') : t('openapi.secretReset')}
            </Button>
            <Form.Text className="d-block mt-2 text-muted">{t('openapi.secretResetWarning')}</Form.Text>
            {resetError && <Alert variant="danger" className="mt-2 mb-0">{resetError}</Alert>}
            {resetDone && <Alert variant="success" className="mt-2 mb-0">{t('openapi.secretResetDone')}</Alert>}

            <hr />
            <h6>{t('openapi.diagTitle')}</h6>
            <div className="text-muted small mb-2">{t('openapi.diagHint')}</div>
            <Row className="g-2 align-items-end">
              <Col xs="auto">
                <Form.Label className="small mb-1">{t('openapi.diagTTL')}</Form.Label>
                <Form.Select size="sm" value={diagTTL} onChange={(e) => setDiagTTL(e.target.value)}>
                  <option value="5">5</option>
                  <option value="15">15</option>
                  <option value="30">30</option>
                  <option value="60">60</option>
                  <option value="120">120</option>
                </Form.Select>
              </Col>
              <Col>
                <Form.Label className="small mb-1">{t('openapi.diagNote')}</Form.Label>
                <Form.Control size="sm" type="text" value={diagNote} maxLength={120}
                  placeholder={t('openapi.diagNotePlaceholder')}
                  onChange={(e) => setDiagNote(e.target.value)} />
              </Col>
              <Col xs="auto">
                <Button size="sm" variant="primary" disabled={diagBusy} onClick={createDiagToken}>
                  {diagBusy ? t('openapi.diagCreating') : t('openapi.diagCreate')}
                </Button>
              </Col>
            </Row>
            {diagError && <Alert variant="danger" className="mt-2 mb-0">{diagError}</Alert>}
            {diagToken && (
              <Alert variant="success" className="mt-2 mb-0">
                <div className="small mb-1">{t('openapi.diagTokenOnce')}</div>
                <code style={{wordBreak: 'break-all'}}>{diagToken}</code>
                <div className="mt-2">
                  <Button size="sm" variant="outline-success"
                    onClick={(e) => copyToClipboard(e, diagToken)}>{t('openapi.secretCopy')}</Button>
                </div>
              </Alert>
            )}
            <Table size="sm" className="mt-3 mb-1 align-middle">
              <thead>
                <tr>
                  <th>{t('openapi.diagColID')}</th>
                  <th>{t('openapi.diagColNote')}</th>
                  <th>{t('openapi.diagColExpires')}</th>
                  <th>{t('openapi.diagColUses')}</th>
                  <th></th>
                </tr>
              </thead>
              <tbody>
                {diagTokens.length === 0 && (
                  <tr><td colSpan={5} className="text-muted small">{t('openapi.diagEmpty')}</td></tr>
                )}
                {diagTokens.map((d) => (
                  <tr key={d.id} className="small">
                    <td><code>{d.id}</code></td>
                    <td>{d.note || '—'}</td>
                    <td>{d.expiresAt ? new Date(d.expiresAt).toLocaleString() : '—'}
                      {!d.active && <Badge bg="secondary" className="ms-1">{t('openapi.diagExpired')}</Badge>}</td>
                    <td>{d.uses || 0}</td>
                    <td className="text-nowrap">
                      <Button size="sm" variant="outline-danger" onClick={() => revokeDiagToken(d.id)}>
                        {t('openapi.diagRevoke')}
                      </Button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </Table>
            {diagTokens.length > 0 && (
              <Button size="sm" variant="outline-secondary" onClick={() => revokeDiagToken('')}>
                {t('openapi.diagRevokeAll')}
              </Button>
            )}
          </Form>
        </Accordion.Body>
      </Accordion.Item>
      <Accordion.Item eventKey="2">
        <Accordion.Header>{t('openapi.apiPublishSecret')}</Accordion.Header>
        <Accordion.Body>
          <RunOpenAPI apiSecret={apiSecret} api='/terraform/v1/hooks/srs/secret/query' />
        </Accordion.Body>
      </Accordion.Item>
      <Accordion.Item eventKey="3">
        <Accordion.Header>{t('openapi.apiPublishSecret2')}</Accordion.Header>
        <Accordion.Body>
          <pre>{curlCode}</pre>
          <Button variant="primary" type="submit" onClick={(e) => copyApiSecret(e, curlCode)}>
            {t('openapi.curlCopy')}
          </Button>
        </Accordion.Body>
      </Accordion.Item>
      <Accordion.Item eventKey="4">
        <Accordion.Header>{t('openapi.apiPublishSecret3')}</Accordion.Header>
        <Accordion.Body>
          <pre>{jQueryCode}</pre>
          <Button variant="primary" type="submit" onClick={(e) => copyApiSecret(e, jQueryCode)}>
            {t('openapi.codeCopy')}
          </Button>
        </Accordion.Body>
      </Accordion.Item>
    </Accordion>
  );
}

function SettingCallback() {
  const handleError = useApiErrorHandler();
  const [config, setConfig] = React.useState();
  const [activeKey, setActiveKey] = React.useState();

  React.useEffect(() => {
    axios.post('/terraform/v1/mgmt/hooks/query', {
    }, {
      headers: Token.loadBearerHeader(),
    }).then(res => {
      const data = res.data.data;

      setConfig(data);
      if (data.all) {
        setActiveKey('2');
      } else {
        setActiveKey('1');
      }
      console.log(`Hooks: Query ok, ${JSON.stringify(data)}`);
    }).catch(handleError);
  }, [handleError]);

  if (!activeKey) return <></>;
  return <SettingCallbackImpl {...{
    activeKey, defaultEnabled: config?.all, defaultConf: config
  }} />;
}

function SettingCallbackImpl({ activeKey, defaultEnabled, defaultConf }) {
  const defaultUrl = `${window.location.protocol}//${window.location.host}/terraform/v1/mgmt/hooks/example?fail=false`;
  const handleError = useApiErrorHandler();
  const { t } = useTranslation();
  const [target, setTarget] = React.useState(defaultConf.target || defaultUrl);
  const [opaque, setOpaque] = React.useState(defaultConf.opaque);
  const [allEvents, setAllEvents] = React.useState(defaultEnabled);
  const [task, setTask] = React.useState();

  React.useEffect(() => {
    const refreshTask = () => {
      axios.post('/terraform/v1/mgmt/hooks/query', {
      }, {
        headers: Token.loadBearerHeader(),
      }).then(res => {
        const task = res.data.data;
        if (task?.req) task.req = JSON.parse(task.req);
        if (task?.res) task.res = JSON.parse(task.res);
        setTask(task);
        console.log(`Hooks: Query task ${JSON.stringify(task)}`);
      }).catch(handleError);
    };

    refreshTask();
    const timer = setInterval(() => refreshTask(), 10 * 1000);
    return () => clearInterval(timer);
  }, [handleError, setTask]);

  const onUpdateCallback = React.useCallback((e) => {
    e.preventDefault();

    axios.post('/terraform/v1/mgmt/hooks/apply', {
      all: !!allEvents, target, opaque,
    }, {
      headers: Token.loadBearerHeader(),
    }).then(res => {
      alert(t('helper.setOk'));
      console.log(`Hooks apply ok, all=${allEvents}, target=${target}, opaque=${opaque}, response=${JSON.stringify(res.data.data)}`);
    }).catch(handleError);
  }, [handleError, t, allEvents, target, opaque]);

  return <Accordion defaultActiveKey={[activeKey]} alwaysOpen>
    <Accordion.Item eventKey="0">
      <Accordion.Header>{t('cb.title')}</Accordion.Header>
      <Accordion.Body>
        <div>
          {t('cb.summary')}
          <p></p>
        </div>
        <p>Usage:</p>
        <ul>
          <li> {t('cb.usage1')} </li>
          <li> {t('cb.usage2')} </li>
        </ul>
      </Accordion.Body>
    </Accordion.Item>
    <Accordion.Item eventKey="1">
      <Accordion.Header>{t('cb.setting')}</Accordion.Header>
      <Accordion.Body>
        <Form>
          <Form.Group className="mb-3">
            <Form.Label>{t('cb.target')}</Form.Label>
            <Form.Text>* {t('cb.target2')}</Form.Text>
            <Form.Control as="input" placeholder='For example: http://your-server/callback' defaultValue={target}
              onChange={(e) => setTarget(e.target.value)} />
          </Form.Group>
          <Form.Group className="mb-3">
            <Form.Label>{t('cb.opaque')}</Form.Label>
            <Form.Text>* {t('cb.opaque2')}</Form.Text>
            <Form.Control as="input" placeholder='For example: authentication secret for hooks' defaultValue={opaque}
              onChange={(e) => setOpaque(e.target.value)} />
          </Form.Group>
          <Form.Group className="mb-3" controlId="formCbAllCheckbox">
            <Form.Label>{t('cb.event')}</Form.Label>
            <Form.Text>
              * {t('cb.event2')}: &nbsp;
              <a href={t('helper.doc') + '#http-callback-on_publish'} target='_blank' rel='noreferrer'>publish,</a> &nbsp;
              <a href={t('helper.doc') + '#http-callback-on_unpublish'} target='_blank' rel='noreferrer'>unpublish,</a> &nbsp;
              <a href={t('helper.doc') + '#http-callback-on_record_begin'} target='_blank' rel='noreferrer'>on_record_begin,</a> &nbsp;
              <a href={t('helper.doc') + '#http-callback-on_record_end'} target='_blank' rel='noreferrer'>on_record_end,</a> &nbsp;
              <a href={t('helper.doc') + '#http-callback-on_ocr'} target='_blank' rel='noreferrer'>on_ocr</a> &nbsp;
            </Form.Text>
            <Form.Check type="checkbox" checked={allEvents} label={t('cb.event3')}
              onChange={(e) => setAllEvents(e.target.checked)} />
          </Form.Group>
          <Button variant="primary" type="submit" onClick={(e) => onUpdateCallback(e)}>
            {t('settings.footerSubmit')}
          </Button>
        </Form>
      </Accordion.Body>
    </Accordion.Item>
    <Accordion.Item eventKey="2">
      <Accordion.Header>{t('cb.show')}</Accordion.Header>
      <Accordion.Body>
        <Stack gap={1}>
          <div>
            <Badge bg={allEvents ? 'success' : 'secondary'}>
              {allEvents ? t('cb.active') : t('cb.inactive')}
            </Badge>
          </div>
          <div>{t('cb.show2')}</div>
          <div>{t('cb.target')}: {target}</div>
          <div>
            {t('cb.req')}:
            <pre>{task?.req && JSON.stringify(task.req, null, 2)}</pre>
          </div>
          <div>
            {t('cb.res')}:
            <pre>{task?.res && JSON.stringify(task.res, null, 2)}</pre>
          </div>
        </Stack>
      </Accordion.Body>
    </Accordion.Item>
  </Accordion>;
}

function SettingStreams() {
  const handleError = useApiErrorHandler();
  const { t } = useTranslation();
  const [streams, setStreams] = React.useState();
  const [refresh, setRefresh] = React.useState(false);

  React.useEffect(() => {
    axios.post('/terraform/v1/mgmt/streams/query', {
    }, {
      headers: Token.loadBearerHeader(),
    }).then(res => {
      if (res.data.data?.streams?.length) {
        setStreams(res.data.data.streams.map((e) => {
          return { ...e, update: moment(e.update) };
        }));
      } else {
        setStreams(null);
      }
      console.log(`Streams: refresh=${refresh}, query ${JSON.stringify(res.data.data)}`);
    }).catch(handleError);
  }, [handleError, setStreams, refresh]);

  const removeStream = React.useCallback((stream) => {
    axios.post('/terraform/v1/mgmt/streams/kickoff', {
      vhost: stream.vhost, app: stream.app, stream: stream.stream,
    }, {
      headers: Token.loadBearerHeader(),
    }).then(res => {
      setRefresh(!refresh);
      console.log(`Streams: kickoff ${JSON.stringify(res.data.data)}`);
    }).catch(handleError);
  }, [handleError, refresh, setRefresh]);

  return (
    <Accordion defaultActiveKey={["1"]} alwaysOpen>
      <Accordion.Item eventKey="1">
        <Accordion.Header>{t('settings.activeStreams')}</Accordion.Header>
        <Accordion.Body>
          {!streams && "No streams"}
          {streams && <Table striped bordered hover>
            <thead>
              <tr>
                <th>#</th>
                <th>URL</th>
                <th>Server</th>
                <th>Client</th>
                <th>Updated</th>
                <th>Actions</th>
              </tr>
            </thead>
            <tbody>
              {streams && streams.map((stream, index) => {
                return <tr key={`${stream.app}/${stream.stream}`} className="mb-3">
                  <td>{index + 1}</td>
                  <td>{stream.app}/{stream.stream}</td>
                  <td>{stream.server_id}</td>
                  <td>{stream.client_id}</td>
                  <td>{stream.update.format('YYYY-MM-DD HH:mm:ss')}</td>
                  <td>
                    <PopoverConfirm placement='top' trigger={<a href='#!'>{t('helper.kickoff')}</a>} onClick={() => removeStream(stream)}>
                      <p>{t('settings.kickoff')}</p>
                    </PopoverConfirm>
                  </td>
                </tr>;
              })}
            </tbody>
          </Table>}
        </Accordion.Body>
      </Accordion.Item>
    </Accordion>
  );
}

function SettingLLM() {
  const { t } = useTranslation();
  const handleError = useApiErrorHandler();

  const [aiSecretKey, setAiSecretKey] = React.useState();
  const [aiBaseURL, setAiBaseURL] = React.useState();
  const [aiOrganization, setAiOrganization] = React.useState();

  React.useEffect(() => {
    axios.post('/terraform/v1/mgmt/openai/query', null, {
      headers: Token.loadBearerHeader(),
    }).then(res => {
      const data = res.data.data;
      setAiSecretKey(data.aiSecretKey);
      setAiBaseURL(data.aiBaseURL);
      setAiOrganization(data.aiOrganization);
      console.log(`Setting: Query open ai ok, data=${JSON.stringify(data)}`);
    }).catch(handleError);
  }, [handleError, setAiSecretKey, setAiBaseURL, setAiOrganization]);

  const updateOpenAI = React.useCallback((e) => {
    e.preventDefault();

    axios.post('/terraform/v1/mgmt/openai/update', {
      aiSecretKey, aiBaseURL, aiOrganization,
    }, {
      headers: Token.loadBearerHeader(),
    }).then(res => {
      alert(t('helper.setOk'));
      console.log(`Setting: Update open ai ok`);
    }).catch(handleError);
  }, [t, handleError, aiSecretKey, aiBaseURL, aiOrganization]);

  return <>
    <Accordion defaultActiveKey={["1"]} alwaysOpen>
      <Accordion.Item eventKey="1">
        <Accordion.Header>{t('settings.openaiTitle')}</Accordion.Header>
        <Accordion.Body>
          <Form>
            <OpenAISecretSettings {...{
              baseURL: aiBaseURL, setBaseURL: setAiBaseURL,
              secretKey: aiSecretKey, setSecretKey: setAiSecretKey,
              organization: aiOrganization, setOrganization: setAiOrganization,
            }} />
            <p></p>
            <Button variant="primary" type="submit" onClick={(e) => updateOpenAI(e)}>
              {t('helper.submit')}
            </Button>
          </Form>
        </Accordion.Body>
      </Accordion.Item>
    </Accordion>
  </>;
}

function SettingLimits() {
  const handleError = useApiErrorHandler();
  const { t } = useTranslation();
  const [vLiveBitrate, setVLiveBitrate] = React.useState();
  const [ipCameraBitrate, setIpCameraBitrate] = React.useState();

  React.useEffect(() => {
    axios.post('/terraform/v1/mgmt/limits/query', {
    }, {
      headers: Token.loadBearerHeader(),
    }).then(res => {
      if (res.data.data?.vlive) setVLiveBitrate(res.data.data.vlive);
      if (res.data.data?.camera) setIpCameraBitrate(res.data.data.camera);
      console.log(`Limits: query ${JSON.stringify(res.data.data)}`);
    }).catch(handleError);
  }, [handleError, setVLiveBitrate, setIpCameraBitrate]);

  const updateLimits = React.useCallback((e) => {
    e.preventDefault();

    axios.post('/terraform/v1/mgmt/limits/update', {
      vlive: parseInt(vLiveBitrate), camera: parseInt(ipCameraBitrate),
    }, {
      headers: Token.loadBearerHeader(),
    }).then(res => {
      alert(t('helper.setOk'));
    }).catch(handleError);
  }, [handleError, vLiveBitrate, ipCameraBitrate, t]);

  return (
    <Accordion defaultActiveKey={["1"]} alwaysOpen>
      <Accordion.Item eventKey="1">
        <Accordion.Header>{t('settings.limitsTitle')}</Accordion.Header>
        <Accordion.Body>
          <Form>
            <Form.Text className="text-muted d-block mb-2">{t('settings.limitsDesc')}</Form.Text>
            <Form.Group className="mb-3">
              <Form.Label>{t('settings.limitsVLive')}</Form.Label>
              <Form.Text> * in Kbps</Form.Text>
              <Form.Control as="input" defaultValue={vLiveBitrate} onChange={(e) => setVLiveBitrate(e.target.value)} />
            </Form.Group>
            <Form.Group className="mb-3">
              <Form.Label>{t('settings.limitsCamera')}</Form.Label>
              <Form.Text> * in Kbps</Form.Text>
              <Form.Control as="input" defaultValue={ipCameraBitrate} onChange={(e) => setIpCameraBitrate(e.target.value)} />
            </Form.Group>
            <Button variant="primary" type="submit" onClick={(e) => updateLimits(e)}>
              {t('helper.submit')}
            </Button>
          </Form>
        </Accordion.Body>
      </Accordion.Item>
    </Accordion>
  );
}

function SettingBeian() {
  const [beian, setBeian] = React.useState();
  const [siteTitle, setSiteTitle] = React.useState();
  const handleError = useApiErrorHandler();
  const { t } = useTranslation();

  React.useEffect(() => {
    axios.get('/terraform/v1/mgmt/beian/query')
      .then(res => {
        setSiteTitle(res.data.data.title);
        setBeian(res.data.data.icp);
        console.log(`Beian: query ${JSON.stringify(res.data.data)}`);
      }).catch(handleError);
  }, [handleError]);

  // Update the footer for beian.
  const updateBeian = React.useCallback((e) => {
    e.preventDefault();

    axios.post('/terraform/v1/mgmt/beian/update', {
      beian: 'icp', text: beian,
    }, {
      headers: Token.loadBearerHeader(),
    }).then(res => {
      alert(t('settings.footer'));
    }).catch(handleError);
  }, [handleError, beian, t]);

  // Update the title for site.
  const updateSiteTitle = React.useCallback((e) => {
    e.preventDefault();

    axios.post('/terraform/v1/mgmt/beian/update', {
      beian: 'title', text: siteTitle,
    }, {
      headers: Token.loadBearerHeader(),
    }).then(res => {
      alert(t('settings.header'));
    }).catch(handleError);
  }, [handleError, siteTitle, t]);

  return (
    <Accordion defaultActiveKey={["1", "2"]} alwaysOpen>
      <Accordion.Item eventKey="1">
        <Accordion.Header>{t('settings.footerTitle')}</Accordion.Header>
        <Accordion.Body>
          <Form>
            <Form.Group className="mb-3">
              <Form.Label>{t('settings.footerIcp')}</Form.Label>
              <Form.Control as="input" defaultValue={beian} placeholder={t('settings.footerHolder')} onChange={(e) => setBeian(e.target.value)} />
            </Form.Group>
            <Button variant="primary" type="submit" onClick={(e) => updateBeian(e)}>
              {t('settings.footerSubmit')}
            </Button>
          </Form>
        </Accordion.Body>
      </Accordion.Item>
      <Accordion.Item eventKey="2">
        <Accordion.Header>{t('settings.headerTitle')}</Accordion.Header>
        <Accordion.Body>
          <Form>
            <Form.Group className="mb-3">
              <Form.Label>{t('settings.headerIcp')}</Form.Label>
              <Form.Control as="input" defaultValue={siteTitle} placeholder={t('settings.headerHolder')} onChange={(e) => setSiteTitle(e.target.value)} />
            </Form.Group>
            <Button variant="primary" type="submit" onClick={(e) => updateSiteTitle(e)}>
              {t('settings.headerSubmit')}
            </Button>
          </Form>
        </Accordion.Body>
      </Accordion.Item>
    </Accordion>
  );
}

function SettingAuth() {
  const [secret, setSecret] = React.useState();
  const [allowNoAuth, setAllowNoAuth] = React.useState();
  const [noAuth, setNoAuth] = React.useState();
  const [searchParams] = useSearchParams();
  const handleError = useApiErrorHandler();
  const { t } = useTranslation();

  React.useEffect(() => {
    const allowNoAuth = searchParams.get('allow-noauth') === 'true';
    console.log(`?allow-noauth=true|false, current=${allowNoAuth}, Whether allow disable auth`);
    setAllowNoAuth(allowNoAuth);
  }, [searchParams]);

  React.useEffect(() => {
    axios.post('/terraform/v1/hooks/srs/secret/query', {
    }, {
      headers: Token.loadBearerHeader(),
    }).then(res => {
      setSecret(res.data.data.publish);
      console.log(`Status: Query ok, secret=${JSON.stringify(res.data.data)}`);
    }).catch(handleError);
  }, [handleError]);

  const updateSecret = React.useCallback((e) => {
    e.preventDefault();

    if (!secret) {
      alert(t('settings.secretNoValue'));
      return;
    }

    axios.post('/terraform/v1/hooks/srs/secret/update', {
      secret,
    }, {
      headers: Token.loadBearerHeader(),
    }).then(res => {
      alert(t('settings.secretOk'));
      console.log(`Secret: Update ok`);
    }).catch(handleError);
  }, [handleError, secret, t]);

  const updateNoAuth = React.useCallback((e) => {
    axios.post('/terraform/v1/hooks/srs/secret/disable', {
      pubNoAuth: !!noAuth,
    }, {
      headers: Token.loadBearerHeader(),
    }).then(res => {
      alert(t('helper.setOk'));
      console.log(`Disable: Update ok, noAuth=${noAuth}`);
    }).catch(handleError);
  }, [handleError, t, noAuth])

  return (
    <Accordion defaultActiveKey={["0"]} alwaysOpen>
      <Accordion.Item eventKey="0">
        <Accordion.Header>{t('settings.authTitle')}</Accordion.Header>
        <Accordion.Body>

          <Form onSubmit={(e) => updateSecret(e, true)}>
            <div className="mb-3">
              <span>{t('settings.authSecret')}</span>
              <TipText> {t('settings.authSecretTip')}</TipText>
              <SecretInput
                value={secret}
                onChange={(val) => setSecret(val)}
              />

            </div>
            <Button variant="primary" type="submit">
              {t('settings.authSubmit')}
            </Button>
          </Form>

        </Accordion.Body>
      </Accordion.Item>
      {allowNoAuth && <>
        <Accordion.Item eventKey="1">
          <Accordion.Header>{t('settings.noAuthTitle')}</Accordion.Header>
          <Accordion.Body>
            <Form.Group className="mb-3" controlId="formDisableAuthCheckbox">
              <Form.Check type="checkbox" label={t('settings.noAuthTips')} checked={!!noAuth} onChange={(e) => setNoAuth(e.target.checked)} />
            </Form.Group>
            <Button variant="primary" type="submit" onClick={(e) => updateNoAuth(e)}>
              {t('helper.submit')}
            </Button>
          </Accordion.Body>
        </Accordion.Item>
      </>}
    </Accordion>
  );
}

function SettingHttps() {
  const [config, setConfig] = React.useState({});
  const [loading, setLoading] = React.useState(true);
  const handleError = useApiErrorHandler();

  React.useEffect(() => {
    setLoading(true);

    axios.post('/terraform/v1/mgmt/cert/query', {
    }, {
      headers: Token.loadBearerHeader(),
    }).then(res => {
      setConfig(res?.data?.data || {});
      console.log(`SSL: Query ok, provider=${res?.data?.data?.provider}`);
    }).catch(handleError).finally(setLoading);
  }, [handleError, setLoading, setConfig]);

  return !loading ? <SettingHttpsImpl config={config} /> : <></>;
}

function SettingHttpsImpl({ config }) {
  const [key, setKey] = React.useState(config.key);
  const [crt, setCrt] = React.useState(config.crt);
  const [domain, setDomain] = React.useState(config.domain);
  const [operating, setOperating] = React.useState(false);
  const handleError = useApiErrorHandler();
  const { t } = useTranslation();

  const domainRegex = React.useMemo(() => {
    return /^(?=.{1,253})(?:(?!-)[A-Za-z0-9-]{1,63}(?<!-)\.?)+[A-Za-z]{2,6}$/;
  }, []);

  React.useEffect(() => {
    if (!domainRegex.test(window.location.hostname)) return;
    if (domain) return;
    setDomain(window.location.hostname);
  }, [domain, domainRegex, setDomain]);

  const sslTutorials = useTutorials('ssl');

  const updateSSL = React.useCallback(async (e) => {
    e.preventDefault();

    if (!key || !crt) {
      alert(t('settings.sslNoFile'));
      return;
    }

    setOperating(true);

    axios.post('/terraform/v1/mgmt/ssl', {
      key, crt,
    }, {
      headers: Token.loadBearerHeader(),
    }).then(res => {
      alert(t('settings.sslOk'));
      console.log(`SSL: Update ok`);
    }).catch(handleError).finally(setOperating);
  }, [handleError, key, crt, t, setOperating]);

  const requestLetsEncrypt = React.useCallback((e) => {
    e.preventDefault();

    const port = window.location.port;
    if (port && port !== '80' && port !== '3000') {
      return alert(`${t('settings.sslInvalidPort')} ${port} (${window.location.host})`);
    }

    if (!domainRegex.test(window.location.hostname)) {
      return alert(`${t('settings.sslInvalidHost')} "${window.location.hostname}", ${t('settings.sslInvalidHost3')}`);
    }

    if (!domain) {
      return alert(t('settings.sslNoDomain'));
    }

    if (!domainRegex.test(domain)) {
      return alert(t('settings.sslInvalidDomain'));
    }

    if (window.location.hostname !== domain) {
      return alert(`${t('settings.sslInvalidHost')} "${window.location.hostname}", ${t('settings.sslInvalidHost2')} "${domain}"`);
    }

    setOperating(true);

    axios.post('/terraform/v1/mgmt/letsencrypt', {
      domain,
    }, {
      headers: Token.loadBearerHeader(),
    }).then(res => {
      alert(t('settings.sslLetsOk'));
      console.log(`SSL: Let's Encrypt SSL ok`);
    }).catch(handleError).finally(setOperating);
  }, [handleError, domain, t, setOperating, domainRegex]);

  const defaultKey = config?.provider === 'ssl' ? '1' : '0';
  return (
    <Accordion defaultActiveKey={[defaultKey]} alwaysOpen>
      <Accordion.Item eventKey="0">
        <Accordion.Header>{t('settings.letsTitle')}</Accordion.Header>
        <Accordion.Body>
          <Form>
            <Form.Group className="mb-3">
              <Form.Label>{t('settings.letsDomain')}</Form.Label>
              <Form.Text> * {t('settings.letsDomainTip')}</Form.Text>
              <Form.Control as="input" defaultValue={domain} onChange={(e) => setDomain(e.target.value)} />
            </Form.Group>
            <Button variant="primary" type="submit" disabled={operating} onClick={(e) => requestLetsEncrypt(e)}>
              {t('settings.letsDomainSubmit')}
            </Button> &nbsp;
            <TutorialsButton prefixLine={true} tutorials={sslTutorials} /> &nbsp;
            {operating && <Spinner animation="border" variant="success" style={{ verticalAlign: 'middle' }} />}
          </Form>
        </Accordion.Body>
      </Accordion.Item>
      <Accordion.Item eventKey="1">
        <Accordion.Header>{t('settings.sslFileTitle')}</Accordion.Header>
        <Accordion.Body>
          <Form>
            <Form.Group className="mb-3">
              <Form.Label>{t('settings.sslFileKey')}</Form.Label>
              <Form.Text> * {t('settings.sslFileKeyTip')}</Form.Text>
              <Form.Control as="textarea" rows={5} defaultValue={key} onChange={(e) => setKey(e.target.value)} />
            </Form.Group>
            <Form.Group className="mb-3">
              <Form.Label>{t('settings.sslFileCert')}</Form.Label>
              <Form.Text> * {t('settings.sslFileCertTip')}</Form.Text>
              <Form.Control as="textarea" rows={5} defaultValue={crt} onChange={(e) => setCrt(e.target.value)} />
            </Form.Group>
            <Button variant="primary" type="submit" disabled={operating} onClick={(e) => updateSSL(e)}>
              {t('settings.sslFileSubmit')}
            </Button> &nbsp;
            <TutorialsButton prefixLine={true} tutorials={sslTutorials} /> &nbsp;
            {operating && <Spinner animation="border" variant="success" style={{ verticalAlign: 'middle' }} />}
          </Form>
        </Accordion.Body>
      </Accordion.Item>
    </Accordion>
  );
}

function RunOpenAPI(props) {
  const [showResult, setShowResult] = React.useState();
  const { t } = useTranslation();
  const { apiSecret, api, data } = props;

  const onClick = React.useCallback((e) => {
    e.preventDefault();
    setShowResult(!showResult);
  }, [showResult]);

  if (!apiSecret) {
    return (
      <div>
        {t('openapi.secretEmpty')}<code>{t('openapi.secret')}</code>
      </div>
    );
  }

  return (
    <Form>
      <Form.Group className="mb-3">
        <Form.Label>URL</Form.Label>
        <Form.Control as="textarea" rows={1} defaultValue={`POST ${api}`} readOnly={true} />
      </Form.Group>
      <Form.Group className="mb-3">
        <Form.Label>Headers</Form.Label>
        <Form.Control as="textarea" rows={1} defaultValue={`Authorization: Bearer ${apiSecret}`} readOnly={true} />
      </Form.Group>
      {data &&
        <Form.Group className="mb-3">
          <Form.Label>Body</Form.Label>
          <Form.Control as="textarea" rows={5} defaultValue={JSON.stringify(data, null, 2)} readOnly={true} />
          <pre>

          </pre>
        </Form.Group>
      }
      <Form.Group className="mb-3">
        {showResult && <SrsErrorBoundary><OpenAPIResult {...props} /></SrsErrorBoundary>}
      </Form.Group>
      <Button variant="primary" type="submit" onClick={(e) => onClick(e)}>
        {showResult ? 'Reset' : 'Try it out'}
      </Button> &nbsp;
    </Form>
  );
}

function OpenAPIResult({ apiSecret, api, data }) {
  const [openAPIRes, setOpenAPIRes] = React.useState();
  const handleError = useApiErrorHandler();

  React.useEffect(() => {
    axios.post(api, data, {
      headers: {
        'Authorization': `Bearer ${apiSecret}`,
      }
    }).then(res => {
      setOpenAPIRes(res.data);
      console.log(`OpenAPI: Run api=${api} ok, data=${JSON.stringify(res.data.data)}`);
    }).catch(handleError);
  }, [handleError, apiSecret, api, data]);

  return (
    <>
      <Form.Label>Response</Form.Label>
      <pre>
        {JSON.stringify(openAPIRes, null, 2)}
      </pre>
    </>
  );
}


// The fallback slate shown while a forwarded source is offline: the clock's timezone, the
// explanatory text, and an optional policy to stop a forward after the source has been offline.
function SettingForwardSlate() {
  const {t} = useTranslation();
  const handleError = useApiErrorHandler();
  const [conf, setConf] = React.useState();
  const [saving, setSaving] = React.useState();
  const [saved, setSaved] = React.useState();
  const [master, setMaster] = React.useState();

  React.useEffect(() => {
    axios.post('/terraform/v1/ffmpeg/forward/slate', {action: 'query'}, {
      headers: Token.loadBearerHeader(),
    }).then(res => setConf(res.data.data)).catch(handleError);
    axios.post('/terraform/v1/ffmpeg/forward/enabled', {action: 'query'}, {
      headers: Token.loadBearerHeader(),
    }).then(res => setMaster(res.data.data?.enabled !== false)).catch(handleError);
  }, [handleError]);

  const updateMaster = (enabled) => {
    axios.post('/terraform/v1/ffmpeg/forward/enabled', {action: 'update', enabled: !!enabled}, {
      headers: Token.loadBearerHeader(),
    }).then(res => setMaster(res.data.data?.enabled !== false)).catch(handleError);
  };

  if (!conf) return <Spinner animation="border" size="sm" />;

  const save = () => {
    setSaving(true); setSaved(false);
    axios.post('/terraform/v1/ffmpeg/forward/slate', {...conf, action: 'update'}, {
      headers: Token.loadBearerHeader(),
    }).then(res => { setConf(res.data.data); setSaved(true); }).catch(handleError).finally(() => setSaving(false));
  };

  return (<>
    <h6>{t('settings.forwardMasterTitle')}</h6>
    <Form.Check type="checkbox" id="forward-master"
      label={t('settings.forwardMaster')} checked={!!master} onChange={e => updateMaster(e.target.checked)} />
    <Form.Text className="text-muted d-block mb-3">{t('settings.forwardMasterHint')}</Form.Text>
    <hr/>
    <h6>{t('settings.failoverTitle')}</h6>
    <p className="text-muted small">{t('settings.failoverHint')}</p>
    <Form.Group className="mb-3">
      <Form.Check inline type="radio" name="forward-failover" id="forward-failover-hold"
        label={t('settings.failoverHold')} checked={(conf.failover || 'hold') === 'hold'}
        onChange={() => setConf({...conf, failover: 'hold'})} />
      <Form.Check inline type="radio" name="forward-failover" id="forward-failover-slate"
        label={t('settings.failoverSlate')} checked={conf.failover === 'slate'}
        onChange={() => setConf({...conf, failover: 'slate'})} />
      <Form.Text className="text-muted d-block">{t('settings.failoverEffect')}</Form.Text>
    </Form.Group>
    <hr/>
    <h6>{t('settings.slateTitle')}</h6>
    <p className="text-muted small">{t('settings.slateHint')}</p>
    <Form.Group className="mb-3">
      <Form.Label>{t('settings.slateTZ')}</Form.Label>
      <Form.Control as="input" value={conf.tz || ''} placeholder="Asia/Taipei"
        onChange={e => setConf({...conf, tz: e.target.value})} />
      <Form.Text className="text-muted">{t('settings.slateTZHint')}</Form.Text>
    </Form.Group>
    <Form.Group className="mb-3">
      <Form.Label>{t('settings.slateText')}</Form.Label>
      <Form.Control as="textarea" rows={2} value={conf.text || ''}
        onChange={e => setConf({...conf, text: e.target.value})} />
      <Form.Text className="text-muted">{t('settings.slateTextHint')}</Form.Text>
    </Form.Group>
    <Form.Group className="mb-3">
      <Form.Check type="checkbox" label={t('settings.slateOfflineStop')} checked={!!conf.offlineStopEnabled}
        onChange={e => setConf({...conf, offlineStopEnabled: e.target.checked})} />
      <Form.Text className="text-muted">{t('settings.slateOfflineStopHint')}</Form.Text>
    </Form.Group>
    <Form.Group className="mb-3">
      <Form.Check type="checkbox" label={t('settings.sourceArchive')} checked={!!conf.sourceArchive}
        onChange={e => setConf({...conf, sourceArchive: e.target.checked})} />
      <Form.Text className="text-muted">{t('settings.sourceArchiveHint')}</Form.Text>
    </Form.Group>
    <Form.Group className="mb-3">
      <Form.Label>{t('settings.rescaleTitle')}</Form.Label>
      <div className="d-flex gap-3 flex-wrap">
        <Form.Check inline type="radio" name="forward-rescale" id="forward-rescale-auto"
          label={t('settings.rescaleAuto')} checked={(conf.timelineRescaleMode || 'auto') === 'auto'}
          onChange={() => setConf({...conf, timelineRescaleMode: 'auto'})} />
        <Form.Check inline type="radio" name="forward-rescale" id="forward-rescale-off"
          label={t('settings.rescaleOff')} checked={conf.timelineRescaleMode === 'off'}
          onChange={() => setConf({...conf, timelineRescaleMode: 'off'})} />
        <Form.Check inline type="radio" name="forward-rescale" id="forward-rescale-manual"
          label={t('settings.rescaleManual')} checked={conf.timelineRescaleMode === 'manual'}
          onChange={() => setConf({...conf, timelineRescaleMode: 'manual'})} />
      </div>
      <Form.Text className="text-muted d-block">{t('settings.rescaleHint')}</Form.Text>
      {conf.timelineRescaleMode === 'manual' && (
        <div className="mt-2 d-flex gap-2 align-items-center">
          <Form.Control as="input" type="number" step="0.01" min="0.5" max="2" style={{maxWidth: 140}}
            value={conf.timelineRescaleRate || 1}
            onChange={e => setConf({...conf, timelineRescaleRate: Number(e.target.value) || 1})} />
          <span className="small text-muted">{t('settings.rescaleManualHint')}</span>
        </div>
      )}
    </Form.Group>
    <Form.Group className="mb-3">
      <Form.Label>{t('settings.slateOfflineMinutes')}</Form.Label>
      <Form.Control as="input" type="number" min="1" max="1440" disabled={!conf.offlineStopEnabled}
        value={conf.offlineStopMinutes || 5} onChange={e => setConf({...conf, offlineStopMinutes: Number(e.target.value) || 5})} />
    </Form.Group>
    <Form.Group className="mb-3">
      <Form.Label>{t('settings.keyframeSeconds')}</Form.Label>
      <Form.Control as="input" type="number" min="1" max="10"
        value={conf.keyframeSeconds || 2} onChange={e => setConf({...conf, keyframeSeconds: Number(e.target.value) || 2})} />
      <Form.Text className="text-muted">{t('settings.keyframeSecondsHint')}</Form.Text>
    </Form.Group>
    <Form.Group className="mb-3">
      <Form.Label>{t('settings.outputRate')}</Form.Label>
      <div className="d-flex gap-3 align-items-center flex-wrap">
        <Form.Check inline type="radio" name="outputRateMode" label={t('settings.outputRateAuto')}
          checked={(conf.outputRateMode || 'auto') === 'auto'}
          onChange={() => setConf({...conf, outputRateMode: 'auto'})} />
        <Form.Check inline type="radio" name="outputRateMode" label={t('settings.outputRateFixed')}
          checked={conf.outputRateMode === 'fixed'}
          onChange={() => setConf({...conf, outputRateMode: 'fixed', outputRate: conf.outputRate || 30})} />
        <Form.Select style={{width: 130}} disabled={(conf.outputRateMode || 'auto') !== 'fixed'}
          value={conf.outputRate || 30}
          onChange={e => setConf({...conf, outputRate: Number(e.target.value)})}>
          {[23.976, 24, 25, 29.97, 30, 50, 59.94, 60, 120].map(v => <option key={v} value={v}>{v} fps</option>)}
        </Form.Select>
        <Form.Control style={{width: 110}} type="number" min="1" max="240" step="0.001"
          disabled={(conf.outputRateMode || 'auto') !== 'fixed'}
          value={conf.outputRate || 30}
          onChange={e => setConf({...conf, outputRate: Number(e.target.value)})} />
      </div>
      <Form.Text className="text-muted">{t('settings.outputRateHint')}</Form.Text>
    </Form.Group>
    <Form.Group className="mb-3">
      <Form.Label>{t('settings.outputBitrate')}</Form.Label>
      <Form.Control as="input" type="number" min="1" max="50"
        value={conf.outputBitrateMbps || 6}
        onChange={e => setConf({...conf, outputBitrateMbps: Number(e.target.value) || 6})} />
      <Form.Text className="text-muted">{t('settings.outputBitrateHint')}</Form.Text>
    </Form.Group>
    <Form.Group className="mb-3">
      <Form.Label>{t('settings.normalizeMode')}</Form.Label>
      <Form.Select value={conf.normalizeMode || 'auto'}
        onChange={e => setConf({...conf, normalizeMode: e.target.value, normalize: e.target.value !== 'off'})}>
        <option value="auto">{t('settings.normalizeModeAuto')}</option>
        <option value="passthrough">{t('settings.normalizeModePassthrough')}</option>
        <option value="cfr">{t('settings.normalizeModeCfr')}</option>
        <option value="off">{t('settings.normalizeModeOff')}</option>
      </Form.Select>
      <Form.Text className="text-muted">{t('settings.normalizeModeHint')}</Form.Text>
      {(conf.normalizeMode || 'auto') === 'cfr' && (
        <div className="mt-2 small text-warning">{t('settings.normalizeCfrWarning')}</div>
      )}
      {(conf.normalizeMode || 'auto') !== 'off' && (
        <>
          <div className="mt-2 small text-muted">{t('settings.normalizeArgsPreview')}</div>
          <pre className="small bg-body-tertiary p-2 rounded mb-0" style={{whiteSpace: 'pre-wrap'}}>
{`-fflags +genpts -fps_mode cfr -c:v h264_nvenc|libx264 -preset ${(conf.outputPresets || {}).nvenc || 'p4'} -tune hq -profile:v high -rc vbr -cq ${conf.outputCQ || 21} -b:v ${conf.outputBitrateMbps || 6}M -maxrate ${conf.outputBitrateMbps || 6}M -bufsize ${(conf.outputBitrateMbps || 6) * 2}M -g <keyframeSeconds × 來源 fps> -keyint_min <同 g> -sc_threshold 0 -c:a aac -b:a 128k -ar 44100`}
          </pre>
        </>
      )}
    </Form.Group>
    <Form.Group className="mb-3">
      <Form.Label>{t('settings.outputCQ')}</Form.Label>
      <Form.Control as="input" type="number" min="1" max="51"
        value={conf.outputCQ || 21}
        onChange={e => setConf({...conf, outputCQ: Number(e.target.value) || 21})} />
      <Form.Text className="text-muted">{t('settings.outputCQHint')}</Form.Text>
    </Form.Group>
    <Form.Group className="mb-3">
      <Form.Label>{t('settings.outputPresetNvenc')}</Form.Label>
      <Form.Select
        value={(conf.outputPresets || {}).nvenc || 'p4'}
        onChange={e => setConf({...conf, outputPresets: {...(conf.outputPresets || {}), nvenc: e.target.value}})}>
        {['p1', 'p2', 'p3', 'p4', 'p5', 'p6', 'p7'].map(v => <option key={v} value={v}>{v}</option>)}
      </Form.Select>
      <Form.Text className="text-muted">{t('settings.outputPresetNvencHint')}</Form.Text>
    </Form.Group>
    <Form.Group className="mb-3">
      <Form.Label>{t('settings.outputPresetX264')}</Form.Label>
      <Form.Select
        value={(conf.outputPresets || {}).x264 || 'veryfast'}
        onChange={e => setConf({...conf, outputPresets: {...(conf.outputPresets || {}), x264: e.target.value}})}>
        {['ultrafast', 'superfast', 'veryfast', 'faster', 'fast', 'medium', 'slow', 'slower', 'veryslow'].map(v => <option key={v} value={v}>{v}</option>)}
      </Form.Select>
      <Form.Text className="text-muted">{t('settings.outputPresetX264Hint')}</Form.Text>
    </Form.Group>
    <Form.Group className="mb-3">
      <Form.Label>{t('settings.outputTuneNvenc')}</Form.Label>
      <Form.Select
        value={(conf.outputTunes || {}).nvenc || 'hq'}
        onChange={e => setConf({...conf, outputTunes: {...(conf.outputTunes || {}), nvenc: e.target.value}})}>
        {['none', 'hq', 'll', 'ull', 'lossless'].map(v => <option key={v} value={v}>{v}</option>)}
      </Form.Select>
      <Form.Text className="text-muted">{t('settings.outputTuneNvencHint')}</Form.Text>
    </Form.Group>
    <Form.Group className="mb-3">
      <Form.Label>{t('settings.outputTuneX264')}</Form.Label>
      <Form.Select
        value={(conf.outputTunes || {}).x264 || 'none'}
        onChange={e => setConf({...conf, outputTunes: {...(conf.outputTunes || {}), x264: e.target.value}})}>
        {['none', 'film', 'animation', 'grain', 'stillimage', 'fastdecode', 'zerolatency', 'psnr', 'ssim'].map(v => <option key={v} value={v}>{v}</option>)}
      </Form.Select>
      <Form.Text className="text-muted">{t('settings.outputTuneX264Hint')}</Form.Text>
    </Form.Group>
    <Form.Group className="mb-3">
      <Form.Label>{t('settings.endText')}</Form.Label>
      <Form.Control as="input" type="text" maxLength="200"
        value={conf.endText || ''}
        onChange={e => setConf({...conf, endText: e.target.value})} />
      <Form.Text className="text-muted">{t('settings.endTextHint')}</Form.Text>
    </Form.Group>
    <Form.Group className="mb-3">
      <Form.Label>{t('settings.endGraceSeconds')}</Form.Label>
      <Form.Control as="input" type="number" min="1" max="600"
        value={conf.endGraceSeconds || 60}
        onChange={e => setConf({...conf, endGraceSeconds: Number(e.target.value) || 60})} />
      <Form.Text className="text-muted">{t('settings.endGraceSecondsHint')}</Form.Text>
    </Form.Group>
    <Button variant="primary" disabled={saving} onClick={save}>{t('settings.slateSave')}</Button>
    {saved && <span className="ms-2 text-success">{t('settings.slateSaved')}</span>}
  </>);
}