import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Pencil, Plus } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { ApiError, api, unwrap, type Schemas } from "@/api/client";
import { useAuth } from "@/auth/session";
import { dayMonth, moneyShort, num, toMinor } from "@/lib/format";
import { useBeforePages } from "@/lib/paging";
import { RequestKey, TOPUP_METHODS, takaDecimalInput, takaInput, trxId, unknownOutcome, type TopupMethod } from "@/lib/wallet";
import { Button, Dialog, ErrorNote, Field, Input, Panel, fieldErrors, useToast } from "@/ui";
import { useUserAutoRenew, useUserBalance, userWalletKey } from "../../wallet/adminData";
import { renewalDue } from "../../wallet/data";
import { Choice, Failed, Line, Moves } from "../../wallet/parts";

type Kind = "add" | "fix";

/** A user's wallet: balance, ledger, money staff received and corrections (ADR-0054). */
export function WalletPanel({ userId, closed }: { userId: string; /** One's own account, or a deleted one: look only. */ closed: boolean }) {
  const { t } = useTranslation();
  const { can } = useAuth();
  const qc = useQueryClient();
  const [open, setOpen] = useState<Kind | null>(null);
  // Kept here, not in the dialog: closing it must not lose the key of a change whose outcome is unknown.
  const [keys] = useState(() => ({ add: new RequestKey(), fix: new RequestKey() }));
  const [unsure, setUnsure] = useState<Partial<Record<Kind, boolean>>>({});
  const refresh = () => {
    void qc.invalidateQueries({ queryKey: userWalletKey(userId) });
    void qc.invalidateQueries({ queryKey: ["admin", "wallet"] });
  };
  const close = () => {
    if (!open) return;
    keys[open].closed();
    if (unsure[open]) refresh();
    setOpen(null);
  };
  const wallet = useUserBalance(userId);
  const moves = useBeforePages<Schemas["AdminCustomerWalletTransaction"], number>(
    [...userWalletKey(userId), "transactions"],
    (before, limit) => unwrap(api.GET("/api/v1/admin/users/{userID}/wallet/transactions", { params: { path: { userID: userId }, query: { before, limit } } })).then((r) => r.data),
    10,
  );
  const w = wallet.data;
  return (
    <Panel
      title={t("nav.wallet")}
      flush
      actions={
        w &&
        !closed &&
        can("payments:write") && (
          <>
            <Button size="sm" variant="ghost" onClick={() => setOpen("fix")}>
              <Pencil size={14} />
              {t("adminWallet.fix")}
            </Button>
            <Button size="sm" variant="primary" onClick={() => setOpen("add")}>
              <Plus size={14} />
              {t("wallet.add")}
            </Button>
          </>
        )
      }
    >
      {!w && wallet.error ? (
        <Failed error={wallet.error} retry={wallet.refetch} />
      ) : (
        <p className="num border-b border-line px-4 py-3 text-[26px] leading-tight font-semibold">{w ? moneyShort(w.balance_minor, w.currency) : "…"}</p>
      )}
      <RenewalLine userId={userId} />
      {!!w && <Moves list={moves} owner={userId} />}
      <Dialog open={!!open} onOpenChange={(o) => !o && close()} title={open === "fix" ? t("adminWallet.fixTitle") : t("wallet.add")}>
        {w && open && (
          <Change
            key={open}
            userId={userId}
            wallet={w}
            fix={open === "fix"}
            requestKey={keys[open]}
            unsure={!!unsure[open]}
            onUnsure={(on) => setUnsure((u) => ({ ...u, [open]: on }))}
            refresh={refresh}
            onDone={() => setOpen(null)}
          />
        )}
      </Dialog>
    </Panel>
  );
}

/** Whether the customer's plan renews by itself, or why not (ADR-0055). Only they can change it. */
function RenewalLine({ userId }: { userId: string }) {
  const { t } = useTranslation();
  const { data: a, error } = useUserAutoRenew(userId);
  if (!a && !error) return null;
  let text = t("wallet.auto.failed");
  if (a) {
    if (a.status === "unavailable" && !a.enabled) return null;
    const amount = moneyShort(a.amount_minor ?? 0, a.currency);
    text = {
      scheduled: () => [renewalDue(a) || !a.renews_at ? t("adminWallet.autoToday") : dayMonth(a.renews_at), a.changes_plan && a.plan_name, amount].filter(Boolean).join(" · "),
      needs_money: () => t("adminWallet.autoShort", { missing: moneyShort(a.missing_minor, a.currency) }),
      needs_agreement: () => t("adminWallet.autoAgree"),
      needs_devices: () => t("adminWallet.autoDevices", { count: a.excess_devices, n: num(a.excess_devices) }),
      off: () => t("adminWallet.autoOff"),
      unavailable: () => t(a.plan_name ? "adminWallet.autoCannot" : "adminWallet.autoNoPlan"),
    }[a.status]();
  }
  return (
    <dl className="border-b border-line px-4 py-0.5">
      <Line k={t("wallet.auto.title")}>{text}</Line>
    </dl>
  );
}

