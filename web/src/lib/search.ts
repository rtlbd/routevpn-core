import { useEffect, useRef, useState } from "react";
import type { Schemas } from "@/api/client";
import { TEXT_PAGES, type TextPageName } from "@/lib/textpages";

/*
 * URL search parameters for list filters.
 *
 * The validators are deliberately forgiving: an unknown or malformed value
 * falls back to the default instead of throwing, so a hand-edited or stale
 * link always opens the page. Defaults come back as `undefined`, which the
 * router leaves out of the URL.
 */

/** Delay before a text filter is written to the URL. */
export const TEXT_DEBOUNCE_MS = 300;

/** A free-text value: trimmed and capped at `max` characters; empty → undefined. */
export function textParam(raw: unknown, max: number): string | undefined {
  // The router JSON-parses values, so "?q=123" arrives as a number.
  const s = typeof raw === "string" ? raw : typeof raw === "number" && Number.isFinite(raw) ? String(raw) : typeof raw === "boolean" ? String(raw) : undefined;
  const v = s?.trim().slice(0, max).trim();
  return v ? v : undefined;
}

/** One of `allowed`, or undefined. */
export function enumParam<T extends string>(raw: unknown, allowed: readonly T[]): T | undefined {
  return typeof raw === "string" && (allowed as readonly string[]).includes(raw) ? (raw as T) : undefined;
}

/** An on/off switch: true when set, undefined (left out of the URL) otherwise. */
export function flagParam(raw: unknown): true | undefined {
  // The router JSON-parses values, so "?x=true" arrives as a boolean.
  return raw === true || raw === "true" ? true : undefined;
}

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

export function isUuid(s: string): boolean {
  return UUID.test(s);
}

/** A UUID (lower-cased), or undefined. */
export function uuidParam(raw: unknown): string | undefined {
  return typeof raw === "string" && isUuid(raw.trim()) ? raw.trim().toLowerCase() : undefined;
}

/** `value`, or undefined when it equals the default (keeps URLs clean). */
export function omitDefault<T>(value: T | undefined, def: T): T | undefined {
  return value === def ? undefined : value;
}

type Raw = Record<string, unknown>;

// Admin users.
export const USER_STATUSES = ["active", "pending_verification", "suspended", "deleted"] as const satisfies readonly Schemas["UserStatus"][];
export const EMAIL_PREFIX_MAX = 320;
export type UsersSearch = { q?: string; status?: (typeof USER_STATUSES)[number] };
export function validateUsersSearch(raw: Raw): UsersSearch {
  return { q: textParam(raw.q, EMAIL_PREFIX_MAX), status: enumParam(raw.status, USER_STATUSES) };
}

// Admin nodes.
export const NODE_HEALTH = ["healthy", "unhealthy", "unknown"] as const satisfies readonly Schemas["NodeHealth"][];
export const NODE_STATES = ["enabled", "disabled", "maintenance", "draining"] as const satisfies readonly Schemas["NodeAdminState"][];
export type NodesSearch = { health?: (typeof NODE_HEALTH)[number]; state?: (typeof NODE_STATES)[number]; gone?: true };
export function validateNodesSearch(raw: Raw): NodesSearch {
  return { health: enumParam(raw.health, NODE_HEALTH), state: enumParam(raw.state, NODE_STATES), gone: flagParam(raw.gone) };
}

// Admin peers. The user field is free text until it holds a whole UUID.
export const PEER_STATUSES = ["live", "all"] as const;
export const PEER_STATUS_DEFAULT = "live";
export const PEER_USER_MAX = 64;
// Scope: connection (session) peers or fleet installations (ADR-0048);
// both when unset.
export const PEER_SCOPES = ["session", "fleet"] as const satisfies readonly Schemas["AdminPeer"]["scope"][];
export type PeersSearch = { status?: (typeof PEER_STATUSES)[number]; node?: string; user?: string; scope?: (typeof PEER_SCOPES)[number] };
export function validatePeersSearch(raw: Raw): PeersSearch {
  return {
    status: omitDefault(enumParam(raw.status, PEER_STATUSES), PEER_STATUS_DEFAULT),
    node: uuidParam(raw.node),
    user: textParam(raw.user, PEER_USER_MAX),
    scope: enumParam(raw.scope, PEER_SCOPES),
  };
}

