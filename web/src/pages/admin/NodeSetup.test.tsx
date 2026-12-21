import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import "@/i18n";
import i18n from "i18next";
import type { Schemas } from "@/api/client";
import { ToastProvider } from "@/ui";
import { SetupForm, SetupPanel, SetupSteps, setupPollInterval } from "./NodeSetup";

const m = vi.hoisted(() => ({ GET: vi.fn(), POST: vi.fn(), can: vi.fn((_p: string) => true) }));

vi.mock("@/auth/session", () => ({ useAuth: () => ({ can: m.can }) }));
vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, to }: { children: ReactNode; to: string }) => <a href={to}>{children}</a>,
}));
vi.mock("@/api/client", async (importOriginal) => {
  const real = await importOriginal<typeof import("@/api/client")>();
  return { ...real, api: { GET: m.GET, POST: m.POST } };
});

type Node = Schemas["Node"];

const node = (over: Partial<Node> = {}): Node =>
  ({
    id: "11111111-1111-4111-8111-111111111111",
    name: "sg-1",
    vpn_port: 443,
    enrolment_status: "pending",
    admin_state: "disabled",
    health: "unknown",
    auto_enable: true,
    engine: null,
    system: null,
    setup_kind: "standard",
    fleet_enabled: false,
    decommissioned_at: null,
    probe: { requested_at: null, next_at: null, consecutive_failures: 0, last: null, failing: false, peer_installed: false },
    ...over,
  }) as Node;

const ok = (data: unknown, status = 200) => Promise.resolve({ data: { data }, response: new Response(null, { status }) });

const setup = (n: Node): Schemas["NodeSetup"] => ({
  node: n,
  ipv4_pool: n.setup_kind === "fleet" ? "10.200.0.0/16" : "10.65.0.0/16",
  token: `rvn_enrol_${"a".repeat(43)}`,
  expires_at: "2026-12-21T15:40:00Z",
  command: "curl -fsSL 'https://api.example.com/api/v1/node-setup/script' | sudo sh -s -- rvn_enrol_x",
  root_command: "curl -fsSL 'https://api.example.com/api/v1/node-setup/script' | sh -s -- rvn_enrol_x",
});

let mode: "off" | "staff" | "all" | null = "all";
/** The node the last setup created; GET of a node answers it. */
let created: Node = node();

beforeEach(() => {
  mode = "all";
  created = node();
  m.can.mockReset().mockImplementation(() => true);
  m.GET.mockReset().mockImplementation((path: string) => {
    if (path === "/api/v1/admin/vpn/fleet") {
      return mode
        ? ok({ mode, pools: [], eligible_nodes: 0, installations: { provisioning: 0, active: 0, revoking: 0 }, missing: null, coverage_gap: null, coverage_measured_at: null, renewal_late: 0, key_shared_devices: 0 })
        : Promise.resolve({ error: { error: { code: "forbidden", message: "no" } }, response: new Response(null, { status: 403 }) });
    }
    return ok(created);
  });
  m.POST.mockReset().mockImplementation((_path: string, init: { body: Schemas["NodeSetupRequest"] }) => {
    created = node({ name: init.body.name, vpn_port: init.body.vpn_port, setup_kind: init.body.kind ?? "standard" });
    return ok(setup(created), 201);
  });
  void i18n.changeLanguage("en");
});
afterEach(() => cleanup());

function show(ui: ReactNode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={qc}>
      <ToastProvider>{ui}</ToastProvider>
    </QueryClientProvider>,
  );
}

function fill() {
  const type = (label: string, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } });
  type("Name", "sg-1");
  type("Public host", "203.0.113.10");
  type("City", "Singapore");
  type("Country", "SG");
  type("Region", "sg");
}

const sentBody = () => (m.POST.mock.calls[0]![1] as { body: Record<string, unknown> }).body;

