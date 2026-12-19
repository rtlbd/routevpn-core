/*
 * Pure helpers for resellers (ADR-0046): where a plan's wholesale price
 * comes from, the reseller's margin, the currencies to choose from and the
 * body of the one-step creation.
 *
 * Nothing here stores anything: a new account's password only ever lives
 * in the creating dialog's state.
 */
import type { Schemas } from "@/api/client";
import type { Tone } from "@/ui/Badge";
import { toMinor } from "./format";

export type PriceSource = Schemas["ResellerPlan"]["price_source"];

/**
 * The badge of a price source: the reseller's own price stands out (info),
 * the plan price without a reseller price warns that there is no margin,
 * the price manager's reseller price is neutral.
 */
export function priceSourceTone(source: PriceSource): Tone {
  return source === "custom" ? "info" : source === "retail" ? "warn" : "neutral";
}

/** Translation key of a price source's badge. */
export const priceSourceKey = (source: PriceSource) => `resellerPrice.${source}` as const;

/**
 * What the reseller keeps per sale at the suggested retail price: retail
 * less wholesale. Null when there is no suggested retail price (the
 * reseller sets its own; nothing to compute).
 */
export function margin(p: Pick<Schemas["ResellerPlan"], "wholesale_minor" | "retail_minor">): number | null {
  return p.retail_minor == null ? null : p.retail_minor - p.wholesale_minor;
}

const CURRENCY = /^[A-Z]{3}$/;

/**
 * Currencies to offer: the home currency, those of the plans' prices and
 * default reseller prices, and any already chosen; sorted, without
 * duplicates or malformed codes.
 */
export function currencyOptions(plans: Pick<Schemas["Plan"], "prices" | "reseller_prices">[] | undefined, ...chosen: (string | undefined)[]): string[] {
  const s = new Set<string>(["BDT"]);
  for (const p of plans ?? []) {
    p.prices.forEach((x) => s.add(x.currency));
    p.reseller_prices.forEach((x) => s.add(x.currency));
  }
  for (const c of chosen) if (c) s.add(c);
  return [...s].filter((c) => CURRENCY.test(c)).sort();
}

/** Minimum length of an e-mail search for an existing account. */
export const ACCOUNT_SEARCH_MIN = 2;
/** At most this many accounts are offered at once. */
export const ACCOUNT_SEARCH_LIMIT = 5;

/** The e-mail prefix to search for, or undefined while it is too short. */
export function accountSearchPrefix(text: string): string | undefined {
  const v = text.trim().toLowerCase();
  return v.length >= ACCOUNT_SEARCH_MIN ? v.slice(0, 320) : undefined;
}

/** Whether an account found by the search can be picked (the API decides the rest). */
export function pickable(u: Pick<Schemas["AdminUser"], "status">): boolean {
  return u.status === "active";
}

/** The "New reseller" form, as typed. */
export interface NewResellerForm {
  who: "new" | "existing";
  /** New account. */
  name: string;
  email: string;
  password: string;
  /** Existing account. */
  userId: string;
  /** The shop. */
  shop: string;
  currency: string;
  /** Opening deposit, in major units as typed ("5000"), and its reason. */
  deposit: string;
  reason: string;
}

/** Whether the opening deposit is filled in (an amount above zero). */
export function hasDeposit(f: Pick<NewResellerForm, "deposit" | "currency">): boolean {
  const v = f.deposit.trim();
  if (!v || !CURRENCY.test(f.currency)) return false;
  return toMinor(v, f.currency) > 0;
}

/**
 * POST /api/v1/admin/resellers: either `account` (a new account) or
 * `user_id` (an existing one), never both. The password is sent as typed:
 * spaces are part of it. An empty or zero deposit is left out.
 */
export function createResellerBody(f: NewResellerForm) {
  const who =
    f.who === "new"
      ? { account: { email: f.email.trim(), password: f.password, ...(f.name.trim() ? { name: f.name.trim() } : {}) } }
      : { user_id: f.userId };
  const deposit = hasDeposit(f) ? { deposit: { amount_minor: toMinor(f.deposit.trim(), f.currency), reason: f.reason.trim() } } : {};
  return { ...who, name: f.shop.trim(), currency: f.currency, ...deposit };
}
