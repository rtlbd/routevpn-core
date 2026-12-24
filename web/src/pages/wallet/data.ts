import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useRef } from "react";
import { api, unwrap, type Schemas } from "@/api/client";

const PENDING_POLL_MS = 30_000;

/** The caller's balance, without anything else of the wallet. */
export const useBalance = (enabled = true, refetchInterval: number | false = false) =>
  useQuery({ queryKey: ["wallet", "balance"], queryFn: () => unwrap(api.GET("/api/v1/wallet")).then((r) => r.data), enabled, refetchInterval });

export const autoRenewKey = ["wallet", "auto-renew"];

/** Automatic renewal of the caller's plan (ADR-0055). */
export const useAutoRenew = (enabled = true) =>
  useQuery({ queryKey: autoRenewKey, queryFn: () => unwrap(api.GET("/api/v1/wallet/auto-renew")).then((r) => r.data), enabled });

/** What changing to each plan costs now, for those it can change to (ADR-0056). */
export const usePlanChanges = (enabled = true) =>
  useQuery({ queryKey: ["wallet", "plan-changes"], queryFn: () => unwrap(api.GET("/api/v1/wallet/plan-changes")).then((r) => r.data), enabled });

/** The renewal is on time or late: it is bought as soon as nothing is missing. */
export const renewalDue = (a: Pick<Schemas["AutoRenew"], "renews_at">, now = Date.now()) => !!a.renews_at && Date.parse(a.renews_at) <= now;

/**
 * The caller's wallet and pending top-ups. Both are read again every 30 s
 * while a top-up waits for staff; once one is decided, so are the ledger and
 * the renewal, which may have waited for the money.
 */
export function useWallet() {
  const qc = useQueryClient();
  const pending = useQuery({
    queryKey: ["wallet", "topups", "pending"],
    queryFn: () => unwrap(api.GET("/api/v1/wallet/topups", { params: { query: { status: "pending" } } })).then((r) => r.data),
    refetchInterval: (q) => (q.state.data?.length ? PENDING_POLL_MS : false),
  });
  const wallet = useBalance(true, pending.data?.length ? PENDING_POLL_MS : false);
  const ids = pending.data?.map((x) => x.id).join();
  const before = useRef<string | undefined>(undefined);
  useEffect(() => {
    if (before.current && ids !== undefined && ids !== before.current)
      for (const key of [["wallet", "balance"], autoRenewKey, ["wallet", "transactions"], ["wallet", "topups", "rejected"]]) void qc.invalidateQueries({ queryKey: key });
    before.current = ids;
  }, [ids, qc]);
  return { wallet, pending };
}
