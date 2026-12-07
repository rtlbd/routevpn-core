import { useMutation } from "@tanstack/react-query";
import { Link, useSearch } from "@tanstack/react-router";
import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "@/api/client";
import { Button, ErrorNote, Field, fieldErrors, Input } from "@/ui";
import { AuthLayout } from "./AuthLayout";

const tokenFromUrl = () => {
  const s = new URLSearchParams(location.search).get("token") ?? "";
  // Keep the token out of the history and any later Referer.
  if (s) history.replaceState(null, "", location.pathname);
  return s;
};

export function ForgotPassword() {
  const { t } = useTranslation();
  const [email, setEmail] = useState("");
  const m = useMutation({ mutationFn: () => unwrap(api.POST("/api/v1/auth/forgot-password", { body: { email } })) });
  if (m.isSuccess) {
    return (
      <AuthLayout title={t("auth.checkInbox")} lead={t("auth.resetSent")}>
        <Link to="/login" className="text-sm font-medium underline underline-offset-2">
          {t("auth.backToSignIn")}
        </Link>
      </AuthLayout>
    );
  }
  return (
    <AuthLayout title={t("auth.forgotTitle")} lead={t("auth.forgotLead")}>
      <form
        className="flex flex-col gap-4"
        onSubmit={(e) => {
          e.preventDefault();
          m.mutate();
        }}
      >
        <Field label={t("auth.email")}>
          {(p) => <Input {...p} type="email" autoComplete="email" value={email} onChange={(e) => setEmail(e.target.value)} required autoFocus />}
        </Field>
        <ErrorNote error={m.error} />
        <Button type="submit" variant="primary" busy={m.isPending}>
          {t("auth.sendLink")}
        </Button>
        <Link to="/login" className="text-sm text-muted hover:text-ink">
          {t("auth.backToSignIn")}
        </Link>
      </form>
    </AuthLayout>
  );
}

export function ResetPassword() {
  const { t } = useTranslation();
  useSearch({ strict: false });
  const [token] = useState(tokenFromUrl);
  const [password, setPassword] = useState("");
  const m = useMutation({
    mutationFn: () => unwrap(api.POST("/api/v1/auth/reset-password", { body: { token, new_password: password } })),
  });
  const fe = fieldErrors(m.error);
  if (m.isSuccess) {
    return (
      <AuthLayout title={t("auth.passwordSet")} lead={t("auth.passwordSetLead")}>
        <Link to="/login" className="text-sm font-medium underline underline-offset-2">
          {t("auth.signIn")}
        </Link>
      </AuthLayout>
    );
  }
  return (
    <AuthLayout title={t("auth.resetTitle")}>
      {!token ? (
        <p className="text-sm text-danger">{t("auth.linkInvalid")}</p>
      ) : (
        <form
          className="flex flex-col gap-4"
          onSubmit={(e) => {
            e.preventDefault();
            m.mutate();
          }}
        >
          <Field label={t("auth.newPassword")} hint={t("auth.passwordRule")} error={fe.new_password}>
            {(p) => (
              <Input {...p} type="password" autoComplete="new-password" minLength={12} value={password} onChange={(e) => setPassword(e.target.value)} required autoFocus />
            )}
          </Field>
          {!fe.new_password && <ErrorNote error={m.error} />}
          <Button type="submit" variant="primary" busy={m.isPending}>
            {t("auth.setPassword")}
          </Button>
        </form>
      )}
    </AuthLayout>
  );
}

export function VerifyEmail() {
  const { t } = useTranslation();
  const [token] = useState(tokenFromUrl);
  const m = useMutation({ mutationFn: () => unwrap(api.POST("/api/v1/auth/verify-email", { body: { token } })) });
  const fired = useRef(false);
  useEffect(() => {
    if (token && !fired.current) {
      fired.current = true;
      m.mutate();
    }
  }, [token, m]);
  return (
    <AuthLayout title={m.isSuccess ? t("auth.verified") : t("auth.verifying")} lead={m.isSuccess ? t("auth.verifiedLead") : undefined}>
      {m.isError && <ErrorNote error={m.error} className="mb-4" />}
      {(m.isSuccess || m.isError) && (
        <Link to="/login" className="text-sm font-medium underline underline-offset-2">
          {t("auth.signIn")}
        </Link>
      )}
    </AuthLayout>
  );
}
