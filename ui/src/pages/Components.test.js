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
    expect(axios.post).toHaveBeenCalledWith(
      "/terraform/v1/mgmt/core/capabilities",
      {},
      expect.objectContaining({headers: expect.anything()})
    );
  });
});
