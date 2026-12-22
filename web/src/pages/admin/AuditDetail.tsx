import { Link } from "@tanstack/react-router";
import { ChevronRight } from "lucide-react";
import type { TFunction } from "i18next";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import type { Schemas } from "@/api/client";
import { dateTime, place } from "@/lib/format";
import { Copy, DefList } from "@/ui";
import { describeAgent } from "../app/account/agent";

/** "admin.reseller_wallet_credit" → "Admin · reseller wallet credit". */
export function auditLabel(t: TFunction, action: string): string {
  const [scope, ...rest] = action.split(".");
  const key = `audit.scope.${scope}`;
  const s = t(key, { defaultValue: scope });
  return `${s} · ${rest.join(" ").replace(/_/g, " ")}`;
}

const linkClass = "font-mono text-[12.5px] underline decoration-line-strong underline-offset-2 hover:decoration-ink";

/** One metadata value as text: scalars as they are, nested values as compact JSON. */
export function metaValue(v: unknown): string {
  if (v === null || v === undefined) return "—";
  if (typeof v === "string") return v === "" ? "—" : v;
  if (typeof v === "number" || typeof v === "boolean") return String(v);
  return JSON.stringify(v);
}

/** The audit entry as a readable list; the raw record stays one click away. */
export function AuditDetail({ entry: e }: { entry: Schemas["AuditEntry"] }) {
  const { t } = useTranslation();
  const meta = Object.entries(e.metadata ?? {});
  const userLink = (id: string) => (
    <Link to="/admin/users/$userId" params={{ userId: id }} className={linkClass} title={id}>
      {id.slice(0, 8)}
    </Link>
  );
  const actor: ReactNode = e.actor_id ? userLink(e.actor_id) : t(`audit.actorType.${e.actor_type}`);
  const target: ReactNode = !e.target_type ? (
    "—"
  ) : (
    <span>
      {e.target_type}{" "}
      {e.target_id && (e.target_type === "user" && /^[0-9a-f-]{36}$/i.test(e.target_id) ? userLink(e.target_id) : <span className="font-mono text-[12.5px] break-all">{e.target_id}</span>)}
    </span>
  );
  const items: [ReactNode, ReactNode][] = [
    [t("audit.event"), <span key="ev">{auditLabel(t, e.action)}</span>],
    [t("common.date"), dateTime(e.occurred_at)],
    [t("audit.actor"), actor],
    [t("audit.target"), target],
    [t("account.ip"), e.client_ip ? <Copy value={e.client_ip} /> : "—"],
    [t("location.label"), place(e.client_country, e.client_city) ?? <span className="text-muted">{t("location.unknown")}</span>],
    [t("audit.browser"), e.user_agent ? <span title={e.user_agent}>{describeAgent(e.user_agent)}</span> : "—"],
  ];
  if (e.request_id) items.push([t("audit.requestId"), <Copy key="rid" value={e.request_id} className="text-[12.5px]" />]);
  return (
    <>
      <DefList items={items} />
      <p className="mt-2 text-[12.5px] text-muted">{t("location.noteStaff")}</p>
      <h3 className="mt-5 mb-2 text-[12px] font-medium tracking-[0.06em] text-muted uppercase">{t("audit.details")}</h3>
      {meta.length ? (
        <DefList items={meta.map(([k, v]) => [<span key={k} className="font-mono text-[12.5px]">{k}</span>, <span key={`${k}-v`} className={typeof v === "object" && v !== null ? "font-mono text-[12.5px] break-all" : ""}>{metaValue(v)}</span>])} />
      ) : (
        <p className="text-[13px] text-muted">{t("audit.noDetails")}</p>
      )}
      <details className="group mt-5 text-[13px] text-ink-2">
        <summary className="flex min-h-10 cursor-pointer list-none items-center gap-1.5 [&::-webkit-details-marker]:hidden">
          <ChevronRight size={15} className="text-muted transition-transform group-open:rotate-90" aria-hidden />
          {t("audit.showRaw")}
        </summary>
        <pre className="mt-1 max-h-[50vh] overflow-auto rounded-[var(--radius)] bg-surface-2 p-3 font-mono text-[12px] leading-relaxed text-ink">{JSON.stringify(e, null, 2)}</pre>
      </details>
    </>
  );
}
