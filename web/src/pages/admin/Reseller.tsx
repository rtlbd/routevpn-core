import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useNavigate, useParams } from "@tanstack/react-router";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap, type Schemas } from "@/api/client";
import { useAuth } from "@/auth/session";
import { date, dateTime, money, num, toMinor } from "@/lib/format";
import { useBeforePages, useCursorPages } from "@/lib/paging";
import { priceSourceKey, priceSourceTone } from "@/lib/resellers";
import { CUSTOMER_Q_MAX, customersQuery, useDebouncedParam, type CustomersSearch } from "@/lib/search";
import { Badge, Button, DataTable, Dialog, DialogActions, Empty, ErrorNote, Field, Input, LoadMore, PageHeader, Panel, Select, Stat, StatRow, cx, useToast } from "@/ui";
import { BackLink } from "../BackLink";
import { CustomerTable } from "../people/CustomerTable";
import { Status } from "../status";
import { ActionButton, NumberField } from "./common";
import { ApiPanel } from "./resellers/ApiPanel";

export default function Reseller() {
  const { t } = useTranslation();
  const { can } = useAuth();
  const { resellerId } = useParams({ strict: false }) as { resellerId: string };
  const id = { params: { path: { resellerID: resellerId } } };
  const r = useQuery({ queryKey: ["admin", "reseller", resellerId], queryFn: () => unwrap(api.GET("/api/v1/admin/resellers/{resellerID}", id)).then((x) => x.data) });
  const business = useQuery({ queryKey: ["admin", "reseller", resellerId, "business"], queryFn: () => unwrap(api.GET("/api/v1/admin/resellers/{resellerID}/business", id)).then((x) => x.data) });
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
        description={a?.email}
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
            <Stat label={t("nav.customers")} value={business.data ? num(business.data.customers.total) : "—"} />
            <Stat label={t("common.status")} value={<Status value={a.status} />} />
            <Stat
              label={t("adminRes.owner")}
              value={
                <Link to="/admin/users/$userId" params={{ userId: a.user_id }} title={a.email} className="block truncate text-base underline decoration-line-strong underline-offset-2">
                  {a.email}
                </Link>
              }
            />
          </StatRow>
          {write && (
            <div className="mt-4 flex flex-wrap gap-2">
              <ActionButton label={t("adminRes.credit")} variant="primary" title={t("adminRes.creditTitle", { name: a.name })} body={t("adminRes.creditBody")} reason done={t("adminRes.credited")}
                action={(reason, key) => {
                  const body = { amount_minor: toMinor(amount, a.currency), reason };
                  return key.send(body, (header) => api.POST("/api/v1/admin/resellers/{resellerID}/credit", { params: { path: { resellerID: resellerId }, header }, body }));
                }}
                onDone={() => setAmount("")}
                invalidate={[...inv, ["admin", "reseller", resellerId, "ledger"]]}>
                <NumberField label={t("adminRes.amount", { cur: a.currency })} value={amount} onChange={setAmount} min={0.01} step="0.01" />
              </ActionButton>
              <ActionButton label={t("adminRes.adjust")} title={t("adminRes.adjustTitle", { name: a.name })} body={t("adminRes.adjustBody")} reason
                action={(reason, key) => {
                  const body = { amount_minor: toMinor(amount, a.currency), reason };
                  return key.send(body, (header) => api.POST("/api/v1/admin/resellers/{resellerID}/adjust", { params: { path: { resellerID: resellerId }, header }, body }));
                }}
                onDone={() => setAmount("")}
                invalidate={[...inv, ["admin", "reseller", resellerId, "ledger"]]}>
                <NumberField label={t("adminRes.amountSigned", { cur: a.currency })} value={amount} onChange={setAmount} step="0.01" />
              </ActionButton>
              <Rename reseller={a} />
            </div>
          )}
          <div className="mt-5">
            <PlanPrices reseller={a} />
          </div>
          <Customers resellerId={resellerId} counts={business.data?.customers} />
          <ApiPanel reseller={a} />
          <Panel title={t("reseller.ledger")} flush className="mt-5">
            <DataTable
              rows={ledger.rows}
              loading={ledger.isLoading}
              error={ledger.error}
              onRetry={() => void ledger.refetch()}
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

/** The reseller's customers as the reseller lists them; a row opens the account. */
function Customers({ resellerId, counts }: { resellerId: string; counts: Schemas["ResellerBusiness"]["customers"] | undefined }) {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const [search, setSearch] = useState<CustomersSearch>({});
  const [text, setText] = useDebouncedParam(search.q ?? "", (q) => setSearch((s) => ({ ...s, q: q || undefined })), CUSTOMER_Q_MAX);
  const query = customersQuery(search);
  const list = useCursorPages(["admin", "reseller", resellerId, "customers", query], (cursor) =>
    unwrap(api.GET("/api/v1/admin/resellers/{resellerID}/customers", { params: { path: { resellerID: resellerId }, query: { ...query, cursor, limit: 25 } } })),
  );
  return (
    <section className="mt-5" aria-label={t("nav.customers")}>
      <h2 className="mb-2 text-[13px] font-semibold tracking-[0.06em] text-ink-2 uppercase">{t("nav.customers")}</h2>
      <CustomerTable
        list={list}
        counts={counts}
        search={search}
        text={text}
        onText={setText}
        onTerm={(term) => setSearch((s) => ({ ...s, term }))}
        onOpen={(c) => void navigate({ to: "/admin/users/$userId", params: { userId: c.user_id } })}
      />
    </section>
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
  const [edit, setEdit] = useState<Schemas["ResellerPlan"] | "new" | null>(null);
  const prices = useQuery({
    queryKey: ["admin", "reseller", reseller.id, "plans"],
    queryFn: () => unwrap(api.GET("/api/v1/admin/resellers/{resellerID}/plans", { params: { path: { resellerID: reseller.id } } })).then((r) => r.data),
  });
  const cur = reseller.currency;
  return (
    <Panel title={t("adminRes.prices")} flush actions={can("resellers:write") && <Button size="sm" onClick={() => setEdit("new")}>{t("adminRes.addPrice")}</Button>}>
      <DataTable
        rows={prices.data}
        loading={prices.isLoading}
        error={prices.error}
        onRetry={() => void prices.refetch()}
        rowKey={(p) => p.plan_id}
        onRowClick={can("resellers:write") ? (p) => setEdit(p) : undefined}
        columns={[
          {
            key: "p",
            header: t("overview.plan"),
            primary: true,
            cell: (p) => (
              <span className="flex flex-col">
                <span className="flex flex-wrap items-center gap-x-2 gap-y-1 font-medium">
                  {p.plan_name}
                  <Badge tone={priceSourceTone(p.price_source)}>{t(priceSourceKey(p.price_source))}</Badge>
                </span>
                <span className="text-[12.5px] text-muted">{t("plans.days", { count: p.duration_days })}{p.plan_status === "archived" && ` · ${t("status.archived")}`}</span>
              </span>
            ),
          },
          { key: "w", header: t("reseller.wholesale"), numeric: true, cell: (p) => money(p.wholesale_minor, cur) },
          {
            key: "d",
            header: t("pricing.defaultPrice"),
            numeric: true,
            cell: (p) => (p.default_wholesale_minor != null ? <span className={p.custom ? "text-muted line-through" : "text-muted"}>{money(p.default_wholesale_minor, cur)}</span> : "—"),
          },
          { key: "r", header: t("reseller.retail"), numeric: true, cell: (p) => (p.retail_minor != null ? money(p.retail_minor, cur) : "—") },
        ]}
        empty={<Empty title={t("adminRes.noPrices")}>{t("adminRes.noPricesBody")}</Empty>}
      />
      {edit && <PriceEditor reseller={reseller} current={edit === "new" ? null : edit} custom={prices.data?.filter((p) => p.custom).map((p) => p.plan_id) ?? []} onClose={() => setEdit(null)} />}
    </Panel>
  );
}

function PriceEditor({ reseller, current, custom, onClose }: { reseller: Schemas["Reseller"]; current: Schemas["ResellerPlan"] | null; custom: string[]; onClose: () => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toast = useToast();
  const cur = reseller.currency;
  const plans = useQuery({ queryKey: ["admin", "plans"], queryFn: () => unwrap(api.GET("/api/v1/admin/plans")).then((r) => r.data) });
  // Any active plan without its own price for this reseller (one with a
  // default can get its own price too).
  const choices = plans.data?.filter((p) => p.status === "active" && !custom.includes(p.id)) ?? [];
  const [planId, setPlanId] = useState(current?.plan_id ?? "");
  const pid = planId || choices[0]?.id || "";
  const plan = plans.data?.find((p) => p.id === pid);
  const def = plan?.reseller_prices.find((x) => x.currency === cur);
  const listPrice = plan?.prices.find((x) => x.currency === cur);
  const digits = new Intl.NumberFormat("en", { style: "currency", currency: cur }).resolvedOptions().maximumFractionDigits ?? 2;
  const asMajor = (m: number | null | undefined) => (m != null ? String(m / 10 ** digits) : "");
  const [wholesale, setWholesale] = useState(asMajor(current?.wholesale_minor));
  const [retail, setRetail] = useState(asMajor(current?.retail_minor));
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
  const isCustom = current?.custom ?? false;
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()} title={current ? t("adminRes.editPriceFor", { plan: current.plan_name }) : t("adminRes.addPrice")}>
      <form className="flex flex-col gap-4" onSubmit={(e) => { e.preventDefault(); save.mutate(); }}>
        {!current && (
          <Field label={t("overview.plan")}>
            {(p) => (
              <Select {...p} value={pid} onChange={(e) => setPlanId(e.target.value)}>
                {choices.map((x) => <option key={x.id} value={x.id}>{x.name}</option>)}
              </Select>
            )}
          </Field>
        )}
        <dl className="grid grid-cols-2 gap-x-4 gap-y-1 text-sm">
          <dt className="text-muted">{t("pricing.defaultPrice")}</dt>
          <dd className="text-right tabular-nums">{def ? money(def.wholesale_minor, cur) : t("pricing.noDefault")}</dd>
          {listPrice && (
            <>
              <dt className="text-muted">{t("pricing.customerPrice")}</dt>
              <dd className="text-right tabular-nums">{money(listPrice.amount_minor, cur)}</dd>
            </>
          )}
        </dl>
        <p className="text-[13px] text-muted">{t("adminRes.ownPriceLead")}</p>
        <div className="grid grid-cols-2 gap-3">
          <NumberField label={t("adminRes.ownWholesale")} hint={t("adminRes.wholesaleHint")} value={wholesale} onChange={setWholesale} min={0} step="0.01" />
          <Field label={t("reseller.retail")} hint={t("adminRes.retailHint")}>{(p) => <Input {...p} type="number" min={0} step="0.01" value={retail} onChange={(e) => setRetail(e.target.value)} />}</Field>
        </div>
        <ErrorNote error={save.error ?? remove.error} />
        <DialogActions>
          {isCustom && (
            <Button variant={def ? "secondary" : "danger"} className="sm:mr-auto" busy={remove.isPending} onClick={() => remove.mutate()}>
              {def ? t("adminRes.resetPrice") : t("adminRes.removePrice")}
            </Button>
          )}
          <Button onClick={onClose}>{t("common.cancel")}</Button>
          <Button type="submit" variant="primary" busy={save.isPending} disabled={!pid}>{t("common.save")}</Button>
        </DialogActions>
      </form>
    </Dialog>
  );
}
