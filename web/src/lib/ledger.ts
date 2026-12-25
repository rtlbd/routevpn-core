import { dayMonth } from "./format";

/** Rows of one day of a ledger; `day` is "today", "yesterday" or a date. */
export interface LedgerDay<T> {
  /** The local date, as a key. */
  key: string;
  day: "today" | "yesterday" | "date";
  /** "22 December"; with the year when it is not this one. */
  label: string;
  rows: T[];
}

/** Groups ledger rows (newest first) by the reader's local day. */
export function byDay<T extends { created_at: string }>(rows: T[], now = Date.now()): LedgerDay<T>[] {
  const today = new Date(now);
  const yesterday = new Date(today.getFullYear(), today.getMonth(), today.getDate() - 1);
  const out: LedgerDay<T>[] = [];
  for (const r of rows) {
    const key = new Date(r.created_at).toDateString();
    const last = out.at(-1);
    if (last?.key === key) last.rows.push(r);
    else {
      const day = key === today.toDateString() ? "today" : key === yesterday.toDateString() ? "yesterday" : "date";
      out.push({ key, day, label: dayMonth(r.created_at, now), rows: [r] });
    }
  }
  return out;
}
