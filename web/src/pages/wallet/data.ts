import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useRef } from "react";
import { api, unwrap } from "@/api/client";

const PENDING_POLL_MS = 30_000;

/** The caller's balance, without anything else of the wallet. */
export const useBalance = (enabled = true, refetchInterval: number | false = false) =>
  useQuery({ queryKey: ["wallet", "balance"], queryFn: () => unwrap(api.GET("/api/v1/wallet")).then((r) => r.data), enabled, refetchInterval });

/**
 * The caller's wallet and pending top-ups. Both are read again every 30 s
 * while a top-up waits for staff; once one is decided, so is the ledger.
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
      for (const key of [["wallet", "balance"], ["wallet", "transactions"], ["wallet", "topups", "rejected"]]) void qc.invalidateQueries({ queryKey: key });
    before.current = ids;
  }, [ids, qc]);
  return { wallet, pending };
}
