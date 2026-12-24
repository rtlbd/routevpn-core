import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { api, unwrap, type Schemas } from "@/api/client";
import { date, dateTime, money, moneyShort, relative } from "@/lib/format";
import { useBeforePages } from "@/lib/paging";
import { Button, Empty, LoadMore, PageHeader, Panel, cx } from "@/ui";

export default function Notifications() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const list = useBeforePages<Schemas["Notification"], string>(["notifications"], (before, limit) =>
    unwrap(api.GET("/api/v1/notifications", { params: { query: { before, limit } } })).then((r) => r.data),
  );
  const read = useMutation({
    mutationFn: (id: string) => unwrap(api.PATCH("/api/v1/notifications/{notificationID}", { params: { path: { notificationID: id } }, body: { read: true } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["notifications"] }),
  });
  return (
    <>
      <PageHeader title={t("nav.notifications")} description={t("notifications.lead")} />
      <Panel flush>
        {list.isLoading ? (
          <p className="p-4 text-sm text-muted">{t("common.loading")}</p>
        ) : !list.rows?.length ? (
          <Empty title={t("notifications.none")} />
        ) : (
          <ul className="divide-y divide-line">
            {list.rows.map((n) => (
              <li key={n.id} className={cx("flex items-start gap-3 px-4 py-3", !n.read_at && "bg-surface-2/50")}>
                <span className={cx("mt-2 size-1.5 shrink-0 rounded-full", n.read_at ? "bg-transparent" : "bg-signal")} aria-hidden />
                <div className="min-w-0 flex-1">
                  <p className={cx("text-sm", !n.read_at && "font-medium")}>{t(`notifications.t.${textKey(n)}`, view(n))}</p>
                  <p className="mt-0.5 text-[12.5px] text-muted" title={dateTime(n.created_at)}>
                    {relative(n.created_at)} · {t(`notifications.channel.${n.channel}`)}
                  </p>
                </div>
                {!n.read_at && (
                  <Button size="sm" variant="ghost" onClick={() => read.mutate(n.id)}>
                    {t("notifications.markRead")}
                  </Button>
                )}
              </li>
            ))}
          </ul>
        )}
        <LoadMore hasMore={!!list.hasNextPage} loading={list.isFetchingNextPage} onClick={() => void list.fetchNextPage()} />
      </Panel>
    </>
  );
}

/** Minor units a renewal lacks beside the top-ups that wait for approval. */
const rest = (d: Schemas["Notification"]["data"]) => Number(d.missing_minor) - Number(d.pending_minor ?? 0);

/** The text of a notification: its template, except where money is on its way already. */
function textKey({ data: d, template }: Schemas["Notification"]): string {
  if (template !== "renewal_needs_money" || !Number(d.pending_minor)) return template;
  return rest(d) > 0 ? "renewal_needs_more" : "renewal_waits";
}

/** Formats the template data (RFC 3339 times, minor-unit amounts) for display. */
function view({ data: d, template }: Schemas["Notification"]): Record<string, string> {
  const out = { ...d };
  for (const k of ["ends_at", "term_ends_at", "renews_at", "occurred_at"]) if (d[k]) out[k] = k === "occurred_at" ? dateTime(d[k]) : date(d[k]);
  const show = /^(wallet_|renewal_|subscription_renewed$)/.test(template) ? moneyShort : money;
  if (d.amount_minor && d.currency) out.amount = show(Number(d.amount_minor), d.currency);
  if (d.missing_minor && d.currency) out.missing = show(Number(d.missing_minor), d.currency);
  if (d.pending_minor && d.currency) {
    out.pending = show(Number(d.pending_minor), d.currency);
    out.missing = show(rest(d), d.currency);
  }
  // Until when the money helps: the day it renews, else the end of the term.
  out.by = out.renews_at ?? out.ends_at ?? "";
  return out;
}
