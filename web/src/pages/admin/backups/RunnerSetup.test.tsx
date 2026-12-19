import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import "@/i18n";
import i18n from "i18next";
import { RunnerSetup } from "./RunnerSetup";

afterEach(async () => {
  cleanup();
  await i18n.changeLanguage("en");
});

describe("RunnerSetup", () => {
  it("says why and gives the command to copy", async () => {
    const writeText = vi.fn(() => Promise.resolve());
    Object.assign(navigator, { clipboard: { writeText } });
    render(<RunnerSetup hint={i18n.t("backups.runner.offlineHint")} />);
    expect(screen.getByRole("status").textContent).toContain("The backup runner on the database host is not running.");
    expect(screen.getByText("sudo make backup-setup")).toBeTruthy();
    expect(screen.getByText(/in the RouteVPN folder/)).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Copy" }));
    await waitFor(() => expect(writeText).toHaveBeenCalledWith("sudo make backup-setup"));
  });

  it("in Bangla the command stays the same", async () => {
    await i18n.changeLanguage("bn");
    render(<RunnerSetup hint={i18n.t("backups.runner.neverHint")} />);
    expect(screen.getByRole("status").textContent).toContain("ডেটাবেস হোস্টের ব্যাকআপ রানার কখনো খবর পাঠায়নি");
    expect(screen.getByText("sudo make backup-setup")).toBeTruthy();
    expect(screen.getByText(/RouteVPN ফোল্ডারে/)).toBeTruthy();
  });
});
