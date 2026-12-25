import { useQuery } from "@tanstack/react-query";
import { api, unwrap } from "@/api/client";

export const useAccount = (enabled = true) =>
  useQuery({ queryKey: ["reseller", "account"], queryFn: () => unwrap(api.GET("/api/v1/reseller/account")).then((r) => r.data), enabled });
export const usePlans = (enabled = true) =>
  useQuery({ queryKey: ["reseller", "plans"], queryFn: () => unwrap(api.GET("/api/v1/reseller/plans")).then((r) => r.data), enabled });
/** Customers and purchases at a glance, counted and summed by the server. */
export const useBusiness = () => useQuery({ queryKey: ["reseller", "business"], queryFn: () => unwrap(api.GET("/api/v1/reseller/business")).then((r) => r.data) });
