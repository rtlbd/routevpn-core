import { useTranslation } from "react-i18next";
import { PageHeader } from "@/ui";
import { DangerPanel } from "./account/DangerPanel";
import { PasswordPanel } from "./account/PasswordPanel";
import { ProfilePanel } from "./account/ProfilePanel";
import { Sessions } from "./account/Sessions";
import { TwoFactor } from "./account/TwoFactor";

export { describeAgent } from "./account/agent";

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
