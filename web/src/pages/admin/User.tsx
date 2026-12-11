import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useNavigate, useParams } from "@tanstack/react-router";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, idem, unwrap, type Schemas } from "@/api/client";
import { useAuth } from "@/auth/session";
import { bytes, date, dateTime, money, relative, toMinor } from "@/lib/format";
import { Badge, Button, Checkbox, DataTable, DefList, Dialog, DialogActions, Empty, ErrorNote, Field, fieldErrors, Input, PageHeader, Panel, Select, useToast } from "@/ui";
import { describeAgent } from "../app/Account";
import { UsageChart } from "../app/UsageChart";
import { BackLink } from "../reseller/Customer";
import { Status } from "../status";
import { ActionButton, NumberField } from "./common";

export default function User() {
  const { t } = useTranslation();
  const { can, profile } = useAuth();
  const { userId } = useParams({ strict: false }) as { userId: string };
  const navigate = useNavigate();
  const key = ["admin", "user", userId];
  const user = useQuery({ queryKey: key, queryFn: () => unwrap(api.GET("/api/v1/admin/users/{userID}", { params: { path: { userID: userId } } })).then((r) => r.data) });
  const u = user.data;
  const self = profile?.id === userId;
  const path = { userID: userId };
  return (
    <>
      <PageHeader
        back={<BackLink to="/admin/users" label={t("nav.users")} />}
        title={u?.email ?? "…"}
        description={u?.display_name ?? undefined}
        actions={
          u &&
          !self && (
            <>
              {can("users:suspend") && u.status === "active" && (
                <ActionButton
                  label={t("admin.suspend")}
                  title={t("admin.suspendUser")}
                  body={t("admin.suspendUserBody")}
                  reason
                  variant="danger"
                  action={(reason) => unwrap(api.POST("/api/v1/admin/users/{userID}/suspend", { params: { path }, body: { reason } }))}
                  invalidate={[key]}
                />
              )}
              {can("users:suspend") && u.status === "suspended" && (
                <ActionButton
                  label={t("admin.reactivate")}
                  title={t("admin.reactivateUser")}
                  action={() => unwrap(api.POST("/api/v1/admin/users/{userID}/reactivate", { params: { path } }))}
                  invalidate={[key]}
                />
              )}
              {can("users:delete") && u.status !== "deleted" && (
                <ActionButton
                  label={t("admin.deleteUser")}
                  title={t("admin.deleteUser")}
                  body={t("admin.deleteUserBody")}
                  variant="danger"
                  action={async () => {
                    await unwrap(api.DELETE("/api/v1/admin/users/{userID}", { params: { path } }));
                    await navigate({ to: "/admin/users" });
                  }}
                  invalidate={[["admin", "users"]]}
                />
              )}
            </>
          )
        }
      />
      <ErrorNote error={user.error} />
      {u && (
        <div className="grid gap-5 lg:grid-cols-2">
          <Panel title={t("account.profile")}>
            <DefList
              items={[
                [t("common.status"), <span className="flex flex-wrap items-center gap-2"><Status value={u.status} />{u.suspended_reason && <span className="text-[13px] text-muted">{u.suspended_reason}</span>}</span>],
                [t("auth.email"), u.email_verified_at ? <>{u.email} <Badge tone="ok">{t("account.verified")}</Badge></> : <>{u.email} <Badge tone="warn">{t("account.unverified")}</Badge></>],
                [t("admin.lastLogin"), u.last_login_at ? dateTime(u.last_login_at) : t("devices.never")],
                [t("admin.created"), dateTime(u.created_at)],
                [t("admin.timezone"), `${u.timezone} · ${u.locale}`],
                ["ID", <span className="font-mono text-[12.5px]">{u.id}</span>],
              ]}
            />
          </Panel>
          {can("roles:read") && <Roles userId={userId} self={self} />}
          {can("subscriptions:read") && <SubscriptionPanel userId={userId} self={self} />}
          {can("usage:read") && <UsagePanel userId={userId} />}
          {can("devices:read") && (
            <div className="lg:col-span-2">
              <Devices userId={userId} />
            </div>
          )}
          {can("plans:read") && <CustomerPrices userId={userId} />}
          {can("payments:read") && (
            <div className="lg:col-span-2">
              <Payments userId={userId} self={self} />
            </div>
          )}
          {can("sessions:read") && (
            <div className="lg:col-span-2">
              <SessionsPanel userId={userId} />
            </div>
          )}
        </div>
      )}
    </>
  );
}

