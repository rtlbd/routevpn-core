import { useTranslation } from "react-i18next";
import { useAuth } from "@/auth/session";
import { PageHeader } from "@/ui";
import { DangerPanel } from "./account/DangerPanel";
import { Passkeys } from "./account/Passkeys";
import { PasswordPanel } from "./account/PasswordPanel";
import { ProfilePanel } from "./account/ProfilePanel";
import { Sessions } from "./account/Sessions";
import { TwoFactor } from "./account/TwoFactor";

export { describeAgent } from "./account/agent";

export default function Account() {
  const { t } = useTranslation();
  const card = useAuth().profile?.kind === "card";
  return (
    <>
      <PageHeader title={t("nav.account")} />
      <div className="grid gap-5 lg:grid-cols-2">
        <ProfilePanel />
        {!card && <TwoFactor />}
        {/* Every account kind, card accounts too (ADR-0043). */}
        <Passkeys className={card ? undefined : "lg:col-span-2"} />
        {!card && <PasswordPanel />}
        <DangerPanel />
        <div className="lg:col-span-2">
          <Sessions />
        </div>
      </div>
    </>
  );
}
