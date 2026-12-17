import { useEffect, useState } from "react";
import type { Schemas } from "@/api/client";
import { savePdf, saveCsv, type CardSheet, type ExportFormat } from "../export";

export type Mode = "admin" | "reseller";
export type Batch = Schemas["CardBatch"];
export type Card = Schemas["Card"];
export type CardStatus = Card["status"];
export type BatchStatus = Batch["status"];

/** Debounces a search box so typing does not fire a request per key. */
export function useDebounced<T>(value: T, ms = 300): T {
  const [v, setV] = useState(value);
  useEffect(() => {
    const id = setTimeout(() => setV(value), ms);
    return () => clearTimeout(id);
  }, [value, ms]);
  return v;
}

/**
 * Parses the card search box: a full 12-digit number, its last 1-4 digits,
 * a serial as printed ("#42", "#00042"), or a serial and last digits
 * together ("#42 1234"). Null for anything else.
 */
export function parseCardSearch(query: string): { q?: string; serial?: number } | null {
  const s = query.trim();
  if (s === "") return {};
  if (/^\d{12}$/.test(s) || /^\d{1,4}$/.test(s)) return { q: s };
  const m = /^#(\d{1,5})(?:\s+(\d{1,4}))?$/.exec(s);
  if (!m) return null;
  const serial = Number(m[1]);
  if (serial < 1 || serial > 10000) return null;
  return m[2] ? { serial, q: m[2] } : { serial };
}

export async function saveSheet(f: ExportFormat, sheet: CardSheet, id: string) {
  if (f === "pdf") await savePdf(sheet, id);
  else saveCsv(sheet, id);
}
