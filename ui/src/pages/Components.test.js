import React from "react";
import {render, screen, cleanup} from "@testing-library/react";
import {afterEach, beforeEach, describe, expect, it, vi} from "vitest";
import axios from "axios";
import Components from "./Components";
import {SrsEnvContext} from "../components/SrsEnvContext";

vi.mock("axios");
vi.mock("react-i18next", () => ({
  useTranslation: () => ({t: (k) => k}),
}));

beforeEach(() => {
  vi.resetAllMocks();
  axios.get.mockResolvedValue({data: {code: 0, data: {
    version: "5.22.17", revision: "b34ee273abc", buildChannel: "local", buildTime: "2026-12-16T07:00:00Z",
    startedAt: "2026-12-16T15:00:00+08:00", uptimeSec: 120, goVersion: "go1.21.13", os: "linux", arch: "amd64",
    timezone: "CST", srsVersion: "7.0.218", srsSource: "upstream", srsImage: "ossrs/srs:7",
  }}});
});

afterEach(cleanup);

describe("Components core capability matrix", () => {
  it("shows verdict, image identity, and unsupported optional capability impact", async () => {
    axios.post.mockImplementation((url) => {
      if (url.endsWith("/mgmt/core/capabilities")) {
        return Promise.resolve({data: {code: 0, data: {
          core: "srs",
          coreLabel: "SRS",
          version: "8.0.82",
          image: "ossrs/srs:v8.0-d4",
          source: "local",
          verdict: "partial",
          checkedAt: "2026-12-16T05:00:00Z",
          capabilities: [
            {id: "rtmp", required: true, supported: true},
            {id: "http_api", required: true, supported: true},
            {id: "hooks", required: true, supported: true},
            {id: "webrtc", required: false, supported: false, detail: "rtc_server missing"},
          ],
        }}});
      }
      if (url.endsWith("/mgmt/ffmpeg/capabilities")) {
        return Promise.resolve({data: {code: 0, data: {version: "7.1", encoders: [], devices: []}}});
      }
      return Promise.resolve({data: {code: 0, data: {version: "5.22.17"}}});
    });

    const {container} = render(
      <SrsEnvContext.Provider value={[{}]}>
        <Components />
      </SrsEnvContext.Provider>
    );

    expect(await screen.findByText("coms.verdictPartial")).toBeTruthy();
    expect(container.textContent).toContain("ossrs/srs:v8.0-d4 (local)");
    expect(screen.getByText("coms.capWebrtc")).toBeTruthy();
    expect(screen.getByText("coms.capWebrtcImpact")).toBeTruthy();
    expect(screen.getAllByText("coms.capUnsupported").length).toBeGreaterThan(0);
    expect(container.textContent).toContain("rtc_server missing");
    // Required capabilities must be visually distinct from optional ones (red, not grey).
    const requiredBadges = Array.from(container.querySelectorAll('.badge.bg-danger'))
      .filter(el => el.textContent === 'coms.capRequired');
    expect(requiredBadges.length).toBeGreaterThan(0);
    expect(axios.post).toHaveBeenCalledWith(
      "/terraform/v1/mgmt/core/capabilities",
      {},
      expect.objectContaining({headers: expect.anything()})
    );
  });

  it("renders a failed runtime selftest with translated step labels and details", async () => {
    axios.post.mockImplementation((url) => {
      if (url.endsWith("/mgmt/core/capabilities")) {
        return Promise.resolve({data: {code: 0, data: {core: "srs", version: "7.0.218", verdict: "compatible", capabilities: []}}});
      }
      if (url.endsWith("/mgmt/ffmpeg/capabilities")) {
        return Promise.resolve({data: {code: 0, data: {version: "7.1", encoders: [], devices: []}}});
      }
      if (url.endsWith("/mgmt/core/selftest")) {
        return Promise.resolve({data: {code: 0, data: {
          running: false, verdict: "failed", passed: 1, failed: 1, skipped: 1,
          finishedAt: "2026-12-16T06:10:00Z",
          steps: [
            {id: "identity.versions", ok: true, detail: "version=7.0.218", durationMs: 5},
            {id: "play.http_flv", ok: false, detail: "status 502", durationMs: 12},
            {id: "hls.segments", ok: true, skipped: true, detail: "HLS disabled, skipped"},
          ],
        }}});
      }
      return Promise.resolve({data: {code: 0, data: {version: "5.22.17"}}});
    });

    const {container} = render(
      <SrsEnvContext.Provider value={[{}]}>
        <Components />
      </SrsEnvContext.Provider>
    );

    expect(await screen.findByText("coms.selftestVerdictFailed")).toBeTruthy();
    expect(screen.getByText("coms.stVersions")).toBeTruthy();
    expect(screen.getByText("coms.stHttpFlv")).toBeTruthy();
    expect(container.textContent).toContain("status 502");
    expect(container.textContent).toContain("HLS disabled, skipped");
    expect(container.textContent).toContain("coms.selftestSummary");
  });
});
