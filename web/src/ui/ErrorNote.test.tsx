import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import "@/i18n";
import i18n from "i18next";
import { ApiError } from "@/api/client";
import { ErrorNote, apiReason } from "./ErrorNote";

const setupUnavailable = () =>
  new ApiError(503, {
    error: {
      code: "service_unavailable",
      message: "node setup is not configured: the Agent release in NODE_SETUP_AGENT_DIR is missing SHA256SUMS (scripts/fetch-agent-release.sh)",
      request_id: "19b9a5fc",
    },
  });

describe("ErrorNote", () => {
  beforeEach(() => void i18n.changeLanguage("en"));
  afterEach(cleanup);

  it("shows only the translated text by default", () => {
    render(<ErrorNote error={setupUnavailable()} />);
    const note = screen.getByRole("alert");
    expect(note.textContent).toContain("The service is busy");
    expect(note.textContent).not.toContain("node setup is not configured");
    expect(note.textContent).toContain("ref 19b9a5fc");
  });

  it("with reason, shows the API's message under the translated text", () => {
    render(<ErrorNote error={setupUnavailable()} reason />);
    const note = screen.getByRole("alert");
    expect(note.textContent).toContain("The service is busy");
    expect(note.textContent).toContain("Reason: node setup is not configured: the Agent release");
  });

  it("labels the reason in Bangla too", async () => {
    await i18n.changeLanguage("bn");
    render(<ErrorNote error={setupUnavailable()} reason />);
    expect(screen.getByRole("alert").textContent).toContain("কারণ: node setup is not configured");
  });
});

describe("apiReason", () => {
  it("is empty when the API said nothing more", () => {
    expect(apiReason(new ApiError(500, undefined), "x")).toBeUndefined(); // "HTTP 500"
    expect(apiReason(new ApiError(0, undefined), "x")).toBeUndefined(); // network error
    expect(apiReason(new Error("boom"), "x")).toBeUndefined();
    const same = new ApiError(409, { error: { code: "conflict", message: "Already exists." } });
    expect(apiReason(same, "Already exists.")).toBeUndefined();
  });

  it("is the API's message otherwise", () => {
    expect(apiReason(setupUnavailable(), "The service is busy. Try again in a moment.")).toMatch(/^node setup is not configured/);
  });
});
