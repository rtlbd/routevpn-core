import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "@/api/client";
import { useAuth } from "@/auth/session";
import { Badge, Button, Panel } from "@/ui";
import { DisableMfa, EnableMfa, RegenerateCodes } from "./MfaDialogs";

export function TwoFactor() {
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
