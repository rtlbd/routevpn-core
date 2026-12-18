import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { api, ApiError, unwrap } from "@/api/client";
import { num } from "@/lib/format";
import { durationParts } from "@/lib/system";

/**
 * The overview of the Core (GET /admin/system, permission system:read),
 * asked every 30 seconds. The System page and the admin overview's System
 * panel share the query.
 */
export function useSystemOverview(enabled = true) {
  return useQuery({
    queryKey: ["admin", "system"],
    queryFn: () => unwrap(api.GET("/api/v1/admin/system")).then((r) => r.data),
    enabled,
    refetchInterval: 30_000,
  });
}

/** "41 d 7 h", "2 h 5 min", "12 min": a length of time in the reader's digits. */
export function useSpan() {
  const { t } = useTranslation();
  return (ms: number) => {
    const { d, h, m } = durationParts(ms);
    if (d) return t("system.days", { d: num(d), h: num(h) });
    if (h) return t("system.hours", { h: num(h), m: num(m) });
    return m ? t("system.minutes", { m: num(m) }) : t("system.underMinute");
  };
}

/** 403 and other client errors do not change on a second try. */
export const retryable = (e: unknown) => !(e instanceof ApiError && e.status >= 400 && e.status < 500);
