import React from "react";
import axios from "axios";
import { Badge, Table } from "react-bootstrap";
import { useTranslation } from "react-i18next";

// Build identity. The product version is a source constant, so revision and channel are the only
// way to tell which build a running container actually is. Shown in 元件管理 so version identity
// lives next to the other components instead of in the stream diagnostics accordion.
export default function BuildInfo() {
  const { t } = useTranslation();
  const [versions, setVersions] = React.useState();

  React.useEffect(() => {
    axios.get('/terraform/v1/mgmt/versions')
      .then(res => setVersions(res.data.data))
      .catch(() => {});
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

  if (!versions) {
    return <div className="text-muted small">{t('console.buildLoading')}</div>;
  }

  return (
    <Table size="sm" borderless responsive className="small mb-0">
      <tbody>
        <tr>
          <td className="text-muted" style={{width: 110}}>{t('console.buildVersion')}</td>
          <td>
            <code>v{versions.version}</code> {channelBadge(versions.buildChannel)}
            {versions.revision && versions.revision.startsWith('dev-') &&
              <span className="text-warning small ms-2">{t('console.buildUnstamped')}</span>}
          </td>
        </tr>
        <tr>
          <td className="text-muted">{t('console.buildRevision')}</td>
          <td style={{wordBreak: 'break-all'}}><code>{versions.revision || '—'}</code></td>
        </tr>
        <tr>
          <td className="text-muted">{t('console.buildBuildTime')}</td>
          <td>{versions.buildTime
            ? <span title={versions.buildTime}>{new Date(versions.buildTime).toLocaleString()}</span>
            : '—'}</td>
        </tr>
        <tr>
          <td className="text-muted">{t('console.buildStarted')}</td>
          <td>{versions.startedAt} <span className="text-muted">（{uptimeText(versions.uptimeSec)}）</span></td>
        </tr>
        <tr>
          <td className="text-muted">{t('console.buildRuntime')}</td>
          <td>{versions.goVersion} · {versions.os}/{versions.arch}</td>
        </tr>
        <tr>
          <td className="text-muted">{t('console.buildTimezone')}</td>
          <td>{versions.timezone || '—'}</td>
        </tr>
        <tr>
          <td className="text-muted">{t('console.buildSrs')}</td>
          <td>
            {versions.srsVersion || '—'}{versions.srsSource && versions.srsSource !== 'upstream' ? ` (${versions.srsSource})` : ''}
            {versions.srsImage && <span className="text-muted small"> · {versions.srsImage}</span>}
          </td>
        </tr>
      </tbody>
    </Table>
  );
}
