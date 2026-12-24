import { useState } from "react";
import { useTranslation } from "react-i18next";
import { chars } from "@/lib/appinfo";
import { isPast, localToUtc } from "@/lib/backups";
import { num } from "@/lib/format";
import { cx, Field, Input, Textarea } from "@/ui";

interface Props {
  label: string;
  value: string;
  onChange: (v: string) => void;
  /** Shown but not editable; keeps the focus, unlike `disabled`. */
  locked: boolean;
  error?: string;
}

/** Two columns from `sm` on. */
export const PAIR = "grid items-start gap-4 sm:grid-cols-2";

const LOCKED = "read-only:bg-surface-2 read-only:text-ink-2";

/** A text with its length against the Core's limit; one line, or several with `rows`. */
export function TextField({ label, value, onChange, locked, error, max, lang, rows }: Props & { max: number; lang?: "en" | "bn"; rows?: number }) {
  const n = chars(value);
  return (
    <Field label={label} hint={<span className={cx("num", n > max && "text-danger")}>{num(n)}/{num(max)}</span>} error={error}>
      {(p) =>
        rows ? (
          <Textarea {...p} rows={rows} lang={lang} value={value} onChange={(e) => onChange(e.target.value)} readOnly={locked} className={cx("field-sizing-content max-h-[60vh]", LOCKED)} />
        ) : (
          <Input {...p} lang={lang} value={value} onChange={(e) => onChange(e.target.value)} readOnly={locked} autoComplete="off" className={LOCKED} />
        )
      }
    </Field>
  );
}

export function LinkField({ label, value, onChange, locked, error }: Props) {
  return (
    <Field label={label} error={error}>
      {(p) => (
        <Input {...p} type="url" inputMode="url" placeholder={locked ? undefined : "https://"} value={value} onChange={(e) => onChange(e.target.value)} readOnly={locked}
          autoComplete="off" spellCheck={false} className={cx("font-mono text-[13px]", LOCKED)} />
      )}
    </Field>
  );
}

/** When a notice or banner stops showing, in local time. */
export function EndField({ value, onChange, locked, error }: Omit<Props, "label">) {
  const { t } = useTranslation();
  const [incomplete, setIncomplete] = useState(false);
  const at = localToUtc(value);
  return (
    <Field label={t("appScreens.ends")} hint={at && isPast(at) ? <span className="text-warn">{t("appScreens.endsPast")}</span> : t("appScreens.endsHint")} error={incomplete ? t("appScreens.endsIncomplete") : error}>
      {(p) => (
        <Input {...p} type="datetime-local" max="9999-12-31T23:59:59" step={value.length > 16 ? 1 : 60} value={value} readOnly={locked} className={cx("num", LOCKED)}
          onChange={(e) => {
            setIncomplete(false);
            onChange(e.target.value);
          }}
          onInvalid={() => setIncomplete(true)}
          onBlur={(e) => e.target.validity.valid && setIncomplete(false)} />
      )}
    </Field>
  );
}
