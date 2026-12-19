import { Link } from "@tanstack/react-router";
import { Check, Fingerprint } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { useAuth } from "@/auth/session";
import { passkeysSupported } from "@/lib/webauthn";
import { Button, Copy, Dialog, ErrorNote, Field, Input, cx } from "@/ui";
import { RecoveryCodes, useTotpSetup } from "./MfaDialogs";

/** The secret in groups of four, easier to type by hand. */
export const groupKey = (secret: string) => secret.replace(/\s+/g, "").replace(/(.{4})(?=.)/g, "$1 ");

/**
 * Turning on two-factor authentication step by step, for people who have
 * never used an authenticator app (resellers, ADR-0046): 1) scan the QR code
 * (or type the key), or add a passkey on this device instead; 2) the app's
 * code and the password; 3) the recovery codes; then done. The API calls
 * are those of the account page (useTotpSetup).
 */
export function TwoFactorWizard({ onClose, onPasskey }: { onClose: () => void; onPasskey?: () => void }) {
  const { t } = useTranslation();
  const { profile } = useAuth();
  const verified = profile?.kind === "email" && profile.email_verified;
  const { setup, qr, enable, enabled, finish } = useTotpSetup(verified);
  const [step, setStep] = useState(0);
  const [code, setCode] = useState("");
  const [password, setPassword] = useState("");
  const [passkeys] = useState(passkeysSupported);
  // Once on, closing in any way refreshes the profile (which hides the banner).
  const close = () => {
    if (enabled.data) finish();
    onClose();
  };
  const steps = [t("mfaWizard.step.app"), t("mfaWizard.step.code"), t("mfaWizard.step.codes")];
  const current = enabled.data ? (step === 3 ? 3 : 2) : step;

  return (
    <Dialog open onOpenChange={(o) => !o && close()} title={t("mfaWizard.title")}>
      <div className="flex flex-col gap-4">
        {current < 3 && (
          <ol className="grid grid-cols-3 gap-2" aria-label={t("mfaWizard.steps")}>
            {steps.map((s, i) => (
              <li
                key={s}
                aria-current={i === current ? "step" : undefined}
                className={cx("border-t-2 pt-1.5 text-[12.5px]", i <= current ? "border-ink text-ink" : "border-line text-muted")}
              >
                <span className="num">{i + 1}</span> · {s}
              </li>
            ))}
          </ol>
        )}

        {!verified ? (
          <div className="flex flex-col gap-3">
            <p className="text-sm text-ink-2">{t("account.verifyFirst")}</p>
            <Link to="/app/account" onClick={onClose}>
              <Button variant="primary" className="h-11 w-full">
                {t("gate.mfaAction")}
              </Button>
            </Link>
          </div>
        ) : current === 0 ? (
          <div className="flex flex-col gap-4">
            <p className="text-[14px] text-ink-2">{t("mfaWizard.scanLead")}</p>
            <ErrorNote error={setup.error} />
            {!setup.error && (
              <div className="mx-auto grid size-44 place-items-center rounded-[var(--radius)] border border-line bg-white p-2">
                {qr ? (
                  <img src={qr} alt={t("account.qrAlt")} className="block w-full" />
                ) : (
                  <span className="size-5 animate-spin rounded-full border-2 border-line-strong border-r-transparent" role="status" aria-label={t("common.loading")} />
                )}
              </div>
            )}
            {setup.data && (
              <details className="text-[13px] text-ink-2">
                <summary className="flex min-h-10 cursor-pointer items-center">{t("mfaWizard.cantScan")}</summary>
                <div className="mt-1 flex items-center justify-between gap-2 rounded-[var(--radius)] border border-line bg-surface-2 px-2 py-1.5">
                  <code className="min-w-0 font-mono text-[13px] break-all text-ink">{groupKey(setup.data.secret)}</code>
                  <Copy value={setup.data.secret} display={t("common.copy")} className="shrink-0 font-sans" />
                </div>
              </details>
            )}
            <Button variant="primary" className="h-11" disabled={!setup.data} onClick={() => setStep(1)}>
              {t("mfaWizard.next")}
            </Button>
            {onPasskey && passkeys && (
              <>
                <div className="flex items-center gap-2 text-[12.5px] text-muted" aria-hidden>
                  <span className="h-px flex-1 bg-line" />
                  {t("mfaWizard.or")}
                  <span className="h-px flex-1 bg-line" />
                </div>
                <Button className="h-11" onClick={onPasskey}>
                  <Fingerprint className="size-4" aria-hidden />
                  {t("mfaWizard.passkey")}
                </Button>
              </>
            )}
          </div>
        ) : current === 1 ? (
          <form
            className="flex flex-col gap-4"
            onSubmit={(e) => {
              e.preventDefault();
              enable(password, code);
            }}
          >
            <p className="text-[14px] text-ink-2">{t("mfaWizard.codeLead")}</p>
            <Field label={t("mfaWizard.code")}>
              {(a) => (
                <Input
                  {...a}
                  value={code}
                  onChange={(e) => setCode(e.target.value)}
                  inputMode="numeric"
                  autoComplete="one-time-code"
                  maxLength={8}
                  required
                  autoFocus
                  className="num h-12 text-center font-mono text-[22px] tracking-[0.3em]"
                />
              )}
            </Field>
            <Field label={t("mfaWizard.password")} hint={t("mfaWizard.passwordHint")}>
              {(a) => <Input {...a} type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} required />}
            </Field>
            <ErrorNote error={enabled.error} />
            <div className="flex gap-2">
              <Button className="h-11 flex-1" onClick={() => setStep(0)} disabled={enabled.isPending}>
                {t("mfaWizard.back")}
              </Button>
              <Button type="submit" variant="primary" className="h-11 flex-[2]" busy={enabled.isPending}>
                {t("account.turnOn")}
              </Button>
            </div>
          </form>
        ) : current === 2 && enabled.data ? (
          <div className="flex flex-col">
            <RecoveryCodes codes={enabled.data.recovery_codes} onDone={() => setStep(3)} doneLabel={t("mfaWizard.codesSaved")} />
          </div>
        ) : (
          <div className="flex flex-col items-center gap-3 py-4 text-center" role="status">
            <Check className="size-10 text-signal" aria-hidden />
            <p className="text-[16px] font-medium">{t("mfaWizard.doneTitle")}</p>
            <p className="text-[14px] text-ink-2">{t("mfaWizard.doneBody")}</p>
            <Button variant="primary" className="mt-2 h-11 w-full" onClick={close}>
              {t("mfaWizard.ok")}
            </Button>
          </div>
        )}
      </div>
    </Dialog>
  );
}
