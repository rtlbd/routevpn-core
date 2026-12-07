import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useParams } from "@tanstack/react-router";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, idem, unwrap, type Schemas } from "@/api/client";
import { useAuth } from "@/auth/session";
import { date, dateTime, money, toMinor } from "@/lib/format";
import { useBeforePages } from "@/lib/paging";
import { Button, DataTable, Dialog, DialogActions, Empty, ErrorNote, Field, Input, LoadMore, PageHeader, Panel, Select, Stat, StatRow, cx, useToast } from "@/ui";
import { BackLink } from "../reseller/Customer";
import { Status } from "../status";
import { ActionButton, NumberField } from "./common";

export default function Reseller() {
  const { t } = useTranslation();
  const { can } = useAuth();
  const { resellerId } = useParams({ strict: false }) as { resellerId: string };
  const id = { params: { path: { resellerID: resellerId } } };
  const r = useQuery({ queryKey: ["admin", "reseller", resellerId], queryFn: () => unwrap(api.GET("/api/v1/admin/resellers/{resellerID}", id)).then((x) => x.data) });
  const customers = useQuery({ queryKey: ["admin", "reseller", resellerId, "customers"], queryFn: () => unwrap(api.GET("/api/v1/admin/resellers/{resellerID}/customers", { ...id, params: { ...id.params, query: { limit: 100 } } })).then((x) => x.data) });
  const ledger = useBeforePages<Schemas["WalletTransaction"], number>(["admin", "reseller", resellerId, "ledger"], (before, limit) =>
    unwrap(api.GET("/api/v1/admin/resellers/{resellerID}/transactions", { params: { path: { resellerID: resellerId }, query: { before, limit } } })).then((x) => x.data),
  );
  const [amount, setAmount] = useState("");
  const a = r.data;
  const inv = [["admin", "reseller", resellerId], ["admin", "resellers"]];
  const write = can("resellers:write");
  return (
    <>
      <PageHeader
        back={<BackLink to="/admin/resellers" label={t("nav.resellers")} />}
        title={a?.name ?? "…"}
        actions={
          a && write && (
            <div className="flex flex-wrap gap-2">
              {a.status === "active" ? (
                <ActionButton label={t("admin.suspend")} variant="danger" title={t("adminRes.suspendTitle", { name: a.name })} body={t("adminRes.suspendBody")} reason
                  action={(reason) => unwrap(api.POST("/api/v1/admin/resellers/{resellerID}/suspend", { ...id, body: { reason } }))} invalidate={inv} />
              ) : (
                <ActionButton label={t("admin.reactivate")} variant="primary" title={t("adminRes.reactivateTitle", { name: a.name })}
                  action={() => unwrap(api.POST("/api/v1/admin/resellers/{resellerID}/reactivate", id))} invalidate={inv} />
              )}
            </div>
          )
        }
      />
      {a?.status === "suspended" && (
        <p className="mb-4 rounded-[var(--radius)] border border-warn/30 bg-warn-soft px-3 py-2.5 text-sm text-warn">
          {t("adminRes.suspendedOn", { when: a.suspended_at ? date(a.suspended_at) : "" })} {a.suspend_reason}
        </p>
      )}
      {a && (
        <>
          <StatRow>
            <Stat label={t("reseller.balance")} value={money(a.balance_minor, a.currency)} />
            <Stat label={t("nav.customers")} value={customers.data ? String(customers.data.length) : "—"} />
            <Stat label={t("common.status")} value={<Status value={a.status} />} />
            <Stat label={t("adminRes.owner")} value={<Link to="/admin/users/$userId" params={{ userId: a.user_id }} className="font-mono text-base underline decoration-line-strong underline-offset-2">{a.user_id.slice(0, 8)}</Link>} />
          </StatRow>
          {write && (
            <div className="mt-4 flex flex-wrap gap-2">
              <ActionButton label={t("adminRes.credit")} variant="primary" title={t("adminRes.creditTitle", { name: a.name })} body={t("adminRes.creditBody")} reason done={t("adminRes.credited")}
                action={(reason) => unwrap(api.POST("/api/v1/admin/resellers/{resellerID}/credit", { params: { path: { resellerID: resellerId }, header: idem() }, body: { amount_minor: toMinor(amount, a.currency), reason } })).then(() => setAmount(""))}
                invalidate={[...inv, ["admin", "reseller", resellerId, "ledger"]]}>
                <NumberField label={t("adminRes.amount", { cur: a.currency })} value={amount} onChange={setAmount} min={0.01} step="0.01" />
              </ActionButton>
              <ActionButton label={t("adminRes.adjust")} title={t("adminRes.adjustTitle", { name: a.name })} body={t("adminRes.adjustBody")} reason
                action={(reason) => unwrap(api.POST("/api/v1/admin/resellers/{resellerID}/adjust", { params: { path: { resellerID: resellerId }, header: idem() }, body: { amount_minor: toMinor(amount, a.currency), reason } })).then(() => setAmount(""))}
                invalidate={[...inv, ["admin", "reseller", resellerId, "ledger"]]}>
                <NumberField label={t("adminRes.amountSigned", { cur: a.currency })} value={amount} onChange={setAmount} step="0.01" />
              </ActionButton>
              <Rename reseller={a} />
            </div>
          )}
          <div className="mt-5 grid gap-5 lg:grid-cols-[2fr_3fr]">
            <PlanPrices reseller={a} />
            <Panel title={t("nav.customers")} flush>
              <DataTable
                rows={customers.data}
                loading={customers.isLoading}
                rowKey={(c) => c.user_id}
                columns={[
                  { key: "e", header: t("auth.email"), primary: true, cell: (c) => <Link to="/admin/users/$userId" params={{ userId: c.user_id }} className="hover:underline">{c.email}</Link> },
                  { key: "s", header: t("common.status"), cell: (c) => <Status value={c.status} /> },
                  { key: "d", header: t("adminRes.since"), cell: (c) => date(c.created_at) },
                ]}
                empty={<Empty title={t("reseller.noCustomers")} />}
              />
            </Panel>
          </div>
          <Panel title={t("reseller.ledger")} flush className="mt-5">
            <DataTable
              rows={ledger.rows}
              loading={ledger.isLoading}
              rowKey={(x) => String(x.id)}
              columns={[
                {
                  key: "what",
                  header: t("reseller.entry"),
                  primary: true,
                  cell: (x) => (
                    <span className="flex flex-col">
                      <span>{t(`reseller.kind.${x.kind}`)}</span>
                      <span className="text-[12.5px] text-muted">{x.description}</span>
                    </span>
                  ),
                },
                { key: "d", header: t("common.date"), cell: (x) => dateTime(x.created_at) },
                { key: "amt", header: t("reseller.amount"), numeric: true, cell: (x) => <span className={cx(x.amount_minor > 0 && "text-signal")}>{x.amount_minor > 0 ? "+" : ""}{money(x.amount_minor, x.currency)}</span> },
                { key: "bal", header: t("reseller.balance"), numeric: true, desktopOnly: true, cell: (x) => money(x.balance_after, x.currency) },
              ]}
              empty={<Empty title={t("reseller.noLedger")} />}
              footer={<LoadMore hasMore={!!ledger.hasNextPage} loading={ledger.isFetchingNextPage} onClick={() => void ledger.fetchNextPage()} />}
            />
          </Panel>
        </>
      )}
      {r.error && <ErrorNote error={r.error} />}
    </>
  );
}

