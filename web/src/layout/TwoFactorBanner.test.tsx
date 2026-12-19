import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import "@/i18n";
import i18n from "i18next";
import { TwoFactorBanner } from "./TwoFactorBanner";

const m = vi.hoisted(() => ({ profile: undefined as undefined | { id: string; mfa_enabled: boolean; passkey_session: boolean } }));

vi.mock("@/auth/session", async (importOriginal) => {
  const real = await importOriginal<typeof import("@/auth/session")>();
  return { ...real, useAuth: () => ({ profile: m.profile }) };
});

const title = () => screen.queryByRole("heading", { name: /Turn on two-factor/ });

beforeEach(() => void i18n.changeLanguage("en"));
afterEach(() => cleanup());

describe("TwoFactorBanner", () => {
  it("offers two-factor to a session without a second factor, as optional", () => {
    m.profile = { id: "a", mfa_enabled: false, passkey_session: false };
    render(<TwoFactorBanner />);
    expect(title()).toBeTruthy();
    expect(screen.getByText("(optional)")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Turn on" })).toBeTruthy();
  });

  it("is not shown with an authenticator app or a passkey session", () => {
    m.profile = { id: "b", mfa_enabled: true, passkey_session: false };
    const { unmount } = render(<TwoFactorBanner />);
    expect(title()).toBeNull();
    unmount();
    m.profile = { id: "b", mfa_enabled: false, passkey_session: true };
    render(<TwoFactorBanner />);
    expect(title()).toBeNull();
  });

  it("remembers Later in memory for that account only, never in storage", () => {
    const local = vi.spyOn(Storage.prototype, "setItem");
    m.profile = { id: "c", mfa_enabled: false, passkey_session: false };
    const { unmount } = render(<TwoFactorBanner />);
    fireEvent.click(screen.getByRole("button", { name: "Later" }));
    expect(title()).toBeNull();
    unmount();
    // Back in the area (remounted): still put away.
    const again = render(<TwoFactorBanner />);
    expect(title()).toBeNull();
    again.unmount();
    // Another account signed in in this tab is offered it.
    m.profile = { id: "d", mfa_enabled: false, passkey_session: false };
    render(<TwoFactorBanner />);
    expect(title()).toBeTruthy();
    expect(local).not.toHaveBeenCalled();
    local.mockRestore();
  });
});
