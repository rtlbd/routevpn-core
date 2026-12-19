import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { KeyRound } from "lucide-react";
import { useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { ApiError, api, idem, unwrap, type Schemas } from "@/api/client";
import { useAuth, type Profile } from "@/auth/session";
import { cardDigits, formatCard } from "@/lib/card";
import { dateTime, relative } from "@/lib/format";
import { PasskeyError, createPasskey, deviceKind, passkeysSupported, type DeviceKind } from "@/lib/webauthn";
import { Badge, Button, Dialog, DialogActions, Empty, ErrorNote, Field, fieldErrors, Input, Panel, useToast } from "@/ui";

type Passkey = Schemas["Passkey"];

/** An account holds at most this many passkeys (the API answers 409 beyond it). */
const MAX_PASSKEYS = 10;

/**
 * Passkeys of the signed-in account (ADR-0043), for every account kind: an
 * e-mail account confirms with its password (and an authenticator code when
 * it has one and this session was not started with a passkey), a card
 * account with the number of a card it used.
 */
export function Passkeys({ className }: { className?: string }) {
  const { t } = useTranslation();
  const { profile } = useAuth();
  const [supported] = useState(passkeysSupported);
  const list = useQuery({ queryKey: ["passkeys"], queryFn: () => unwrap(api.GET("/api/v1/profile/passkeys")).then((r) => r.data) });
  const [dialog, setDialog] = useState<null | { kind: "add" } | { kind: "rename" | "remove"; pk: Passkey }>(null);

  const keys = list.data;
  const card = profile?.kind === "card";
  const unverified = !card && profile?.email_verified === false;
  const full = (keys?.length ?? 0) >= MAX_PASSKEYS;
  const canAdd = supported && !unverified && !full && !!profile;
  const addButton = (variant: "primary" | "secondary", size?: "sm") => (
    // Touch targets of at least 40 px on phones.
    <Button variant={variant} size={size} className="max-sm:h-10" onClick={() => setDialog({ kind: "add" })}>
      {t("passkeys.add")}
    </Button>
  );

  let body: ReactNode;
  if (list.isLoading) {
    body = (
      <p className="mt-4 text-sm text-muted" role="status">
        {t("common.loading")}
      </p>
    );
  } else if (list.error) {
    body = (
      <div className="mt-4 flex flex-col items-start gap-2">
        <ErrorNote error={list.error} className="w-full" />
        {!(list.error instanceof ApiError && list.error.status >= 400 && list.error.status < 500) && (
          <Button size="sm" onClick={() => void list.refetch()}>
            {t("common.retry")}
          </Button>
        )}
      </div>
    );
  } else if (!keys || keys.length === 0) {
    body = (
      <div className="mt-3">
        <Empty title={t("passkeys.none")} action={canAdd && addButton("primary")}>
          {t("passkeys.noneBody")}
        </Empty>
      </div>
    );
  } else {
    body = (
      <ul className="mt-4 divide-y divide-line border-t border-line">
        {keys.map((pk) => (
          <li key={pk.id} className="flex items-start gap-3 py-3">
            <span className="mt-0.5 grid size-8 shrink-0 place-items-center rounded-[var(--radius)] border border-line bg-surface-2 text-ink-2">
              <KeyRound size={16} aria-hidden />
            </span>
            <div className="min-w-0 flex-1">
              <div className="flex flex-wrap items-center gap-2">
                <span className="min-w-0 truncate text-sm font-medium">{pk.name}</span>
                {pk.synced && <Badge>{t("passkeys.synced")}</Badge>}
              </div>
              <div className="mt-0.5 text-[13px] text-muted">
                {t("passkeys.added", { when: dateTime(pk.created_at) })} ·{" "}
                {pk.last_used_at ? (
                  <span title={dateTime(pk.last_used_at)}>{t("passkeys.used", { when: relative(pk.last_used_at) })}</span>
                ) : (
                  t("passkeys.neverUsed")
                )}
              </div>
              <div className="mt-2 flex gap-2">
                <Button size="sm" variant="ghost" className="max-sm:h-10" aria-label={`${t("passkeys.rename")}: ${pk.name}`} onClick={() => setDialog({ kind: "rename", pk })}>
                  {t("passkeys.rename")}
                </Button>
                <Button size="sm" variant="ghost" className="max-sm:h-10" aria-label={`${t("passkeys.remove")}: ${pk.name}`} onClick={() => setDialog({ kind: "remove", pk })}>
                  {t("passkeys.remove")}
                </Button>
              </div>
            </div>
          </li>
        ))}
      </ul>
    );
  }

  return (
    <Panel className={className} title={t("passkeys.title")} actions={canAdd && keys && keys.length > 0 && addButton("secondary", "sm")}>
      <p className="text-sm text-ink-2">{t("passkeys.lead")}</p>
      {body}
      {keys && !supported && <p className="mt-3 text-[13px] text-muted">{t("passkeys.unsupported")}</p>}
      {keys && supported && unverified && <p className="mt-3 text-[13px] text-muted">{t("account.verifyFirst")}</p>}
      {supported && full && <p className="mt-3 text-[13px] text-muted">{t("passkeys.limit")}</p>}
      {dialog?.kind === "add" && profile && <AddPasskey profile={profile} onClose={() => setDialog(null)} />}
      {dialog?.kind === "rename" && <RenamePasskey pk={dialog.pk} onClose={() => setDialog(null)} />}
      {dialog?.kind === "remove" && profile && <RemovePasskey pk={dialog.pk} card={card} onClose={() => setDialog(null)} />}
    </Panel>
  );
}

/** The default name of a passkey made on this device. */
function useDeviceName(): string {
  const { t } = useTranslation();
  const names: Record<DeviceKind, string> = {
    iphone: t("passkeys.device.iphone"),
    ipad: t("passkeys.device.ipad"),
    androidPhone: t("passkeys.device.androidPhone"),
    androidTablet: t("passkeys.device.androidTablet"),
    mac: t("passkeys.device.mac"),
    windows: t("passkeys.device.windows"),
    chromebook: t("passkeys.device.chromebook"),
    linux: t("passkeys.device.linux"),
  };
  const kind = deviceKind(navigator.userAgent, navigator.maxTouchPoints);
  return kind ? names[kind] : t("passkeys.device.other");
}

type Reauth = Schemas["PasskeyReauth"];

/** Where an error of the re-check belongs: under a field, or in the note below the form. */
function useReauthErrors(err: unknown, card: boolean) {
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

/** The password, or the card number, that proves who is asking. */
function SecretField({ card, value, onChange, error }: { card: boolean; value: string; onChange: (v: string) => void; error?: string }) {
  const { t } = useTranslation();
  return card ? (
    <Field label={t("auth.cardNumber")} hint={t("passkeys.cardHint")} error={error}>
      {(p) => (
        <Input
          {...p}
          value={formatCard(value)}
          onChange={(e) => onChange(e.target.value)}
          inputMode="numeric"
          autoComplete="off"
          spellCheck={false}
          placeholder="0000 0000 0000"
          className="num font-mono tracking-[0.12em]"
          required
        />
      )}
    </Field>
  ) : (
    <Field label={t("auth.password")} hint={t("passkeys.passwordHint")} error={error}>
      {(p) => <Input {...p} type="password" autoComplete="current-password" value={value} onChange={(e) => onChange(e.target.value)} required />}
    </Field>
  );
}

/** Adds a passkey made on this device, after the owner's proof. `onAdded` runs after it is saved. */
export function AddPasskey({ profile, onClose, onAdded }: { profile: Profile; onClose: () => void; onAdded?: () => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toast = useToast();
  const card = profile.kind === "card";
  // A passkey session already passed a second factor (ADR-0043).
  const needCode = !card && profile.mfa_enabled && !profile.passkey_session;
  const deviceName = useDeviceName();
  const [name, setName] = useState(deviceName);
  const [secret, setSecret] = useState("");
  const [code, setCode] = useState("");

  const m = useMutation({
    mutationFn: async () => {
      const reauth: Reauth = card ? { card_code: cardDigits(secret) } : needCode ? { password: secret, code: code.trim() } : { password: secret };
      const { data: ceremony } = await unwrap(api.POST("/api/v1/profile/passkeys/options", { body: reauth }));
      const credential = await createPasskey(ceremony.public_key);
      return unwrap(
        api.POST("/api/v1/profile/passkeys", {
          headers: idem(),
          body: { ceremony_id: ceremony.ceremony_id, name: name.trim(), credential },
        }),
      ).then((r) => r.data);
    },
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["passkeys"] });
      void qc.invalidateQueries({ queryKey: ["profile"] });
      toast(t("passkeys.addedToast"));
      onAdded?.();
      onClose();
    },
  });

  // The browser's own prompt says why it stopped; a cancelled one needs no word from us.
  const err = m.error;
  const reauth = useReauthErrors(err, card);
  let note: ReactNode = null;
  let fields: Record<string, string | undefined> = {};
  if (err instanceof PasskeyError) {
    if (err.kind !== "cancelled") note = <Alert>{t(err.kind === "exists" ? "passkeys.exists" : "passkeys.failed")}</Alert>;
  } else if (err instanceof ApiError && err.code === "conflict") {
    note = <Alert>{t("passkeys.cannotAdd")}</Alert>;
  } else if (err instanceof ApiError && err.code === "invalid_token") {
    note = <Alert>{t("passkeys.expired")}</Alert>;
  } else if (err instanceof ApiError && err.code === "validation_failed" && fieldErrors(err).credential) {
    note = <Alert>{t("passkeys.failed")}</Alert>;
  } else if (err) {
    fields = reauth.fields;
    if (reauth.note) note = <ErrorNote error={reauth.note} />;
  }

  return (
    <Dialog open onOpenChange={(o) => !o && !m.isPending && onClose()} title={t("passkeys.add")} description={t("passkeys.addLead")}>
      <form
        className="flex flex-col gap-4"
        onSubmit={(e) => {
          e.preventDefault();
          m.mutate();
        }}
      >
        <Field label={t("passkeys.name")} hint={t("passkeys.nameHint")} error={fields.name}>
          {(p) => <Input {...p} value={name} onChange={(e) => setName(e.target.value)} maxLength={64} autoComplete="off" required />}
        </Field>
        <SecretField card={card} value={secret} onChange={setSecret} error={fields[card ? "card_code" : "password"]} />
        {needCode && (
          <Field label={t("auth.code")} hint={t("passkeys.codeHint")} error={fields.code}>
            {(p) => (
              <Input
                {...p}
                value={code}
                onChange={(e) => setCode(e.target.value)}
                inputMode="numeric"
                autoComplete="one-time-code"
                maxLength={8}
                className="font-mono tracking-[0.2em]"
                required
              />
            )}
          </Field>
        )}
        {note}
        <DialogActions>
          <Button onClick={onClose} disabled={m.isPending}>
            {t("common.cancel")}
          </Button>
          <Button type="submit" variant="primary" busy={m.isPending} disabled={!name.trim() || (card && cardDigits(secret).length === 0)}>
            {t("passkeys.create")}
          </Button>
        </DialogActions>
      </form>
    </Dialog>
  );
}

