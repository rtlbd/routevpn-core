import { useTranslation } from "react-i18next";
import { ApiError } from "@/api/client";
import { Field, Input, fieldErrors } from "@/ui";

/* The password and the authenticator code that confirm who is asking. */

/** Where an error of the re-check belongs: under a field, or in the note below the form. */
export function useReauthErrors(err: unknown, card = false) {
  const { t } = useTranslation();
  const fe = fieldErrors(err);
  const secret = card ? "card_code" : "password";
  const fields: Record<string, string | undefined> = { name: fe.name, [secret]: fe[secret], code: fe.code };
  if (err instanceof ApiError) {
    if (err.code === "invalid_credentials" && err.status === 401) fields[secret] = card ? t("passkeys.wrongCard") : t("passkeys.wrongPassword");
    if (err.code === "invalid_card") fields.card_code = t("passkeys.wrongCard");
    if (err.code === "invalid_mfa_code") fields.code = t("errors.invalid_mfa_code");
  }
  const placed = Object.values(fields).some(Boolean);
  return { fields, secret: fields[secret], note: placed ? undefined : err };
}

interface Props {
  label: string;
  hint?: string;
  value: string;
  onChange: (v: string) => void;
  error?: string;
}

export function PasswordField({ label, hint, value, onChange, error }: Props) {
  return (
    <Field label={label} hint={hint} error={error}>
      {(p) => <Input {...p} type="password" autoComplete="current-password" value={value} onChange={(e) => onChange(e.target.value)} required />}
    </Field>
  );
}

export function CodeField({ label, hint, value, onChange, error }: Props) {
  return (
    <Field label={label} hint={hint} error={error}>
      {(p) => (
        <Input
          {...p}
          value={value}
          onChange={(e) => onChange(e.target.value)}
          inputMode="numeric"
          autoComplete="one-time-code"
          maxLength={8}
          className="font-mono tracking-[0.2em]"
          required
        />
      )}
    </Field>
  );
}
