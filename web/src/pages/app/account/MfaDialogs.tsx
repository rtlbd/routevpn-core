import { useMutation, useQueryClient } from "@tanstack/react-query";
import QRCode from "qrcode";
import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "@/api/client";
import { Button, Copy, Dialog, DialogActions, ErrorNote, Field, Input } from "@/ui";

/** Recovery codes, shown once, with a copy-all button. */
export function RecoveryCodes({ codes, onDone, doneLabel }: { codes: string[]; onDone: () => void; doneLabel?: string }) {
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
          {doneLabel ?? t("account.codesSaved")}
        </Button>
      </DialogActions>
    </>
  );
}

/**
 * Turning on the authenticator app: a new secret when `start` is true (POST
 * /profile/2fa/setup) and its QR code, then `enable(password, code)` (POST
 * /profile/2fa/enable), which answers with the recovery codes. The password
 * and code are kept in a ref, never as mutation variables, so they do not
 * reach the mutation cache. `finish` refreshes what depends on it (the
 * profile, the 2FA status, the sessions).
 */
export function useTotpSetup(start = true) {
  const qc = useQueryClient();
  const [qr, setQr] = useState("");
  const creds = useRef({ password: "", code: "" });
  const setup = useMutation({ mutationFn: () => unwrap(api.POST("/api/v1/profile/2fa/setup")).then((r) => r.data) });
  const enabling = useMutation({
    gcTime: 0,
    mutationFn: () => {
      const { password, code } = creds.current;
      creds.current = { password: "", code: "" };
      return unwrap(api.POST("/api/v1/profile/2fa/enable", { body: { password, code: code.trim() } })).then((r) => r.data);
    },
  });
  const { mutate } = setup;
  useEffect(() => {
    if (start) mutate();
  }, [mutate, start]);
  useEffect(() => {
    if (setup.data) void QRCode.toDataURL(setup.data.otpauth_uri, { margin: 1, width: 400 }).then(setQr);
  }, [setup.data]);
  const enable = (password: string, code: string) => {
    creds.current = { password, code };
    enabling.mutate();
  };
  const finish = () => {
    void qc.invalidateQueries({ queryKey: ["mfa"] });
    void qc.invalidateQueries({ queryKey: ["profile"] });
    void qc.invalidateQueries({ queryKey: ["my-sessions"] });
  };
  return { setup, qr, enable, enabled: enabling, finish };
}

export function EnableMfa({ onClose }: { onClose: () => void }) {
  const { t } = useTranslation();
  const [password, setPassword] = useState("");
  const [code, setCode] = useState("");
  const { setup, qr, enable, enabled, finish } = useTotpSetup();
  const done = () => {
    finish();
    onClose();
  };
  return (
    <Dialog open onOpenChange={(o) => !o && (enabled.data ? done() : onClose())} title={t("account.turnOn")}>
      {enabled.data ? (
        <RecoveryCodes codes={enabled.data.recovery_codes} onDone={done} />
      ) : (
        <form
          className="flex flex-col gap-4"
          onSubmit={(e) => {
            e.preventDefault();
            enable(password, code);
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
          <ErrorNote error={enabled.error} />
          <DialogActions>
            <Button onClick={onClose}>{t("common.cancel")}</Button>
            <Button type="submit" variant="primary" busy={enabled.isPending} disabled={!setup.data}>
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