function Roles({ userId, self }: { userId: string; self: boolean }) {
  const { t } = useTranslation();
  const { can } = useAuth();
  const qc = useQueryClient();
  const toast = useToast();
  const key = ["admin", "user", userId, "roles"];
  const mine = useQuery({ queryKey: key, queryFn: () => unwrap(api.GET("/api/v1/admin/users/{userID}/roles", { params: { path: { userID: userId } } })).then((r) => r.data.roles) });
  const all = useQuery({ queryKey: ["admin", "roles"], queryFn: () => unwrap(api.GET("/api/v1/admin/roles")).then((r) => r.data) });
  const [edit, setEdit] = useState<string[] | null>(null);
  const save = useMutation({
    mutationFn: (roles: string[]) => unwrap(api.PUT("/api/v1/admin/users/{userID}/roles", { params: { path: { userID: userId } }, body: { roles } })),
    onSuccess: () => {
      setEdit(null);
      toast(t("common.saved"));
      void qc.invalidateQueries({ queryKey: key });
    },
  });
  const editable = can("roles:assign") && !self;
  return (
    <Panel
      title={t("nav.roles")}
      actions={
        editable &&
        (edit ? (
          <>
            <Button size="sm" onClick={() => setEdit(null)}>
              {t("common.cancel")}
            </Button>
            <Button size="sm" variant="primary" busy={save.isPending} onClick={() => save.mutate(edit)}>
              {t("common.save")}
            </Button>
          </>
        ) : (
          <Button size="sm" variant="ghost" onClick={() => setEdit(mine.data ?? [])}>
            {t("admin.change")}
          </Button>
        ))
      }
    >
      {edit ? (
        <div className="flex flex-col gap-2.5">
          {all.data?.map((r) => (
            <Checkbox
              key={r.id}
              label={
                <span>
                  <span className="font-medium">{r.name}</span>
                  {r.description && <span className="text-muted"> · {r.description}</span>}
                </span>
              }
              checked={edit.includes(r.name)}
              onChange={(e) => setEdit(e.target.checked ? [...edit, r.name] : edit.filter((x) => x !== r.name))}
            />
          ))}
          <p className="text-[13px] text-muted">{t("admin.rolesNeedMfa")}</p>
          <ErrorNote error={save.error} />
        </div>
      ) : (
        <div className="flex flex-wrap gap-1.5">
          {mine.data?.map((r) => (
            <Badge key={r} tone={r === "customer" ? "neutral" : "info"} dot={false}>
              {r}
            </Badge>
          ))}
        </div>
      )}
    </Panel>
  );
}