function RenamePasskey({ pk, onClose }: { pk: Passkey; onClose: () => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toast = useToast();
  const [name, setName] = useState(pk.name);
  const m = useMutation({
    mutationFn: () =>
      unwrap(api.PATCH("/api/v1/profile/passkeys/{passkeyID}", { params: { path: { passkeyID: pk.id } }, body: { name: name.trim() } })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["passkeys"] });
      toast(t("common.saved"));
      onClose();
    },
    onError: (e) => {
      if (e instanceof ApiError && e.status === 404) void qc.invalidateQueries({ queryKey: ["passkeys"] });
    },
  });
  const fe = fieldErrors(m.error);
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()} title={t("passkeys.rename")}>
      <form
        className="flex flex-col gap-4"
        onSubmit={(e) => {
          e.preventDefault();
          m.mutate();
        }}
      >
        <Field label={t("passkeys.name")} error={fe.name}>
          {(p) => <Input {...p} value={name} onChange={(e) => setName(e.target.value)} maxLength={64} autoComplete="off" required autoFocus />}
        </Field>
        {!fe.name && <ErrorNote error={m.error} />}
        <DialogActions>
          <Button onClick={onClose}>{t("common.cancel")}</Button>
          <Button type="submit" variant="primary" busy={m.isPending} disabled={!name.trim()}>
            {t("common.save")}
          </Button>
        </DialogActions>
      </form>
    </Dialog>
  );
}

