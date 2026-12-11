import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, idem, unwrap, type Schemas } from "@/api/client";
import { useAuth } from "@/auth/session";
import { bytes, money, toMinor } from "@/lib/format";
import { Badge, Button, Checkbox, DataTable, Dialog, DialogActions, Empty, ErrorNote, Field, fieldErrors, Input, PageHeader, Panel, Textarea, useToast } from "@/ui";
import { Status } from "../status";

const GiB = 2 ** 30;

export default function Plans() {
  const { t } = useTranslation();
  const { can } = useAuth();
  const plans = useQuery({ queryKey: ["admin", "plans"], queryFn: () => unwrap(api.GET("/api/v1/admin/plans")).then((r) => r.data) });
  const [edit, setEdit] = useState<Schemas["Plan"] | "new" | null>(null);
  return (
    <>
      <PageHeader title={t("nav.plans")} description={t("adminPlans.lead")} actions={can("plans:write") && <Button variant="primary" onClick={() => setEdit("new")}>{t("adminPlans.new")}</Button>} />
      <Panel flush>
        <DataTable
          rows={plans.data}
          loading={plans.isLoading}
          error={plans.error}
          onRetry={() => void plans.refetch()}
          rowKey={(p) => p.id}
          onRowClick={can("plans:write") ? setEdit : undefined}
          columns={[
            {
              key: "name",
              header: t("overview.plan"),
              primary: true,
              sort: (p) => p.name,
              cell: (p) => (
                <span className="flex flex-col">
                  <span className="flex items-center gap-2 font-medium">
                    {p.name}
                    {!p.public && <Badge dot={false}>{t("adminPlans.hidden")}</Badge>}
                  </span>
                  <span className="font-mono text-[12px] text-muted">{p.code}</span>
                </span>
              ),
            },
            { key: "d", header: t("adminPlans.term"), sort: (p) => p.duration_days, cell: (p) => t("plans.days", { count: p.duration_days }) },
            { key: "dev", header: t("overview.devices"), numeric: true, sort: (p) => p.device_limit, cell: (p) => p.device_limit },
            { key: "data", header: t("admin.data"), numeric: true, sort: (p) => p.bandwidth_limit_bytes ?? Number.MAX_SAFE_INTEGER, cell: (p) => (p.bandwidth_limit_bytes ? bytes(p.bandwidth_limit_bytes) : "∞") },
            { key: "tier", header: t("adminPlans.tier"), sort: (p) => p.tier, cell: (p) => p.tier },
            { key: "price", header: t("adminPlans.price"), numeric: true, cell: (p) => p.prices.map((x) => money(x.amount_minor, x.currency)).join(" · ") || "—" },
            { key: "rprice", header: t("adminPlans.resellerPrice"), numeric: true, cell: (p) => p.reseller_prices.map((x) => money(x.wholesale_minor, x.currency)).join(" · ") || "—" },
            { key: "s", header: t("common.status"), sort: (p) => p.status, cell: (p) => <Status value={p.status} /> },
          ]}
          empty={<Empty title={t("plans.none")} />}
        />
      </Panel>
      {edit && <PlanEditor plan={edit === "new" ? null : edit} onClose={() => setEdit(null)} />}
    </>
  );
}

