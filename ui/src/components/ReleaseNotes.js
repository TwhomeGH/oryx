import React from "react";
import axios from "axios";
import { Badge } from "react-bootstrap";
import { useTranslation } from "react-i18next";
import releaseNotes from "../resources/release-notes.json";
import { Token } from "../utils";

// 版本紀錄: the console page reads the compact JSON generated from docs/change-history.md. The
// running version comes from the existing versions endpoint so the user can see which entry is
// "current"; no extra backend endpoint or storage is needed.
export default function ReleaseNotes() {
  const {t} = useTranslation();
  const [current, setCurrent] = React.useState("");

  React.useEffect(() => {
    axios.post('/terraform/v1/mgmt/versions', {}, {headers: Token.loadBearerHeader()})
      .then(res => setCurrent(String(res.data?.data?.version || '').replace(/^v/, '')))
      .catch(() => {});
  }, []);

  const releases = Array.isArray(releaseNotes.releases) ? releaseNotes.releases : [];

  return (<>
    <div className="text-muted small mb-3">{t('console.releasePageHint')}</div>
    {releases.length === 0 && <div className="text-muted small">{t('console.releaseEmpty')}</div>}
    {releases.map(r => {
      const version = String(r.version || '');
      const isCurrent = current && version.replace(/^v/, '') === current;
      const highlights = Array.isArray(r.highlights) ? r.highlights : [];
      const changes = Array.isArray(r.changes) ? r.changes : [];
      return (
        <div className="card mb-3" key={version}>
          <div className="card-body">
            <div className="d-flex align-items-center flex-wrap gap-2">
              <h5 className="mb-0">{version}</h5>
              {isCurrent && <Badge bg="success">{t('console.releaseCurrent')}</Badge>}
              <span className="text-muted small">{r.date}</span>
            </div>
            {r.title && <div className="mt-2">{r.title}</div>}
            {r.core && (r.core.srs || r.core.valkey) && (
              <div className="small text-muted mt-2 d-flex flex-wrap gap-3">
                {r.core.srs && (
                  <span>
                    <strong>{t('console.releaseSrsCore')}</strong>{' '}
                    <code>{r.core.srs.image}</code>{r.core.srs.version ? ` (${r.core.srs.version})` : ''}
                  </span>
                )}
                {r.core.valkey && (
                  <span>
                    <strong>{t('console.releaseValkey')}</strong>{' '}
                    <code>{r.core.valkey.image}</code>{r.core.valkey.version ? ` (${r.core.valkey.version})` : ''}
                  </span>
                )}
              </div>
            )}
            {highlights.length > 0 && (
              <ul className="mt-2 mb-2">
                {highlights.map((item, idx) => <li key={idx}>{item}</li>)}
              </ul>
            )}
            {changes.length > 0 && (
              <details className="mt-2">
                <summary className="small text-muted cursor-pointer">
                  {t('console.releaseAllChanges', {count: changes.length})}
                </summary>
                <ul className="small mt-2 mb-0">
                  {changes.map((item, idx) => <li key={idx}>{item}</li>)}
                </ul>
              </details>
            )}
          </div>
        </div>
      );
    })}
    <div className="small">
      <a href="https://twhomegh.github.io/oryx/changelog/" target="_blank" rel="noreferrer">
        {t('console.releaseFullHistory')}
      </a>
    </div>
  </>);
}