function SubscriptionPanel({ userId, self }: { userId: string; self: boolean }) {
  const { t } = useTranslation();
  const { can } = useAuth();
  const key = ["admin", "user", userId, "subscriptions"];
  const subs = useQuery({
    queryKey: key,
    queryFn: () => unwrap(api.GET("/api/v1/admin/subscriptions", { params: { query: { user_id: userId, limit: 20 } } })).then((r) => r.data),
  });
  const plans = useQuery({ queryKey: ["admin", "plans"], queryFn: () => unwrap(api.GET("/api/v1/admin/plans")).then((r) => r.data), enabled: can("plans:read") });
  const cur = subs.data?.find((s) => s.status === "active" || s.status === "suspended");
  const [planId, setPlanId] = useState("");
  const [days, setDays] = useState("30");
  const [atEnd, setAtEnd] = useState(true);
  const write = can("subscriptions:write") && !self;
  const path = cur ? { subscriptionID: cur.id } : { subscriptionID: "" };
  const inv = [key, ["admin", "subscriptions"]];
  return (
    <Panel title={t("reseller.currentPlan")}>
      {cur ? (
        <>
          <DefList
            items={[
              [t("overview.plan"), cur.plan.name],
              [t("common.status"), <span className="flex flex-wrap gap-2"><Status value={cur.status} />{cur.cancel_at_period_end && <Badge tone="warn">{t("admin.endsAtPeriodEnd")}</Badge>}</span>],
              [t("billing.from"), date(cur.starts_at)],
              [t("overview.ends"), `${date(cur.ends_at)} (${relative(cur.ends_at)})`],
              [t("overview.devices"), String(cur.device_limit)],
              [t("admin.data"), cur.bandwidth_limit_bytes ? bytes(cur.bandwidth_limit_bytes) : t("overview.unlimited")],
            ]}
          />
          {write && (
            <div className="mt-4 flex flex-wrap gap-2 border-t border-line pt-4">
              <ActionButton
                size="sm"
                label={t("admin.extend")}
                title={t("admin.extend")}
                reason
                reasonRequired={false}
                action={(reason) => unwrap(api.POST("/api/v1/admin/subscriptions/{subscriptionID}/extend", { params: { path, header: idem() }, body: { days: Number(days), ...(reason ? { reason } : {}) } }))}
                invalidate={inv}
              >
                <NumberField label={t("admin.days")} value={days} onChange={setDays} min={1} />
              </ActionButton>
              {cur.status === "active" ? (
                <ActionButton size="sm" label={t("admin.suspend")} title={t("admin.suspendSub")} body={t("admin.suspendSubBody")} reason variant="danger"
                  action={(reason) => unwrap(api.POST("/api/v1/admin/subscriptions/{subscriptionID}/suspend", { params: { path }, body: { reason } }))} invalidate={inv} />
              ) : (
                <ActionButton size="sm" label={t("admin.reactivate")} title={t("admin.reactivate")}
                  action={() => unwrap(api.POST("/api/v1/admin/subscriptions/{subscriptionID}/reactivate", { params: { path } }))} invalidate={inv} />
              )}
              {cur.cancel_at_period_end ? (
                <ActionButton size="sm" label={t("admin.withdrawCancel")} title={t("admin.withdrawCancel")}
                  action={() => unwrap(api.POST("/api/v1/admin/subscriptions/{subscriptionID}/withdraw-cancellation", { params: { path } }))} invalidate={inv} />
              ) : (
                <ActionButton size="sm" label={t("admin.cancel")} title={t("admin.cancelSub")} reason reasonRequired={false} variant="danger"
                  action={(reason) => unwrap(api.POST("/api/v1/admin/subscriptions/{subscriptionID}/cancel", { params: { path }, body: { at_period_end: atEnd, ...(reason ? { reason } : {}) } }))} invalidate={inv}>
                  <Checkbox label={t("admin.atPeriodEnd")} checked={atEnd} onChange={(e) => setAtEnd(e.target.checked)} />
                </ActionButton>
              )}
            </div>
          )}
        </>
      ) : (
        <>
          <Empty title={t("reseller.noPlanYet")} />
          {write && plans.data && (
            <div className="flex justify-center pb-2">
              <ActionButton
                variant="primary"
                label={t("admin.grant")}
                title={t("admin.grant")}
                body={t("admin.grantBody")}
                reason
                reasonRequired={false}
                action={(reason) =>
                  unwrap(api.POST("/api/v1/admin/subscriptions", { params: { header: idem() }, body: { user_id: userId, plan_id: planId || plans.data[0]!.id, ...(reason ? { reason } : {}) } }))
                }
                invalidate={inv}
              >
                <Field label={t("overview.plan")}>
                  {(p) => (
                    <Select {...p} value={planId} onChange={(e) => setPlanId(e.target.value)}>
                      {plans.data.filter((x) => x.status === "active").map((x) => (
                        <option key={x.id} value={x.id}>
                          {x.name} · {t("plans.days", { count: x.duration_days })}
                        </option>
                      ))}
                    </Select>
                  )}
                </Field>
              </ActionButton>
            </div>
          )}
        </>
      )}
    </Panel>
  );
}

function UsagePanel({ userId }: { userId: string }) {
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
      <UsageChart days={usage.data?.daily} loading={usage.isLoading} />
    </Panel>
  );
}

