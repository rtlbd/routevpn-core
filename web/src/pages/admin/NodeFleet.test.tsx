import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, renderHook, screen, waitFor, within } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import "@/i18n";
import i18n from "i18next";
import type { Schemas } from "@/api/client";
import { FLEET_REASONS, type NodeFleet } from "@/lib/nodefleet";
import { ToastProvider } from "@/ui";
import { FleetAlerts, FleetCell, NodeFleetPanel, useAlsoRemoved, useFleetReason } from "./NodeFleet";

const m = vi.hoisted(() => ({ PUT: vi.fn(), perms: new Set<string>() }));

vi.mock("@/auth/session", () => ({ useAuth: () => ({ can: (p: string) => m.perms.has(p) }) }));
vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, to, search }: { children: ReactNode; to: string; search?: Record<string, string> }) => (
    <a href={search ? `${to}?${new URLSearchParams(search).toString()}` : to}>{children}</a>
  ),
}));
vi.mock("@/api/client", async (importOriginal) => {
  const real = await importOriginal<typeof import("@/api/client")>();
  return { ...real, api: { PUT: m.PUT } };
});

type Node = Schemas["Node"];

const fleet = (over: Partial<NodeFleet> = {}): NodeFleet => ({ eligible: true, reason: null, installations: 0, provisioning: 0, revoking: 0, failed: 0, ...over });
const ineligible = (reason: NodeFleet["reason"], over: Partial<NodeFleet> = {}) => fleet({ eligible: false, reason, ...over });

const node = (over: Partial<Node> = {}): Node =>
  ({
    id: "11111111-1111-4111-8111-111111111111",
    name: "sg-1",
    enrolment_status: "enrolled",
    decommissioned_at: null,
    admin_state: "enabled",
    fleet_enabled: true,
    fleet: fleet(),
    ...over,
  }) as Node;

beforeEach(() => {
  m.PUT.mockReset();
  m.perms = new Set(["nodes:read", "nodes:write", "peers:read"]);
  void i18n.changeLanguage("en");
});
afterEach(() => cleanup());

function show(ui: ReactNode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const spy = vi.spyOn(qc, "invalidateQueries");
  render(
    <QueryClientProvider client={qc}>
      <ToastProvider>{ui}</ToastProvider>
    </QueryClientProvider>,
  );
  return spy;
}

describe("fleet reasons", () => {
  it.each(["en", "bn"])("has a short label and an explanation for every reason in %s", (lng) => {
    for (const r of FLEET_REASONS) {
      expect(i18n.getResource(lng, "translation", `nodes.fleet.reason.${r}`), `${lng} reason.${r}`).toEqual(expect.any(String));
      expect(i18n.getResource(lng, "translation", `nodes.fleet.reasonBody.${r}`), `${lng} reasonBody.${r}`).toEqual(expect.any(String));
    }
  });

  it.each(["en", "bn"])("shows an unknown reason as its raw value without an explanation in %s", async (lng) => {
    await i18n.changeLanguage(lng);
    const { result } = renderHook(() => useFleetReason());
    expect(result.current.short("engine_too_new")).toBe("engine too new");
    expect(result.current.body("engine_too_new")).toBeUndefined();
  });

  it("says why an operator must act on not_enabled", () => {
    const { result } = renderHook(() => useFleetReason());
    expect(result.current.short("not_enabled")).toBe("Not allowed by an operator");
    expect(result.current.body("not_enabled")).toBe("An operator has not allowed fleet installations on this node. Use Allow fleet below.");
  });
});

