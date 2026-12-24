import { useMutation } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "@/api/client";
import { useAuth } from "@/auth/session";
import { cardDigits, formatCard } from "@/lib/card";
import { moneyShort } from "@/lib/format";
import { Button, Dialog, DialogActions, ErrorNote, Field, Input, Panel } from "@/ui";
import { useBalance } from "../../wallet/data";

export function DangerPanel() {
  const { t } = useTranslation();
  const { signOut, profile } = useAuth();
  const card = profile?.kind === "card";
  const [open, setOpen] = useState(false);
  const [password, setPassword] = useState("");
  const wallet = useBalance(open).data;
  const m = useMutation({
    mutationFn: () => unwrap(api.POST("/api/v1/profile/delete", { body: card ? { card_code: cardDigits(password) } : { password } })),
    onSuccess: () => void signOut(),
  });
  return (
    <Panel title={t("account.deleteTitle")}>
      <p className="text-sm text-ink-2">{t("account.deleteLead")}</p>
      <div className="mt-4">
        <Button variant="danger" onClick={() => setOpen(true)}>
          {t("account.delete")}
        </Button>
      </div>
      <Dialog open={open} onOpenChange={setOpen} title={t("account.deleteTitle")} description={t("account.deleteConfirm")}>
        <form
          onSubmit={(e) => {
            e.preventDefault();
            m.mutate();
          }}
        >
          {!!wallet?.balance_minor && <p className="mb-4 text-sm font-medium text-danger">{t("wallet.lost", { amount: moneyShort(wallet.balance_minor, wallet.currency) })}</p>}
          {card ? (
            <Field label={t("auth.cardNumber")} hint={t("account.deleteCardHint")}>
              {(p) => (
                <Input {...p} value={formatCard(password)} onChange={(e) => setPassword(e.target.value)} inputMode="numeric" autoComplete="off" className="num font-mono tracking-[0.12em]" required />
              )}
            </Field>
          ) : (
            <Field label={t("auth.password")}>
              {(p) => <Input {...p} type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} required />}
            </Field>
          )}
          <ErrorNote error={m.error} className="mt-3" />
          <DialogActions>
            <Button onClick={() => setOpen(false)}>{t("common.cancel")}</Button>
            <Button type="submit" variant="danger" busy={m.isPending}>
              {t("account.deleteForever")}
            </Button>
          </DialogActions>
        </form>
      </Dialog>
    </Panel>
  );
}
