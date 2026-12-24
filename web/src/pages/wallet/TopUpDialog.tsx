import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { ApiError, api, unwrap, type Schemas } from "@/api/client";
import { moneyShort } from "@/lib/format";
import { QUICK_TAKA, RequestKey, WALLET_CURRENCY, showMobile, takaInput, trxId, validTrxId } from "@/lib/wallet";
import { Button, Copy, Dialog, ErrorNote, Field, Input, fieldErrors, useToast } from "@/ui";
import { Choice } from "./parts";

type Offer = Schemas["Wallet"]["topup"];

/** The customer sent money and submits the amount and the TrxID (ADR-0054). */
export function TopUpDialog({ open, onClose, offer, startMinor = 50_000, onSent }: { open: boolean; onClose: () => void; offer: Offer; startMinor?: number; onSent?: () => void }) {
  const { t } = useTranslation();
  return (
    <Dialog open={open} onOpenChange={(o) => !o && onClose()} title={t("wallet.add")}>
      {offer.methods.length ? (
        <Form offer={offer} startMinor={startMinor} onDone={() => (onClose(), onSent?.())} />
      ) : (
        <p className="text-sm text-ink-2">{t("wallet.unavailable")}</p>
      )}
    </Dialog>
  );
}

function Form({ offer, startMinor, onDone }: { offer: Offer; startMinor: number; onDone: () => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toast = useToast();
  const [requestKey] = useState(() => new RequestKey());
  const [amount, setAmount] = useState(String(startMinor / 100));
  const [via, setVia] = useState(offer.methods[0]!.method);
  const [trx, setTrx] = useState("");
  const minor = Number(amount) * 100;
  const chosen = offer.methods.find((m) => m.method === via) ?? offer.methods[0]!;
  const inRange = minor >= offer.min_minor && minor <= offer.max_minor;
  const taka = (n: number) => moneyShort(n, WALLET_CURRENCY);
  const m = useMutation({
    mutationFn: () => {
      const body = { method: chosen.method, amount_minor: minor, reference: trxId(trx) };
      return unwrap(api.POST("/api/v1/wallet/topups", { params: { header: requestKey.header(body) }, body }));
    },
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["wallet"] });
      toast(t("wallet.sent"));
      onDone();
    },
    onError: (e) => requestKey.failed(e),
  });
  const fe = fieldErrors(m.error);
  const code = m.error instanceof ApiError ? m.error.code : undefined;
  const taken = code === "reference_already_used" ? t("errors.reference_already_used") : code === "conflict" ? t("wallet.tooMany") : undefined;
  return (
    <form
      className="grid gap-4"
      onSubmit={(e) => {
        e.preventDefault();
        if (!m.isPending) m.mutate();
      }}
    >
      <div>
        <Field label={t("wallet.amount")} error={fe.amount_minor ?? (amount && !inRange ? t("wallet.limits", { min: taka(offer.min_minor), max: taka(offer.max_minor) }) : undefined)}>
          {(p) => <Input {...p} className="num h-11 text-[17px] font-semibold" inputMode="numeric" autoComplete="off" value={amount} onChange={(e) => setAmount(takaInput(e.target.value))} />}
        </Field>
        <div className="mt-2 grid grid-cols-4 gap-2">
          {QUICK_TAKA.filter((x) => x * 100 >= offer.min_minor && x * 100 <= offer.max_minor).map((x) => (
            <Choice key={x} on={minor === x * 100} onClick={() => setAmount(String(x))}>
              {taka(x * 100)}
            </Choice>
          ))}
        </div>
      </div>
      <div role="group" aria-label={t("wallet.sendTo")}>
        <p className="mb-1.5 text-[13px] font-medium text-ink-2">{t("wallet.sendTo")}</p>
        <div className="grid grid-cols-2 gap-2">
          {offer.methods.map((x) => (
            <Choice key={x.method} on={chosen.method === x.method} onClick={() => setVia(x.method)}>
              {t(`wallet.method.${x.method}`)}
            </Choice>
          ))}
        </div>
        <div className="mt-2 flex items-center justify-between rounded-[var(--radius)] border border-line bg-surface-2 px-3 py-2.5">
          <Copy value={chosen.number} display={showMobile(chosen.number)} />
        </div>
      </div>
      <Field label="TrxID" hint={t("wallet.trxHint")} error={fe.reference ?? taken}>
        {(p) => (
          <Input {...p} className="font-mono uppercase" value={trx} onChange={(e) => (setTrx(e.target.value), m.isError && m.reset())} placeholder="9KD3XY71QA" maxLength={80} autoComplete="off" autoCapitalize="characters" spellCheck={false} />
        )}
      </Field>
      {!taken && !fe.reference && !fe.amount_minor && <ErrorNote error={m.error} />}
      <Button type="submit" variant="primary" className="h-11 w-full" busy={m.isPending} disabled={!inRange || !validTrxId(trx)}>
        {t("wallet.submit")}
      </Button>
    </form>
  );
}
