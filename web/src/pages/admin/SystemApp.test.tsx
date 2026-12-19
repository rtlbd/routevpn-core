import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import "@/i18n";
import i18n from "i18next";
import type { AppMetrics } from "@/lib/appmetrics";
import { AppSection } from "./SystemApp";

const m = vi.hoisted(() => ({ GET: vi.fn() }));

vi.mock("@/api/client", async (importOriginal) => {
  const real = await importOriginal<typeof import("@/api/client")>();
  return { ...real, api: { GET: m.GET } };
});

// Recharts measures its container; jsdom has no layout.
vi.stubGlobal(
  "ResizeObserver",
  class {
    observe() {}
    unobserve() {}
    disconnect() {}
  },
);

const empty: AppMetrics["current"] = {
  requests_per_minute: null,
  server_error_ratio: null,
  latency_p95_seconds: null,
  jobs_waiting: null,
  oldest_waiting_seconds: null,
  agents_connected: null,
  nodes: null,
  sessions_open: null,
  signins_failed_24h: null,
  payments_failed_24h: null,
};

const metrics = (over: Partial<AppMetrics> = {}): AppMetrics => ({
  prometheus: "ok",
  range: "24h",
  step_seconds: 300,
  from: "2026-12-18T09:00:00Z",
  to: "2026-12-19T09:00:00Z",
  current: {
    requests_per_minute: 612,
    server_error_ratio: 0.001,
    latency_p95_seconds: 0.096,
    jobs_waiting: 1,
    oldest_waiting_seconds: 4,
    agents_connected: 5,
    nodes: 6,
    sessions_open: 812,
    signins_failed_24h: 23,
    payments_failed_24h: 2,
  },
  points: [],
  ...over,
});

const ok = (data: unknown) => Promise.resolve({ data: { data }, response: new Response(null, { status: 200 }) });
const fail = (status: number, code: string) =>
  Promise.resolve({ error: { error: { code, message: code, details: [], request_id: "req-7" } }, response: new Response(null, { status }) });

function show() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <AppSection />
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  m.GET.mockReset();
  void i18n.changeLanguage("en");
});
afterEach(() => cleanup());

describe("Application section", () => {
  it("shows the current figures and asks for the chosen period", async () => {
    m.GET.mockImplementation(() => ok(metrics()));
    show();
    expect(await screen.findByText("612")).toBeTruthy();
    expect(screen.getByText("0.1%")).toBeTruthy();
    expect(screen.getByText("96 ms")).toBeTruthy();
    expect(screen.getByText("oldest 4 s")).toBeTruthy();
    expect(screen.getAllByText("of 6 nodes").length).toBeGreaterThan(0);
    expect(screen.getByText("812")).toBeTruthy();
    expect(screen.getByText("23")).toBeTruthy();
    expect(m.GET).toHaveBeenCalledWith("/api/v1/admin/system/app-metrics", { params: { query: { range: "24h" } } });

    fireEvent.click(screen.getByRole("button", { name: "1 h" }));
    await waitFor(() => expect(m.GET).toHaveBeenCalledWith("/api/v1/admin/system/app-metrics", { params: { query: { range: "1h" } } }));
  });

  it("shows a dash for a figure Prometheus has no value for", async () => {
    m.GET.mockImplementation(() => ok(metrics({ current: { ...empty, requests_per_minute: 3 } })));
    show();
    expect(await screen.findByText("3")).toBeTruthy();
    expect(screen.getAllByText("—")).toHaveLength(7);
    expect(screen.queryByText(/^oldest/)).toBeNull();
  });

  it("says Prometheus is not running when it does not answer", async () => {
    m.GET.mockImplementation(() => ok(metrics({ prometheus: "unreachable", current: empty })));
    show();
    expect(await screen.findByText("Prometheus is not running")).toBeTruthy();
    expect(screen.getByText(/did not answer/)).toBeTruthy();
    expect(screen.queryByText("Requests / min")).toBeNull();
  });

  it("names PROMETHEUS_URL when it is not configured", async () => {
    m.GET.mockImplementation(() => ok(metrics({ prometheus: "not_configured", current: empty })));
    show();
    expect(await screen.findByText(/PROMETHEUS_URL is not set/)).toBeTruthy();
  });

  it("shows the error with its request id and no retry on 403", async () => {
    m.GET.mockImplementation(() => fail(403, "forbidden"));
    show();
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("req-7");
    expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
  });

  it("offers a retry on a server error", async () => {
    m.GET.mockImplementation(() => fail(503, "unavailable"));
    show();
    fireEvent.click(await screen.findByRole("button", { name: "Try again" }));
    await waitFor(() => expect(m.GET).toHaveBeenCalledTimes(2));
  });
});
