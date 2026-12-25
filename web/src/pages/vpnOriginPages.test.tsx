import { cleanup, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import i18n from "@/i18n";
import type { Schemas } from "@/api/client";
import { Devices as UserDevices } from "./admin/user/Devices";
import MyDevices from "./app/Devices";
import Servers from "./app/Servers";
import { ok, show } from "./wallet/testing";

// The pages that show where a device's VPN connection comes from (ADR-0058).
const m = vi.hoisted(() => ({ GET: vi.fn() }));
vi.mock("@/auth/session", () => ({ useAuth: () => ({ can: () => true, profile: { kind: "email" } }) }));
vi.mock("@tanstack/react-router", () => ({ Link: ({ children }: { children: React.ReactNode }) => <a href="#">{children}</a>, useSearch: () => ({}) }));
vi.mock("@/api/client", async (importOriginal) => ({ ...(await importOriginal<typeof import("@/api/client")>()), api: { GET: m.GET } }));

const AT = "2026-12-20T10:00:00Z";

const device = (id: string, name: string, over: Partial<Schemas["AdminDevice"]> = {}): Schemas["AdminDevice"] => ({
  id,
  name,
  platform: "android",
  app_version: null,
  status: "active",
  public_key: "k",
  key_id: "key",
  key_created_at: AT,
  private_key_stored: true,
  last_seen_at: AT,
  // The last connect request came from elsewhere: it must not show here.
  last_ip: "192.0.2.1",
  last_via_node: false,
  last_country: "SG",
  last_city: "Singapore",
  last_location_at: AT,
  vpn_ip: "203.0.113.24",
  vpn_country: "BD",
  vpn_seen_at: AT,
  revoked_at: null,
  revoked_reason: null,
  created_at: AT,
  updated_at: AT,
  user_id: "u",
  revoked_by: null,
  ...over,
});

const session: Schemas["VPNSession"] = {
  id: "s1",
  connection_id: "c1",
  device_id: "d1",
  status: "connected",
  started_at: AT,
  last_handshake_at: AT,
  ended_at: null,
  end_reason: null,
  ip: "203.0.113.90",
  country: "MY",
  first_ip: "203.0.113.24",
  first_country: "BD",
};

beforeEach(async () => {
  document.documentElement.lang = "en";
  await i18n.changeLanguage("en");
  const devices = [device("d1", "Samsung A54"), device("d2", "Old phone", { vpn_ip: null, vpn_country: null, vpn_seen_at: null })];
  m.GET.mockReset().mockImplementation((path: string) => {
    if (path.endsWith("/devices")) return ok(devices);
    if (path === "/api/v1/vpn/sessions") return ok([session]);
    if (path === "/api/v1/subscriptions/current") return ok({ devices_used: 2, device_limit: 5 });
    return ok([]);
  });
});
afterEach(() => cleanup());

const row = async (name: string) => within((await screen.findAllByText(name)).map((e) => e.closest("tr")).find((r) => r)!);
const credits = () => screen.getAllByRole("link", { name: "IP data by DB-IP" });

describe.each([
  ["the staff's device list", () => show(<UserDevices userId="u" />)],
  ["the customer's device list", () => show(<MyDevices />)],
])("%s", (_, open) => {
  it("shows the VPN connection's country and address, not the last connect's place", async () => {
    open();
    const seen = await row("Samsung A54");
    expect(seen.getByText("Bangladesh")).toBeTruthy();
    expect(seen.getByText("203.0.113.24")).toBeTruthy();
    expect((await row("Old phone")).getAllByText("—").length).toBeGreaterThan(0);
    expect(screen.getAllByRole("columnheader").map((h) => h.textContent)).toContain("From");
    expect(screen.queryByText(/Singapore|192\.0\.2\.1|Cloudflare/)).toBeNull();
    expect(credits()).toHaveLength(1);
  });
});

describe("the customer's recent sessions", () => {
  it("show the latest and the first address", async () => {
    show(<Servers />);
    await screen.findAllByText("Malaysia");
    const r = await row("Samsung A54");
    expect(r.getByText("203.0.113.90")).toBeTruthy();
    expect(r.getByText(/^At first: Bangladesh/).textContent).toBe("At first: Bangladesh · 203.0.113.24");
    expect(credits()).toHaveLength(1);
  });
});
