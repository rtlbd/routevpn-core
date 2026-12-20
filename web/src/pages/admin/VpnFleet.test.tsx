import { focusManager, QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import "@/i18n";
import i18n from "i18next";
import type { Schemas } from "@/api/client";
import { VpnFleet, vpnFleetQuery } from "./VpnFleet";

const m = vi.hoisted(() => ({ GET: vi.fn() }));

vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, to }: { children: ReactNode; to: string }) => <a href={to}>{children}</a>,
}));
vi.mock("@/api/client", async (importOriginal) => {
  const real = await importOriginal<typeof import("@/api/client")>();
  return { ...real, api: { GET: m.GET } };
});

type Fleet = Schemas["FleetOverview"];

const NOW = Date.parse("2026-12-20T12:00:00Z");

const overview = (over: Partial<Fleet> = {}): Fleet => ({
  mode: "all",
  pools: [{ family: 4, cidr: "10.200.0.0/16", capacity: 65532, live: 1200, quarantined: 3 }],
  eligible_nodes: 3,
  installations: { provisioning: 5, active: 120, revoking: 2 },
  missing: 7,
  coverage_gap: 0,
  coverage_measured_at: "2026-12-20T11:58:00Z",
  renewal_late: 0,
  key_shared_devices: 0,
  ...over,
});

const ok = (d: Fleet) => Promise.resolve({ data: { data: d }, response: new Response(null, { status: 200 }) });
const fail = () =>
  Promise.resolve({
    error: { error: { code: "internal", message: "boom", request_id: "req-1" } },
    response: new Response(null, { status: 500, headers: { "X-Request-Id": "req-1" } }),
  });

beforeEach(() => {
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(NOW);
  m.GET.mockReset();
  void i18n.changeLanguage("en");
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  focusManager.setFocused(undefined);
});

function show() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={qc}>
      <VpnFleet />
    </QueryClientProvider>,
  );
  return qc;
}

/** The value next to a DefList label. */
const row = (label: string) => screen.getByText(label, { selector: "dt" }).nextElementSibling as HTMLElement;

