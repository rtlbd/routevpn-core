import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useNavigate } from "@tanstack/react-router";
import { Check, Copy as CopyIcon, Eye, EyeOff, KeyRound } from "lucide-react";
import { useRef, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { ApiError, api, randomUUID, unwrap, type Schemas } from "@/api/client";
import { useAuth } from "@/auth/session";
import { date, money } from "@/lib/format";
import { adminBody, generatePassword, planEndsAt, resellerBody, signInText, type AdminForm } from "@/lib/people";
import { Button, DefList, Dialog, DialogActions, ErrorNote, Field, Input, Select, cx, fieldErrors, useToast } from "@/ui";
import { useAccount, usePlans } from "../reseller/data";

/*
 * "Create user" (staff) and "Create customer" (resellers), ADR-0045: name,
 * e-mail and a password in one step, optionally starting a plan; without a
 * password the address gets an invitation, as before. After a creation with
 * a password the sign-in details are shown once, to hand over.
 *
 * The password lives only in this component's state: never in the query or
 * mutation cache, storage, URLs or logs. Closing a dialog forgets it.
 */

export type PeopleMode = "admin" | "reseller";

/** What the "Created" dialog shows; forgotten when it closes. */
export interface CreatedAccount {
  userId: string;
  email: string;
  name: string;
  password: string;
  plan?: { name: string; endsAt: string };
}

export function CreateUser({ mode, open, onClose }: { mode: PeopleMode; open: boolean; onClose: () => void }) {
  const { t } = useTranslation();
  const [created, setCreated] = useState<CreatedAccount | null>(null);
  return (
    <>
      <Dialog open={open} onOpenChange={(o) => !o && onClose()} title={mode === "admin" ? t("people.newUser") : t("people.newCustomer")}>
        {/* Unmounted when the dialog closes, which clears the form. */}
        <CreateForm
          mode={mode}
          onClose={onClose}
          onCreated={(c) => {
            onClose();
            setCreated(c);
          }}
        />
      </Dialog>
      {created && <CreatedDialog mode={mode} created={created} onClose={() => setCreated(null)} />}
    </>
  );
}

type Request = { mode: "admin"; body: ReturnType<typeof adminBody> } | { mode: "reseller"; body: ReturnType<typeof resellerBody> };

/** One submission: the request, its Idempotency-Key and what to show after. */
interface Attempt {
  json: string;
  key: string;
  req: Request;
  summary: { email: string; name: string; password: string; plan?: { name: string; days: number } };
}

const EMPTY: AdminForm = { email: "", name: "", password: "", planId: "", sale: "paid", currency: "", reference: "", note: "", reason: "" };
type Sale = AdminForm["sale"];

function CreateForm({ mode, onClose, onCreated }: { mode: PeopleMode; onClose: () => void; onCreated: (c: CreatedAccount) => void }) {
  const { t } = useTranslation();
  const { can } = useAuth();
  const qc = useQueryClient();
  const toast = useToast();
  const [f, setF] = useState<AdminForm>(EMPTY);
  const set = (patch: Partial<AdminForm>) => setF((x) => ({ ...x, ...patch }));
  const [show, setShow] = useState(false);
  const [sentPaid, setSentPaid] = useState(false);
  const attempt = useRef<Attempt | null>(null);

  // Staff: the plans, and the kinds of sale this member of staff may record.
  const canPaid = mode === "admin" && can("payments:write");
  const canFree = mode === "admin" && can("subscriptions:write");
  const adminPlanSection = mode === "admin" && can("plans:read") && (canPaid || canFree);
  const adminPlans = useQuery({
    queryKey: ["admin", "plans"],
    queryFn: () => unwrap(api.GET("/api/v1/admin/plans")).then((r) => r.data),
    enabled: adminPlanSection,
  });
  const sellable = (adminPlans.data ?? []).filter((p) => p.status === "active" && ((canPaid && p.prices.length > 0) || canFree));
  const adminPlan = sellable.find((p) => p.id === f.planId);
  const sales: Sale[] = adminPlan ? [...(canPaid && adminPlan.prices.length > 0 ? (["paid"] as const) : []), ...(canFree ? (["free"] as const) : [])] : [];
  const sale: Sale | undefined = sales.includes(f.sale) ? f.sale : sales[0];
  const price = adminPlan?.prices.find((p) => p.currency === f.currency) ?? adminPlan?.prices[0];

  // Reseller: the offered plans and the wallet.
  const resellerPlans = usePlans(mode === "reseller");
  const account = useAccount(mode === "reseller");
  const offered = (resellerPlans.data ?? []).filter((p) => p.plan_status === "active");
  const offer = offered.find((p) => p.plan_id === f.planId);
  const cur = account.data?.currency;
  const after = account.data && offer ? account.data.balance_minor - offer.wholesale_minor : null;

  // A plan goes only with a password.
  const withPlan = f.password !== "" && (mode === "admin" ? !!adminPlan && !!sale : !!offer);
  const paid = mode === "admin" && withPlan && sale === "paid";

  const m = useMutation({
    // Neither variables nor the password reach the mutation cache, and the
    // mutation is dropped as soon as nothing observes it.
    gcTime: 0,
    mutationFn: async (): Promise<string> => {
      const a = attempt.current!;
      const header = { "Idempotency-Key": a.key };
      if (a.req.mode === "admin") {
        return (await unwrap(api.POST("/api/v1/admin/users", { params: { header }, body: a.req.body }))).data.id;
      }
      return (await unwrap(api.POST("/api/v1/reseller/customers", { params: { header }, body: a.req.body }))).data.user_id;
    },
    onSuccess: (userId) => {
      const a = attempt.current;
      attempt.current = null;
      void qc.invalidateQueries({ queryKey: mode === "admin" ? (a?.summary.plan ? ["admin"] : ["admin", "users"]) : ["reseller"] });
      if (!a?.summary.password) {
        toast(t("reseller.invited", { email: a?.summary.email ?? "" }));
        onClose();
        return;
      }
      const { plan, ...rest } = a.summary;
      onCreated({ ...rest, userId, ...(plan ? { plan: { name: plan.name, endsAt: planEndsAt(plan.days) } } : {}) });
    },
    onError: (err) => {
      // A definite answer is stored with its key (ADR-0015), so the next try
      // needs a new one. An unknown outcome (network, 5xx) keeps the key:
      // sending the same form again then cannot create the account twice.
      // So does one that still runs.
      if (err instanceof ApiError && err.status >= 400 && err.status < 500 && err.retryAfter === undefined) attempt.current = null;
      // The account exists. The form stays open: it holds the password.
      if (err instanceof ApiError && err.code === "already_done") void qc.invalidateQueries({ queryKey: [mode] });
    },
  });

  const submit = () => {
    // Enter pressed again while the first request runs would only meet a
    // 409 for the same key.
    if (m.isPending) return;
    const req: Request =
      mode === "admin"
        ? { mode, body: adminBody({ ...f, planId: withPlan ? f.planId : "", sale: sale ?? "free", currency: price?.currency ?? "" }) }
        : { mode, body: resellerBody({ ...f, planId: withPlan ? f.planId : "" }) };
    const json = JSON.stringify(req);
    if (attempt.current?.json !== json) {
      const plan = !withPlan ? undefined : mode === "admin" ? adminPlan && { name: adminPlan.name, days: adminPlan.duration_days } : offer && { name: offer.plan_name, days: offer.duration_days };
      attempt.current = { json, key: randomUUID(), req, summary: { email: f.email.trim(), name: f.name.trim(), password: f.password, ...(plan ? { plan } : {}) } };
    }
    setSentPaid(paid);
    m.mutate();
  };

  // Errors on the field the API names; anything else in a note.
  const err = m.error;
  const code = err instanceof ApiError ? err.code : undefined;
  const fe = fieldErrors(err);
  const emailTaken = code === "conflict" && !sentPaid && err instanceof ApiError && err.retryAfter === undefined;
  const short = code === "insufficient_balance";
  const used = code === "reference_already_used";
  const errs: Errs = {
    email: fe.email ?? (emailTaken ? t("people.emailTaken") : undefined),
    name: fe.name,
    password: fe.password,
    plan: fe.plan ?? fe["plan.plan_id"] ?? fe["plan.sale"] ?? fe.plan_id ?? (short ? t("people.insufficientBalance") : undefined),
    currency: fe["plan.currency"],
    reference: fe["plan.reference"] ?? (used ? t("errors.reference_already_used") : undefined),
    note: fe["plan.note"],
    reason: fe["plan.reason"],
  };
  const onFields =
    emailTaken ||
    short ||
    used ||
    (code === "validation_failed" && err instanceof ApiError && err.details.length > 0 && err.details.every((d) => FIELDS.has(d.field)));

  const label = !f.password
    ? t("people.createInvite")
    : !withPlan
      ? t("people.create")
      : mode === "admin"
        ? t("people.createWithPlan")
        : offer && cur
          ? t("people.createPay", { amount: money(offer.wholesale_minor, cur) })
          : t("people.create");

  return (
    <form
      className="flex flex-col gap-4"
      onSubmit={(e) => {
        e.preventDefault();
        submit();
      }}
    >
      <Field label={t("people.name")} error={errs.name}>
        {(a) => <Input {...a} value={f.name} onChange={(e) => set({ name: e.target.value })} maxLength={100} autoComplete="off" autoFocus />}
      </Field>
      <Field label={t("auth.email")} error={errs.email}>
        {(a) => (
          <Input {...a} type="email" value={f.email} onChange={(e) => set({ email: e.target.value })} maxLength={mode === "admin" ? 320 : 254} required autoComplete="off" />
        )}
      </Field>
      <Field label={t("auth.password")} hint={t("people.passwordHint")} error={errs.password}>
        {(a) => (
          <div className="flex gap-2">
            <Input
              {...a}
              type={show ? "text" : "password"}
              value={f.password}
              onChange={(e) => set({ password: e.target.value })}
              minLength={12}
              maxLength={128}
              autoComplete="off"
              autoCapitalize="off"
              spellCheck={false}
              className="min-w-0 flex-1 font-mono"
            />
            <Button aria-label={show ? t("people.hidePassword") : t("people.showPassword")} aria-pressed={show} onClick={() => setShow(!show)} className="w-10 shrink-0 px-0">
              {show ? <EyeOff className="size-4" aria-hidden /> : <Eye className="size-4" aria-hidden />}
            </Button>
            <Button
              aria-label={t("people.generate")}
              title={t("people.generate")}
              onClick={() => {
                set({ password: generatePassword() });
                setShow(true);
              }}
              className="w-10 shrink-0 px-0"
            >
              <KeyRound className="size-4" aria-hidden />
            </Button>
          </div>
        )}
      </Field>

      {adminPlanSection && (
        <PlanField
          disabled={!f.password}
          loading={adminPlans.isLoading}
          error={adminPlans.error}
          value={f.planId}
          onChange={(planId) => set({ planId })}
          options={sellable.map((p) => ({ id: p.id, label: `${p.name} · ${t("plans.days", { count: p.duration_days })}` }))}
          fieldError={errs.plan}
        />
      )}
      {adminPlanSection && withPlan && adminPlan && sale && (
        <AdminSale plan={adminPlan} sales={sales} sale={sale} price={price} f={f} set={set} errs={errs} />
      )}

      {mode === "reseller" && (
        <PlanField
          disabled={!f.password}
          loading={resellerPlans.isLoading}
          error={resellerPlans.error}
          value={f.planId}
          onChange={(planId) => set({ planId })}
          options={offered.map((p) => ({ id: p.plan_id, label: cur ? `${p.plan_name} · ${money(p.wholesale_minor, cur)}` : p.plan_name }))}
          fieldError={errs.plan}
          empty={t("reseller.noPlans")}
        />
      )}
      {mode === "reseller" && withPlan && offer && (
        <Box>
          <DefList
            items={[
              [t("people.walletDebit"), <span className="num">{cur ? money(offer.wholesale_minor, cur) : "—"}</span>],
              ...(offer.retail_minor != null && cur ? [[t("people.retail"), <span className="num">{money(offer.retail_minor, cur)}</span>] as [ReactNode, ReactNode]] : []),
              [t("people.balanceAfter"), <span className={cx("num font-medium", after != null && after < 0 && "text-warn")}>{after != null && cur ? money(after, cur) : "—"}</span>],
            ]}
          />
          {account.error ? <ErrorNote error={account.error} /> : null}
          {after != null && after < 0 && <p className="text-[13px] text-warn">{t("people.balanceShort")}</p>}
        </Box>
      )}

      {!onFields && <ErrorNote error={err} reason={mode === "admin"} />}
      <DialogActions>
        <Button onClick={onClose}>{t("common.cancel")}</Button>
        <Button type="submit" variant="primary" busy={m.isPending}>
          {label}
        </Button>
      </DialogActions>
    </form>
  );
}

interface Errs {
  email?: string;
  name?: string;
  password?: string;
  plan?: string;
  currency?: string;
  reference?: string;
  note?: string;
  reason?: string;
}

/** API field names shown on a field of the form. */
const FIELDS = new Set(["email", "name", "password", "plan", "plan.plan_id", "plan.sale", "plan_id", "plan.currency", "plan.reference", "plan.note", "plan.reason"]);

function Box({ children }: { children: ReactNode }) {
  return <div className="flex flex-col gap-3 rounded-[var(--radius)] border border-line bg-surface-2 p-3">{children}</div>;
}

/** The optional plan: usable only once a password is set. */
function PlanField({
  disabled,
  loading,
  error,
  value,
  onChange,
  options,
  fieldError,
  empty,
}: {
  disabled: boolean;
  loading: boolean;
  error: unknown;
  value: string;
  onChange: (id: string) => void;
  options: { id: string; label: string }[];
  fieldError?: string;
  empty?: string;
}) {
  const { t } = useTranslation();
  if (error) return <ErrorNote error={error} />;
  const none = !loading && options.length === 0;
  return (
    <Field label={t("people.plan")} hint={disabled ? t("people.planNeedsPassword") : none ? (empty ?? t("people.noPlans")) : undefined} error={fieldError}>
      {(a) => (
        <Select {...a} value={disabled ? "" : value} onChange={(e) => onChange(e.target.value)} disabled={disabled || loading || none}>
          <option value="">{loading ? t("common.loading") : t("people.noPlan")}</option>
          {options.map((o) => (
            <option key={o.id} value={o.id}>
              {o.label}
            </option>
          ))}
        </Select>
      )}
    </Field>
  );
}

/** Staff: paid (a payment received by other means) or free (a grant). */
function AdminSale({
  plan,
  sales,
  sale,
  price,
  f,
  set,
  errs,
}: {
  plan: Schemas["Plan"];
  sales: Sale[];
  sale: Sale;
  price?: Schemas["PriceItem"];
  f: AdminForm;
  set: (patch: Partial<AdminForm>) => void;
  errs: Errs;
}) {
  const { t } = useTranslation();
  return (
    <Box>
      {sales.length > 1 && (
        <div role="radiogroup" aria-label={t("people.sale")} className="grid grid-cols-2 gap-1 rounded-[var(--radius)] border border-line bg-surface p-1">
          {sales.map((k) => (
            <button
              key={k}
              type="button"
              role="radio"
              aria-checked={sale === k}
              onClick={() => set({ sale: k })}
              className={cx("h-10 truncate rounded-[var(--radius-sm)] px-2 text-[13.5px]", sale === k ? "bg-ink text-bg" : "text-ink-2 hover:bg-surface-2")}
            >
              {k === "paid" ? t("people.paid", { price: price ? money(price.amount_minor, price.currency) : "" }) : t("people.free")}
            </button>
          ))}
        </div>
      )}
      {sale === "paid" ? (
        <>
          <div className="grid gap-3 sm:grid-cols-2">
            <Field label={t("people.currency")} error={errs.currency}>
              {(a) => (
                <Select {...a} value={price?.currency ?? ""} onChange={(e) => set({ currency: e.target.value })}>
                  {plan.prices.map((p) => (
                    <option key={p.currency} value={p.currency}>
                      {p.currency} · {money(p.amount_minor, p.currency)}
                    </option>
                  ))}
                </Select>
              )}
            </Field>
            <Field label={t("adminWallet.reference")} error={errs.reference}>
              {(a) => <Input {...a} value={f.reference} onChange={(e) => set({ reference: e.target.value })} maxLength={200} required autoComplete="off" className="font-mono" />}
            </Field>
          </div>
          <Field label={t("people.note")} error={errs.note}>
            {(a) => <Input {...a} value={f.note} onChange={(e) => set({ note: e.target.value })} maxLength={500} autoComplete="off" />}
          </Field>
          <p className="text-[13px] text-muted">{t("people.paidNote")}</p>
        </>
      ) : (
        <>
          <Field label={t("people.reason")} hint={t("admin.reasonHint")} error={errs.reason}>
            {(a) => <Input {...a} value={f.reason} onChange={(e) => set({ reason: e.target.value })} maxLength={500} autoComplete="off" />}
          </Field>
          <p className="text-[13px] text-muted">{t("people.freeNote")}</p>
        </>
      )}
    </Box>
  );
}

/** After a creation with a password: the sign-in details, shown once. */
function CreatedDialog({ mode, created, onClose }: { mode: PeopleMode; created: CreatedAccount; onClose: () => void }) {
  const { t } = useTranslation();
  const navigate = useNavigate();
  return (
    <Dialog
      open
      onOpenChange={(o) => !o && onClose()}
      title={mode === "admin" ? t("people.userCreated") : t("people.customerCreated")}
      description={created.name ? `${created.name} · ${created.email}` : created.email}
    >
      <div className="flex flex-col gap-4">
        {created.plan && (
          <p className="flex items-start gap-2 text-[14px] text-signal">
            <Check className="mt-0.5 size-4 shrink-0" aria-hidden />
            {t("people.planStarted", { plan: created.plan.name, date: date(created.plan.endsAt) })}
          </p>
        )}
        <SignInDetails title={t("people.detailsTitle")} email={created.email} password={created.password} />
        <p className="text-[12.5px] text-muted">{t("people.notStored")}</p>
        <DialogActions>
          <Button onClick={onClose}>{t("common.close")}</Button>
          <Button
            onClick={() => {
              onClose();
              if (mode === "admin") void navigate({ to: "/admin/users/$userId", params: { userId: created.userId } });
              else void navigate({ to: "/reseller/customers/$userId", params: { userId: created.userId } });
            }}
          >
            {t("people.openProfile")}
          </Button>
        </DialogActions>
      </div>
    </Dialog>
  );
}

/**
 * The sign-in details of a new account (e-mail, password, the sign-in
 * page), to copy and hand over. Shown once; never stored.
 */
export function SignInDetails({ title, email, password }: { title: string; email: string; password: string }) {
  const { t } = useTranslation();
  const [copy, setCopy] = useState<"idle" | "done" | "failed">("idle");
  const text = signInText(
    { title, email: t("people.detailsEmail"), password: t("people.detailsPassword"), signIn: t("people.detailsSignIn") },
    { email, password, origin: window.location.origin },
  );
  const doCopy = () => {
    // navigator.clipboard exists only in a secure context.
    const clip = typeof navigator !== "undefined" ? (navigator.clipboard as Clipboard | undefined) : undefined;
    if (!clip) return setCopy("failed");
    clip.writeText(text).then(
      () => setCopy("done"),
      () => setCopy("failed"),
    );
  };
  return (
    <>
      <pre className="whitespace-pre-wrap break-all rounded-[var(--radius)] border border-line bg-surface-2 p-3 font-mono text-[13px] leading-6 text-ink select-all">{text}</pre>
      <Button variant="primary" className="h-11" onClick={doCopy}>
        {copy === "done" ? <Check className="size-4" aria-hidden /> : <CopyIcon className="size-4" aria-hidden />}
        {t("people.copyDetails")}
      </Button>
      <p aria-live="polite" className={cx("text-[13px]", copy === "failed" ? "text-warn" : "text-ink-2", copy === "idle" && "sr-only")}>
        {copy === "done" ? t("people.copied") : copy === "failed" ? t("people.copyFailed") : ""}
      </p>
    </>
  );
}