describe("SetupForm", () => {
  it("starts with a standard node and its capacity", () => {
    show(<SetupForm onClose={() => {}} onCreated={() => {}} />);
    expect((screen.getByRole("radio", { name: /Standard \(3x-ui\)/ }) as HTMLInputElement).checked).toBe(true);
    expect((screen.getByRole("radio", { name: /Fleet \(AmneziaWG\)/ }) as HTMLInputElement).checked).toBe(false);
    expect(screen.getByRole("button", { name: "UDP port 443, up to 1000 peers. Change" })).toBeTruthy();
    expect(screen.queryByText(/A fleet node gets no address range/)).toBeNull();
  });

  it("sends kind standard with max_peers", async () => {
    show(<SetupForm onClose={() => {}} onCreated={() => {}} />);
    fill();
    fireEvent.click(screen.getByRole("button", { name: "Create and get command" }));
    await waitFor(() => expect(m.POST).toHaveBeenCalledTimes(1));
    expect(sentBody()).toMatchObject({ kind: "standard", vpn_port: 443, max_peers: 1000, auto_enable: true });
  });

  it("shows the fleet mode on the fleet option, from the fleet overview", async () => {
    show(<SetupForm onClose={() => {}} onCreated={() => {}} />);
    expect(await screen.findByText("Fleet mode: Everyone")).toBeTruthy();
    expect(m.GET).toHaveBeenCalledWith("/api/v1/admin/vpn/fleet");
  });

  it("shows no fleet mode it cannot read", async () => {
    mode = null;
    show(<SetupForm onClose={() => {}} onCreated={() => {}} />);
    await waitFor(() => expect(m.GET).toHaveBeenCalledWith("/api/v1/admin/vpn/fleet"));
    expect(screen.queryByText(/Fleet mode:/)).toBeNull();
  });

  it("does not ask for the fleet mode without nodes:read", () => {
    m.can.mockImplementation((p: string) => p !== "nodes:read");
    show(<SetupForm onClose={() => {}} onCreated={() => {}} />);
    expect(m.GET).not.toHaveBeenCalled();
  });

  it("switches to fleet: fleet range, note and wording, no max peers", () => {
    show(<SetupForm onClose={() => {}} onCreated={() => {}} />);
    fireEvent.click(screen.getByRole("radio", { name: /Fleet \(AmneziaWG\)/ }));
    expect((screen.getByRole("radio", { name: /Fleet \(AmneziaWG\)/ }) as HTMLInputElement).checked).toBe(true);
    expect(screen.getByText(/A fleet node gets no address range of its own/)).toBeTruthy();
    expect((screen.getByRole("checkbox", { name: "Enable and allow the fleet automatically after a successful connection test" }) as HTMLInputElement).checked).toBe(true);
    fireEvent.click(screen.getByRole("button", { name: "UDP port 443, fleet range 10.200.0.0/16. Change" }));
    expect((screen.getByLabelText("VPN port") as HTMLInputElement).value).toBe("443");
    expect(screen.queryByLabelText("Max peers")).toBeNull();
    fireEvent.click(screen.getByRole("radio", { name: /Standard \(3x-ui\)/ }));
    expect(screen.getByLabelText("Max peers")).toBeTruthy();
  });

  it("sends kind fleet without max_peers, then shows the fleet command", async () => {
    show(<SetupForm onClose={() => {}} onCreated={() => {}} />);
    fireEvent.click(screen.getByRole("radio", { name: /Fleet \(AmneziaWG\)/ }));
    fill();
    fireEvent.click(screen.getByRole("button", { name: "Create and get command" }));
    await waitFor(() => expect(m.POST).toHaveBeenCalledTimes(1));
    expect(m.POST.mock.calls[0]![0]).toBe("/api/v1/admin/nodes/setup");
    expect(sentBody()).toMatchObject({ kind: "fleet", vpn_port: 443, auto_enable: true });
    expect(sentBody()).not.toHaveProperty("max_peers");

    expect(await screen.findByText("Log in to the new server (Debian 13, amd64 or arm64).")).toBeTruthy();
    expect(screen.getAllByText("Fleet").length).toBeGreaterThan(0);
    expect(screen.getByText(/Fleet engine rvawg0 on UDP 443, range 10.200.0.0\/16\./)).toBeTruthy();
    expect(
      screen.getByText("If your provider has a cloud firewall, allow UDP port 443 in it. The script opens nothing in the server's own firewall and stops if one is running."),
    ).toBeTruthy();
    expect(screen.getByText("Agent connected, AmneziaWG engine reported")).toBeTruthy();
    expect(screen.getByText("Devices installed")).toBeTruthy();
  });

  it("refuses port 51820 for a fleet node before sending", () => {
    show(<SetupForm onClose={() => {}} onCreated={() => {}} />);
    fireEvent.click(screen.getByRole("radio", { name: /Fleet \(AmneziaWG\)/ }));
    fill();
    fireEvent.click(screen.getByRole("button", { name: /fleet range/ }));
    fireEvent.change(screen.getByLabelText("VPN port"), { target: { value: "51820" } });
    fireEvent.click(screen.getByRole("button", { name: "Create and get command" }));
    expect(screen.getByText("A fleet node cannot use port 51820. Choose another port.")).toBeTruthy();
    expect(screen.getByLabelText("VPN port").getAttribute("aria-invalid")).toBe("true");
    expect(m.POST).not.toHaveBeenCalled();
  });

  it("allows port 51820 for a standard node", async () => {
    show(<SetupForm onClose={() => {}} onCreated={() => {}} />);
    fill();
    fireEvent.click(screen.getByRole("button", { name: /up to 1000 peers/ }));
    fireEvent.change(screen.getByLabelText("VPN port"), { target: { value: "51820" } });
    fireEvent.click(screen.getByRole("button", { name: "Create and get command" }));
    await waitFor(() => expect(m.POST).toHaveBeenCalledTimes(1));
    expect(sentBody()).toMatchObject({ kind: "standard", vpn_port: 51820 });
  });
});

