import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { ApiError, api, unwrap, type Schemas } from "@/api/client";
import { useAuth } from "@/auth/session";
import { dateTime, moneyShort, relative } from "@/lib/format";
import { useBeforePages } from "@/lib/paging";
import { TOPUP_STATUSES, TOPUP_STATUS_DEFAULT, enumParam } from "@/lib/search";
import { mobileNumber, validMobile } from "@/lib/wallet";
import { Button, Copy, DataTable, Dialog, DialogActions, Empty, ErrorNote, Field, Input, LoadMore, Panel, Select, Stat, StatRow, Textarea, fieldErrors, useToast } from "@/ui";
import { CodeField, PasswordField, useReauthErrors } from "../app/account/Reauth";
import { TopupStatus } from "../status";
import { useWalletSummary } from "../wallet/adminData";
import { Failed, Line } from "../wallet/parts";

type Topup = Schemas["AdminWalletTopup"];

function useOwner() {
  const { t } = useTranslation();
  return (x: Topup) => x.user_email ?? (x.user_card_last4 ? t("account.cardLabel", { last4: x.user_card_last4 }) : x.user_id.slice(0, 8));
}

/** The first tab of the payments page: top-ups waiting for staff (ADR-0054). */
export function Topups({ status, onStatus }: { status: string | undefined; onStatus: (s: string) => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const owner = useOwner();
  const [open, setOpen] = useState<Topup | null>(null);
  const shown = status ?? TOPUP_STATUS_DEFAULT;
  const filter = enumParam(shown, TOPUP_STATUSES);
  const summary = useWalletSummary();
  const list = useBeforePages<Topup, string>(["admin", "wallet", "topups", shown], (before, limit) =>
    unwrap(api.GET("/api/v1/admin/wallet/topups", { params: { query: { before, limit, ...(filter ? { status: filter } : {}) } } })).then((r) => r.data),
  );
  // A top-up came in or was decided elsewhere: the list follows the count.
  const waiting = summary.data?.pending_topups;
  const before = useRef(waiting);
  useEffect(() => {
    if (before.current !== undefined && waiting !== before.current) void qc.invalidateQueries({ queryKey: ["admin", "wallet", "topups"] });
    before.current = waiting;
  }, [waiting, qc]);
  const s = summary.data;
  const fig = (minor: number | undefined) => (s && minor !== undefined ? moneyShort(minor, s.currency) : "—");
  const columns = [
    {
      key: "u",
      header: t("wallet.byCustomer"),
      primary: true,
      cell: (x: Topup) => (
        <Link to="/admin/users/$userId" params={{ userId: x.user_id }} onClick={(e) => e.stopPropagation()} className="underline-offset-2 hover:underline">
          {owner(x)}
        </Link>
      ),
    },
    { key: "n", header: t("adminWallet.amount"), cell: (x: Topup) => <b className="num">{moneyShort(x.amount_minor, x.currency)}</b> },
    { key: "v", header: t("adminWallet.method"), cell: (x: Topup) => t(`wallet.method.${x.method}`) },
    {
      key: "t",
      header: "TrxID",
      cell: (x: Topup) => <span className="font-mono text-[13px]">{x.reference}</span>,
    },
    { key: "a", header: t("adminWallet.time"), cell: (x: Topup) => <span className="text-muted" title={dateTime(x.created_at)}>{relative(x.created_at)}</span> },
    { key: "s", header: t("common.status"), cell: (x: Topup) => <TopupStatus value={x.status} /> },
  ];
  return (
    <div className="grid gap-4">
      {summary.error && !s ? (
        <Failed error={summary.error} retry={summary.refetch} />
      ) : (
        <StatRow>
          <Stat label={t("adminWallet.allBalances")} value={fig(s?.balance_minor)} />
          <Stat label={t("adminWallet.today")} value={fig(s?.topped_up_today_minor)} />
          <Stat label={t("adminWallet.month")} value={fig(s?.topped_up_month_minor)} />
        </StatRow>
      )}
      <Panel
        flush
        actions={
          <Select value={shown} onChange={(e) => onStatus(e.target.value)} className="h-9 w-auto" aria-label={t("common.status")}>
            {TOPUP_STATUSES.map((x) => (
              <option key={x} value={x}>
                {t(`wallet.status.${x}`)}
              </option>
            ))}
            <option value="any">{t("admin.anyStatus")}</option>
          </Select>
        }
      >
        <DataTable
          rows={list.rows}
          loading={list.isLoading}
          error={list.error}
          onRetry={() => void list.refetch()}
          rowKey={(x) => x.id}
          onRowClick={setOpen}
          columns={columns}
          // The phone card is a button: the same rows, with the name as text (the review links to the user).
          card={(x) => (
            <>
              <span className="mb-1.5 block font-medium break-words">{owner(x)}</span>
              <span className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 text-[13.5px]">
                {columns.slice(1).map((c) => (
                  <span key={c.key} className="contents">
                    <span className="text-muted">{c.header}</span>
                    <span className="min-w-0 text-right break-words">{c.cell(x)}</span>
                  </span>
                ))}
              </span>
            </>
          )}
          empty={<Empty title={shown === "pending" ? t("adminWallet.noPending") : t("adminWallet.none")} />}
          footer={<LoadMore hasMore={!!list.hasNextPage} loading={list.isFetchingNextPage} onClick={() => void list.fetchNextPage()} />}
        />
      </Panel>
      <Dialog open={!!open} onOpenChange={(o) => !o && setOpen(null)} title={t("adminWallet.review")}>
        {open && <Review key={open.id} topup={open} onDone={() => setOpen(null)} />}
      </Dialog>
    </div>
  );
}

function Review({ topup: x, onDone }: { topup: Topup; onDone: () => void }) {
  const { t } = useTranslation();
  const { can, profile } = useAuth();
  const qc = useQueryClient();
  const toast = useToast();
  const owner = useOwner();
  const [rejecting, setRejecting] = useState(false);
  const [reason, setReason] = useState(t("adminWallet.rejectDefault"));
  const path = { topupID: x.id };
  const m = useMutation({
    mutationFn: (approve: boolean) =>
      approve
        ? unwrap(api.POST("/api/v1/admin/wallet/topups/{topupID}/approve", { params: { path } }))
        : unwrap(api.POST("/api/v1/admin/wallet/topups/{topupID}/reject", { params: { path }, body: { reason: reason.trim() } })),
    onSuccess: (_, approve) => {
      toast(approve ? t("adminWallet.approved", { amount: moneyShort(x.amount_minor, x.currency) }) : t("adminWallet.rejected"));
      onDone();
    },
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: ["admin", "wallet"] });
      void qc.invalidateQueries({ queryKey: ["admin", "user", x.user_id] });
    },
  });
  const pending = x.status === "pending";
  const self = profile?.id === x.user_id;
  const decide = pending && !self && can("payments:write");
  const method = t(`wallet.method.${x.method}`);
  const conflict = m.error instanceof ApiError && m.error.code === "conflict";
  return (
    <form
      onSubmit={(e) => {
        e.preventDefault();
        if (!m.isPending) m.mutate(!rejecting);
      }}
    >
      <dl className="divide-y divide-line">
        <Line k={t("wallet.byCustomer")}>
          <Link to="/admin/users/$userId" params={{ userId: x.user_id }} className="underline decoration-line-strong underline-offset-2 hover:decoration-ink">
            {owner(x)}
          </Link>
        </Line>
        <Line k={t("adminWallet.amount")}>{moneyShort(x.amount_minor, x.currency)}</Line>
        <Line k={x.method === "bkash" || x.method === "nagad" ? `${method} TrxID` : method}>
          <Copy value={x.reference} />
        </Line>
        {pending ? (
          !rejecting && (
            <Line k={t("wallet.newBalance")}>
              {moneyShort(x.balance_minor, x.currency)} → {moneyShort(x.balance_minor + x.amount_minor, x.currency)}
            </Line>
          )
        ) : (
          <>
            <Line k={t("common.status")}>
              <TopupStatus value={x.status} />
            </Line>
            <Line k={t("adminWallet.time")}>{dateTime(x.decided_at)}</Line>
          </>
        )}
        {x.reject_reason && <Line k={t("admin.reason")}>{x.reject_reason}</Line>}
      </dl>
      {decide && !rejecting && <p className="mt-3 text-[13px] text-muted">{t("adminWallet.checkFirst", { method })}</p>}
      {pending && self && <p className="mt-3 text-[13px] text-muted">{t("adminWallet.own")}</p>}
      {rejecting && (
        <Field label={t("admin.reason")} hint={t("adminWallet.reasonHint")} className="mt-3">
          {(p) => <Textarea {...p} value={reason} onChange={(e) => setReason(e.target.value)} maxLength={500} required rows={2} />}
        </Field>
      )}
      {conflict ? (
        <p role="alert" className="mt-3 text-sm text-danger">
          {t("adminWallet.conflict")}
        </p>
      ) : (
        <ErrorNote error={m.error} className="mt-3" />
      )}
      {decide && (
        <DialogActions>
          {rejecting ? (
            <>
              <Button onClick={() => (setRejecting(false), m.reset())}>{t("common.back")}</Button>
              <Button type="submit" variant="danger" busy={m.isPending} disabled={!reason.trim()}>
                {t("adminWallet.reject")}
              </Button>
            </>
          ) : (
            <>
              <Button variant="danger" disabled={m.isPending} onClick={() => (setRejecting(true), m.reset())}>
                {t("adminWallet.reject")}
              </Button>
              <Button type="submit" variant="primary" busy={m.isPending}>
                {t("adminWallet.approve")}
              </Button>
            </>
          )}
        </DialogActions>
      )}
    </form>
  );
}

