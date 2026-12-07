import { Check, Copy as CopyIcon } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { cx } from "./cx";

/** Monospace value with a copy button. `display` overrides what is shown. */
export function Copy({ value, display, className }: { value: string; display?: string; className?: string }) {
  const { t } = useTranslation();
  const [done, setDone] = useState(false);
  return (
    <span className={cx("inline-flex max-w-full items-center gap-1 font-mono text-[13px]", className)}>
      <span className="truncate" title={value}>
        {display ?? value}
      </span>
      <button
        type="button"
        className="shrink-0 rounded p-1 text-muted hover:bg-surface-2 hover:text-ink"
        aria-label={t("common.copy")}
        onClick={(e) => {
          e.stopPropagation();
          void navigator.clipboard.writeText(value).then(() => {
            setDone(true);
            setTimeout(() => setDone(false), 1500);
          });
        }}
      >
        {done ? <Check size={14} /> : <CopyIcon size={14} />}
      </button>
    </span>
  );
}