function RemovePasskey({ pk, card, onClose }: { pk: Passkey; card: boolean; onClose: () => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toast = useToast();
  const [secret, setSecret] = useState("");
  const m = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST("/api/v1/profile/passkeys/{passkeyID}/remove", {
          params: { path: { passkeyID: pk.id } },
          body: card ? { card_code: cardDigits(secret) } : { password: secret },
        }),
      ),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["passkeys"] });
      // This session may have been started with it: it no longer counts as two-factor.
      void qc.invalidateQueries({ queryKey: ["profile"] });
      toast(t("passkeys.removedToast"));
      onClose();
    },
    onError: (e) => {
      if (e instanceof ApiError && e.status === 404) void qc.invalidateQueries({ queryKey: ["passkeys"] });
    },
  });
  const { secret: secretError } = useReauthErrors(m.error, card);
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()} title={t("passkeys.removeTitle", { name: pk.name })} description={t("passkeys.removeLead")}>
      <form
        className="flex flex-col gap-4"
        onSubmit={(e) => {
          e.preventDefault();
          m.mutate();
        }}
      >
        <SecretField card={card} value={secret} onChange={setSecret} error={secretError} />
        {!secretError && <ErrorNote error={m.error} />}
        <DialogActions>
          <Button onClick={onClose}>{t("common.cancel")}</Button>
          <Button type="submit" variant="danger" busy={m.isPending} disabled={card && cardDigits(secret).length === 0}>
            {t("passkeys.remove")}
          </Button>
        </DialogActions>
      </form>
    </Dialog>
  );
}

/** A failure the API did not word (the browser's side of a ceremony): styled as ErrorNote. */
function Alert({ children }: { children: ReactNode }) {
  return (
    <div role="alert" className="rounded-[var(--radius)] border border-danger/30 bg-danger-soft px-3 py-2.5 text-sm text-danger">
      {children}
    </div>
  );
}