describe("FleetCell", () => {
  it("shows a dash where the fleet does not apply", () => {
    render(<FleetCell n={node({ fleet: undefined })} />);
    expect(screen.getByText("—")).toBeTruthy();
  });

  it("shows Off for a node an operator has not allowed, with what is still being removed", () => {
    render(<FleetCell n={node({ fleet_enabled: false, fleet: ineligible("not_enabled", { installations: 2, revoking: 1 }) })} />);
    expect(screen.getByText(/^Off/)).toBeTruthy();
    expect(screen.getByText(/Removing 3/)).toBeTruthy();
    expect(screen.queryByText("Not eligible")).toBeNull();
  });

  it("shows an eligible node's active installations with the breakdown for screen readers", () => {
    render(<FleetCell n={node({ fleet: fleet({ installations: 12, provisioning: 3 }) })} />);
    expect(screen.getByText("Eligible")).toBeTruthy();
    const count = screen.getByTitle("12 active · 3 setting up · 0 removing");
    expect(count.textContent).toContain("12");
    expect(count.textContent).toContain("active installations");
    expect(count.textContent).toContain("(12 active · 3 setting up · 0 removing)");
  });

  it("warns when an allowed node is not eligible, with the reason", () => {
    render(<FleetCell n={node({ fleet: ineligible("not_synced") })} />);
    expect(screen.getByText("Not eligible").className).toContain("text-warn");
    expect(screen.getByText("No revision sync")).toBeTruthy();
  });

  it("stays neutral for a retired node that still holds installations", () => {
    render(<FleetCell n={node({ decommissioned_at: "2026-12-01T00:00:00Z", fleet: ineligible("decommissioned", { revoking: 4 }) })} />);
    expect(screen.getByText("Not eligible").className).not.toContain("text-warn");
    expect(screen.getByText("Removing 4")).toBeTruthy();
  });
});

describe("FleetAlerts", () => {
  it("shows the badge only when an allowed node is not eligible", () => {
    const { rerender } = render(<FleetAlerts n={node({ fleet: ineligible("engine_ipv6") })} />);
    expect(screen.getByText("Fleet: not eligible")).toBeTruthy();
    rerender(<FleetAlerts n={node({ fleet_enabled: false, fleet: ineligible("not_enabled") })} />);
    expect(screen.queryByText("Fleet: not eligible")).toBeNull();
    rerender(<FleetAlerts n={node()} />);
    expect(screen.queryByText("Fleet: not eligible")).toBeNull();
  });
});

describe("useAlsoRemoved", () => {
  it("counts installations not already being removed, in plural", () => {
    const one = renderHook(() => useAlsoRemoved(node({ fleet: fleet({ installations: 1, revoking: 5 }) })));
    expect(one.result.current).toBe("Its 1 fleet installation is removed too.");
    const many = renderHook(() => useAlsoRemoved(node({ fleet: fleet({ installations: 2, provisioning: 1 }) })));
    expect(many.result.current).toBe("Its 3 fleet installations are removed too.");
    expect(renderHook(() => useAlsoRemoved(node({ fleet: fleet({ revoking: 3 }) }))).result.current).toBeNull();
    expect(renderHook(() => useAlsoRemoved(undefined)).result.current).toBeNull();
  });
});

