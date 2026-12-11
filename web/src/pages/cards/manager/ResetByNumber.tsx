import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "@/api/client";
import { Button, Dialog, DialogActions, ErrorNote, Field, fieldErrors, Input, useToast } from "@/ui";
import type { Mode } from "./shared";

/** Reset by number, for a customer who has the card in hand. */
export function ResetByNumber({ mode }: { mode: Mode }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toast = useToast();
  const [open, setOpen] = useState(false);
  const [code, setCode] = useState("");
  const [reason, setReason] = useState("");
  const m = useMutation({
    mutationFn: () => {
      const body = { code: code.trim(), reason: reason.trim() };
      return mode === "admin" ? unwrap(api.POST("/api/v1/admin/cards/reset", { body })) : unwrap(api.POST("/api/v1/reseller/cards/reset", { body }));
    },
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: [mode, "cards"] });
      toast(t("cards.resetDone"));
      close();
    },
  });
  const fe = fieldErrors(m.error);
  function close() {
    setOpen(false);
    setCode("");
    setReason("");
    m.reset();
  }
  return (
    <>
      <Button onClick={() => setOpen(true)}>{t("cards.reset")}</Button>
      {open && (
        <Dialog open onOpenChange={(o) => !o && close()} title={t("cards.resetTitle")} description={t("cards.resetLead")}>
          <form className="flex flex-col gap-4" onSubmit={(e) => (e.preventDefault(), m.mutate())}>
            <Field label={t("cards.number")} hint={t("cards.numberHint")} error={fe.code}>
              {(p) => <Input {...p} value={code} onChange={(e) => setCode(e.target.value.replace(/\D/g, "").slice(0, 12))} inputMode="numeric" pattern="[0-9]{12}" placeholder="431448376033" required autoComplete="off" />}
            </Field>
            <Field label={t("admin.reason")} hint={t("cards.reasonHint")} error={fe.reason}>
              {(p) => <Input {...p} value={reason} onChange={(e) => setReason(e.target.value)} maxLength={500} required />}
            </Field>
            {!Object.keys(fe).length && <ErrorNote error={m.error} />}
            <DialogActions>
              <Button onClick={close}>{t("common.cancel")}</Button>
              <Button type="submit" variant="danger" busy={m.isPending}>
                {t("cards.resetConfirm")}
              </Button>
            </DialogActions>
          </form>
        </Dialog>
      )}
    </>
  );
}