// Fleet VPN sessions: open ones by default. Same user field as peers.
export const SESSION_STATUSES = ["open", "all"] as const;
export const SESSION_STATUS_DEFAULT = "open";
export type SessionsSearch = { status?: (typeof SESSION_STATUSES)[number]; node?: string; user?: string };
export function validateSessionsSearch(raw: Raw): SessionsSearch {
  return {
    status: omitDefault(enumParam(raw.status, SESSION_STATUSES), SESSION_STATUS_DEFAULT),
    node: uuidParam(raw.node),
    user: textParam(raw.user, PEER_USER_MAX),
  };
}

// Admin subscriptions: the page opens on active ones; "any" lifts the filter.
export const SUB_STATUSES = ["active", "suspended", "expired", "cancelled"] as const satisfies readonly Schemas["SubscriptionStatus"][];
export const SUB_STATUS_DEFAULT = "active";
export type SubscriptionsSearch = { status?: (typeof SUB_STATUSES)[number] | "any" };
export function validateSubscriptionsSearch(raw: Raw): SubscriptionsSearch {
  return { status: omitDefault(enumParam(raw.status, [...SUB_STATUSES, "any"] as const), SUB_STATUS_DEFAULT) };
}

// Admin payments: top-ups first, then payments and invoices. The top-ups open
// on the pending ones; "any" lifts the filter. A payment status without a tab
// (links made before top-ups existed) means the payments.
export const PAYMENT_STATUSES = ["review", "pending", "succeeded", "failed", "refunded", "returned"] as const satisfies readonly Schemas["PaymentStatus"][];
export const TOPUP_STATUSES = ["pending", "approved", "rejected", "cancelled"] as const satisfies readonly Schemas["WalletTopupStatus"][];
export const TOPUP_STATUS_DEFAULT = "pending";
export const PAYMENT_TABS = ["topups", "payments", "invoices"] as const;
export type PaymentsTab = (typeof PAYMENT_TABS)[number];
export type PaymentsSearch = { status?: (typeof PAYMENT_STATUSES)[number] | (typeof TOPUP_STATUSES)[number] | "any"; tab?: PaymentsTab };
export function validatePaymentsSearch(raw: Raw): PaymentsSearch {
  const payment = enumParam(raw.status, PAYMENT_STATUSES);
  const tab = enumParam(raw.tab, PAYMENT_TABS) ?? (payment ? "payments" : "topups");
  if (tab !== "topups") return { status: payment, tab };
  return { status: omitDefault(enumParam(raw.status, [...TOPUP_STATUSES, "any"] as const), TOPUP_STATUS_DEFAULT), tab: undefined };
}

// Admin app info: one tab per part of the record, named as the API names it,
// and `pages` with the text page that is open in it.
export const APP_INFO_TABS = ["links", "about", "pages", "login", "home"] as const;
export type AppInfoTab = (typeof APP_INFO_TABS)[number];
export type AppInfoSearch = { tab?: AppInfoTab; page?: TextPageName };
export function validateAppInfoSearch(raw: Raw): AppInfoSearch {
  const tab = omitDefault(enumParam(raw.tab, APP_INFO_TABS), "links");
  return { tab, page: tab === "pages" ? omitDefault(enumParam(raw.page, TEXT_PAGES), "faq") : undefined };
}

// The reseller's API page (ADR-0052): the tab and the guide's page.
export const RESELLER_API_TABS = ["keys", "docs"] as const;
export const API_DOC_PAGES = ["start", "safe", "limits", "make", "again", "batch", "customer", "sell", "balance", "plans", "ledger", "errors"] as const;
export type ApiDocPage = (typeof API_DOC_PAGES)[number];
export type ResellerApiSearch = { tab?: (typeof RESELLER_API_TABS)[number]; page?: ApiDocPage };
export function validateResellerApiSearch(raw: Raw): ResellerApiSearch {
  const tab = omitDefault(enumParam(raw.tab, RESELLER_API_TABS), "keys");
  return { tab, page: tab === "docs" ? omitDefault(enumParam(raw.page, API_DOC_PAGES), "start") : undefined };
}

// Admin resellers (ADR-0046). Limits and values follow the API: q ≤ 100,
// currency an ISO 4217 code, sort by name unless asked otherwise.
export const RESELLER_STATUSES = ["active", "suspended"] as const satisfies readonly Schemas["Reseller"]["status"][];
export const RESELLER_SORTS = ["name", "balance", "newest"] as const;
export const RESELLER_SORT_DEFAULT = "name";
export const RESELLER_Q_MAX = 100;
export type ResellersSearch = {
  q?: string;
  status?: (typeof RESELLER_STATUSES)[number];
  balance?: "zero";
  currency?: string;
  sort?: (typeof RESELLER_SORTS)[number];
};
/** A currency code, upper-cased, or undefined. */
export function currencyParam(raw: unknown): string | undefined {
  const v = typeof raw === "string" ? raw.trim().toUpperCase() : "";
  return /^[A-Z]{3}$/.test(v) ? v : undefined;
}
export function validateResellersSearch(raw: Raw): ResellersSearch {
  return {
    q: textParam(raw.q, RESELLER_Q_MAX),
    status: enumParam(raw.status, RESELLER_STATUSES),
    balance: enumParam(raw.balance, ["zero"] as const),
    currency: currencyParam(raw.currency),
    sort: omitDefault(enumParam(raw.sort, RESELLER_SORTS), RESELLER_SORT_DEFAULT),
  };
}