describe("NodeFleetPanel", () => {
  it("explains the mode when the answer has no fleet state, and hides the counts", () => {
    show(<NodeFleetPanel node={node({ fleet_enabled: false, fleet: undefined })} />);
    expect(screen.getByText("The fleet is off in this deployment.")).toBeTruthy();
    expect(screen.getByText("Not allowed")).toBeTruthy();
    expect(screen.queryByText("Active installations")).toBeNull();
  });

  it("explains why a node is not eligible", () => {
    show(<NodeFleetPanel node={node({ fleet: ineligible("session_peers") })} />);
    expect(screen.getByText("Has connection peers")).toBeTruthy();
    expect(screen.getByText(/It becomes eligible when its connection peers are gone/)).toBeTruthy();
  });

  it("links to the node's fleet installations and the fleet overview", () => {
    show(<NodeFleetPanel node={node()} />);
    expect(screen.getByRole("link", { name: "Show installations" }).getAttribute("href")).toBe("/admin/peers?node=11111111-1111-4111-8111-111111111111&scope=fleet");
    expect(screen.getByRole("link", { name: "Fleet overview" }).getAttribute("href")).toBe("/admin/vpn-settings");
  });

  it("shows failed installations with the Reconcile hint only for writers", () => {
    show(<NodeFleetPanel node={node({ fleet: fleet({ installations: 4, failed: 2 }) })} />);
    expect(screen.getByText("2 failed")).toBeTruthy();
    expect(screen.getByText(/Also counted under Peer sync\. Reconcile/)).toBeTruthy();
    cleanup();
    m.perms = new Set(["nodes:read"]);
    show(<NodeFleetPanel node={node({ fleet: fleet({ installations: 4, failed: 2 }) })} />);
    expect(screen.getByText("Also counted under Peer sync.")).toBeTruthy();
    expect(screen.queryByRole("button")).toBeNull();
    expect(screen.queryByRole("link", { name: "Show installations" })).toBeNull();
  });

  it("allows the fleet with PUT {enabled: true} and reads the node, the list and the overview again", async () => {
    m.PUT.mockResolvedValue({ data: { data: {} }, response: new Response(null, { status: 200 }) });
    const invalidate = show(<NodeFleetPanel node={node({ fleet_enabled: false, fleet: ineligible("not_enabled") })} />);
    fireEvent.click(screen.getByRole("button", { name: "Allow fleet" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getAllByText("Allow fleet installations on sg-1?").length).toBeGreaterThan(0);
    expect(within(dialog).queryByRole("textbox")).toBeNull();
    fireEvent.click(within(dialog).getByRole("button", { name: "Allow fleet" }));
    await waitFor(() => expect(m.PUT).toHaveBeenCalledTimes(1));
    expect(m.PUT).toHaveBeenCalledWith("/api/v1/admin/nodes/{nodeID}/fleet", { params: { path: { nodeID: "11111111-1111-4111-8111-111111111111" } }, body: { enabled: true } });
    await waitFor(() => expect(invalidate).toHaveBeenCalledTimes(3));
    expect(invalidate.mock.calls.map((c) => c[0]?.queryKey)).toEqual([
      ["admin", "node", "11111111-1111-4111-8111-111111111111"],
      ["admin", "nodes"],
      ["admin", "vpn-fleet"],
    ]);
    expect(await screen.findByText("Fleet allowed on sg-1.")).toBeTruthy();
  });

  it("warns how many installations a stop removes", async () => {
    show(<NodeFleetPanel node={node({ fleet: fleet({ installations: 40, provisioning: 2 }) })} />);
    fireEvent.click(screen.getByRole("button", { name: "Stop fleet" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText(/The node's 42 fleet installations are removed/)).toBeTruthy();
  });

  it("says nothing is removed when the node holds no installations", async () => {
    show(<NodeFleetPanel node={node({ fleet: ineligible("not_awg") })} />);
    fireEvent.click(screen.getByRole("button", { name: "Stop fleet" }));
    expect(within(await screen.findByRole("dialog")).getByText("No new fleet installations are placed on this node.")).toBeTruthy();
  });

  it("shows a retired node's remaining installations without actions, and nothing once they are gone", () => {
    show(<NodeFleetPanel node={node({ decommissioned_at: "2026-12-01T00:00:00Z", fleet: ineligible("decommissioned", { revoking: 3 }) })} />);
    expect(screen.getByText("Fleet")).toBeTruthy();
    expect(screen.queryByRole("button")).toBeNull();
    cleanup();
    show(<NodeFleetPanel node={node({ decommissioned_at: "2026-12-01T00:00:00Z", fleet: ineligible("decommissioned") })} />);
    expect(screen.queryByText("Fleet")).toBeNull();
  });

  it("is not shown for a node that has not enrolled", () => {
    show(<NodeFleetPanel node={node({ enrolment_status: "pending", fleet: ineligible("not_enrolled") })} />);
    expect(screen.queryByText("Fleet")).toBeNull();
  });
});