function Rename({ reseller }: { reseller: Schemas["Reseller"] }) {
  const { t } = useTranslation();
  const [name, setName] = useState(reseller.name);
  return (
    <ActionButton label={t("adminRes.rename")} title={t("adminRes.rename")}
      action={() => unwrap(api.PATCH("/api/v1/admin/resellers/{resellerID}", { params: { path: { resellerID: reseller.id } }, body: { name: name.trim() } }))}
      invalidate={[["admin", "reseller", reseller.id], ["admin", "resellers"]]}>
      <Field label={t("adminRes.shopName")}>{(p) => <Input {...p} value={name} onChange={(e) => setName(e.target.value)} required maxLength={100} />}</Field>
    </ActionButton>
  );
}

function PlanPrices({ reseller }: { reseller: Schemas["Reseller"] }) {
  const { t } = useTranslation();
  const { can } = useAuth();
  const [edit, setEdit] = useState<{ plan_id: string; wholesale_minor?: number; retail_minor?: number | null } | null>(null);
  const prices = useQuery({
    queryKey: ["admin", "reseller", reseller.id, "plans"],
    queryFn: () => unwrap(api.GET("/api/v1/admin/resellers/{resellerID}/plans", { params: { path: { resellerID: reseller.id } } })).then((r) => r.data),
  });
  const cur = reseller.currency;
  return (
    <Panel title={t("adminRes.prices")} flush actions={can("resellers:write") && <Button size="sm" onClick={() => setEdit({ plan_id: "" })}>{t("adminRes.addPrice")}</Button>}>
      <DataTable
        rows={prices.data}
        loading={prices.isLoading}
        rowKey={(p) => p.plan_id}
        onRowClick={can("resellers:write") ? (p) => setEdit(p) : undefined}
        columns={[
          {
            key: "p",
            header: t("overview.plan"),
            primary: true,
            cell: (p) => (
              <span className="flex flex-col">
                <span className="font-medium">{p.plan_name}</span>
                <span className="text-[12.5px] text-muted">{t("plans.days", { count: p.duration_days })}{p.plan_status === "archived" && ` · ${t("status.archived")}`}</span>
              </span>
            ),
          },
          { key: "w", header: t("reseller.wholesale"), numeric: true, cell: (p) => money(p.wholesale_minor, cur) },
          { key: "r", header: t("reseller.retail"), numeric: true, cell: (p) => (p.retail_minor != null ? money(p.retail_minor, cur) : "—") },
        ]}
        empty={<Empty title={t("adminRes.noPrices")}>{t("adminRes.noPricesBody")}</Empty>}
      />
      {edit && <PriceEditor reseller={reseller} current={edit} taken={prices.data?.map((p) => p.plan_id) ?? []} onClose={() => setEdit(null)} />}
    </Panel>
  );
}

