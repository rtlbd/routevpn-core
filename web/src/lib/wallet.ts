import { ApiError, randomUUID, type Schemas } from "@/api/client";

/** The wallet's only currency (ADR-0054). */
export const WALLET_CURRENCY = "BDT";

export type TopupMethod = Schemas["WalletTopupMethod"];
export const TOPUP_METHODS = ["bkash", "nagad", "bank", "cash"] as const satisfies readonly TopupMethod[];
export const QUICK_TAKA = [100, 300, 500, 1000] as const;

const BANGLA_ZERO = 0x09e6;
/** Bangla digits to 0-9: a phone's Bangla keyboard types them. */
export function latinDigits(s: string): string {
  return s.replace(/[\u09e6-\u09ef]/g, (c) => String(c.charCodeAt(0) - BANGLA_ZERO));
}

/** Whole taka as typed: digits only. */
export function takaInput(s: string): string {
  return latinDigits(s).replace(/\D/g, "").replace(/^0+(?=\d)/, "").slice(0, 7);
}

/** Taka with at most two decimals as typed, for corrections. */
export function takaDecimalInput(s: string): string {
  const [whole = "", ...rest] = latinDigits(s).replace(/[^\d.]/g, "").split(".");
  return whole.slice(0, 9) + (rest.length ? `.${rest.join("").slice(0, 2)}` : "");
}

/** A transaction ID as the API stores it: upper case, no spaces. */
export function trxId(s: string): string {
  return latinDigits(s).replace(/\s/g, "").toUpperCase();
}
export const validTrxId = (s: string) => /^[A-Z0-9]{6,40}$/.test(trxId(s));

/** A mobile number as the API stores it ("01712345678"), from any usual way to write it. */
export function mobileNumber(s: string): string {
  return latinDigits(s).replace(/[\s()-]/g, "").replace(/^\+?88(?=01)/, "");
}
export const validMobile = (s: string) => /^01[3-9]\d{8}$/.test(mobileNumber(s));
/** "01712-345678". */
export const showMobile = (s: string) => s.replace(/^(\d{5})(\d{6})$/, "$1-$2");

/** What to add so that `price` can be paid: whole taka, within the limits of one top-up. */
export function topupFor(missing: number, limits: { min_minor: number; max_minor: number }): number {
  return Math.min(Math.max(Math.ceil(missing / 100) * 100, limits.min_minor), limits.max_minor);
}

/**
 * The price a customer pays for a plan from the wallet: their own BDT price,
 * else the plan's. Null when the plan has no BDT price. `list` is the plan's
 * price when an own one replaces it.
 */
export function planPrice(plan: Pick<Schemas["CataloguePlan"], "id" | "prices">, own: Pick<Schemas["CustomerPrice"], "plan_id" | "currency" | "amount_minor">[]): { minor: number; list?: number } | null {
  const list = plan.prices.find((p) => p.currency === WALLET_CURRENCY)?.amount_minor;
  const mine = own.find((p) => p.plan_id === plan.id && p.currency === WALLET_CURRENCY)?.amount_minor;
  if (mine !== undefined) return list !== undefined && list !== mine ? { minor: mine, list } : { minor: mine };
  return list === undefined ? null : { minor: list };
}

const REJECTED_SHOWN_MS = 7 * 86_400_000;
/** The latest rejected top-up, while it is news to the customer. */
export function recentRejected<T extends Pick<Schemas["WalletTopup"], "decided_at">>(t: T | undefined, now = Date.now()): T | undefined {
  return t?.decided_at && now - Date.parse(t.decided_at) < REJECTED_SHOWN_MS ? t : undefined;
}

/** No answer, or a failure of the server: the request may have been carried out. */
export const unknownOutcome = (err: unknown) => !(err instanceof ApiError) || err.status === 0 || err.status >= 500;

/**
 * The Idempotency-Key of one form. A retry of the same request keeps its key
 * while the outcome is unknown (network, 5xx, or a conflict, which may mean
 * that the first try still runs), so nothing is charged twice. A definite
 * refusal is stored with its key (ADR-0015): the next try needs a new one.
 */
export class RequestKey {
  private current: { json: string; key: string } | null = null;
  /** The request is on its way. */
  private running = false;
  /** An earlier try may have been carried out. */
  private unknown = false;

  header(body: unknown): { "Idempotency-Key": string } {
    const json = JSON.stringify(body);
    if (this.current?.json !== json) {
      this.current = { json, key: randomUUID() };
      this.unknown = false;
    } else if (this.running) this.unknown = true;
    this.running = true;
    return { "Idempotency-Key": this.current.key };
  }
  failed(err: unknown) {
    this.running = false;
    if (unknownOutcome(err)) this.unknown = true;
    else if (!(err instanceof ApiError && err.code === "conflict")) this.done();
  }
  /** The last request may have been carried out: a retry must be the same request. */
  get unsure(): boolean {
    return !!this.current && (this.unknown || this.running);
  }
  done() {
    this.current = null;
    this.running = false;
    this.unknown = false;
  }
  /** The form closed. Until the outcome is known, the same request keeps its key. */
  closed() {
    if (!this.unsure) this.done();
  }
}
