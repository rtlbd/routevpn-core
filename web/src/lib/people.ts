/*
 * Pure helpers for creating an account with a password (ADR-0045): the
 * generated password, a reference suggestion for a manual payment, the
 * sign-in details handed to the new user and the request bodies.
 *
 * Nothing here stores anything: the password only ever lives in the
 * creating dialog's state.
 */

/** Letters and digits without the ones read alike (0/O/o, 1/l/I/i). */
const UPPER = "ABCDEFGHJKLMNPQRSTUVWXYZ";
export const PASSWORD_ALPHABET = UPPER + "abcdefghjkmnpqrstuvwxyz" + "23456789";
/** Upper-case letters and digits without 0/O and 1/I, for references. */
export const REFERENCE_ALPHABET = UPPER + "23456789";

type RandomBytes = (n: number) => Uint8Array;
const cryptoBytes: RandomBytes = (n) => crypto.getRandomValues(new Uint8Array(n));

/**
 * `length` characters drawn uniformly from `alphabet` with
 * crypto.getRandomValues (rejection sampling: bytes at or above the largest
 * multiple of the alphabet's size are dropped, so no character is likelier).
 */
export function randomString(length: number, alphabet: string, bytes: RandomBytes = cryptoBytes): string {
  const n = alphabet.length;
  if (n < 2 || n > 256) throw new Error("alphabet must have 2 to 256 characters");
  const limit = 256 - (256 % n);
  let out = "";
  while (out.length < length) {
    for (const b of bytes(Math.max(16, length - out.length))) {
      if (b >= limit) continue;
      out += alphabet[b % n];
      if (out.length === length) break;
    }
  }
  return out;
}

/** A 16-character password without ambiguous characters. */
export const generatePassword = (bytes?: RandomBytes) => randomString(16, PASSWORD_ALPHABET, bytes);

/** A prefilled, editable payment reference such as "BK-8F3K2Q". */
export const suggestReference = (bytes?: RandomBytes) => `BK-${randomString(6, REFERENCE_ALPHABET, bytes)}`;

/** Labels of the sign-in details, in the operator's language. */
export interface SignInLabels {
  title: string;
  email: string;
  password: string;
  signIn: string;
}

/** The text an operator copies and sends to the new user. */
export function signInText(labels: SignInLabels, v: { email: string; password: string; origin: string }): string {
  return [labels.title, `${labels.email}: ${v.email}`, `${labels.password}: ${v.password}`, `${labels.signIn}: ${v.origin.replace(/\/+$/, "")}/login`].join("\n");
}

/** When a term of `days` days started at `now` ends (client-side estimate). */
export function planEndsAt(days: number, now: number = Date.now()): string {
  return new Date(now + days * 86_400_000).toISOString();
}

/** The admin create form, as typed. */
export interface AdminForm {
  email: string;
  name: string;
  password: string;
  planId: string;
  sale: "paid" | "free";
  currency: string;
  reference: string;
  note: string;
  reason: string;
}

const opt = <K extends string>(k: K, v: string) => (v.trim() ? ({ [k]: v.trim() } as Record<K, string>) : {});

/**
 * POST /api/v1/admin/users. A plan goes only with a password (the API
 * refuses it otherwise); the fields of the other kind of sale are left out.
 * The password is sent as typed: spaces are part of it.
 */
export function adminBody(f: AdminForm) {
  const base = { email: f.email.trim(), ...opt("name", f.name), ...(f.password ? { password: f.password } : {}) };
  if (!f.password || !f.planId) return base;
  const plan =
    f.sale === "paid"
      ? { plan_id: f.planId, sale: "paid" as const, currency: f.currency, reference: f.reference.trim(), ...opt("note", f.note) }
      : { plan_id: f.planId, sale: "free" as const, ...opt("reason", f.reason) };
  return { ...base, plan };
}

/** The reseller create form, as typed. */
export interface ResellerForm {
  email: string;
  name: string;
  password: string;
  planId: string;
}

/** POST /api/v1/reseller/customers. */
export function resellerBody(f: ResellerForm) {
  return {
    email: f.email.trim(),
    ...opt("name", f.name),
    ...(f.password ? { password: f.password } : {}),
    ...(f.password && f.planId ? { plan_id: f.planId } : {}),
  };
}
