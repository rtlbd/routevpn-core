import createClient, { type Middleware } from "openapi-fetch";
import type { components, paths } from "./schema";

export type Schemas = components["schemas"];
export type ErrorCode = Schemas["ErrorCode"];

/** An error answered by the API (its JSON error envelope), or a network failure. */
export class ApiError extends Error {
  readonly status: number;
  readonly code: ErrorCode | "network_error";
  readonly details: Schemas["FieldError"][];
  readonly requestId?: string;
  readonly retryAfter?: number;

  constructor(status: number, body: unknown, retryAfter?: string | null) {
    const e = (body as Schemas["Error"] | undefined)?.error;
    super(e?.message ?? (status === 0 ? "network error" : `HTTP ${status}`));
    this.status = status;
    this.code = e?.code ?? (status === 0 ? "network_error" : "internal_error");
    this.details = e?.details ?? [];
    this.requestId = e?.request_id;
    const ra = retryAfter ? Number(retryAfter) : NaN;
    this.retryAfter = Number.isFinite(ra) ? ra : undefined;
  }
}

// ---------------------------------------------------------------------------
// Access token: memory only (ADR-0029). The refresh token never reaches
// JavaScript: it lives in an HttpOnly cookie scoped to /api/v1/auth.

let accessToken: string | null = null;
let accessExpiresAt = 0;
const listeners = new Set<() => void>();

// A hint (not a secret) that a refresh cookie probably exists, so that a
// first visit does not send a refresh request that can only fail.
const HINT = "routevpn.signedIn";

export const session = {
  set(token: string, expiresAt: string) {
    accessToken = token;
    accessExpiresAt = Date.parse(expiresAt);
    localStorage.setItem(HINT, "1");
  },
  clear() {
    accessToken = null;
    accessExpiresAt = 0;
    localStorage.removeItem(HINT);
  },
  mayResume: () => localStorage.getItem(HINT) === "1",
  has: () => accessToken !== null,
  /** Called when the session ends without the user asking (refresh failed). */
  onExpired(fn: () => void) {
    listeners.add(fn);
    return () => listeners.delete(fn);
  },
};

const TRANSPORT = { "X-Token-Transport": "cookie" } as const;
let inflight: Promise<boolean> | null = null;

async function doRefresh(): Promise<boolean> {
  try {
    const res = await fetch("/api/v1/auth/refresh", {
      method: "POST",
      headers: { "Content-Type": "application/json", ...TRANSPORT },
      body: "{}",
      credentials: "same-origin",
    });
    // The API is away (a restore stops it, ADR-0042; a deploy restarts it):
    // like a network failure, not a refused refresh.
    if (res.status >= 500) return accessToken !== null;
    if (!res.ok) {
      session.clear();
      return false;
    }
    const body = (await res.json()) as { data: Schemas["TokenPair"] };
    session.set(body.data.access_token, body.data.access_token_expires_at);
    return true;
  } catch {
    // Network failure: keep whatever we had; the next call retries.
    return accessToken !== null;
  }
}

/**
 * Rotates the refresh cookie and fetches a new access token. One refresh at
 * a time per tab, and across tabs when the Web Locks API exists: tabs share
 * the cookie, and a rotated-out token presented later than the API's grace
 * period would revoke the whole session.
 */
export function refreshAccess(): Promise<boolean> {
  if (!inflight) {
    const run = () => doRefresh();
    const locked: Promise<boolean> =
      typeof navigator !== "undefined" && navigator.locks
        ? navigator.locks.request("routevpn-refresh", run).then((ok) => ok)
        : run();
    inflight = locked.finally(() => {
      inflight = null;
    });
  }
  return inflight;
}

const isAuthPath = (url: string) => new URL(url, location.origin).pathname.startsWith("/api/v1/auth/");

/**
 * Whether a 401 means the access token is no longer good. A wrong password or
 * authenticator code in a step-up (2FA settings, a restore) is a 401 too, with
 * its own code: refreshing and sending it again would only repeat the
 * failure (and count against the attempts).
 */
async function sessionExpired(response: Response): Promise<boolean> {
  try {
    const body: unknown = await response.clone().json();
    const err = typeof body === "object" && body !== null ? (body as { error?: { code?: unknown } }).error : undefined;
    return err?.code === undefined || err.code === "unauthenticated";
  } catch {
    return true;
  }
}
const retries = new WeakMap<Request, Request>();

const auth: Middleware = {
  async onRequest({ request }) {
    if (isAuthPath(request.url)) {
      request.headers.set("X-Token-Transport", "cookie");
      // logout needs the bearer token; the other auth calls ignore it.
    } else if (accessToken && accessExpiresAt - Date.now() < 30_000) {
      await refreshAccess();
    }
    if (accessToken) request.headers.set("Authorization", `Bearer ${accessToken}`);
    if (!isAuthPath(request.url)) retries.set(request, request.clone());
    return request;
  },
  async onResponse({ request, response }) {
    if (response.status !== 401 || isAuthPath(request.url) || !(await sessionExpired(response))) return response;
    const retry = retries.get(request);
    if (!retry || !(await refreshAccess())) {
      if (!accessToken) listeners.forEach((fn) => fn());
      return response;
    }
    retry.headers.set("Authorization", `Bearer ${accessToken}`);
    return fetch(retry);
  },
};

export const api = createClient<paths>({ baseUrl: "", credentials: "same-origin" });
api.use(auth);

type Result<T> = { data?: T; error?: unknown; response: Response };

/** Returns `data` of a successful call or throws an ApiError. */
export async function unwrap<T>(p: Promise<Result<T>>): Promise<T> {
  let r: Result<T>;
  try {
    r = await p;
  } catch {
    throw new ApiError(0, undefined);
  }
  if (r.error !== undefined || !r.response.ok) {
    throw new ApiError(r.response.status, r.error, r.response.headers.get("Retry-After"));
  }
  return r.data as T;
}

/**
 * A random (version 4) UUID. crypto.randomUUID exists only in a secure
 * context (HTTPS or localhost): a dashboard opened over plain HTTP by
 * another name would fail every POST before sending it. getRandomValues
 * exists everywhere.
 */
export function randomUUID(): string {
  if (typeof crypto.randomUUID === "function") return crypto.randomUUID();
  const b = crypto.getRandomValues(new Uint8Array(16));
  b[6] = ((b[6] ?? 0) & 0x0f) | 0x40;
  b[8] = ((b[8] ?? 0) & 0x3f) | 0x80;
  const h = Array.from(b, (x) => x.toString(16).padStart(2, "0")).join("");
  return `${h.slice(0, 8)}-${h.slice(8, 12)}-${h.slice(12, 16)}-${h.slice(16, 20)}-${h.slice(20)}`;
}

/** Fresh Idempotency-Key header for a retry-safe POST. */
export const idem = () => ({ "Idempotency-Key": randomUUID() });