describe("VpnFleet", () => {
  it("reads the overview once a minute, not on focus, outside the settings key", () => {
    expect(vpnFleetQuery.queryKey).toEqual(["admin", "vpn-fleet"]);
    expect(vpnFleetQuery.refetchInterval).toBe(60_000);
    expect(vpnFleetQuery.staleTime).toBe(60_000);
    expect(vpnFleetQuery.refetchOnWindowFocus).toBe(false);
  });

  it("does not read again when the window regains focus", async () => {
    m.GET.mockImplementation(() => ok(overview()));
    show();
    await screen.findByText("Everyone");
    act(() => {
      focusManager.setFocused(false);
      focusManager.setFocused(true);
    });
    await new Promise((r) => setTimeout(r, 20));
    expect(m.GET).toHaveBeenCalledTimes(1);
    expect(m.GET).toHaveBeenCalledWith("/api/v1/admin/vpn/fleet");
  });

  it("shows the figures and when the coverage was counted", async () => {
    m.GET.mockImplementation(() => ok(overview()));
    show();
    await screen.findByText("Everyone");
    expect(within(row("Installations")).getByText("120 active · 5 setting up · 2 removing")).toBeTruthy();
    expect(within(row("Not installed yet")).getByText("7")).toBeTruthy();
    expect(within(row("Not active on healthy nodes")).getByText("0")).toBeTruthy();
    const counted = screen.getByText("Counted 2 minutes ago");
    expect(counted.tagName).toBe("TIME");
    expect(counted.getAttribute("datetime")).toBe("2026-12-20T11:58:00Z");
    expect(counted.getAttribute("title")).toBeTruthy();
    expect(within(row("Eligible nodes")).getByRole("link", { name: "See nodes" }).getAttribute("href")).toBe("/admin/nodes");
  });

  it("says the coverage is not counted instead of showing 0", async () => {
    m.GET.mockImplementation(() => ok(overview({ missing: null, coverage_gap: null, coverage_measured_at: null })));
    show();
    await screen.findByText("Everyone");
    for (const [label, metric] of [
      ["Not installed yet", 'routevpn_vpn_fleet_reconcile_backlog{kind="create"}'],
      ["Not active on healthy nodes", "routevpn_vpn_fleet_coverage_gap"],
    ] as const) {
      const v = row(label);
      expect(within(v).getByText("Not counted yet: no recent health snapshot.")).toBeTruthy();
      expect(within(v).getByText(metric).tagName).toBe("CODE");
      expect(v.textContent).toContain(`Grafana shows it (${metric}).`);
      expect(within(v).queryByText("0")).toBeNull();
    }
    // Without a snapshot time, the panel says when the answer was read.
    expect(screen.getByText("Counted now")).toBeTruthy();
  });

  it("with the mode off hides the health rows and the nodes link but keeps the addresses", async () => {
    m.GET.mockImplementation(() =>
      ok(overview({ mode: "off", eligible_nodes: 0, installations: { provisioning: 0, active: 0, revoking: 0 }, missing: 0, coverage_gap: 0 })),
    );
    show();
    expect(await screen.findByText("Off")).toBeTruthy();
    expect(screen.getByText(/VPN_FLEET_MODE on the API and worker turns the fleet on/)).toBeTruthy();
    expect(screen.queryByRole("link", { name: "See nodes" })).toBeNull();
    expect(screen.queryByText("No node is eligible yet. Each node's page says why.")).toBeNull();
    for (const label of ["Installations", "Not installed yet", "Not active on healthy nodes", "Renewals late", "Keys used on several nodes"]) {
      expect(screen.queryByText(label, { selector: "dt" })).toBeNull();
    }
    expect(screen.getByText("Fleet addresses")).toBeTruthy();
    expect(screen.getAllByText("10.200.0.0/16").length).toBeGreaterThan(0);
  });

  it("with the mode off still shows installations being removed and late renewals", async () => {
    m.GET.mockImplementation(() => ok(overview({ mode: "off", installations: { provisioning: 0, active: 4, revoking: 6 }, renewal_late: 2 })));
    show();
    await screen.findByText("Off");
    expect(within(row("Installations")).getByText("The fleet is off. 10 installations are still being removed.")).toBeTruthy();
    expect(within(row("Renewals late")).getByText("2")).toBeTruthy();
    expect(screen.queryByText("Not installed yet", { selector: "dt" })).toBeNull();
  });

  it("says when no node is eligible while the fleet is on", async () => {
    m.GET.mockImplementation(() => ok(overview({ mode: "staff", eligible_nodes: 0 })));
    show();
    expect(await screen.findByText("Staff only")).toBeTruthy();
    expect(screen.getByText("No node is eligible yet. Each node's page says why.")).toBeTruthy();
  });

  it("marks a pool above 90% in use or in quarantine, with text", async () => {
    m.GET.mockImplementation(() =>
      ok(
        overview({
          pools: [
            { family: 4, cidr: "10.200.0.0/16", capacity: 1000, live: 880, quarantined: 30 },
            { family: 6, cidr: "fd00:200::/112", capacity: 1000, live: 100, quarantined: 0 },
          ],
        }),
      ),
    );
    show();
    await screen.findByText("Everyone");
    const table = within(screen.getByRole("table"));
    const [, v4, v6] = table.getAllByRole("row");
    expect(within(v4!).getByText("(Over 90% in use or in quarantine)")).toBeTruthy();
    expect(within(v4!).getByTitle("Over 90% in use or in quarantine")).toBeTruthy();
    expect(within(v4!).getByText("90")).toBeTruthy();
    expect(within(v6!).queryByText(/Over 90%/)).toBeNull();
    expect(within(v6!).getByText("900")).toBeTruthy();
  });

  it("shows the error with a retry and no addresses panel when nothing was read", async () => {
    m.GET.mockImplementation(fail);
    show();
    expect(await screen.findByRole("alert")).toBeTruthy();
    expect(screen.queryByText("Fleet addresses")).toBeNull();
    m.GET.mockImplementation(() => ok(overview()));
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByText("Everyone")).toBeTruthy();
    await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
    expect(screen.getByText("Fleet addresses")).toBeTruthy();
  });

  it("keeps the last figures under the error when a later read fails", async () => {
    m.GET.mockImplementation(() => ok(overview()));
    const qc = show();
    await screen.findByText("Everyone");
    m.GET.mockImplementation(fail);
    await act(() => qc.refetchQueries({ queryKey: ["admin", "vpn-fleet"] }));
    expect(await screen.findByRole("alert")).toBeTruthy();
    expect(screen.getByText("Everyone")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
    expect(screen.getByText("Fleet addresses")).toBeTruthy();
  });

  it("shows an empty addresses panel when no range is stored", async () => {
    m.GET.mockImplementation(() => ok(overview({ pools: [] })));
    show();
    expect(await screen.findByText("No fleet address range is stored")).toBeTruthy();
    expect(screen.getByText("Run the database migrations (cmd/migrate).")).toBeTruthy();
  });
});
