import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "@/api/client";
import { useAuth } from "@/auth/session";
import { dateTime } from "@/lib/format";
import { Badge, Button, DefList, Field, fieldErrors, Input, Panel, useToast } from "@/ui";

export function ProfilePanel() {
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
          profile.kind === "card"
            ? [t("account.card"), <span className="num">•••• {profile.card_last4}</span>]
            : [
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
