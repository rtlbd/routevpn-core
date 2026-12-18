import { useEffect, useState } from "react";
import type { Schemas } from "@/api/client";
import { savePdf, saveCsv, type CardSheet, type ExportFormat } from "../export";

export type Mode = "admin" | "reseller";
export type Batch = Schemas["CardBatch"];
export type Card = Schemas["Card"];
export type CardStatus = Card["status"];
export type BatchStatus = Batch["status"];
export type CardOwner = Schemas["CardAccount"];

/**
 * The owner line's text: the account's address (partly hidden for a
 * reseller when the owner is not one of their customers), or a translated
 * name for an account without one. Empty when there is nothing to show.
 */
export function ownerLabel(owner: CardOwner, t: (key: "cards.ownerCard" | "cards.ownerDeleted") => string): string {
  switch (owner.kind) {
    case "card":
      return t("cards.ownerCard");
    case "deleted":
      return t("cards.ownerDeleted");
    default:
      return owner.email ?? "";
  }
}

/**
 * Where the owner line links to: the account page of the caller's area,
 * only when the API gave the account's id (staff with users:read; a
 * reseller for their own customer). Null otherwise.
 */
export function ownerRoute(mode: Mode, owner: CardOwner): { to: "/admin/users/$userId" | "/reseller/customers/$userId"; userId: string } | null {
  if (!owner.id) return null;
  return { to: mode === "admin" ? "/admin/users/$userId" : "/reseller/customers/$userId", userId: owner.id };
}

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
