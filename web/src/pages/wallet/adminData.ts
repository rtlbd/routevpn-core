import { useQuery } from "@tanstack/react-query";
import { api, unwrap } from "@/api/client";

/** Figures of all wallets (payments:read); read again every 30 s because top-ups arrive on their own. */
export const useWalletSummary = (enabled = true) =>
  useQuery({
    queryKey: ["admin", "wallet", "summary"],
    queryFn: () => unwrap(api.GET("/api/v1/admin/wallet/summary")).then((r) => r.data),
    enabled,
    refetchInterval: 30_000,
  });

export const userWalletKey = (userId: string) => ["admin", "user", userId, "wallet"];

/** A user's balance (payments:read). */
export const useUserBalance = (userId: string, enabled = true) =>
  useQuery({
    queryKey: [...userWalletKey(userId), "balance"],
    queryFn: () => unwrap(api.GET("/api/v1/admin/users/{userID}/wallet", { params: { path: { userID: userId } } })).then((r) => r.data),
    enabled,
  });
