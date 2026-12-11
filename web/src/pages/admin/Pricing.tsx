import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap, type Schemas } from "@/api/client";
import { useAuth } from "@/auth/session";
import { money, toMinor } from "@/lib/format";
import { Button, DataTable, Empty, ErrorNote, Input, PageHeader, Panel, Select, useToast } from "@/ui";

/** Major-unit string for an input, "" when there is no price. */
function major(minor: number | null | undefined, currency: string): string {
  if (minor == null) return "";
  const digits = new Intl.NumberFormat("en", { style: "currency", currency }).resolvedOptions().maximumFractionDigits ?? 2;
  return String(minor / 10 ** digits);
}

type Row = { customer: string; wholesale: string; retail: string };

/**
 * Price manager: the customer price and the default reseller price of every
 * plan, side by side, in one currency (docs/modules/pricing.md). A
 * customer's or reseller's own price, set on their page, overrides these.
 */
export default function Pricing() {
  const { t } = useTranslation();
  const { can } = useAuth();
  const qc = useQueryClient();
  const toast = useToast();
  const editable = can("plans:write");
  const plans = useQuery({ queryKey: ["admin", "plans"], queryFn: () => unwrap(api.GET("/api/v1/admin/plans")).then((r) => r.data) });
  const currencies = useMemo(() => {
    const s = new Set<string>(["BDT"]);
    for (const p of plans.data ?? []) {
      p.prices.forEach((x) => s.add(x.currency));
      p.reseller_prices.forEach((x) => s.add(x.currency));
    }
    return [...s].sort();
  }, [plans.data]);
  const [cur, setCur] = useState("BDT");
  const [showArchived, setShowArchived] = useState(false);
  const rows = (plans.data ?? []).filter((p) => showArchived || p.status === "active");

  // The form: one row per plan, reset whenever the data or currency changes.
  const initial = useMemo(() => {
    const out: Record<string, Row> = {};
    for (const p of plans.data ?? []) {
      const c = p.prices.find((x) => x.currency === cur);
      const r = p.reseller_prices.find((x) => x.currency === cur);
      out[p.id] = { customer: major(c?.amount_minor, cur), wholesale: major(r?.wholesale_minor, cur), retail: major(r?.retail_minor, cur) };
    }
    return out;
  }, [plans.data, cur]);
  const [form, setForm] = useState<Record<string, Row>>({});
  useEffect(() => setForm(initial), [initial]);
  const changed = (plans.data ?? []).filter((p) => {
    const a = form[p.id];
    const b = initial[p.id];
    return a && b && (a.customer !== b.customer || a.wholesale !== b.wholesale || a.retail !== b.retail);
  });
  const empty: Row = { customer: "", wholesale: "", retail: "" };
  const set = (id: string, k: keyof Row) => (e: { target: { value: string } }) => {
    const row: Row = { ...(form[id] ?? empty), [k]: e.target.value };
    setForm({ ...form, [id]: row });
  };

  const save = useMutation({
    mutationFn: async () => {
      for (const p of changed) {
        const f = form[p.id];
        if (!f) continue;
        // Only this currency changes; the plan's prices in other currencies stay.
        const prices = p.prices.filter((x) => x.currency !== cur);
        if (f.customer.trim() !== "") prices.push({ currency: cur, amount_minor: toMinor(f.customer, cur) });
        const reseller_prices: Schemas["ResellerPriceItem"][] = p.reseller_prices.filter((x) => x.currency !== cur);
        if (f.wholesale.trim() !== "") {
          reseller_prices.push({ currency: cur, wholesale_minor: toMinor(f.wholesale, cur), retail_minor: f.retail.trim() !== "" ? toMinor(f.retail, cur) : null });
        }
        await unwrap(api.PATCH("/api/v1/admin/plans/{planID}", { params: { path: { planID: p.id } }, body: { prices, reseller_prices } }));
      }
    },
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["admin", "plans"] });
      void qc.invalidateQueries({ queryKey: ["catalogue"] });
      void qc.invalidateQueries({ queryKey: ["admin", "reseller"] });
      toast(t("pricing.saved", { count: changed.length }));
    },
    // A failure part-way leaves the plans saved so far: reload to show them.
    onError: () => void qc.invalidateQueries({ queryKey: ["admin", "plans"] }),
  });
  const input = "h-9 w-28 text-right tabular-nums";

  return (
    <>
      <PageHeader
        title={t("nav.pricing")}
        description={t("pricing.lead")}
        actions={
          editable && (
            <>
              {changed.length > 0 && (
                <Button onClick={() => setForm(initial)} disabled={save.isPending}>
                  {t("common.cancel")}
                </Button>
              )}
              <Button variant="primary" busy={save.isPending} disabled={changed.length === 0} onClick={() => save.mutate()}>
                {changed.length ? t("pricing.saveCount", { count: changed.length }) : t("common.save")}
              </Button>
            </>
          )
        }
      />
      <Panel
        flush
        title={t("pricing.table")}
        actions={
          <>
            <label className="flex items-center gap-2 text-[13px] text-ink-2">
              <input type="checkbox" checked={showArchived} onChange={(e) => setShowArchived(e.target.checked)} />
              {t("pricing.archived")}
            </label>
            <Select value={cur} onChange={(e) => setCur(e.target.value)} aria-label={t("adminPlans.currency")} disabled={changed.length > 0}>
              {currencies.map((c) => (
                <option key={c} value={c}>
                  {c}
                </option>
              ))}
            </Select>
          </>
        }
      >
        <DataTable
          rows={rows}
          loading={plans.isLoading}
          error={plans.error}
          onRetry={() => void plans.refetch()}
          rowKey={(p) => p.id}
          columns={[
            {
              key: "plan",
              header: t("overview.plan"),
              primary: true,
              cell: (p) => (
                <span className="flex flex-col">
                  <span className="font-medium">{p.name}</span>
                  <span className="text-[12.5px] text-muted">
                    {t("plans.days", { count: p.duration_days })}
                    {p.status === "archived" && ` · ${t("status.archived")}`}
                  </span>
                </span>
              ),
            },
            {
              key: "customer",
              header: t("pricing.customer", { cur }),
              numeric: true,
              cell: (p) =>
                editable ? (
                  <Input className={input} type="number" min={0} step="0.01" inputMode="decimal" aria-label={t("pricing.customerFor", { plan: p.name })} value={form[p.id]?.customer ?? ""} onChange={set(p.id, "customer")} placeholder="—" />
                ) : (
                  shown(p.prices.find((x) => x.currency === cur)?.amount_minor, cur)
                ),
            },
            {
              key: "wholesale",
              header: t("pricing.reseller", { cur }),
              numeric: true,
              cell: (p) =>
                editable ? (
                  <Input className={input} type="number" min={0} step="0.01" inputMode="decimal" aria-label={t("pricing.resellerFor", { plan: p.name })} value={form[p.id]?.wholesale ?? ""} onChange={set(p.id, "wholesale")} placeholder="—" />
                ) : (
                  shown(p.reseller_prices.find((x) => x.currency === cur)?.wholesale_minor, cur)
                ),
            },
            {
              key: "retail",
              header: t("pricing.retail", { cur }),
              numeric: true,
              cell: (p) =>
                editable ? (
                  <Input className={input} type="number" min={0} step="0.01" inputMode="decimal" aria-label={t("pricing.retailFor", { plan: p.name })} value={form[p.id]?.retail ?? ""} onChange={set(p.id, "retail")} placeholder="—" disabled={!form[p.id]?.wholesale} />
                ) : (
                  shown(p.reseller_prices.find((x) => x.currency === cur)?.retail_minor, cur)
                ),
            },
          ]}
          empty={<Empty title={t("plans.none")} />}
        />
      </Panel>
      <ErrorNote error={save.error} />
      <ul className="mt-1 flex list-disc flex-col gap-1 pl-5 text-[13px] text-muted">
        <li>{t("pricing.noteEmpty")}</li>
        <li>{t("pricing.noteOverride")}</li>
        <li>{t("pricing.noteIssued")}</li>
      </ul>
    </>
  );
}

function shown(minor: number | null | undefined, cur: string) {
  return minor == null ? "—" : money(minor, cur);
}