function Devices({ userId }: { userId: string }) {
  const { t } = useTranslation();
  const { can } = useAuth();
  const key = ["admin", "user", userId, "devices"];
  const list = useQuery({
    queryKey: key,
    queryFn: () => unwrap(api.GET("/api/v1/admin/users/{userID}/devices", { params: { path: { userID: userId }, query: { status: "all" } } })).then((r) => r.data),
  });
  return (
    <Panel title={t("nav.devices")} flush>
      <DataTable
        rows={list.data}
        loading={list.isLoading}
        error={list.error}
        onRetry={() => void list.refetch()}
        rowKey={(d) => d.id}
        columns={[
          { key: "name", header: t("devices.name"), primary: true, cell: (d) => <span className="font-medium">{d.name}</span> },
          { key: "p", header: t("devices.platform"), cell: (d) => t(`platform.${d.platform}`) },
          { key: "seen", header: t("devices.lastSeen"), cell: (d) => (d.last_seen_at ? relative(d.last_seen_at) : t("devices.never")) },
          { key: "s", header: t("common.status"), cell: (d) => <Status value={d.status} /> },
          {
            key: "x",
            header: <span className="sr-only">{t("common.actions")}</span>,
            cell: (d) =>
              d.status === "active" &&
              can("devices:revoke") && (
                <ActionButton size="sm" variant="danger" label={t("admin.revoke")} title={t("admin.revokeDevice", { name: d.name })} body={t("devices.removeBody")}
                  action={() => unwrap(api.POST("/api/v1/admin/devices/{deviceID}/revoke", { params: { path: { deviceID: d.id } } }))} invalidate={[key]} />
              ),
          },
        ]}
        empty={<Empty title={t("devices.none")} />}
      />
    </Panel>
  );
}

function Payments({ userId, self }: { userId: string; self: boolean }) {
  const { t } = useTranslation();
  const { can } = useAuth();
  const key = ["admin", "user", userId, "payments"];
  const list = useQuery({
    queryKey: key,
    queryFn: () => unwrap(api.GET("/api/v1/admin/payments", { params: { query: { user_id: userId, limit: 50 } } })).then((r) => r.data),
  });
  const plans = useQuery({ queryKey: ["admin", "plans"], queryFn: () => unwrap(api.GET("/api/v1/admin/plans")).then((r) => r.data), enabled: can("plans:read") });
  const [planId, setPlanId] = useState("");
  const [ref, setRef] = useState("");
  const plan = plans.data?.find((p) => p.id === (planId || plans.data?.filter((x) => x.status === "active")[0]?.id));
  return (
    <Panel
      title={t("nav.payments")}
      flush
      actions={
        can("payments:write") &&
        !self &&
        plans.data && (
          <ActionButton
            size="sm"
            label={t("admin.recordPayment")}
            title={t("admin.recordPayment")}
            body={t("admin.recordPaymentBody")}
            reason
            reasonRequired={false}
            action={(note) =>
              unwrap(
                api.POST("/api/v1/admin/payments", {
                  params: { header: idem() },
                  body: { user_id: userId, plan_id: plan!.id, currency: plan!.prices[0]!.currency, reference: ref.trim(), ...(note ? { note } : {}) },
                }),
              )
            }
            invalidate={[key, ["admin", "user", userId, "subscriptions"]]}
          >
            <Field label={t("overview.plan")}>
              {(p) => (
                <Select {...p} value={plan?.id ?? ""} onChange={(e) => setPlanId(e.target.value)}>
                  {plans.data.filter((x) => x.status === "active" && x.prices.length).map((x) => (
                    <option key={x.id} value={x.id}>
                      {x.name} · {money(x.prices[0]!.amount_minor, x.prices[0]!.currency)}
                    </option>
                  ))}
                </Select>
              )}
            </Field>
            <Field label={t("admin.reference")} hint={t("admin.referenceHint")}>
              {(p) => <Input {...p} value={ref} onChange={(e) => setRef(e.target.value)} maxLength={200} required />}
            </Field>
          </ActionButton>
        )
      }
    >
      <PaymentTable rows={list.data} loading={list.isLoading} error={list.error} onRetry={() => void list.refetch()} invalidate={[key]} />
    </Panel>
  );
}

