import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import QRCode from "qrcode";
import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "@/api/client";
import { useAuth } from "@/auth/session";
import { dateTime, relative } from "@/lib/format";
import { Badge, Button, Copy, DataTable, DefList, Dialog, DialogActions, ErrorNote, Field, fieldErrors, Input, PageHeader, Panel, useToast } from "@/ui";

export default function Account() {
  const { t } = useTranslation();
  return (
    <>
      <PageHeader title={t("nav.account")} />
      <div className="grid gap-5 lg:grid-cols-2">
        <ProfilePanel />
        <TwoFactor />
        <PasswordPanel />
        <DangerPanel />
        <div className="lg:col-span-2">
          <Sessions />
        </div>
      </div>
    </>
  );
}

function ProfilePanel() {
  const { t } = useTranslation();
  const { profile } = useAuth();
  const qc = useQueryClient();
  const toast = useToast();
  const [name, setName] = useState(profile?.display_name ?? "");
  const m = useMutation({
    mutationFn: () => unwrap(api.PATCH("/api/v1/profile", { body: { display_name: name.trim() || null, timezone: Intl.DateTimeFormat().resolvedOptions().timeZone } })),
    onSuccess: (r) => {
      qc.setQueryData(["profile"], r.data);
      toast(t("common.saved"));
    },
  });
  const resend = useMutation({ mutationFn: () => unwrap(api.POST("/api/v1/auth/resend-verification")), onSuccess: () => toast(t("account.verificationSent")) });
  if (!profile) return null;
  return (
    <Panel title={t("account.profile")}>
      <DefList
        items={[
          [
            t("auth.email"),
            <span className="flex flex-wrap items-center gap-2">
              {profile.email}
              {profile.email_verified ? (
                <Badge tone="ok">{t("account.verified")}</Badge>
              ) : (
                <>
                  <Badge tone="warn">{t("account.unverified")}</Badge>
                  <Button size="sm" variant="ghost" busy={resend.isPending} onClick={() => resend.mutate()}>
                    {t("account.resend")}
                  </Button>
                </>
              )}
            </span>,
          ],
          [t("account.memberSince"), dateTime(profile.created_at)],
        ]}
      />
      <form
        className="mt-4 flex flex-col gap-3 border-t border-line pt-4 sm:flex-row sm:items-end"
        onSubmit={(e) => {
          e.preventDefault();
          m.mutate();
        }}
      >
        <Field label={t("account.displayName")} error={fieldErrors(m.error).display_name} className="flex-1">
          {(p) => <Input {...p} value={name} onChange={(e) => setName(e.target.value)} maxLength={100} />}
        </Field>
        <Button type="submit" busy={m.isPending}>
          {t("common.save")}
        </Button>
      </form>
    </Panel>
  );
}