/** The query of GET /admin/resellers for the page's filters (without paging). */
export function resellersQuery(s: ResellersSearch) {
  return {
    ...(s.q ? { q: s.q } : {}),
    ...(s.status ? { status: s.status } : {}),
    ...(s.balance ? { balance: s.balance } : {}),
    ...(s.currency ? { currency: s.currency } : {}),
    ...(s.sort ? { sort: s.sort } : {}),
  };
}

/** The four counts above the list, each of them a filter. */
export const RESELLER_PRESETS = ["total", "active", "suspended", "zero"] as const;
export type ResellerPreset = (typeof RESELLER_PRESETS)[number];

/**
 * The filters a count stands for. A count is over every reseller, so the
 * list it opens has no search or currency either: it then shows exactly
 * the resellers counted. The sort is kept.
 */
export function presetSearch(p: ResellerPreset, s: ResellersSearch): ResellersSearch {
  const base: ResellersSearch = { sort: s.sort };
  if (p === "active" || p === "suspended") return { ...base, status: p };
  if (p === "zero") return { ...base, balance: "zero" };
  return base;
}

/** The count the list currently shows exactly, if any. */
export function activePreset(s: ResellersSearch): ResellerPreset | undefined {
  if (s.q || s.currency) return undefined;
  if (!s.status && !s.balance) return "total";
  if (s.status && !s.balance) return s.status;
  if (!s.status && s.balance === "zero") return "zero";
  return undefined;
}

/** Any filter set (the sort is not a filter). */
export function hasResellerFilters(s: ResellersSearch): boolean {
  return !!(s.q || s.status || s.balance || s.currency);
}

// A reseller's customers: which list, and part of the e-mail address.
export const CUSTOMER_TERMS = ["any", "ending", "none"] as const;
export type CustomerTerm = (typeof CUSTOMER_TERMS)[number];
export const CUSTOMER_Q_MAX = 100;
export type CustomersSearch = { term?: CustomerTerm; q?: string };
export function validateCustomersSearch(raw: Raw): CustomersSearch {
  return { term: omitDefault(enumParam(raw.term, CUSTOMER_TERMS), "any"), q: textParam(raw.q, CUSTOMER_Q_MAX) };
}

/** The query of the customers' listing (without paging): always one of the counted lists. */
export function customersQuery(s: CustomersSearch) {
  return { term: s.term ?? "any", ...(s.q ? { q: s.q } : {}) };
}

// Audit log. Limits follow the API (action ≤ 100, target_id ≤ 200).
export const AUDIT_ACTION_MAX = 100;
export const AUDIT_TARGET_MAX = 200;
export type AuditSearch = { action?: string; target?: string };
export function validateAuditSearch(raw: Raw): AuditSearch {
  return { action: textParam(raw.action, AUDIT_ACTION_MAX), target: textParam(raw.target, AUDIT_TARGET_MAX) };
}

/**
 * Local state for a text filter that lives in the URL. The input updates on
 * every keystroke; `commit` receives the trimmed, capped value once typing
 * pauses for `delay` ms. A change of `value` from outside (back/forward, a
 * link) replaces the local text and drops a pending commit.
 */
export function useDebouncedParam(value: string, commit: (v: string) => void, max: number, delay = TEXT_DEBOUNCE_MS): [string, (v: string) => void] {
  const [text, setText] = useState(value);
  const seen = useRef(value);
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  const latest = useRef(commit);
  useEffect(() => {
    latest.current = commit;
  }, [commit]);
  useEffect(() => {
    if (value !== seen.current) {
      seen.current = value;
      clearTimeout(timer.current);
      setText(value);
    }
  }, [value]);
  useEffect(() => () => clearTimeout(timer.current), []);
  const change = (v: string) => {
    setText(v);
    clearTimeout(timer.current);
    timer.current = setTimeout(() => {
      const next = textParam(v, max) ?? "";
      seen.current = next;
      latest.current(next);
    }, delay);
  };
  return [text, change];
}