/** Payments with approve and refund actions; shared with the payments page. */
export function PaymentTable({
  rows,
  loading,
  error,
  onRetry,
  invalidate,
}: {
  rows: Schemas["Payment"][] | undefined;
  loading?: boolean;
  error?: unknown;
  onRetry?: () => void;
  invalidate: unknown[][];
}) {
  const { t } = useTranslation();
  const { can } = useAuth();
  const [amount, setAmount] = useState("");
  return (
    <DataTable
      rows={rows}
      loading={loading}
      error={error}
      onRetry={onRetry}
      rowKey={(p) => p.id}
      columns={[
        { key: "amt", header: t("billing.amount"), primary: true, cell: (p) => <span className="num font-medium">{money(p.amount_minor, p.currency)}</span> },
        { key: "when", header: t("common.date"), cell: (p) => dateTime(p.created_at) },
        { key: "prov", header: t("admin.provider"), cell: (p) => p.provider },
        { key: "s", header: t("common.status"), cell: (p) => <span className="flex flex-col items-end gap-0.5 md:items-start"><Status value={p.status} />{p.refunded_minor > 0 && <span className="text-[12px] text-muted">{t("admin.refundedAmount", { amount: money(p.refunded_minor, p.currency) })}</span>}</span> },
        {
          key: "x",
          header: <span className="sr-only">{t("common.actions")}</span>,
          cell: (p) => (
            <span className="flex justify-end gap-1.5">
              {p.status === "review" && can("payments:write") && (
                <ActionButton size="sm" label={t("admin.approve")} title={t("admin.approvePayment")} body={t("admin.approveBody")} reason
                  action={(reason) => unwrap(api.POST("/api/v1/admin/payments/{paymentID}/approve", { params: { path: { paymentID: p.id } }, body: { reason } }))} invalidate={invalidate} />
              )}
              {(p.status === "succeeded" || p.status === "review") && can("payments:refund") && p.refunded_minor < p.amount_minor && (
                <ActionButton size="sm" variant="danger" label={p.status === "review" ? t("admin.return") : t("admin.refund")} title={t("admin.refundPayment")} body={t("admin.refundBody")} reason
                  action={(reason) =>
                    unwrap(api.POST("/api/v1/admin/payments/{paymentID}/refund", { params: { path: { paymentID: p.id }, header: idem() }, body: { amount_minor: amount ? toMinor(amount, p.currency) : p.amount_minor - p.refunded_minor, reason } }))
                  }
                  invalidate={invalidate}
                >
                  <NumberField label={t("admin.refundAmount")} hint={t("admin.refundAmountHint", { max: money(p.amount_minor - p.refunded_minor, p.currency) })} value={amount} onChange={setAmount} min={0} step="0.01" />
                </ActionButton>
              )}
            </span>
          ),
        },
      ]}
      empty={<Empty title={t("admin.noPayments")} />}
    />
  );
}

function SessionsPanel({ userId }: { userId: string }) {
  const { t } = useTranslation();
  const { can } = useAuth();
  const key = ["admin", "user", userId, "sessions"];
  const list = useQuery({ queryKey: key, queryFn: () => unwrap(api.GET("/api/v1/admin/users/{userID}/sessions", { params: { path: { userID: userId } } })).then((r) => r.data) });
  return (
    <Panel
      title={t("account.sessions")}
      flush
      actions={
        can("sessions:revoke") &&
        !!list.data?.length && (
          <ActionButton size="sm" variant="danger" label={t("admin.signOutAll")} title={t("admin.signOutAll")} body={t("admin.signOutAllBody")}
            action={() => unwrap(api.DELETE("/api/v1/admin/users/{userID}/sessions", { params: { path: { userID: userId } } }))} invalidate={[key]} />
        )
      }
    >
      <DataTable
        rows={list.data}
        loading={list.isLoading}
        error={list.error}
        onRetry={() => void list.refetch()}
        rowKey={(s) => s.id}
        columns={[
          { key: "a", header: t("account.browser"), primary: true, cell: (s) => describeAgent(s.user_agent) },
          { key: "ip", header: t("account.ip"), cell: (s) => <span className="font-mono text-[13px]">{s.ip ?? "—"}</span> },
          { key: "seen", header: t("account.lastActive"), cell: (s) => relative(s.last_seen_at) },
          { key: "exp", header: t("admin.expires"), cell: (s) => date(s.expires_at) },
        ]}
        empty={<Empty title={t("admin.noSessions")} />}
      />
    </Panel>
  );
}

/** A customer's own prices (docs/modules/pricing.md): override the plan's price on every invoice issued to them. */
function CustomerPrices({ userId }: { userId: string }) {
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
