import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { api, ApiError, unwrap } from "@/api/client";
import { dumpTime, isAgeIdentity, verifyBody, verifyNeedsIdentity, type LocalDump, type Operation, type VerifyTarget } from "@/lib/backups";
import { bytes, dateTime } from "@/lib/format";
import { Button, DefList, Dialog, DialogActions, ErrorNote, Field, fieldErrors, Input, Textarea, useToast } from "@/ui";
import { KEY, Note, type Destination } from "./shared";

/**
 * A test restore (migration 00046): the runner restores one dump into a
 * scratch database beside the database, checks it and drops it. Nothing
 * is replaced, but the whole database is decrypted on the host, so it asks
 * for the same password and authenticator code as a restore. The password,
 * code and identity live only in this component's state.
 */
export function VerifyDialog({
  target,
  dumps,
  destinations,
  onClose,
  onStarted,
}: {
  target: VerifyTarget;
  dumps: LocalDump[];
  destinations: Destination[];
  onClose: () => void;
  onStarted: (op: Operation) => void;
}) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toast = useToast();
  const [identity, setIdentity] = useState("");
  const [password, setPassword] = useState("");
  const [code, setCode] = useState("");
  const [touched, setTouched] = useState(false);

  const keyNeeded = verifyNeedsIdentity(target, dumps);
  const idProblem = identity.trim() ? (isAgeIdentity(identity) ? null : "format") : keyNeeded ? "required" : null;
  const local = dumps.find((d) => d.name === target.dump);
  const dest = destinations.find((d) => d.id === target.destinationId);
  const ready = !idProblem && password !== "" && /^\d{6}$/.test(code.trim());

  const m = useMutation({
    // No variables: the secrets never enter the mutation cache.
    mutationFn: () => unwrap(api.POST("/api/v1/admin/backups/verifications", { body: verifyBody(target, { password, code, identity }) })).then((r) => r.data),
    gcTime: 0,
    onSuccess: (op) => {
      void qc.invalidateQueries({ queryKey: KEY });
      toast(t("backups.verify.queued"));
      onStarted(op);
      onClose();
    },
    onError: (err) => {
      if (err instanceof ApiError && err.code === "invalid_mfa_code") setCode("");
    },
  });
  const api422 = fieldErrors(m.error);
  const authErr = m.error instanceof ApiError && m.error.status === 401 ? m.error.code : null;
  const otherError = m.error && !api422.age_identity && !api422.password && !api422.code && authErr !== "invalid_credentials" && authErr !== "invalid_mfa_code";

  return (
    <Dialog open onOpenChange={(o) => !o && onClose()} title={t("backups.verify.title")} description={t("backups.verify.lead")} wide>
      <form
        className="flex flex-col gap-4"
        noValidate
        onSubmit={(e) => {
          e.preventDefault();
          setTouched(true);
          if (ready) m.mutate();
        }}
      >
        <DefList
          items={[
            [t("backups.op.dump"), <span className="font-mono text-[13px] break-all">{target.dump}</span>],
            [t("backups.verify.made"), <span className="num">{dateTime(local?.modified_at ?? dumpTime(target.dump))}</span>],
            [t("backups.restore.source"), target.source === "local" ? t("backups.source.local") : dest?.name ?? "—"],
            ...(local ? [[t("backups.local.size"), <span className="num">{bytes(local.bytes)}</span>] as [ReactNode, ReactNode]] : []),
          ]}
        />
        <Note tone="info">
          <p>{t("backups.verify.what")}</p>
          <p className="mt-1">{t("backups.verify.space")}</p>
        </Note>
        <Field
          label={t("backups.restore.identity")}
          error={(touched && idProblem ? t(`backups.restore.identity_${idProblem}`) : undefined) ?? api422.age_identity}
          hint={keyNeeded ? t("backups.verify.identityNeeded") : t("backups.verify.identityOptional")}
        >
          {(p) => (
            <Textarea {...p} value={identity} onChange={(e) => (setIdentity(e.target.value), m.reset())} rows={2} autoComplete="off" autoCorrect="off"
              autoCapitalize="off" spellCheck={false} data-1p-ignore data-lpignore="true" placeholder="AGE-SECRET-KEY-…"
              className="font-mono text-[13px] [-webkit-text-security:disc]" />
          )}
        </Field>
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label={t("auth.password")} error={authErr === "invalid_credentials" ? t("backups.restore.wrongPassword") : api422.password}>
            {(p) => <Input {...p} type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} required />}
          </Field>
          <Field label={t("backups.restore.code")} error={authErr === "invalid_mfa_code" ? t("errors.invalid_mfa_code") : api422.code} hint={t("backups.restore.codeHint")}>
            {(p) => (
              <Input {...p} value={code} onChange={(e) => setCode(e.target.value.replace(/\D/g, "").slice(0, 6))} inputMode="numeric" autoComplete="one-time-code"
                maxLength={6} pattern="[0-9]{6}" className="num font-mono tracking-[0.2em]" required />
            )}
          </Field>
        </div>
        {otherError && <ErrorNote error={m.error} reason />}
        <DialogActions>
          <Button onClick={onClose}>{t("common.cancel")}</Button>
          <Button type="submit" variant="primary" busy={m.isPending}>{t("backups.verify.submit")}</Button>
        </DialogActions>
      </form>
    </Dialog>
  );
}
