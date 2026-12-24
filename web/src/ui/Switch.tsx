import { useId, type ReactNode } from "react";
import { cx } from "./cx";

/**
 * A setting that takes effect at once, with its label and what it does. It
 * shows `checked` as given: the caller changes it when the server has. While
 * `busy` it keeps the focus and ignores clicks.
 */
export function Switch({ label, hint, checked, onChange, busy, disabled, className }: { label: ReactNode; hint?: ReactNode; checked: boolean; onChange: (on: boolean) => void; busy?: boolean; disabled?: boolean; className?: string }) {
  const id = useId();
  return (
    <div className={cx("flex items-center gap-3", className)}>
      <div className="min-w-0 flex-1">
        <label htmlFor={id} className="block text-sm font-medium">
          {label}
        </label>
        {hint && (
          <div id={`${id}-hint`} className="num text-[12.5px] break-words text-muted">
            {hint}
          </div>
        )}
      </div>
      <button
        id={id}
        type="button"
        role="switch"
        aria-checked={checked}
        aria-describedby={hint ? `${id}-hint` : undefined}
        aria-busy={busy || undefined}
        aria-disabled={busy || undefined}
        disabled={disabled}
        onClick={() => !busy && onChange(!checked)}
        className={cx("group grid h-10 w-12 shrink-0 place-items-center outline-none disabled:opacity-50", busy && "cursor-default opacity-50")}
      >
        <span
          className={cx(
            "relative h-7 w-12 rounded-full border transition-colors group-focus-visible:outline-2 group-focus-visible:outline-offset-2 group-focus-visible:outline-[var(--focus)] motion-reduce:transition-none",
            checked ? "border-signal bg-signal" : "border-muted bg-surface-2",
          )}
        >
          <span className={cx("absolute top-0.5 size-[22px] rounded-full transition-[left] motion-reduce:transition-none", checked ? "left-[22px] bg-surface" : "left-0.5 bg-muted")} />
        </span>
      </button>
    </div>
  );
}
