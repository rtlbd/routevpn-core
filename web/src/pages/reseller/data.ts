import { useQuery } from "@tanstack/react-query";
import { api, unwrap } from "@/api/client";

export const useAccount = (enabled = true) =>
  useQuery({ queryKey: ["reseller", "account"], queryFn: () => unwrap(api.GET("/api/v1/reseller/account")).then((r) => r.data), enabled });
export const usePlans = (enabled = true) =>
  useQuery({ queryKey: ["reseller", "plans"], queryFn: () => unwrap(api.GET("/api/v1/reseller/plans")).then((r) => r.data), enabled });
export const useCustomers = () =>
  useQuery({
    queryKey: ["reseller", "customers"],
    queryFn: () => unwrap(api.GET("/api/v1/reseller/customers", { params: { query: { limit: 100 } } })).then((r) => r.data),
  });
