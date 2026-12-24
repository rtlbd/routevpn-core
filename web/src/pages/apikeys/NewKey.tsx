import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Check, Copy as CopyIcon } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { ApiError, api, unwrap, type Schemas } from "@/api/client";
import type { Profile } from "@/auth/session";
import { newKeyBody, type NewKeyForm } from "@/lib/apikeys";
import { money, toMajor, toMinor } from "@/lib/format";
import { Button, Checkbox, Dialog, DialogActions, ErrorNote, Field, Input, fieldErrors } from "@/ui";

export const API_KEYS = ["reseller", "api-keys"] as const;

/** Makes an API key after the owner's proof, then shows it once (ADR-0052). */
export function NewKey({ settings, profile, onClose }: { settings: Schemas["ResellerAPI"]; profile: Profile; onClose: () => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const cur = settings.currency;
  const max = settings.daily_limit_minor ?? 0;
  // A passkey session already passed a second factor (ADR-0043).
  const needCode = profile.mfa_enabled && !profile.passkey_session;
  const [f, setF] = useState<NewKeyForm>({ name: "", cards: true, customers: false, limit: "", ips: "", password: "", code: "" });
  const set = (x: Partial<NewKeyForm>) => setF((o) => ({ ...o, ...x }));
  // The key lives only in this window: not in the query or mutation cache.
  const [key, setKey] = useState<string | null>(null);
  const m = useMutation({
    mutationFn: async () => {
      const r = await unwrap(api.POST("/api/v1/reseller/api-keys", { body: newKeyBody(f, cur) }));
      setKey(r.data.key);
    },
    gcTime: 0,
    onSuccess: () => {
      set({ password: "", code: "" });
      void qc.invalidateQueries({ queryKey: API_KEYS });
    },
    onError: (e) => e instanceof ApiError && e.code === "invalid_mfa_code" && set({ code: "" }),
  });
  if (key) return <Made value={key} onClose={onClose} />;

  const spends = f.cards || f.customers;
  const limitMinor = f.limit ? toMinor(f.limit, cur) : 0;
  const tooMuch = spends && limitMinor > max;
  const fe = fieldErrors(m.error);
  const code = m.error instanceof ApiError ? m.error.code : undefined;
  const errors = {
    name: fe.name,
    limit: tooMuch || fe.daily_limit_minor ? t("apiKeys.limitMax", { max: money(max, cur) }) : undefined,
    ips: fe.allowed_ips ? t("apiKeys.badIP") : undefined,
    password: code === "invalid_credentials" ? t("passkeys.wrongPassword") : fe.password,
    code: code === "invalid_mfa_code" ? t("errors.invalid_mfa_code") : fe.code,
  };
  const placed = Object.values(errors).some(Boolean) && !tooMuch;
  const option = (checked: boolean, name: string, hint: string, onChange?: (on: boolean) => void) => (
    <div className="py-2.5">
      <Checkbox
        checked={checked}
        disabled={!onChange}
        onChange={(e) => onChange?.(e.target.checked)}
        label={
          <span className="flex flex-col">
            <span className="font-medium">{name}</span>
            <span className="text-[12.5px] text-muted">{hint}</span>
          </span>
        }
      />
    </div>
  );
  return (
    <Dialog open onOpenChange={(o) => !o && !m.isPending && onClose()} title={t("apiKeys.new")}>
      <form
        className="flex flex-col gap-4"
        onSubmit={(e) => {
          e.preventDefault();
          if (!tooMuch) m.mutate();
        }}
      >
        <Field label={t("apiKeys.name")} error={errors.name}>
          {(p) => <Input {...p} value={f.name} onChange={(e) => set({ name: e.target.value })} placeholder={t("apiKeys.namePlaceholder")} maxLength={60} autoComplete="off" required />}
        </Field>
        <fieldset>
          <legend className="text-[13px] font-medium text-ink-2">{t("apiKeys.can")}</legend>
          <div className="mt-1 divide-y divide-line border-y border-line">
            {option(true, t("apiKeys.scope.read"), t("apiKeys.scopeHint.read"))}
            {option(f.cards, t("apiKeys.scope.cards"), t("apiKeys.scopeHint.pays"), (cards) => set({ cards }))}
            {option(f.customers, t("apiKeys.scope.customers"), t("apiKeys.scopeHint.pays"), (customers) => set({ customers }))}
          </div>
        </fieldset>
        {spends && (
          <Field label={t("apiKeys.limit", { cur })} hint={t("apiKeys.limitHint", { max: money(max, cur) })} error={errors.limit}>
            {(p) => <Input {...p} type="number" inputMode="decimal" min={toMajor(1, cur)} step="any" value={f.limit} onChange={(e) => set({ limit: e.target.value })} required />}
          </Field>
        )}
        <Field label={t("apiKeys.ips")} hint={t("apiKeys.ipsHint")} error={errors.ips}>
          {(p) => <Input {...p} value={f.ips} onChange={(e) => set({ ips: e.target.value })} placeholder="203.0.113.24" autoComplete="off" spellCheck={false} />}
        </Field>
        <Field label={t("apiKeys.password")} error={errors.password}>
          {(p) => <Input {...p} type="password" autoComplete="current-password" value={f.password} onChange={(e) => set({ password: e.target.value })} required />}
        </Field>
        {needCode && (
          <Field label={t("auth.code")} hint={t("passkeys.codeHint")} error={errors.code}>
            {(p) => <Input {...p} value={f.code} onChange={(e) => set({ code: e.target.value })} inputMode="numeric" autoComplete="one-time-code" maxLength={8} className="font-mono tracking-[0.2em]" required />}
          </Field>
        )}
        {code === "conflict" ? (
          <p role="alert" className="rounded-[var(--radius)] border border-danger/30 bg-danger-soft px-3 py-2.5 text-sm text-danger">{t("apiKeys.cannotMake")}</p>
        ) : (
          !placed && <ErrorNote error={m.error} />
        )}
        <Button type="submit" variant="primary" busy={m.isPending}>{t("apiKeys.make")}</Button>
      </form>
    </Dialog>
  );
}

function Made({ value, onClose }: { value: string; onClose: () => void }) {
  const { t } = useTranslation();
  const [copied, setCopied] = useState(false);
  const [asked, setAsked] = useState(false);
  // Closing by accident would lose the key: the first try without a copy asks.
  const close = () => (copied || asked ? onClose() : setAsked(true));
  return (
    <Dialog open onOpenChange={(o) => !o && close()} title={t("apiKeys.madeTitle")}>
      <div className="break-all rounded-[var(--radius)] border border-line bg-surface-2 px-4 py-4 text-center font-mono text-[15px]" data-testid="api-key">{value}</div>
      <Button variant="primary" className="mt-3 w-full" onClick={() => void navigator.clipboard.writeText(value).then(() => setCopied(true))}>
        {copied ? <Check size={16} /> : <CopyIcon size={16} />}
        {copied ? t("apiKeys.copied") : t("apiKeys.copyKey")}
      </Button>
      <p className="mt-3 rounded-[var(--radius)] border border-warn/30 bg-warn-soft px-3 py-2.5 text-sm text-warn">{t("apiKeys.madeOnce")}</p>
      {asked && !copied && <p role="alert" className="mt-3 text-sm font-medium text-danger">{t("apiKeys.notCopied")}</p>}
      <DialogActions>
        <Button onClick={close}>{asked && !copied ? t("apiKeys.closeAnyway") : t("apiKeys.kept")}</Button>
      </DialogActions>
    </Dialog>
  );
}
