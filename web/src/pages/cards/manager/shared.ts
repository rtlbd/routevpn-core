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

export async function saveSheet(f: ExportFormat, sheet: CardSheet, id: string) {
  if (f === "pdf") await savePdf(sheet, id);
  else saveCsv(sheet, id);
}
