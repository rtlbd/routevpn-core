import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap, type Schemas } from "@/api/client";
import { useAuth } from "@/auth/session";
import { date, money, toMinor } from "@/lib/format";
import { Button, DataTable, Dialog, DialogActions, Empty, ErrorNote, Field, fieldErrors, Input, Panel, Select, useToast } from "@/ui";
import { userWalletKey } from "../../wallet/adminData";

/** A customer's own prices (docs/modules/pricing.md): override the plan's price on every invoice issued to them. */
export function CustomerPrices({ userId }: { userId: string }) {
  const { t } = useTranslation();
  const { can } = useAuth();
  const [edit, setEdit] = useState<Schemas["CustomerPrice"] | "new" | null>(null);
  const key = ["admin", "user", userId, "prices"];
  const prices = useQuery({ queryKey: key, queryFn: () => unwrap(api.GET("/api/v1/admin/users/{userID}/prices", { params: { path: { userID: userId } } })).then((r) => r.data) });
  const write = can("plans:write");
  return (
    <Panel title={t("pricing.customerPrices")} flush actions={write && <Button size="sm" onClick={() => setEdit("new")}>{t("pricing.addCustomer")}</Button>}>
      <DataTable
        rows={prices.data}
        loading={prices.isLoading}
        error={prices.error}
        onRetry={() => void prices.refetch()}
        rowKey={(p) => p.plan_id + p.currency}
        onRowClick={write ? setEdit : undefined}
        columns={[
          { key: "p", header: t("overview.plan"), primary: true, cell: (p) => <span className="font-medium">{p.plan_name}</span> },
          { key: "own", header: t("pricing.ownPrice"), numeric: true, cell: (p) => money(p.amount_minor, p.currency) },
          {
            key: "def",
            header: t("pricing.customerPrice"),
            numeric: true,
            cell: (p) => (p.default_minor != null ? <span className="text-muted line-through">{money(p.default_minor, p.currency)}</span> : "—"),
          },
          { key: "at", header: t("pricing.changed"), cell: (p) => date(p.updated_at) },
        ]}
        empty={<Empty title={t("pricing.noCustomer")}>{t("pricing.noCustomerBody")}</Empty>}
      />
      {edit && <CustomerPriceEditor userId={userId} current={edit === "new" ? null : edit} onClose={() => setEdit(null)} invalidate={key} />}
    </Panel>
  );
}

function CustomerPriceEditor({ userId, current, onClose, invalidate }: { userId: string; current: Schemas["CustomerPrice"] | null; onClose: () => void; invalidate: unknown[] }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toast = useToast();
  const plans = useQuery({ queryKey: ["admin", "plans"], queryFn: () => unwrap(api.GET("/api/v1/admin/plans")).then((r) => r.data) });
  const active = plans.data?.filter((p) => p.status === "active") ?? [];
  const [planId, setPlanId] = useState(current?.plan_id ?? "");
  const pid = planId || active[0]?.id || "";
  const plan = plans.data?.find((p) => p.id === pid);
  const [currency, setCurrency] = useState(current?.currency ?? "BDT");
  const cur = currency.toUpperCase();
  const list = plan?.prices.find((x) => x.currency === cur);
  const digits = /^[A-Z]{3}$/.test(cur) ? (new Intl.NumberFormat("en", { style: "currency", currency: cur }).resolvedOptions().maximumFractionDigits ?? 2) : 2;
  const [amount, setAmount] = useState(current ? String(current.amount_minor / 10 ** digits) : "");
  const path = { params: { path: { userID: userId, planID: pid } } };
  const done = () => {
    void qc.invalidateQueries({ queryKey: invalidate });
    void qc.invalidateQueries({ queryKey: userWalletKey(userId) });
    toast(t("common.saved"));
    onClose();
  };
  const save = useMutation({
    mutationFn: () => unwrap(api.PUT("/api/v1/admin/users/{userID}/prices/{planID}", { ...path, body: { currency: cur, amount_minor: toMinor(amount, cur) } })),
    onSuccess: done,
  });
  const remove = useMutation({
    mutationFn: () => unwrap(api.DELETE("/api/v1/admin/users/{userID}/prices/{planID}", { params: { path: path.params.path, query: { currency: cur } } })),
    onSuccess: done,
  });
  const fe = fieldErrors(save.error);
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()} title={current ? t("pricing.editCustomerFor", { plan: current.plan_name }) : t("pricing.addCustomer")}>
      <form className="flex flex-col gap-4" onSubmit={(e) => { e.preventDefault(); save.mutate(); }}>
        {!current && (
          <Field label={t("overview.plan")}>
            {(p) => (
              <Select {...p} value={pid} onChange={(e) => setPlanId(e.target.value)}>
                {active.map((x) => <option key={x.id} value={x.id}>{x.name}</option>)}
              </Select>
            )}
          </Field>
        )}
        <p className="text-sm text-muted">{list ? t("pricing.planPriceIs", { price: money(list.amount_minor, cur) }) : t("pricing.planNoPrice", { cur })}</p>
        <div className="grid grid-cols-[6rem_1fr] gap-3">
          <Field label={t("adminPlans.currency")} error={fe.currency}>
            {(p) => <Input {...p} value={currency} onChange={(e) => setCurrency(e.target.value)} maxLength={3} disabled={!!current} className="font-mono uppercase" required />}
          </Field>
          <Field label={t("pricing.ownPrice")} hint={t("pricing.ownPriceHint")} error={fe.amount_minor}>
            {(p) => <Input {...p} type="number" inputMode="decimal" min={0} step="0.01" value={amount} onChange={(e) => setAmount(e.target.value)} required />}
          </Field>
        </div>
        <ErrorNote error={Object.keys(fe).length ? null : (save.error ?? remove.error)} />
        <DialogActions>
          {current && (
            <Button className="sm:mr-auto" busy={remove.isPending} onClick={() => remove.mutate()}>
              {t("pricing.resetCustomer")}
            </Button>
          )}
          <Button onClick={onClose}>{t("common.cancel")}</Button>
          <Button type="submit" variant="primary" busy={save.isPending} disabled={!pid}>{t("common.save")}</Button>
        </DialogActions>
      </form>
    </Dialog>
  );
}
