import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "@/api/client";
import { Button, ErrorNote, Field, fieldErrors, Input, Panel, useToast } from "@/ui";

export function PasswordPanel() {
  const { t } = useTranslation();
  const toast = useToast();
  const qc = useQueryClient();
  const [cur, setCur] = useState("");
  const [next, setNext] = useState("");
  const m = useMutation({
    mutationFn: () => unwrap(api.POST("/api/v1/profile/password", { body: { current_password: cur, new_password: next } })),
    onSuccess: () => {
      setCur("");
      setNext("");
      toast(t("account.passwordChanged"));
      void qc.invalidateQueries({ queryKey: ["my-sessions"] });
    },
  });
  const fe = fieldErrors(m.error);
  return (
    <Panel title={t("account.password")}>
      <form
        className="flex flex-col gap-3"
        onSubmit={(e) => {
          e.preventDefault();
          m.mutate();
        }}
      >
        <Field label={t("account.currentPassword")} error={fe.current_password}>
          {(p) => <Input {...p} type="password" autoComplete="current-password" value={cur} onChange={(e) => setCur(e.target.value)} required />}
        </Field>
        <Field label={t("auth.newPassword")} hint={t("auth.passwordRule")} error={fe.new_password}>
          {(p) => <Input {...p} type="password" autoComplete="new-password" minLength={12} value={next} onChange={(e) => setNext(e.target.value)} required />}
        </Field>
        {!fe.current_password && !fe.new_password && <ErrorNote error={m.error} />}
        <p className="text-[13px] text-muted">{t("account.passwordSignsOut")}</p>
        <div>
          <Button type="submit" busy={m.isPending}>
            {t("account.changePassword")}
          </Button>
        </div>
      </form>
    </Panel>
  );
}
