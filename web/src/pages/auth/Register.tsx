import { useMutation } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "@/api/client";
import { Button, ErrorNote, Field, fieldErrors, Input } from "@/ui";
import { AuthLayout } from "./AuthLayout";

export default function Register() {
  const { t } = useTranslation();
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const m = useMutation({ mutationFn: () => unwrap(api.POST("/api/v1/auth/register", { body: { email, password } })) });
  const fe = fieldErrors(m.error);

  if (m.isSuccess) {
    return (
      <AuthLayout title={t("auth.checkInbox")} lead={t("auth.registerSent", { email })}>
        <Link to="/login" className="text-sm font-medium underline underline-offset-2">
          {t("auth.backToSignIn")}
        </Link>
      </AuthLayout>
    );
  }
  return (
    <AuthLayout
      title={t("auth.createAccount")}
      foot={
        <>
          {t("auth.haveAccount")}{" "}
          <Link to="/login" className="font-medium text-ink underline underline-offset-2">
            {t("auth.signIn")}
          </Link>
        </>
      }
    >
      <form
        className="flex flex-col gap-4"
        onSubmit={(e) => {
          e.preventDefault();
          m.mutate();
        }}
      >
        <Field label={t("auth.email")} error={fe.email}>
          {(p) => <Input {...p} type="email" autoComplete="email" value={email} onChange={(e) => setEmail(e.target.value)} required autoFocus />}
        </Field>
        <Field label={t("auth.password")} hint={t("auth.passwordRule")} error={fe.password}>
          {(p) => (
            <Input {...p} type="password" autoComplete="new-password" minLength={12} value={password} onChange={(e) => setPassword(e.target.value)} required />
          )}
        </Field>
        {!fe.email && !fe.password && <ErrorNote error={m.error} />}
        <Button type="submit" variant="primary" busy={m.isPending}>
          {t("auth.createAccount")}
        </Button>
      </form>
    </AuthLayout>
  );
}
