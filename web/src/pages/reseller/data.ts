import { useQuery } from "@tanstack/react-query";
import { api, unwrap } from "@/api/client";

export const useAccount = () =>
  useQuery({ queryKey: ["reseller", "account"], queryFn: () => unwrap(api.GET("/api/v1/reseller/account")).then((r) => r.data) });
export const usePlans = () =>
  useQuery({ queryKey: ["reseller", "plans"], queryFn: () => unwrap(api.GET("/api/v1/reseller/plans")).then((r) => r.data) });
export const useCustomers = () =>
  useQuery({
    queryKey: ["reseller", "customers"],
    queryFn: () => unwrap(api.GET("/api/v1/reseller/customers", { params: { query: { limit: 100 } } })).then((r) => r.data),
  });
