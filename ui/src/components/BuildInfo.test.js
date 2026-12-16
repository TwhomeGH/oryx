import React from "react";
import {render, screen, waitFor, cleanup} from "@testing-library/react";
import {afterEach, beforeEach, describe, expect, it, vi} from "vitest";
import axios from "axios";
import BuildInfo from "./BuildInfo";

vi.mock("axios");
vi.mock("react-i18next", () => ({useTranslation: () => ({t: (k) => k})}));

beforeEach(() => {
  vi.resetAllMocks();
  axios.get.mockResolvedValue({data: {code: 0, data: {
    version: "5.22.16", revision: "f5e27746abc123", buildChannel: "local",
    buildTime: "2026-12-11T08:30:00Z", startedAt: "2026-12-11T16:30:00+08:00",
    uptimeSec: 3725, goVersion: "go1.26.0", os: "linux", arch: "arm64",
    timezone: "CST", srsVersion: "7.0.218", srsSource: "upstream",
  }}});
});

afterEach(cleanup);

describe("BuildInfo", () => {
  it("identifies the running build by revision and channel, not only the source version", async () => {
    render(<BuildInfo />);
    expect(await screen.findByText("f5e27746abc123")).toBeTruthy();
    expect(screen.getByText("console.buildChannelLocal")).toBeTruthy();
    expect(screen.getByText("go1.26.0 · linux/arm64")).toBeTruthy();
    await waitFor(() => expect(axios.get).toHaveBeenCalledWith("/terraform/v1/mgmt/versions"));
  });
});