function Change({
  userId,
  wallet: w,
  fix,
  requestKey,
  unsure,
  onUnsure,
  refresh,
  onDone,
}: {
  userId: string;
  wallet: Schemas["WalletBalance"];
  fix: boolean;
  requestKey: RequestKey;
  /** The last try may have been carried out. */
  unsure: boolean;
  onUnsure: (on: boolean) => void;
  refresh: () => void;
  onDone: () => void;
}) {
  const { t } = useTranslation();
  const toast = useToast();
  const [amount, setAmount] = useState("");
  const [method, setMethod] = useState<TopupMethod>("bkash");
  const [text, setText] = useState("");
  const [minus, setMinus] = useState(true);
  const minor = toMinor(amount || "0", w.currency) * (fix && minus ? -1 : 1);
  const after = w.balance_minor + minor;
  const show = (n: number) => moneyShort(n, w.currency);
  const path = { userID: userId };
  const m = useMutation<unknown>({
    mutationFn: () => {
      if (fix) {
        const body = { amount_minor: minor, reason: text.trim() };
        return unwrap(api.POST("/api/v1/admin/users/{userID}/wallet/adjust", { params: { path, header: requestKey.header(body) }, body }));
      }
      const body = { method, amount_minor: minor, reference: method === "bkash" || method === "nagad" ? trxId(text) : text.trim().toUpperCase() };
      return unwrap(api.POST("/api/v1/admin/users/{userID}/wallet/topups", { params: { path, header: requestKey.header(body) }, body }));
    },
    onSuccess: () => {
      requestKey.done();
      onUnsure(false);
      toast(fix ? t("common.saved") : t("adminWallet.approved", { amount: show(minor) }));
      onDone();
    },
    onError: (e) => {
      requestKey.failed(e);
      if (unknownOutcome(e)) onUnsure(true);
      else if (!(e instanceof ApiError && e.code === "conflict")) onUnsure(false);
    },
    onSettled: refresh,
  });
  const fe = fieldErrors(m.error);
  const taken = !fix && m.error instanceof ApiError && m.error.code === "reference_already_used" ? t("adminWallet.referenceTaken") : undefined;
  const textError = (fix ? fe.reason : fe.reference) ?? taken;
  return (
    <form
      className="grid gap-4"
      onSubmit={(e) => {
        e.preventDefault();
        if (!m.isPending) m.mutate();
      }}
    >
      {fix && (
        <div className="grid grid-cols-2 gap-2">
          <Choice on={!minus} onClick={() => setMinus(false)}>
            {t("adminWallet.plus")}
          </Choice>
          <Choice on={minus} onClick={() => setMinus(true)}>
            {t("adminWallet.minus")}
          </Choice>
        </div>
      )}
      <Field label={t("wallet.amount")} error={fe.amount_minor ?? (after < 0 ? t("adminWallet.belowZero") : undefined)}>
        {(p) => <Input {...p} className="num" inputMode={fix ? "decimal" : "numeric"} autoComplete="off" value={amount} onChange={(e) => setAmount((fix ? takaDecimalInput : takaInput)(e.target.value))} />}
      </Field>
      {!fix && (
        <div className="grid grid-cols-4 gap-2">
          {TOPUP_METHODS.map((x) => (
            <Choice key={x} on={method === x} onClick={() => setMethod(x)}>
              {t(`wallet.method.${x}`)}
            </Choice>
          ))}
        </div>
      )}
      <Field label={fix ? t("admin.reason") : t("adminWallet.reference")} hint={fix ? t("adminWallet.fixHint") : undefined} error={textError}>
        {(p) => <Input {...p} className={fix ? undefined : "font-mono uppercase"} autoComplete="off" value={text} onChange={(e) => (setText(e.target.value), m.isError && m.reset())} maxLength={fix ? 500 : 64} />}
      </Field>
      <div className="num flex justify-between rounded-[var(--radius)] border border-line bg-surface-2 px-3 py-2.5 text-sm">
        <span className="text-muted">{t("wallet.newBalance")}</span>
        <b>
          {show(w.balance_minor)} → {show(after)}
        </b>
      </div>
      {m.error && !unknownOutcome(m.error)
        ? !textError && !fe.amount_minor && <ErrorNote error={m.error} />
        : unsure && (
            <p role="alert" className="text-sm text-warn">
              {t("adminWallet.unsure")}
            </p>
          )}
      <Button type="submit" variant="primary" busy={m.isPending} disabled={!minor || after < 0 || text.trim().length < (fix ? 1 : 4)}>
        {fix ? t("adminWallet.save") : minor ? t("wallet.addAmount", { amount: show(minor) }) : t("wallet.add")}
      </Button>
    </form>
  );
}