function PriceEditor({ reseller, current, taken, onClose }: { reseller: Schemas["Reseller"]; current: { plan_id: string; wholesale_minor?: number; retail_minor?: number | null }; taken: string[]; onClose: () => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toast = useToast();
  const cur = reseller.currency;
  const plans = useQuery({ queryKey: ["admin", "plans"], queryFn: () => unwrap(api.GET("/api/v1/admin/plans")).then((r) => r.data) });
  const choices = plans.data?.filter((p) => p.status === "active" && !taken.includes(p.id)) ?? [];
  const [planId, setPlanId] = useState(current.plan_id);
  const [wholesale, setWholesale] = useState(current.wholesale_minor != null ? String(current.wholesale_minor / 100) : "");
  const [retail, setRetail] = useState(current.retail_minor != null ? String(current.retail_minor / 100) : "");
  const pid = planId || choices[0]?.id || "";
  const listPrice = plans.data?.find((p) => p.id === pid)?.prices.find((x) => x.currency === cur);
  const path = { params: { path: { resellerID: reseller.id, planID: pid } } };
  const done = () => {
    void qc.invalidateQueries({ queryKey: ["admin", "reseller", reseller.id, "plans"] });
    toast(t("common.saved"));
    onClose();
  };
  const save = useMutation({
    mutationFn: () => unwrap(api.PUT("/api/v1/admin/resellers/{resellerID}/plans/{planID}", { ...path, body: { wholesale_minor: toMinor(wholesale, cur), ...(retail ? { retail_minor: toMinor(retail, cur) } : {}) } })),
    onSuccess: done,
  });
  const remove = useMutation({ mutationFn: () => unwrap(api.DELETE("/api/v1/admin/resellers/{resellerID}/plans/{planID}", path)), onSuccess: done });
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()} title={current.plan_id ? t("adminRes.editPrice") : t("adminRes.addPrice")}>
      <form className="flex flex-col gap-4" onSubmit={(e) => { e.preventDefault(); save.mutate(); }}>
        {!current.plan_id && (
          <Field label={t("overview.plan")}>
            {(p) => (
              <Select {...p} value={pid} onChange={(e) => setPlanId(e.target.value)}>
                {choices.map((x) => <option key={x.id} value={x.id}>{x.name}</option>)}
              </Select>
            )}
          </Field>
        )}
        {listPrice && <p className="text-sm text-muted">{t("adminRes.listPrice", { price: money(listPrice.amount_minor, cur) })}</p>}
        <div className="grid grid-cols-2 gap-3">
          <NumberField label={t("reseller.wholesale")} hint={t("adminRes.wholesaleHint")} value={wholesale} onChange={setWholesale} min={0} step="0.01" />
          <Field label={t("reseller.retail")} hint={t("adminRes.retailHint")}>{(p) => <Input {...p} type="number" min={0} step="0.01" value={retail} onChange={(e) => setRetail(e.target.value)} />}</Field>
        </div>
        <ErrorNote error={save.error ?? remove.error} />
        <DialogActions>
          {current.plan_id && <Button variant="danger" className="sm:mr-auto" busy={remove.isPending} onClick={() => remove.mutate()}>{t("adminRes.removePrice")}</Button>}
          <Button onClick={onClose}>{t("common.cancel")}</Button>
          <Button type="submit" variant="primary" busy={save.isPending} disabled={!pid}>{t("common.save")}</Button>
        </DialogActions>
      </form>
    </Dialog>
  );
}
