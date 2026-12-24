import type { Schemas } from "@/api/client";
import { toMinor } from "./format";

export type APIKey = Schemas["ResellerAPIKey"];

/** The "New key" form, as typed. */
export interface NewKeyForm {
  name: string;
  cards: boolean;
  customers: boolean;
  /** The 24-hour limit in major units ("2000"). */
  limit: string;
  /** Addresses separated by commas, spaces or new lines. */
  ips: string;
  password: string;
  code: string;
}

/**
 * POST /api/v1/reseller/api-keys. A key that only reads has no limit (the
 * API refuses one). The password is sent as typed: spaces are part of it.
 */
export function newKeyBody(f: NewKeyForm, currency: string): Schemas["NewResellerAPIKey"] {
  const scopes: Schemas["ResellerAPIKeyScopes"] = [];
  if (f.cards) scopes.push("cards");
  if (f.customers) scopes.push("customers");
  const ips = f.ips.split(/[\s,]+/).filter(Boolean);
  return {
    name: f.name.trim(),
    password: f.password,
    ...(scopes.length ? { scopes, daily_limit_minor: toMinor(f.limit, currency) } : {}),
    ...(ips.length ? { allowed_ips: ips } : {}),
    ...(f.code.trim() ? { code: f.code.trim() } : {}),
  };
}

/** 203.0.113.24/32 as 203.0.113.24; a network stays a network. */
export const plainIP = (cidr: string) => cidr.replace(cidr.includes(":") ? /\/128$/ : /\/32$/, "");

/** How much of a limit is used, 0 to 100. */
export const usedPercent = (spent: number, limit: number) => (limit > 0 ? Math.min(100, (100 * spent) / limit) : 0);
