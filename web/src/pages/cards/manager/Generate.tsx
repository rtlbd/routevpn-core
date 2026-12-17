import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Download } from "lucide-react";
import { useEffect, useMemo, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "@/api/client";
import { useAuth } from "@/auth/session";
import { money, num } from "@/lib/format";
import { Button, DefList, Dialog, DialogActions, ErrorNote, Field, fieldErrors, Input, Panel, Select, useToast } from "@/ui";
import { serialText, type CardSheet, type ExportFormat } from "../export";
import { saveSheet, type Mode } from "./shared";

export function Generate({ mode, defaultReseller }: { mode: Mode; defaultReseller: string }) {
  const { t } = useTranslation();
  const { can } = useAuth();
  const qc = useQueryClient();
  const toast = useToast();
  const admin = mode === "admin";
  const [name, setName] = useState("");
  const [count, setCount] = useState("100");
  const [planId, setPlanId] = useState("");
  const [resellerId, setResellerId] = useState(defaultReseller);
  const [format, setFormat] = useState<ExportFormat>("pdf");
  const [result, setResult] = useState<{ sheet: CardSheet; id: string; pending: boolean; selfApproved: boolean } | null>(null);
  const [exporting, setExporting] = useState(false);
  useEffect(() => setResellerId(defaultReseller), [defaultReseller]);

  const canIssueToReseller = admin && can("resellers:write") && can("resellers:read");
  // Staff: the plans; a reseller (or staff issuing to one): the reseller's offered plans with wholesale prices.
  const adminPlans = useQuery({
    queryKey: ["admin", "plans"],
    queryFn: () => unwrap(api.GET("/api/v1/admin/plans")).then((r) => r.data),
    enabled: admin,
  });
  const resellers = useQuery({
    queryKey: ["admin", "resellers"],
    queryFn: () => unwrap(api.GET("/api/v1/admin/resellers", { params: { query: { limit: 200 } } })).then((r) => r.data),
    enabled: canIssueToReseller,
  });
  const offered = useQuery({
    queryKey: admin ? ["admin", "resellers", resellerId, "plans"] : ["reseller", "plans"],
    queryFn: () =>
      admin
        ? unwrap(api.GET("/api/v1/admin/resellers/{resellerID}/plans", { params: { path: { resellerID: resellerId } } })).then((r) => r.data)
        : unwrap(api.GET("/api/v1/reseller/plans")).then((r) => r.data),
    enabled: !admin || !!resellerId,
  });
  const account = useQuery({
    queryKey: ["reseller", "account"],
    queryFn: () => unwrap(api.GET("/api/v1/reseller/account")).then((r) => r.data),
    enabled: !admin,
  });

  const wallet = admin ? resellers.data?.find((r) => r.id === resellerId) : account.data;
  const paid = !admin || !!resellerId; // a reseller batch is paid from the wallet
  type Option = { id: string; name: string; days: number; unit?: number };
  const options: Option[] = useMemo(
    () =>
      paid
        ? (offered.data ?? []).filter((p) => p.plan_status === "active").map((p) => ({ id: p.plan_id, name: p.plan_name, days: p.duration_days, unit: p.wholesale_minor }))
        : (adminPlans.data ?? []).filter((p) => p.status === "active").map((p) => ({ id: p.id, name: p.name, days: p.duration_days })),
    [paid, offered.data, adminPlans.data],
  );
  const plan = options.find((p) => p.id === planId) ?? options[0];
  const n = Math.max(0, Math.floor(Number(count) || 0));
  const cost = plan?.unit !== undefined ? plan.unit * n : undefined;
  const before = wallet?.balance_minor;
  const after = cost !== undefined && before !== undefined ? before - cost : undefined;
  const currency = wallet?.currency ?? "BDT";
  const short = after !== undefined && after < 0;

  const m = useMutation({
    mutationFn: async () => {
      const body = { name: name.trim(), plan_id: plan!.id, count: n };
      return admin
        ? unwrap(api.POST("/api/v1/admin/card-batches", { body: resellerId ? { ...body, reseller_id: resellerId } : body })).then((r) => r.data)
        : unwrap(api.POST("/api/v1/reseller/card-batches", { body })).then((r) => r.data);
    },
    onSuccess: async (d) => {
      void qc.invalidateQueries({ queryKey: [mode, "cards"] });
      void qc.invalidateQueries({ queryKey: admin ? ["admin", "resellers"] : ["reseller"] });
      const sheet: CardSheet = { cards: d.numbers.map((number, i) => ({ serial: i + 1, number })), batchName: d.batch.name, planName: d.batch.plan_name, planDays: d.batch.plan_duration_days };
      setResult({ sheet, id: d.batch.id, pending: d.batch.status === "pending", selfApproved: d.batch.self_approved });
      toast(t("cards.created", { count: d.numbers.length }));
      setName("");
      await exportAs(format, sheet, d.batch.id);
    },
  });
  async function exportAs(f: ExportFormat, sheet: CardSheet, id: string) {
    setExporting(true);
    try {
      await saveSheet(f, sheet, id);
    } catch {
      toast(t("cards.exportFailed"), "danger");
    } finally {
      setExporting(false);
    }
  }
  const fe = fieldErrors(m.error);

  return (
    <Panel title={t("cards.generate")} className="mt-5">
      <form
        className="grid gap-4 lg:grid-cols-[1fr_280px]"
        onSubmit={(e) => {
          e.preventDefault();
          if (!m.isPending) m.mutate();
        }}
      >
        <div className="grid gap-3 sm:grid-cols-2">
          <Field label={t("cards.batchName")} hint={t("cards.batchNameHint")} error={fe.name}>
            {(p) => <Input {...p} value={name} onChange={(e) => setName(e.target.value)} maxLength={100} required />}
          </Field>
          <Field label={t("cards.quantity")} hint={t("cards.quantityHint")} error={fe.count}>
            {(p) => <Input {...p} type="number" inputMode="numeric" min={1} max={10000} value={count} onChange={(e) => setCount(e.target.value)} required />}
          </Field>
          {canIssueToReseller && (
            <Field label={t("cards.issueTo")} error={fe.reseller_id}>
              {(p) => (
                <Select {...p} value={resellerId} onChange={(e) => (setResellerId(e.target.value), setPlanId(""))}>
                  <option value="">{t("cards.staffBatch")}</option>
                  {(resellers.data ?? [])
                    .filter((r) => r.status === "active")
                    .map((r) => (
                      <option key={r.id} value={r.id}>
                        {r.name} · {money(r.balance_minor, r.currency)}
                      </option>
                    ))}
                </Select>
              )}
            </Field>
          )}
          <Field label={t("overview.plan")} error={fe.plan_id}>
            {(p) => (
              <Select {...p} value={plan?.id ?? ""} onChange={(e) => setPlanId(e.target.value)} required>
                {options.length === 0 && <option value="">{t("cards.noPlans")}</option>}
                {options.map((x) => (
                  <option key={x.id} value={x.id}>
                    {x.name} · {t("cards.days", { count: x.days })}
                    {x.unit !== undefined ? ` · ${money(x.unit, currency)}` : ""}
                  </option>
                ))}
              </Select>
            )}
          </Field>
          <Field label={t("cards.format")}>
            {(p) => (
              <Select {...p} value={format} onChange={(e) => setFormat(e.target.value as ExportFormat)}>
                <option value="pdf">{t("cards.pdf")}</option>
                <option value="csv">{t("cards.csv")}</option>
              </Select>
            )}
          </Field>
          <p className="text-[12.5px] text-muted sm:col-span-2">{t("cards.noExpiry")}</p>
        </div>

        <div className="flex flex-col gap-3 rounded-[var(--radius)] border border-line bg-surface-2 p-3.5">
          <h3 className="text-[12px] font-semibold uppercase tracking-[0.06em] text-ink-2">{t("cards.summary")}</h3>
          <DefList
            items={[
              [t("cards.cardsToMake"), num(n)],
              [t("cards.unitPrice"), paid ? (plan?.unit !== undefined ? money(plan.unit, currency) : "—") : t("cards.free")],
              [t("cards.cost"), paid ? (cost !== undefined ? money(cost, currency) : "—") : t("cards.free")],
              ...(paid
                ? ([
                    [t("cards.balanceBefore"), before !== undefined ? money(before, currency) : "—"],
                    [t("cards.balanceAfter"), after !== undefined ? <span className={short ? "font-semibold text-danger" : "font-semibold"}>{money(after, currency)}</span> : "—"],
                  ] as [ReactNode, ReactNode][])
                : []),
            ]}
          />
          {short && <p className="text-[12.5px] text-danger">{t("cards.notEnough")}</p>}
          {!Object.keys(fe).length && <ErrorNote error={m.error} />}
          <Button type="submit" variant="primary" busy={m.isPending || exporting} disabled={!plan || n < 1 || n > 10000 || !name.trim() || short}>
            {t("cards.create")}
          </Button>
        </div>
      </form>
      {result && (
        <Dialog open onOpenChange={(o) => !o && setResult(null)} title={t("cards.readyTitle", { count: result.sheet.cards.length })} wide>
          <p className="rounded-[var(--radius)] border border-warn/30 bg-warn-soft px-3 py-2.5 text-sm text-warn">{t("cards.onceOnly")}</p>
          {result.pending && <p className="mt-2 rounded-[var(--radius)] border border-line bg-surface-2 px-3 py-2.5 text-sm">{t("cards.pendingNote")}</p>}
          {result.selfApproved && <p className="mt-2 rounded-[var(--radius)] border border-line bg-surface-2 px-3 py-2.5 text-sm">{t("cards.selfApprovedNote")}</p>}
          <ol className="mt-3 grid max-h-64 grid-cols-2 gap-y-1 overflow-auto rounded-[var(--radius)] border border-line bg-surface-2 p-3 font-mono text-[13px] sm:grid-cols-3">
            {result.sheet.cards.slice(0, 300).map((c) => (
              <li key={c.number}>
                <span className="text-muted">{serialText(c.serial)}</span> {c.number}
              </li>
            ))}
            {result.sheet.cards.length > 300 && <li className="col-span-full text-muted">{t("cards.more", { n: num(result.sheet.cards.length - 300) })}</li>}
          </ol>
          <div className="mt-3 flex flex-wrap gap-2">
            <Button variant="primary" busy={exporting} onClick={() => void exportAs("pdf", result.sheet, result.id)}>
              <Download className="size-4" aria-hidden /> {t("cards.downloadPdf")}
            </Button>
            <Button onClick={() => void exportAs("csv", result.sheet, result.id)}>
              <Download className="size-4" aria-hidden /> {t("cards.downloadCsv")}
            </Button>
          </div>
          <DialogActions>
            <Button onClick={() => setResult(null)}>{t("cards.saved")}</Button>
          </DialogActions>
        </Dialog>
      )}
    </Panel>
  );
}
