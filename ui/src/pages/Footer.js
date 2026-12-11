//
// Copyright (c) 2022-2024 Winlin
//
// SPDX-License-Identifier: MIT
//
import React from "react";
import Container from "react-bootstrap/Container";
import axios from "axios";
import {SrsErrorBoundary} from "../components/SrsErrorBoundary";
import { useApiErrorHandler } from "../useApiErrorHandler.js";

export default function Footer() {
  return (
    <SrsErrorBoundary>
      <FooterImpl />
    </SrsErrorBoundary>
  );
}

function FooterImpl() {
  const [versions, setVersions] = React.useState();
  const [beian, setBeian] = React.useState();
  const handleError = useApiErrorHandler();

  React.useEffect(() => {
    axios.get('/terraform/v1/mgmt/versions')
      .then(res => setVersions(res.data)).catch(handleError);
  }, [handleError]);

  React.useEffect(() => {
    axios.get('/terraform/v1/mgmt/beian/query')
      .then(res => {
        setBeian(res.data.data);
        document.title = res.data.data.title || 'Oryx';
        console.log(`Beian: query ${JSON.stringify(res.data.data)}`);
      }).catch(handleError);
  }, [handleError]);

  return (
    <Container fluid>
      <p></p>
      <p className="text-center">
        <a href='https://github.com/ossrs/oryx' target='_blank' rel='noreferrer'>
          &copy;Oryx/v{versions?.data?.version}
        </a>
        {versions?.data?.revision && (
          <span className="text-muted" title={`build: ${versions.data.revision}${versions.data.buildTime ? ` @ ${versions.data.buildTime}` : ''}`}>
            &nbsp;·&nbsp;<code>{String(versions.data.revision).slice(0, 7)}</code>
            {versions.data.buildChannel && versions.data.buildChannel !== 'release'
              ? ` (${versions.data.buildChannel})` : ''}
          </span>
        )}
        {versions?.data?.srsVersion && (
          <span className="text-muted" title={versions?.data?.srsImage || ''}>
            &nbsp;·&nbsp;SRS {versions.data.srsVersion}
            {versions.data.srsSource && versions.data.srsSource !== 'upstream'
              ? ` (${versions.data.srsSource})`
              : ''}
          </span>
        )}
        &nbsp; <a href='https://beian.miit.gov.cn' target='_blank' rel='noreferrer'>{beian?.icp}</a>
      </p>
    </Container>
  );
}