/** The bKash and Nagad numbers customers send money to (payments:write). */
export function TopupNumbers() {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  return (
    <>
      <Button onClick={() => setOpen(true)}>{t("adminWallet.numbers")}</Button>
      <Dialog open={open} onOpenChange={setOpen} title={t("adminWallet.numbers")}>
        <Numbers onDone={() => setOpen(false)} />
      </Dialog>
    </>
  );
}

/**
 * Reads the numbers each time the dialog opens and never shows a cached
 * copy: saving one would send customers' money to an old number. No refetch
 * on focus: staff leave the window for the authenticator while they type.
 */
function Numbers({ onDone }: { onDone: () => void }) {
  const { t } = useTranslation();
  const [changed, setChanged] = useState(false);
  const q = useQuery({
    queryKey: ["admin", "wallet", "settings"],
    queryFn: () => unwrap(api.GET("/api/v1/admin/wallet/settings")).then((r) => r.data),
    gcTime: 0,
    staleTime: 0,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  });
  if (q.isFetching) return <p className="text-sm text-muted">{t("common.loading")}</p>;
  if (q.error || !q.data) return <Failed error={q.error} retry={q.refetch} />;
  return (
    <NumbersForm
      key={q.data.updated_at}
      settings={q.data}
      changed={changed}
      onConflict={() => {
        setChanged(true);
        void q.refetch();
      }}
      onDone={onDone}
    />
  );
}

