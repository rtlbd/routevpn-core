import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useNavigate } from "@tanstack/react-router";
import { Check, Eye, EyeOff, KeyRound, Search } from "lucide-react";
import { useRef, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { ApiError, api, randomUUID, unwrap, type Schemas } from "@/api/client";
import { useAuth } from "@/auth/session";
import { money, num, toMinor } from "@/lib/format";
import { generatePassword } from "@/lib/people";
import {
  ACCOUNT_SEARCH_LIMIT,
  accountSearchPrefix,
  createResellerBody,
  currencyOptions,
  hasDeposit,
  pickable,
  priceSourceKey,
  priceSourceTone,
  type NewResellerForm,
} from "@/lib/resellers";
import { useDebouncedParam } from "@/lib/search";
import { Badge, Button, Dialog, DialogActions, ErrorNote, Field, Input, Select, cx, fieldErrors } from "@/ui";
import { SignInDetails } from "../../people/CreateUser";
import { Status } from "../../status";

/*
 * "New reseller" (ADR-0046): a new account with a password, or an existing
 * one, made a reseller in one step, optionally with an opening deposit.
 * After a new account the sign-in details are shown once, to hand over.
 *
 * The password lives only in this component's state: never in the query or
 * mutation cache, storage, URLs or logs. Closing a dialog forgets it.
 */

/** What the "Reseller created" dialog shows; forgotten when it closes. */
interface Created {
  id: string;
  shop: string;
  email: string;
  balance: string;
  /** A new account's password; empty for an existing account. */
  password: string;
  /** Plans the reseller can sell, as previewed (unknown if the preview failed). */
  plans?: number;
}

export function NewReseller({ open, onClose }: { open: boolean; onClose: () => void }) {
  const { t } = useTranslation();
  const [created, setCreated] = useState<Created | null>(null);
  return (
    <>
      <Dialog open={open} onOpenChange={(o) => !o && onClose()} title={t("adminRes.new")}>
        {/* Unmounted when the dialog closes, which clears the form. */}
        <CreateForm
          onClose={onClose}
          onCreated={(c) => {
            onClose();
            setCreated(c);
          }}
        />
      </Dialog>
      {created && <CreatedDialog created={created} onClose={() => setCreated(null)} />}
    </>
  );
}

const CURRENCY = /^[A-Z]{3}$/;

type Who = NewResellerForm["who"];

/** One submission: the body, its Idempotency-Key and what to show after. */
interface Attempt {
  json: string;
  key: string;
  body: ReturnType<typeof createResellerBody>;
  who: Who;
  password: string;
}

/** API field names shown on a field of the form. */
const FIELDS = new Set(["account.email", "email", "account.password", "password", "account.name", "user_id", "name", "currency", "deposit", "deposit.amount_minor", "deposit.reason"]);

function CreateForm({ onClose, onCreated }: { onClose: () => void; onCreated: (c: Created) => void }) {
  const { t } = useTranslation();
  const { can } = useAuth();
  const qc = useQueryClient();
  const modes: Who[] = [...(can("users:create") ? (["new"] as const) : []), ...(can("users:read") ? (["existing"] as const) : [])];
  const [f, setF] = useState<NewResellerForm>({ who: "new", name: "", email: "", password: "", userId: "", shop: "", currency: "BDT", deposit: "", reason: "" });
  const set = (patch: Partial<NewResellerForm>) => setF((x) => ({ ...x, ...patch }));
  const who: Who | undefined = modes.includes(f.who) ? f.who : modes[0];
  const [show, setShow] = useState(false);
  const [picked, setPicked] = useState<Schemas["AdminUser"] | null>(null);
  const attempt = useRef<Attempt | null>(null);
  // The kind of account of the last submission, to place its errors.
  const [sentWho, setSentWho] = useState<Who | undefined>(undefined);

  const plans = useQuery({
    queryKey: ["admin", "plans"],
    queryFn: () => unwrap(api.GET("/api/v1/admin/plans")).then((r) => r.data),
    enabled: can("plans:read"),
  });
  const cur = f.currency.trim().toUpperCase();
  const preview = useQuery({
    queryKey: ["admin", "resellers", "default-plans", cur],
    queryFn: () => unwrap(api.GET("/api/v1/admin/resellers/default-plans", { params: { query: { currency: cur } } })).then((r) => r.data),
    enabled: CURRENCY.test(cur),
  });
  const deposit = hasDeposit({ deposit: f.deposit, currency: cur });

  const m = useMutation({
    // Neither variables nor the password reach the mutation cache, and the
    // mutation is dropped as soon as nothing observes it.
    gcTime: 0,
    mutationFn: async () => {
      const a = attempt.current!;
      return (await unwrap(api.POST("/api/v1/admin/resellers", { params: { header: { "Idempotency-Key": a.key } }, body: a.body }))).data;
    },
    onSuccess: (r) => {
      const a = attempt.current;
      attempt.current = null;
      void qc.invalidateQueries({ queryKey: ["admin", "resellers"] });
      if (a?.who === "new") void qc.invalidateQueries({ queryKey: ["admin", "users"] });
      onCreated({
        id: r.id,
        shop: r.name,
        email: r.email,
        balance: money(r.balance_minor, r.currency),
        password: a?.who === "new" ? a.password : "",
        ...(preview.data && cur === r.currency ? { plans: preview.data.length } : {}),
      });
    },
    onError: (err) => {
      // A definite answer is stored with its key (ADR-0015), so the next try
      // needs a new one. An unknown outcome (network, 5xx) keeps the key:
      // sending the same form again then cannot create the reseller twice.
      // So does one that still runs.
      if (err instanceof ApiError && err.status >= 400 && err.status < 500 && err.retryAfter === undefined) attempt.current = null;
      // The reseller exists. The form stays open: it holds the password.
      if (err instanceof ApiError && err.code === "already_done") void qc.invalidateQueries({ queryKey: ["admin"] });
    },
  });

  const submit = () => {
    if (m.isPending || !who) return;
    const body = createResellerBody({ ...f, who, currency: cur, userId: picked?.id ?? "" });
    const json = JSON.stringify(body);
    if (attempt.current?.json !== json) {
      attempt.current = { json, key: randomUUID(), body, who, password: f.password };
    }
    setSentWho(who);
    m.mutate();
  };

  // Errors on the field the API names; anything else in a note.
  const err = m.error;
  const code = err instanceof ApiError ? err.code : undefined;
  const fe = fieldErrors(err);
  const conflict = code === "conflict" && err instanceof ApiError && err.retryAfter === undefined;
  const missing = code === "not_found" && sentWho === "existing";
  const errs = {
    email: fe["account.email"] ?? fe.email ?? (conflict && sentWho === "new" ? t("people.emailTaken") : undefined),
    password: fe["account.password"] ?? fe.password,
    name: fe["account.name"],
    account: fe.user_id ?? (conflict && sentWho === "existing" ? t("adminRes.cannotBecome") : missing ? t("adminRes.noUser") : undefined),
    shop: fe.name,
    currency: fe.currency,
    amount: fe["deposit.amount_minor"] ?? fe.deposit,
    reason: fe["deposit.reason"],
  };
  // On the fields when they are on screen (the same kind of account as sent).
  const placed =
    sentWho === who &&
    (conflict || missing || (code === "validation_failed" && err instanceof ApiError && err.details.length > 0 && err.details.every((d) => FIELDS.has(d.field))));

  if (!who) {
    return (
      <div className="flex flex-col gap-4">
        <p className="text-sm text-ink-2">{t("adminRes.noAccountPermission")}</p>
        <DialogActions>
          <Button onClick={onClose}>{t("common.close")}</Button>
        </DialogActions>
      </div>
    );
  }

  return (
    <form
      className="flex flex-col gap-4"
      onSubmit={(e) => {
        e.preventDefault();
        submit();
      }}
    >
      {modes.length > 1 && (
        <div role="radiogroup" aria-label={t("adminRes.whichAccount")} className="grid grid-cols-2 gap-1 rounded-[var(--radius)] border border-line bg-surface-2 p-1">
          {modes.map((k) => (
            <button
              key={k}
              type="button"
              role="radio"
              aria-checked={who === k}
              onClick={() => set({ who: k })}
              className={cx("h-10 truncate rounded-[var(--radius-sm)] px-2 text-[13.5px]", who === k ? "bg-ink text-bg" : "text-ink-2 hover:bg-surface")}
            >
              {k === "new" ? t("adminRes.newAccount") : t("adminRes.existingAccount")}
            </button>
          ))}
        </div>
      )}

      {who === "new" ? (
        <>
          <Field label={t("people.name")} error={errs.name}>
            {(a) => <Input {...a} value={f.name} onChange={(e) => set({ name: e.target.value })} maxLength={100} autoComplete="off" />}
          </Field>
          <Field label={t("auth.email")} error={errs.email}>
            {(a) => <Input {...a} type="email" value={f.email} onChange={(e) => set({ email: e.target.value })} maxLength={320} required autoComplete="off" />}
          </Field>
          <Field label={t("auth.password")} hint={t("adminRes.passwordHint")} error={errs.password}>
            {(a) => (
              <div className="flex gap-2">
                <Input
                  {...a}
                  type={show ? "text" : "password"}
                  value={f.password}
                  onChange={(e) => set({ password: e.target.value })}
                  minLength={12}
                  maxLength={128}
                  required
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
        </>
      ) : (
        <AccountPicker picked={picked} onPick={setPicked} error={errs.account} />
      )}

      <div className="grid grid-cols-[1fr_6.5rem] gap-3">
        <Field label={t("adminRes.shopName")} error={errs.shop}>
          {(a) => <Input {...a} value={f.shop} onChange={(e) => set({ shop: e.target.value })} required maxLength={100} autoComplete="off" />}
        </Field>
        <Field label={t("adminPlans.currency")} error={errs.currency}>
          {(a) =>
            plans.data ? (
              <Select {...a} value={cur} onChange={(e) => set({ currency: e.target.value })}>
                {currencyOptions(plans.data, cur).map((c) => (
                  <option key={c} value={c}>
                    {c}
                  </option>
                ))}
              </Select>
            ) : (
              <Input {...a} value={f.currency} onChange={(e) => set({ currency: e.target.value.toUpperCase() })} required maxLength={3} pattern="[A-Za-z]{3}" autoComplete="off" className="font-mono uppercase" />
            )
          }
        </Field>
      </div>
      <p className="-mt-2 text-[13px] text-muted">{t("adminRes.currencyHint")}</p>

      <Box>
        <h3 className="text-[13px] font-medium tracking-wide text-ink-2 uppercase">{t("adminRes.deposit")}</h3>
        <div className="grid grid-cols-2 gap-3">
          <Field label={t("adminRes.amount", { cur: CURRENCY.test(cur) ? cur : "" })} error={errs.amount}>
            {(a) => <Input {...a} type="number" inputMode="decimal" min={0} step="0.01" value={f.deposit} onChange={(e) => set({ deposit: e.target.value })} className="num" />}
          </Field>
          <Field label={t("adminRes.depositReason")} error={errs.reason}>
            {(a) => (
              <Input
                {...a}
                value={f.reason}
                onChange={(e) => set({ reason: e.target.value })}
                required={deposit}
                maxLength={500}
                placeholder={t("adminRes.depositReasonPlaceholder")}
                autoComplete="off"
                className="font-mono"
              />
            )}
          </Field>
        </div>
        <p className="text-[12.5px] text-muted">{t("adminRes.depositNote")}</p>
      </Box>

      <PlanPreview currency={cur} q={preview} />

      {!placed && <ErrorNote error={err} reason />}
      <DialogActions>
        <Button onClick={onClose}>{t("common.cancel")}</Button>
        <Button type="submit" variant="primary" busy={m.isPending} disabled={who === "existing" && !picked}>
          {deposit ? t("adminRes.createWithDeposit", { amount: money(toMinor(f.deposit, cur), cur) }) : t("adminRes.create")}
        </Button>
      </DialogActions>
    </form>
  );
}

function Box({ children }: { children: ReactNode }) {
  return <div className="flex flex-col gap-3 rounded-[var(--radius)] border border-line bg-surface-2 p-3">{children}</div>;
}

/**
 * An existing account, found by the start of its e-mail address as one
 * types (GET /admin/users?email_prefix=, debounced, from two characters).
 */
function AccountPicker({ picked, onPick, error }: { picked: Schemas["AdminUser"] | null; onPick: (u: Schemas["AdminUser"] | null) => void; error?: string }) {
  const { t } = useTranslation();
  const [prefix, setPrefix] = useState("");
  const [text, setText] = useDebouncedParam(prefix, setPrefix, 320);
  const p = accountSearchPrefix(prefix);
  const found = useQuery({
    queryKey: ["admin", "users", "pick", p],
    queryFn: () => unwrap(api.GET("/api/v1/admin/users", { params: { query: { email_prefix: p!, limit: ACCOUNT_SEARCH_LIMIT } } })).then((r) => r.data),
    enabled: !!p && !picked,
  });

  if (picked) {
    return (
      <div role="group" aria-labelledby="new-reseller-account" className="flex flex-col gap-1.5">
        <span id="new-reseller-account" className="text-[13px] font-medium text-ink-2">
          {t("adminRes.account")}
        </span>
        <div className="flex items-center justify-between gap-3 rounded-[var(--radius)] border border-ink bg-surface-2 px-3 py-2">
          <span className="min-w-0">
            <span className="block truncate text-[14px] font-medium">{picked.email}</span>
            {picked.display_name && <span className="block truncate text-[12.5px] text-muted">{picked.display_name}</span>}
          </span>
          <Button size="sm" className="shrink-0 max-sm:h-10" onClick={() => onPick(null)} aria-label={`${t("adminRes.change")}: ${picked.email}`}>
            {t("adminRes.change")}
          </Button>
        </div>
        {error && (
          <p role="alert" className="text-[13px] text-danger">
            {error}
          </p>
        )}
      </div>
    );
  }

  let results: ReactNode = null;
  if (!p) results = null;
  else if (found.isLoading) results = <p className="text-[13px] text-muted" role="status">{t("adminRes.searching")}</p>;
  else if (found.error) results = <ErrorNote error={found.error} />;
  else if (found.data && found.data.length === 0) results = <p className="text-[13px] text-muted">{t("adminRes.noAccountFound")}</p>;
  else if (found.data) {
    results = (
      <ul className="overflow-hidden rounded-[var(--radius)] border border-line bg-surface text-[14px]" aria-label={t("adminRes.accountsFound")}>
        {found.data.map((u, i) => {
          const ok = pickable(u);
          return (
            <li key={u.id} className={cx(i > 0 && "border-t border-line")}>
              <button
                type="button"
                disabled={!ok}
                onClick={() => onPick(u)}
                className="flex min-h-11 w-full items-center justify-between gap-2 px-3 py-2 text-left hover:bg-surface-2 disabled:cursor-not-allowed disabled:text-muted disabled:hover:bg-transparent"
              >
                <span className="min-w-0">
                  <span className="block truncate">{u.email}</span>
                  {u.display_name && <span className="block truncate text-[12.5px] text-muted">{u.display_name}</span>}
                </span>
                {!ok && <Status value={u.status} />}
              </button>
            </li>
          );
        })}
      </ul>
    );
  }

  return (
    <Field label={t("adminRes.findAccount")} hint={t("adminRes.findAccountHint")} error={error}>
      {(a) => (
        <div className="flex flex-col gap-1.5">
          <div className="relative">
            <Search className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted" aria-hidden />
            <Input {...a} type="search" value={text} onChange={(e) => setText(e.target.value)} maxLength={320} autoComplete="off" spellCheck={false} className="pl-9" />
          </div>
          {results}
        </div>
      )}
    </Field>
  );
}

/** What a new reseller in `currency` could sell, at what price (GET /admin/resellers/default-plans). */
function PlanPreview({ currency, q }: { currency: string; q: { data?: Schemas["ResellerPlan"][]; isLoading: boolean; error: unknown; refetch: () => unknown } }) {
  const { t } = useTranslation();
  let body: ReactNode;
  if (!CURRENCY.test(currency)) body = <p className="text-[13px] text-muted">{t("adminRes.previewNeedsCurrency")}</p>;
  else if (q.isLoading) body = <p className="text-[13px] text-muted" role="status">{t("common.loading")}</p>;
  else if (q.error) body = <ErrorNote error={q.error} />;
  else if (!q.data || q.data.length === 0) body = <p className="text-[13px] text-muted">{t("adminRes.previewNone", { cur: currency })}</p>;
  else
    body = (
      <ul className="flex flex-col divide-y divide-line text-[14px]">
        {q.data.map((p) => (
          <li key={p.plan_id} className="flex items-center justify-between gap-3 py-2">
            <span className="flex min-w-0 flex-col items-start gap-1">
              <span className="truncate">
                {p.plan_name} <span className="text-[12.5px] text-muted">· {t("plans.days", { count: p.duration_days })}</span>
              </span>
              <Badge tone={priceSourceTone(p.price_source)}>{t(priceSourceKey(p.price_source))}</Badge>
            </span>
            <span className="num shrink-0 text-right">
              {money(p.wholesale_minor, currency)}
              {p.retail_minor != null && <span className="block text-[12.5px] text-muted">{t("reseller.retailShort", { price: money(p.retail_minor, currency) })}</span>}
            </span>
          </li>
        ))}
      </ul>
    );
  return (
    <section className="rounded-[var(--radius)] border border-line p-3" aria-labelledby="new-reseller-plans">
      <h3 id="new-reseller-plans" className="mb-2 text-[13px] font-medium tracking-wide text-ink-2 uppercase">
        {t("adminRes.previewTitle")}
        {q.data && q.data.length > 0 && <span className="num ml-1.5 text-muted">{num(q.data.length)}</span>}
      </h3>
      {body}
      <p className="mt-2 text-[12.5px] text-muted">
        {t("adminRes.previewNote")}{" "}
        <Link to="/admin/pricing" className="text-ink-2 underline decoration-line-strong underline-offset-2">
          {t("adminRes.previewLink")}
        </Link>
      </p>
    </section>
  );
}

/** After the creation: the summary and, for a new account, the sign-in details once. */
function CreatedDialog({ created, onClose }: { created: Created; onClose: () => void }) {
  const { t } = useTranslation();
  const navigate = useNavigate();
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()} title={t("adminRes.created")} description={`${created.shop} · ${created.email}`}>
      <div className="flex flex-col gap-4">
        <p className="flex items-start gap-2 text-[14px] text-signal">
          <Check className="mt-0.5 size-4 shrink-0" aria-hidden />
          <span>
            {t("adminRes.createdSummary", { name: created.shop, balance: created.balance })}
            {created.plans != null && ` · ${t("adminRes.createdPlans", { count: created.plans, n: num(created.plans) })}`}
          </span>
        </p>
        {created.password ? (
          <>
            <SignInDetails title={t("adminRes.detailsTitle")} email={created.email} password={created.password} />
            <p className="text-[12.5px] text-muted">
              {t("people.notStored")} {t("adminRes.twoFactorOptional")}
            </p>
          </>
        ) : (
          <p className="text-[13.5px] text-ink-2">
            {t("adminRes.existingNext")} {t("adminRes.twoFactorOptional")}
          </p>
        )}
        <DialogActions>
          <Button onClick={onClose}>{t("common.close")}</Button>
          <Button
            onClick={() => {
              onClose();
              void navigate({ to: "/admin/resellers/$resellerId", params: { resellerId: created.id } });
            }}
          >
            {t("adminRes.openPage")}
          </Button>
        </DialogActions>
      </div>
    </Dialog>
  );
}
