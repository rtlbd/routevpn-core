import { useMutation, useQueryClient } from "@tanstack/react-query";
import QRCode from "qrcode";
import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "@/api/client";
import { Button, Copy, Dialog, DialogActions, ErrorNote, Field, Input } from "@/ui";

function RecoveryCodes({ codes, onDone }: { codes: string[]; onDone: () => void }) {
  const { t } = useTranslation();
  return (
    <>
      <p className="rounded-[var(--radius)] border border-warn/30 bg-warn-soft px-3 py-2.5 text-sm text-warn">{t("account.codesOnce")}</p>
      <ol className="mt-3 grid grid-cols-2 gap-x-6 gap-y-1.5 rounded-[var(--radius)] border border-line bg-surface-2 p-3 font-mono text-[13.5px]">
        {codes.map((c) => (
          <li key={c}>{c}</li>
        ))}
      </ol>
      <div className="mt-2">
        <Copy value={codes.join("\n")} display={t("account.copyAll")} className="font-sans" />
      </div>
      <DialogActions>
        <Button variant="primary" onClick={onDone}>
          {t("account.codesSaved")}
        </Button>
      </DialogActions>
    </>
  );
}

export function EnableMfa({ onClose }: { onClose: () => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const [password, setPassword] = useState("");
  const [code, setCode] = useState("");
  const [qr, setQr] = useState("");
  const setup = useMutation({ mutationFn: () => unwrap(api.POST("/api/v1/profile/2fa/setup")).then((r) => r.data) });
  const enable = useMutation({
    mutationFn: () => unwrap(api.POST("/api/v1/profile/2fa/enable", { body: { password, code: code.trim() } })).then((r) => r.data),
  });
  const { mutate } = setup;
  useEffect(() => mutate(), [mutate]);
  useEffect(() => {
    if (setup.data) void QRCode.toDataURL(setup.data.otpauth_uri, { margin: 1, width: 400 }).then(setQr);
  }, [setup.data]);
  const done = () => {
    void qc.invalidateQueries({ queryKey: ["mfa"] });
    void qc.invalidateQueries({ queryKey: ["profile"] });
    void qc.invalidateQueries({ queryKey: ["my-sessions"] });
    onClose();
  };
  return (
    <Dialog open onOpenChange={(o) => !o && (enable.data ? done() : onClose())} title={t("account.turnOn")}>
      {enable.data ? (
        <RecoveryCodes codes={enable.data.recovery_codes} onDone={done} />
      ) : (
        <form
          className="flex flex-col gap-4"
          onSubmit={(e) => {
            e.preventDefault();
            enable.mutate();
          }}
        >
          <ErrorNote error={setup.error} />
          <ol className="list-decimal space-y-1 pl-5 text-sm text-ink-2">
            <li>{t("account.mfaStep1")}</li>
            <li>{t("account.mfaStep2")}</li>
          </ol>
          {setup.data && (
            <div className="flex flex-col items-center gap-2 sm:flex-row sm:items-start">
              <div className="w-44 shrink-0 rounded-[var(--radius)] border border-line bg-white p-2">{qr && <img src={qr} alt={t("account.qrAlt")} className="block w-full" />}</div>
              <div className="min-w-0 text-sm">
                <p className="text-muted">{t("account.cantScan")}</p>
                <Copy value={setup.data.secret} className="mt-1 break-all" />
              </div>
            </div>
          )}
          <Field label={t("auth.code")}>
            {(p) => <Input {...p} value={code} onChange={(e) => setCode(e.target.value)} inputMode="numeric" autoComplete="one-time-code" maxLength={8} className="font-mono tracking-[0.2em]" required />}
          </Field>
          <Field label={t("auth.password")}>
            {(p) => <Input {...p} type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} required />}
          </Field>
          <ErrorNote error={enable.error} />
          <DialogActions>
            <Button onClick={onClose}>{t("common.cancel")}</Button>
            <Button type="submit" variant="primary" busy={enable.isPending} disabled={!setup.data}>
              {t("account.turnOn")}
            </Button>
          </DialogActions>
        </form>
      )}
    </Dialog>
  );
}

export function DisableMfa({ onClose }: { onClose: () => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const [password, setPassword] = useState("");
  const [code, setCode] = useState("");
  const m = useMutation({
    mutationFn: () => unwrap(api.POST("/api/v1/profile/2fa/disable", { body: { password, code: code.trim() } })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["mfa"] });
      void qc.invalidateQueries({ queryKey: ["profile"] });
      onClose();
    },
  });
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()} title={t("account.turnOff")} description={t("account.turnOffLead")}>
      <form
        className="flex flex-col gap-4"
        onSubmit={(e) => {
          e.preventDefault();
          m.mutate();
        }}
      >
        <Field label={t("auth.password")}>
          {(p) => <Input {...p} type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} required />}
        </Field>
        <Field label={t("account.codeOrRecovery")}>
          {(p) => <Input {...p} value={code} onChange={(e) => setCode(e.target.value)} autoComplete="one-time-code" maxLength={32} className="font-mono" required />}
        </Field>
        <ErrorNote error={m.error} />
        <DialogActions>
          <Button onClick={onClose}>{t("common.cancel")}</Button>
          <Button type="submit" variant="danger" busy={m.isPending}>
            {t("account.turnOff")}
          </Button>
        </DialogActions>
      </form>
    </Dialog>
  );
}

export function RegenerateCodes({ onClose }: { onClose: () => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const [code, setCode] = useState("");
  const m = useMutation({ mutationFn: () => unwrap(api.POST("/api/v1/profile/2fa/recovery-codes", { body: { code: code.trim() } })).then((r) => r.data) });
  const done = () => {
    void qc.invalidateQueries({ queryKey: ["mfa"] });
    onClose();
  };
  return (
    <Dialog open onOpenChange={(o) => !o && done()} title={t("account.newCodes")} description={m.data ? undefined : t("account.newCodesLead")}>
      {m.data ? (
        <RecoveryCodes codes={m.data.recovery_codes} onDone={done} />
      ) : (
        <form
          className="flex flex-col gap-4"
          onSubmit={(e) => {
            e.preventDefault();
            m.mutate();
          }}
        >
          <Field label={t("auth.code")}>
            {(p) => <Input {...p} value={code} onChange={(e) => setCode(e.target.value)} inputMode="numeric" autoComplete="one-time-code" maxLength={8} className="font-mono tracking-[0.2em]" required />}
          </Field>
          <ErrorNote error={m.error} />
          <DialogActions>
            <Button onClick={onClose}>{t("common.cancel")}</Button>
            <Button type="submit" variant="primary" busy={m.isPending}>
              {t("account.generate")}
            </Button>
          </DialogActions>
        </form>
      )}
    </Dialog>
  );
}