describe("SetupSteps", () => {
  const awg = { engine_backend: "awg" } as Node["system"];
  const passed = { requested_at: null, next_at: null, consecutive_failures: 0, last: { at: "2026-12-21T10:00:00Z", ok: true, stage: "done" as const, error: null, duration_ms: 900 }, failing: false, peer_installed: true };
  const live = (over: Partial<Node> = {}) =>
    node({ setup_kind: "fleet", enrolment_status: "enrolled", health: "healthy", engine: { engine_id: "default" } as Node["engine"], system: awg, probe: passed, admin_state: "enabled", fleet_enabled: true, ...over });

  it("keeps the standard steps for a standard node", () => {
    show(<SetupSteps node={node()} />);
    expect(screen.getAllByRole("listitem").map((li) => li.textContent)).toEqual([
      "Command run, agent installedWaiting for the command to run on the server…",
      "Agent connected, VPN inbound created",
      "Real connection test",
      "Node enabled",
    ]);
  });

  it("says when the fleet mode is off", () => {
    show(<SetupSteps node={live({ fleet: undefined })} />);
    expect(screen.getByText("Fleet mode is off: no devices are installed until it is staff or all.")).toBeTruthy();
  });

  it("waits for the devices after the node joins", () => {
    show(<SetupSteps node={live({ fleet: { eligible: true, reason: null, installations: 0, provisioning: 3, revoking: 0, failed: 0 } })} />);
    expect(screen.getByText("About 10 minutes after the node joined revision sync.")).toBeTruthy();
  });

  it("gives the translated reason a node is not eligible", () => {
    show(<SetupSteps node={live({ fleet: { eligible: false, reason: "engine_subnet", installations: 0, provisioning: 0, revoking: 0, failed: 0 } })} />);
    expect(screen.getByText("Engine not on the fleet range")).toBeTruthy();
  });
});

describe("SetupPanel", () => {
  it("tags a fleet node", () => {
    show(<SetupPanel node={node({ setup_kind: "fleet" })} />);
    expect(screen.getByText("Fleet")).toBeTruthy();
  });

  it("does not tag a standard node", () => {
    show(<SetupPanel node={node()} />);
    expect(screen.queryByText("Fleet")).toBeNull();
  });
});

describe("setupPollInterval", () => {
  const fleet = (over: Partial<Node>) => node({ setup_kind: "fleet", enrolment_status: "enrolled", admin_state: "enabled", fleet_enabled: true, ...over });
  it("polls fast during the setup, slowly while a fleet node's devices follow, then stops", () => {
    expect(setupPollInterval(node())).toBe(4_000);
    expect(setupPollInterval(node({ admin_state: "enabled" }))).toBe(false);
    expect(setupPollInterval(fleet({ fleet: { eligible: true, reason: null, installations: 0, provisioning: 0, revoking: 0, failed: 0 } }))).toBe(15_000);
    expect(setupPollInterval(fleet({ fleet: { eligible: true, reason: null, installations: 5, provisioning: 0, revoking: 0, failed: 0 } }))).toBe(false);
  });
});
