import { useTranslation } from "react-i18next";
import { money } from "@/lib/format";
import { cx } from "@/ui";

/**
 * The reseller's margin per sale at the suggested retail price (retail less
 * wholesale): green when it earns, muted at zero, a loss in red. A dash when
 * there is no suggested retail price.
 */
export function Margin({ minor, currency, label }: { minor: number | null; currency: string; label?: boolean }) {
  const { t } = useTranslation();
  if (minor == null) return <span className="text-muted">—</span>;
  const shown = money(minor, currency);
  return (
    <span className={cx("num", minor > 0 ? "text-signal" : minor < 0 ? "text-danger" : "text-muted")}>
      {label ? t("reseller.marginShort", { amount: shown }) : shown}
    </span>
  );
}
