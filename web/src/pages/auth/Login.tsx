import { useMutation } from "@tanstack/react-query";
import { Link, useNavigate, useSearch } from "@tanstack/react-router";
import { KeyRound } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { ApiError, api, unwrap } from "@/api/client";
import { useAuth } from "@/auth/session";
import { Button, ErrorNote, Field, Input } from "@/ui";
import { CARD_DIGITS, cardDigits, formatCard } from "@/lib/card";
import { PasskeyError, getPasskey, passkeysSupported } from "@/lib/webauthn";
import { AuthLayout } from "./AuthLayout";

export function safeNext(next: unknown): string {
  return typeof next === "string" && next.startsWith("/") && !next.startsWith("//") ? next : "/";
}

export default function Login() {
  const { t } = useTranslation();
  const { signedIn } = useAuth();
  const navigate = useNavigate();
  const search = useSearch({ strict: false }) as { next?: string; with?: string };
  const [method, setMethod] = useState<"email" | "card">(search.with === "card" ? "card" : "email");
  const [card, setCard] = useState("");
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [mfa, setMfa] = useState<{ token: string } | null>(null);
  const [code, setCode] = useState("");
  const [recovery, setRecovery] = useState(false);

  const done = async (tokens: Parameters<typeof signedIn>[0]) => {
    await signedIn(tokens);
    await navigate({ to: safeNext(search.next) });
  };

  const login = useMutation({
    mutationFn: () => unwrap(api.POST("/api/v1/auth/login", { body: { email, password } })),
    onSuccess: async ({ data }) => {
      if (data.mfa_required && data.mfa) setMfa({ token: data.mfa.token });
      else if (data.tokens) await done(data.tokens);
    },
  });
  // A scratch card signs in with its number alone (ADR-0031): the first time
  // it creates the card account and starts the card's term.
  const cardLogin = useMutation({
    mutationFn: () => unwrap(api.POST("/api/v1/cards/activate", { headers: { "X-Token-Transport": "cookie" }, body: { code: cardDigits(card) } })),
    onSuccess: async ({ data }) => done(data.tokens),
  });
  // A passkey (ADR-0043) needs no e-mail address: the authenticator offers
  // the ones it holds for this site, card accounts' too. User verification
  // makes it two-factor, so there is no code step after it.
  const [passkeys] = useState(passkeysSupported);
  const passkey = useMutation({
    mutationFn: async () => {
      const { data: ceremony } = await unwrap(api.POST("/api/v1/auth/passkey/options", { body: {} }));
      const credential = await getPasskey(ceremony.public_key);
      return unwrap(
        api.POST("/api/v1/auth/passkey/verify", {
          headers: { "X-Token-Transport": "cookie" },
          body: { ceremony_id: ceremony.ceremony_id, credential },
        }),
      );
    },
    onMutate: () => {
      login.reset();
      cardLogin.reset();
    },
    onSuccess: async ({ data }) => done(data),
  });
  const verify = useMutation({
    mutationFn: () => unwrap(api.POST("/api/v1/auth/mfa/verify", { body: { mfa_token: mfa!.token, code: code.trim() } })),
    onSuccess: async ({ data }) => done(data),
  });

  if (mfa) {
    return (
      <AuthLayout title={t("auth.mfaTitle")} lead={recovery ? t("auth.recoveryLead") : t("auth.mfaLead")}>
        <form
          className="flex flex-col gap-4"
          onSubmit={(e) => {
            e.preventDefault();
            verify.mutate();
          }}
        >
          <Field label={recovery ? t("auth.recoveryCode") : t("auth.code")}>
            {(p) => (
              <Input
                {...p}
                value={code}
                onChange={(e) => setCode(e.target.value)}
                autoComplete="one-time-code"
                inputMode={recovery ? "text" : "numeric"}
                autoFocus
                className="font-mono tracking-[0.2em]"
                maxLength={32}
                required
              />
            )}
          </Field>
          <ErrorNote error={verify.error} />
          <Button type="submit" variant="primary" busy={verify.isPending}>
            {t("auth.verify")}
          </Button>
          <div className="flex justify-between text-sm">
            <button type="button" className="text-muted underline-offset-2 hover:text-ink hover:underline" onClick={() => setRecovery((r) => !r)}>
              {recovery ? t("auth.useApp") : t("auth.useRecovery")}
            </button>
            <button
              type="button"
              className="text-muted underline-offset-2 hover:text-ink hover:underline"
              onClick={() => {
                setMfa(null);
                setCode("");
                login.reset();
                verify.reset();
              }}
            >
              {t("common.back")}
            </button>
          </div>
        </form>
      </AuthLayout>
    );
  }

  return (
    <AuthLayout
      title={t("auth.signInTitle")}
      foot={
        <>
          {t("auth.noAccount")}{" "}
          <Link to="/register" className="font-medium text-ink underline underline-offset-2">
            {t("auth.createAccount")}
          </Link>
        </>
      }
    >
      <div className="mb-5 grid grid-cols-2 gap-1 rounded-[var(--radius-md)] border border-line bg-surface-2 p-1" role="tablist">
        {(["email", "card"] as const).map((k) => (
          <button
            key={k}
            type="button"
            role="tab"
            aria-selected={method === k}
            onClick={() => setMethod(k)}
            className={`h-10 rounded-[var(--radius)] text-sm font-medium ${method === k ? "border border-line bg-surface text-ink" : "text-muted hover:text-ink"}`}
          >
            {t(k === "email" ? "auth.withEmail" : "auth.withCard")}
          </button>
        ))}
      </div>
      {method === "card" ? (
        <form
          className="flex flex-col gap-4"
          onSubmit={(e) => {
            e.preventDefault();
            passkey.reset();
            cardLogin.mutate();
          }}
        >
          <Field label={t("auth.cardNumber")} hint={t("auth.cardHint")}>
            {(p) => (
              <Input
                {...p}
                value={formatCard(card)}
                onChange={(e) => setCard(e.target.value)}
                inputMode="numeric"
                autoComplete="off"
                spellCheck={false}
                placeholder="0000 0000 0000"
                className="num h-12 font-mono text-[18px] tracking-[0.14em]"
                required
                autoFocus
              />
            )}
          </Field>
          <ErrorNote error={cardLogin.error} />
          <Button type="submit" variant="primary" busy={cardLogin.isPending} disabled={cardDigits(card).length !== CARD_DIGITS}>
            {t("auth.signIn")}
          </Button>
          <p className="text-sm text-muted">{t("auth.cardFirstUse")}</p>
        </form>
      ) : (
        <form
          className="flex flex-col gap-4"
          onSubmit={(e) => {
            e.preventDefault();
            passkey.reset();
            login.mutate();
          }}
        >
          <Field label={t("auth.email")}>
            {(p) => <Input {...p} type="email" autoComplete="username" value={email} onChange={(e) => setEmail(e.target.value)} required autoFocus />}
          </Field>
          <Field label={t("auth.password")}>
            {(p) => (
              <Input {...p} type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} required />
            )}
          </Field>
          <ErrorNote error={login.error} />
          <Button type="submit" variant="primary" busy={login.isPending}>
            {t("auth.signIn")}
          </Button>
          <Link to="/forgot-password" className="text-sm text-muted underline-offset-2 hover:text-ink hover:underline">
            {t("auth.forgot")}
          </Link>
        </form>
      )}
      {passkeys && (
        <div className="mt-5">
          <div className="flex items-center gap-3 text-[13px] text-muted">
            <span className="h-px flex-1 bg-line" aria-hidden />
            {t("auth.or")}
            <span className="h-px flex-1 bg-line" aria-hidden />
          </div>
          <Button className="mt-4 w-full" busy={passkey.isPending} onClick={() => passkey.mutate()}>
            {!passkey.isPending && <KeyRound size={16} aria-hidden />}
            {t("auth.withPasskey")}
          </Button>
          <p className="mt-2 text-[13px] text-muted">{t("auth.passkeyHint")}</p>
          <PasskeyNote error={passkey.error} />
        </div>
      )}
    </AuthLayout>
  );
}

/**
 * Why a passkey sign-in failed. A closed or timed-out prompt is the user's
 * choice and shows nothing; every refusal by the API is the same 401, which
 * here means the passkey, not an e-mail address or password.
 */
function PasskeyNote({ error }: { error: unknown }) {
  const { t } = useTranslation();
  if (!error || (error instanceof PasskeyError && error.kind === "cancelled")) return null;
  if (error instanceof PasskeyError || (error instanceof ApiError && error.code === "invalid_credentials")) {
    return (
      <div role="alert" className="mt-3 rounded-[var(--radius)] border border-danger/30 bg-danger-soft px-3 py-2.5 text-sm text-danger">
        {error instanceof PasskeyError ? t("auth.passkeyFailed") : t("auth.passkeyRejected")}
      </div>
    );
  }
  return <ErrorNote error={error} className="mt-3" />;
}
