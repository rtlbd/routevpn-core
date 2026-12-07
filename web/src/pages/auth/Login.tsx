import { useMutation } from "@tanstack/react-query";
import { Link, useNavigate, useSearch } from "@tanstack/react-router";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "@/api/client";
import { useAuth } from "@/auth/session";
import { Button, ErrorNote, Field, Input } from "@/ui";
import { AuthLayout } from "./AuthLayout";

export function safeNext(next: unknown): string {
  return typeof next === "string" && next.startsWith("/") && !next.startsWith("//") ? next : "/";
}

export default function Login() {
  const { t } = useTranslation();
  const { signedIn } = useAuth();
  const navigate = useNavigate();
  const search = useSearch({ strict: false }) as { next?: string };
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
      <form
        className="flex flex-col gap-4"
        onSubmit={(e) => {
          e.preventDefault();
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
    </AuthLayout>
  );
}