function PlanEditor({ plan, onClose }: { plan: Schemas["Plan"] | null; onClose: () => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toast = useToast();
  const price = plan?.prices[0];
  const cur0 = price?.currency ?? "BDT";
  const rprice = plan?.reseller_prices.find((x) => x.currency === cur0);
  const digits = (c: string) => new Intl.NumberFormat("en", { style: "currency", currency: c }).resolvedOptions().maximumFractionDigits ?? 2;
  const [f, setF] = useState({
    code: plan?.code ?? "",
    name: plan?.name ?? "",
    description: plan?.description ?? "",
    days: String(plan?.duration_days ?? 30),
    devices: String(plan?.device_limit ?? 2),
    gib: plan?.bandwidth_limit_bytes ? String(Math.round(plan.bandwidth_limit_bytes / GiB)) : "",
    tier: plan?.tier ?? "standard",
    regions: plan?.allowed_regions.join(", ") ?? "",
    currency: price?.currency ?? "BDT",
    amount: price ? String(price.amount_minor / 10 ** digits(cur0)) : "",
    wholesale: rprice ? String(rprice.wholesale_minor / 10 ** digits(cur0)) : "",
    retail: rprice?.retail_minor != null ? String(rprice.retail_minor / 10 ** digits(cur0)) : "",
    public: plan?.public ?? true,
    sort: String(plan?.sort_order ?? 0),
  });
  const set = (k: keyof typeof f) => (e: { target: { value: string } }) => setF({ ...f, [k]: e.target.value });
  const body = () => ({
    name: f.name.trim(),
    description: f.description.trim(),
    duration_days: Number(f.days),
    device_limit: Number(f.devices),
    bandwidth_limit_bytes: f.gib ? Number(f.gib) * GiB : null,
    tier: f.tier.trim(),
    allowed_regions: f.regions.split(/[\s,]+/).map((x) => x.trim().toLowerCase()).filter(Boolean),
    prices: f.amount ? [{ currency: f.currency.toUpperCase(), amount_minor: toMinor(f.amount, f.currency.toUpperCase()) }] : [],
    reseller_prices: f.wholesale
      ? [{ currency: f.currency.toUpperCase(), wholesale_minor: toMinor(f.wholesale, f.currency.toUpperCase()), retail_minor: f.retail ? toMinor(f.retail, f.currency.toUpperCase()) : null }]
      : [],
    public: f.public,
    sort_order: Number(f.sort),
  });
  const done = () => {
    void qc.invalidateQueries({ queryKey: ["admin", "plans"] });
    void qc.invalidateQueries({ queryKey: ["catalogue"] });
    toast(t("common.saved"));
    onClose();
  };
  const save = useMutation({
    mutationFn: () =>
      plan
        ? unwrap(api.PATCH("/api/v1/admin/plans/{planID}", { params: { path: { planID: plan.id } }, body: body() }))
        : unwrap(api.POST("/api/v1/admin/plans", { params: { header: idem() }, body: { ...body(), code: f.code.trim() } })),
    onSuccess: done,
  });
  const archive = useMutation({
    mutationFn: () => unwrap(api.PATCH("/api/v1/admin/plans/{planID}", { params: { path: { planID: plan!.id } }, body: { status: plan!.status === "active" ? "archived" : "active" } })),
    onSuccess: done,
  });
  const fe = fieldErrors(save.error);
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()} title={plan ? plan.name : t("adminPlans.new")} wide>
      <form
        className="grid gap-4 sm:grid-cols-2"
        onSubmit={(e) => {
          e.preventDefault();
          save.mutate();
        }}
      >
        <Field label={t("adminPlans.code")} hint={t("adminPlans.codeHint")} error={fe.code}>
          {(p) => <Input {...p} value={f.code} onChange={set("code")} disabled={!!plan} required className="font-mono" />}
        </Field>
        <Field label={t("roles.name")} error={fe.name}>
          {(p) => <Input {...p} value={f.name} onChange={set("name")} required maxLength={100} />}
        </Field>
        <Field label={t("roles.description")} error={fe.description} className="sm:col-span-2">
          {(p) => <Textarea {...p} value={f.description} onChange={set("description")} rows={2} />}
        </Field>
        <Field label={t("admin.days")} error={fe.duration_days}>
          {(p) => <Input {...p} type="number" min={1} value={f.days} onChange={set("days")} required />}
        </Field>
        <Field label={t("overview.devices")} error={fe.device_limit}>
          {(p) => <Input {...p} type="number" min={1} value={f.devices} onChange={set("devices")} required />}
        </Field>
        <Field label={t("adminPlans.dataGib")} hint={t("adminPlans.dataHint")} error={fe.bandwidth_limit_bytes}>
          {(p) => <Input {...p} type="number" min={1} value={f.gib} onChange={set("gib")} />}
        </Field>
        <Field label={t("adminPlans.tier")} hint={t("adminPlans.tierHint")} error={fe.tier}>
          {(p) => <Input {...p} value={f.tier} onChange={set("tier")} required className="font-mono" />}
        </Field>
        <Field label={t("adminPlans.regions")} hint={t("adminPlans.regionsHint")} error={fe.allowed_regions} className="sm:col-span-2">
          {(p) => <Input {...p} value={f.regions} onChange={set("regions")} className="font-mono" placeholder="sg, de-fra" />}
        </Field>
        <div className="grid grid-cols-[6rem_1fr] gap-3">
          <Field label={t("adminPlans.currency")}>{(p) => <Input {...p} value={f.currency} onChange={set("currency")} maxLength={3} className="font-mono uppercase" />}</Field>
          <Field label={t("adminPlans.customerPrice")} error={fe.prices}>{(p) => <Input {...p} type="number" min={0} step="0.01" value={f.amount} onChange={set("amount")} />}</Field>
        </div>
        <div className="grid grid-cols-2 gap-3 sm:col-span-2">
          <Field label={t("adminPlans.resellerPrice")} hint={t("adminPlans.resellerPriceHint")} error={fe.reseller_prices}>
            {(p) => <Input {...p} type="number" min={0} step="0.01" value={f.wholesale} onChange={set("wholesale")} />}
          </Field>
          <Field label={t("adminPlans.resellerRetail")} hint={t("adminRes.retailHint")}>
            {(p) => <Input {...p} type="number" min={0} step="0.01" value={f.retail} onChange={set("retail")} disabled={!f.wholesale} />}
          </Field>
        </div>
        <Field label={t("adminPlans.sort")} hint={t("adminPlans.sortHint")}>
          {(p) => <Input {...p} type="number" value={f.sort} onChange={set("sort")} />}
        </Field>
        <div className="sm:col-span-2">
          <Checkbox label={t("adminPlans.public")} checked={f.public} onChange={(e) => setF({ ...f, public: e.target.checked })} />
        </div>
        <p className="text-[13px] text-muted sm:col-span-2">{t("adminPlans.snapshot")}</p>
        <div className="sm:col-span-2">
          <ErrorNote error={Object.keys(fe).length ? null : (save.error ?? archive.error)} />
          <DialogActions>
            {plan && (
              <Button variant={plan.status === "active" ? "danger" : "secondary"} className="sm:mr-auto" busy={archive.isPending} onClick={() => archive.mutate()}>
                {plan.status === "active" ? t("adminPlans.archive") : t("adminPlans.restore")}
              </Button>
            )}
            <Button onClick={onClose}>{t("common.cancel")}</Button>
            <Button type="submit" variant="primary" busy={save.isPending}>
              {t("common.save")}
            </Button>
          </DialogActions>
        </div>
      </form>
    </Dialog>
  );
}