function PasswordPanel() {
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

function TwoFactor() {
  const { t } = useTranslation();
  const { profile } = useAuth();
  const status = useQuery({ queryKey: ["mfa"], queryFn: () => unwrap(api.GET("/api/v1/profile/2fa")).then((r) => r.data) });
  const [dialog, setDialog] = useState<null | "enable" | "disable" | "codes">(null);
  const s = status.data;
  return (
    <Panel title={t("account.twoFactor")}>
      <p className="text-sm text-ink-2">{t("account.twoFactorLead")}</p>
      <div className="mt-4 flex flex-wrap items-center gap-3">
        {s?.enabled ? <Badge tone="ok">{t("account.on")}</Badge> : <Badge tone="warn">{t("account.off")}</Badge>}
        {s?.enabled && <span className="text-sm text-muted">{t("account.codesLeft", { count: s.recovery_codes_remaining })}</span>}
      </div>
      <div className="mt-4 flex flex-wrap gap-2 border-t border-line pt-4">
        {s?.enabled ? (
          <>
            <Button onClick={() => setDialog("codes")}>{t("account.newCodes")}</Button>
            <Button variant="danger" onClick={() => setDialog("disable")}>
              {t("account.turnOff")}
            </Button>
          </>
        ) : (
          <Button variant="primary" disabled={!profile?.email_verified} onClick={() => setDialog("enable")}>
            {t("account.turnOn")}
          </Button>
        )}
      </div>
      {!s?.enabled && !profile?.email_verified && <p className="mt-2 text-[13px] text-muted">{t("account.verifyFirst")}</p>}
      {dialog === "enable" && <EnableMfa onClose={() => setDialog(null)} />}
      {dialog === "disable" && <DisableMfa onClose={() => setDialog(null)} />}
      {dialog === "codes" && <RegenerateCodes onClose={() => setDialog(null)} />}
    </Panel>
  );
}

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

function EnableMfa({ onClose }: { onClose: () => void }) {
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

function DisableMfa({ onClose }: { onClose: () => void }) {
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

function RegenerateCodes({ onClose }: { onClose: () => void }) {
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

function Sessions() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const list = useQuery({ queryKey: ["my-sessions"], queryFn: () => unwrap(api.GET("/api/v1/profile/sessions")).then((r) => r.data) });
  const revoke = useMutation({
    mutationFn: (id: string) => unwrap(api.DELETE("/api/v1/profile/sessions/{sessionID}", { params: { path: { sessionID: id } } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["my-sessions"] }),
  });
  return (
    <Panel title={t("account.sessions")} flush>
      <DataTable
        rows={list.data}
        loading={list.isLoading}
        error={list.error}
        onRetry={() => void list.refetch()}
        rowKey={(s) => s.id}
        columns={[
          {
            key: "agent",
            header: t("account.browser"),
            primary: true,
            cell: (s) => (
              <span className="flex items-center gap-2">
                <span className="truncate">{describeAgent(s.user_agent)}</span>
                {s.current && <Badge tone="ok">{t("account.thisOne")}</Badge>}
              </span>
            ),
          },
          { key: "ip", header: t("account.ip"), cell: (s) => <span className="font-mono text-[13px]">{s.ip ?? "—"}</span> },
          { key: "seen", header: t("account.lastActive"), cell: (s) => <span title={dateTime(s.last_seen_at)}>{relative(s.last_seen_at)}</span> },
          { key: "since", header: t("account.signedIn"), cell: (s) => dateTime(s.created_at) },
          {
            key: "x",
            header: <span className="sr-only">{t("common.actions")}</span>,
            cell: (s) =>
              !s.current && (
                <Button size="sm" variant="ghost" busy={revoke.isPending && revoke.variables === s.id} onClick={() => revoke.mutate(s.id)}>
                  {t("account.signOutSession")}
                </Button>
              ),
          },
        ]}
      />
    </Panel>
  );
}

/** "Firefox on Linux" from a user agent string; the raw string otherwise. */
export function describeAgent(ua: string | null): string {
  if (!ua) return "—";
  const browser = /Edg\//.test(ua) ? "Edge" : /OPR\//.test(ua) ? "Opera" : /Firefox\//.test(ua) ? "Firefox" : /Chrome\//.test(ua) ? "Chrome" : /Safari\//.test(ua) ? "Safari" : null;
  const os = /Android/.test(ua) ? "Android" : /iPhone|iPad/.test(ua) ? "iOS" : /Windows/.test(ua) ? "Windows" : /Mac OS X/.test(ua) ? "macOS" : /Linux/.test(ua) ? "Linux" : null;
  if (browser && os) return `${browser} · ${os}`;
  return ua.length > 48 ? ua.slice(0, 48) + "…" : ua;
}

function DangerPanel() {
  const { t } = useTranslation();
  const { signOut } = useAuth();
  const [open, setOpen] = useState(false);
  const [password, setPassword] = useState("");
  const m = useMutation({
    mutationFn: () => unwrap(api.POST("/api/v1/profile/delete", { body: { password } })),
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
          <Field label={t("auth.password")}>
            {(p) => <Input {...p} type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} required />}
          </Field>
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