function NumbersForm({ settings, changed, onConflict, onDone }: { settings: Schemas["WalletSettings"]; changed: boolean; onConflict: () => void; onDone: () => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toast = useToast();
  const [bkash, setBkash] = useState(settings.bkash_number ?? "");
  const [nagad, setNagad] = useState(settings.nagad_number ?? "");
  const [password, setPassword] = useState("");
  const [code, setCode] = useState("");
  const m = useMutation({
    gcTime: 0,
    mutationFn: () =>
      unwrap(
        api.PUT("/api/v1/admin/wallet/settings", {
          body: { bkash_number: mobileNumber(bkash) || null, nagad_number: mobileNumber(nagad) || null, updated_at: settings.updated_at, password, code: code.trim() },
        }),
      ),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["wallet"] });
      toast(t("common.saved"));
      onDone();
    },
    onError: (e) => {
      if (e instanceof ApiError && e.code === "conflict") onConflict();
    },
  });
  const fe = fieldErrors(m.error);
  const reauth = useReauthErrors(m.error);
  const bad = (v: string) => !!mobileNumber(v) && !validMobile(v);
  const field = (label: string, value: string, set: (v: string) => void, err: string | undefined, hint?: string) => (
    <Field label={label} hint={hint} error={err ?? (bad(value) && value.length >= 11 ? t("adminWallet.numberWrong") : undefined)}>
      {(p) => <Input {...p} className="font-mono" inputMode="tel" autoComplete="off" placeholder="01XXXXXXXXX" maxLength={20} value={value} onChange={(e) => set(e.target.value)} />}
    </Field>
  );
  return (
    <form
      className="grid gap-4"
      onSubmit={(e) => {
        e.preventDefault();
        if (!m.isPending) m.mutate();
      }}
    >
      {changed && !m.error && (
        <p role="alert" className="text-sm text-warn">
          {t("adminWallet.numbersChanged")}
        </p>
      )}
      {field("bKash", bkash, setBkash, fe.bkash_number)}
      {field("Nagad", nagad, setNagad, fe.nagad_number, t("adminWallet.numbersHint"))}
      <PasswordField label={t("adminWallet.password")} value={password} onChange={setPassword} error={reauth.fields.password} />
      <CodeField label={t("adminWallet.code")} value={code} onChange={setCode} error={reauth.fields.code} />
      {!fe.bkash_number && !fe.nagad_number && <ErrorNote error={reauth.note} />}
      <Button type="submit" variant="primary" busy={m.isPending} disabled={bad(bkash) || bad(nagad)}>
        {t("adminWallet.save")}
      </Button>
    </form>
  );
}
