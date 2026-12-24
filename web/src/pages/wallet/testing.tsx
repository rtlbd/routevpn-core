import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render } from "@testing-library/react";
import type { ReactNode } from "react";
import type { Schemas } from "@/api/client";
import { ToastProvider } from "@/ui";

/* Helpers of the wallet pages' tests. */

export const ok = (data: unknown, status = 200) => Promise.resolve({ data: { data }, response: new Response(null, { status }) });
export const fail = (status: number, code: string, details: { field: string; reason: string }[] = [], headers?: Record<string, string>) =>
  Promise.resolve({ error: { error: { code, message: code, details, request_id: "req-1" } }, response: new Response(null, { status, headers }) });

export const OFFER = {
  min_minor: 1000,
  max_minor: 1_000_000,
  max_balance_minor: 5_000_000,
  methods: [
    { method: "bkash", number: "01712345678" },
    { method: "nagad", number: "01812345678" },
  ],
};
export const topup = (over: Record<string, unknown> = {}) => ({
  id: "t1", method: "bkash", reference: "9KD3XY71QA", amount_minor: 50_000, currency: "BDT", status: "pending", reject_reason: null, decided_at: null, created_at: new Date().toISOString(), ...over,
});

/** Automatic renewal, on and with enough money; 19 February 2027 is the day it renews. */
export const renewal = (over: Partial<Schemas["AutoRenew"]> = {}): Schemas["AutoRenew"] => ({
  enabled: true, status: "scheduled", changes_plan: false, plan_id: "s", plan_name: "Standard", duration_days: 30, amount_minor: 30_000, agreed_minor: 30_000, agreed_days: 30, missing_minor: 0, pending_minor: 0, excess_devices: 0, currency: "BDT", renews_at: "2027-02-19T05:00:00Z", ends_at: "2027-02-20T05:00:00Z", ...over,
});
export const NO_PLAN = renewal({ enabled: false, status: "unavailable", plan_id: null, plan_name: null, duration_days: null, amount_minor: null, agreed_minor: null, agreed_days: null, renews_at: null, ends_at: null });

export function show(ui: ReactNode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <ToastProvider>{ui}</ToastProvider>
    </QueryClientProvider>,
  );
}

type Call = [string, { params?: { header?: Record<string, string>; query?: Record<string, unknown>; path?: Record<string, string> }; body?: unknown }];
export const call = (mock: { mock: { calls: unknown[] } }, n = 0) => {
  const [path, o] = mock.mock.calls[n] as Call;
  return { path, body: o.body, key: o.params?.header?.["Idempotency-Key"], params: o.params };
};
