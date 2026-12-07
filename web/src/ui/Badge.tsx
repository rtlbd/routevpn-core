import type { ReactNode } from "react";
import { cx } from "./cx";

export type Tone = "ok" | "warn" | "danger" | "info" | "neutral";

const tones: Record<Tone, string> = {
  ok: "bg-signal-soft text-signal",
  warn: "bg-warn-soft text-warn",
  danger: "bg-danger-soft text-danger",
  info: "bg-info-soft text-info",
  neutral: "bg-surface-2 text-ink-2",
};
const dots: Record<Tone, string> = {
  ok: "bg-signal",
  warn: "bg-warn",
  danger: "bg-danger",
  info: "bg-info",
  neutral: "bg-muted",
};

export function Badge({ tone = "neutral", children, dot = true }: { tone?: Tone; children: ReactNode; dot?: boolean }) {
  return (
    <span className={cx("inline-flex h-6 items-center gap-1.5 rounded-[var(--radius-sm)] px-2 text-[12.5px] font-medium whitespace-nowrap", tones[tone])}>
      {dot && <span className={cx("size-1.5 rounded-full", dots[tone])} aria-hidden />}
      {children}
    </span>
  );
}
