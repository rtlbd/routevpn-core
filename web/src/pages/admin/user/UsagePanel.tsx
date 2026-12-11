import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "@/api/client";
import { bytes } from "@/lib/format";
import { Badge, Panel } from "@/ui";
import { UsageChart } from "../../app/UsageChart";

export function UsagePanel({ userId }: { userId: string }) {
  const { t } = useTranslation();
  const usage = useQuery({
    queryKey: ["admin", "user", userId, "usage"],
    queryFn: () => unwrap(api.GET("/api/v1/admin/users/{userID}/usage", { params: { path: { userID: userId } } })).then((r) => r.data),
  });
  const term = usage.data?.current_term;
  return (
    <Panel title={t("admin.usage")}>
      {term && (
        <p className="mb-3 text-sm">
          <span className="num font-semibold">{bytes(term.bytes)}</span>{" "}
          <span className="text-muted">{term.limit_bytes ? t("overview.ofLimit", { limit: bytes(term.limit_bytes) }) : t("overview.unlimited")}</span>
          {term.limit_reached && <Badge tone="danger">{t("admin.limitReached")}</Badge>}
        </p>
      )}
      <UsageChart days={usage.data?.daily} loading={usage.isLoading} error={usage.error} onRetry={() => void usage.refetch()} />
    </Panel>
  );
}
