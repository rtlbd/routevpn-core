import { useEffect, useRef, useState } from "react";
import type { Schemas } from "@/api/client";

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
export type PeersSearch = { status?: (typeof PEER_STATUSES)[number]; node?: string; user?: string };
export function validatePeersSearch(raw: Raw): PeersSearch {
  return {
    status: omitDefault(enumParam(raw.status, PEER_STATUSES), PEER_STATUS_DEFAULT),
    node: uuidParam(raw.node),
    user: textParam(raw.user, PEER_USER_MAX),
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

// Admin payments and invoices.
export const PAYMENT_STATUSES = ["review", "pending", "succeeded", "failed", "refunded", "returned"] as const satisfies readonly Schemas["PaymentStatus"][];
export const PAYMENT_TABS = ["payments", "invoices"] as const;
export type PaymentsSearch = { status?: (typeof PAYMENT_STATUSES)[number]; tab?: (typeof PAYMENT_TABS)[number] };
export function validatePaymentsSearch(raw: Raw): PaymentsSearch {
  return { status: enumParam(raw.status, PAYMENT_STATUSES), tab: omitDefault(enumParam(raw.tab, PAYMENT_TABS), "payments") };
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
