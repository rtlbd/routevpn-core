import { useTranslation } from "react-i18next";
import { RUNNER_SETUP_COMMAND } from "@/lib/backups";
import { Copy } from "@/ui";
import { Note } from "./shared";

/** Why the backup runner is not there, and the one command that sets it up (scripts/backup-setup.sh). */
export function RunnerSetup({ hint }: { hint: string }) {
  const { t } = useTranslation();
  return (
    <Note tone="warn" role="status">
      <p>{hint}</p>
      <p className="mt-2 text-ink-2">{t("backups.runner.setupHow")}</p>
      <Copy value={RUNNER_SETUP_COMMAND} className="mt-1 text-ink" />
      <p className="mt-1 text-[12.5px] text-muted">{t("backups.runner.setupMore")}</p>
    </Note>
  );
}
