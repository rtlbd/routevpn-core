import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "@/api/client";
import { useAuth } from "@/auth/session";
import { num } from "@/lib/format";
import { ErrorNote, PageHeader, Select, Stat, StatRow } from "@/ui";
import { BatchDetail } from "./manager/BatchDetail";
import { Batches } from "./manager/Batches";
import { Cards } from "./manager/Cards";
import { Generate } from "./manager/Generate";
import { ResetByNumber } from "./manager/ResetByNumber";
import type { Batch, Mode } from "./manager/shared";

export { BatchBadge, CardBadge } from "./manager/controls";

// The card manager (ADR-0032), for staff (every batch, every reseller) and
// for a reseller (its own batches, paid from its wallet).

const statsKey = (mode: Mode, reseller: string) => [mode, "cards", "stats", reseller];

export default function CardManager({ mode }: { mode: Mode }) {
  const { t } = useTranslation();
  const { can } = useAuth();
  const admin = mode === "admin";
  const canWrite = admin ? can("cards:write") : true;
  const [tab, setTab] = useState<"batches" | "cards">("batches");
  const [reseller, setReseller] = useState(""); // "" all, "staff", or a reseller ID
  const [open, setOpen] = useState<Batch | null>(null);

  const resellers = useQuery({
    queryKey: ["admin", "resellers"],
    queryFn: () => unwrap(api.GET("/api/v1/admin/resellers", { params: { query: { limit: 200 } } })).then((r) => r.data),
    enabled: admin && can("resellers:read"),
  });
  const stats = useQuery({
    queryKey: statsKey(mode, reseller),
    queryFn: () =>
      admin
        ? unwrap(api.GET("/api/v1/admin/card-stats", { params: { query: reseller ? { reseller_id: reseller } : {} } })).then((r) => r.data)
        : unwrap(api.GET("/api/v1/reseller/card-stats")).then((r) => r.data),
  });
  const s = stats.data;
  const tile = (v: number | undefined) => (s ? num(v ?? 0) : "—");

  return (
    <>
      <PageHeader
        title={t("cards.title")}
        actions={
          <>
            {admin && resellers.data && resellers.data.length > 0 && (
              <div className="w-full sm:w-44">
                <Select value={reseller} onChange={(e) => setReseller(e.target.value)} aria-label={t("cards.reseller")}>
                  <option value="">{t("cards.allIssuers")}</option>
                  <option value="staff">{t("cards.staffOnly")}</option>
                  {resellers.data.map((r) => (
                    <option key={r.id} value={r.id}>
                      {r.name}
                    </option>
                  ))}
                </Select>
              </div>
            )}
            {canWrite && <ResetByNumber mode={mode} />}
            {canWrite && <Generate mode={mode} defaultReseller={reseller !== "staff" ? reseller : ""} />}
          </>
        }
      />
      <StatRow>
        <Stat label={t("cards.stat.batches")} value={tile(s?.batches)} />
        <Stat label={t("cards.stat.cards")} value={tile(s?.cards)} />
        <Stat
          label={t("cards.status.not_active")}
          value={tile(s?.not_active)}
          sub={
            [s?.pending ? t("cards.stat.pendingSub", { n: num(s.pending) }) : "", s?.suspended ? t("cards.stat.suspendedSub", { n: num(s.suspended) }) : ""]
              .filter(Boolean)
              .join(" · ") || undefined
          }
        />
        <Stat label={t("cards.status.active")} value={tile(s?.active)} />
        <Stat label={t("cards.status.expired")} value={tile(s?.expired)} tone={s?.expired ? "warn" : undefined} />
      </StatRow>
      <ErrorNote error={stats.error} className="mt-3" />

      <div className="mt-5 mb-3 flex gap-1 border-b border-line" role="tablist">
        {(["batches", "cards"] as const).map((k) => (
          <button
            key={k}
            role="tab"
            aria-selected={tab === k}
            onClick={() => setTab(k)}
            className={`-mb-px border-b-2 px-3 py-2 text-sm font-medium ${tab === k ? "border-ink text-ink" : "border-transparent text-muted hover:text-ink"}`}
          >
            {t(`cards.tab.${k}`)}
          </button>
        ))}
      </div>
      {tab === "batches" ? <Batches mode={mode} reseller={reseller} onOpen={setOpen} /> : <Cards mode={mode} reseller={reseller} />}
      {open && <BatchDetail mode={mode} batch={open} onClose={() => setOpen(null)} />}
    </>
  );
}
