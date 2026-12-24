import i18n from "@/i18n";

const locale = () => (i18n.language === "bn" ? "bn-BD" : "en-GB");

/** Formats an amount in the currency's minor unit. */
export function money(minor: number, currency: string): string {
  const fmt = new Intl.NumberFormat(locale(), { style: "currency", currency, currencyDisplay: "narrowSymbol" });
  const digits = fmt.resolvedOptions().maximumFractionDigits ?? 2;
  return fmt.format(minor / 10 ** digits);
}

/** As `money`, without the decimals of a whole amount: "৫৫০৳", "৳550". */
export function moneyShort(minor: number, currency: string): string {
  const fmt = (o?: Intl.NumberFormatOptions) => new Intl.NumberFormat(locale(), { style: "currency", currency, currencyDisplay: "narrowSymbol", ...o });
  const unit = 10 ** (fmt().resolvedOptions().maximumFractionDigits ?? 2);
  return minor % unit === 0 ? fmt({ maximumFractionDigits: 0 }).format(minor / unit) : money(minor, currency);
}

/** Major-unit string ("12.50") to minor units, for forms. */
export function toMinor(major: string, currency: string): number {
  const digits = new Intl.NumberFormat("en", { style: "currency", currency }).resolvedOptions().maximumFractionDigits ?? 2;
  return Math.round(Number(major) * 10 ** digits);
}

/** Minor units to a major-unit string without grouping ("2000", "12.5"), for forms. */
export function toMajor(minor: number, currency: string): string {
  const digits = new Intl.NumberFormat("en", { style: "currency", currency }).resolvedOptions().maximumFractionDigits ?? 2;
  return String(minor / 10 ** digits);
}

export function num(n: number): string {
  return new Intl.NumberFormat(locale()).format(n);
}

/** A load average or similar: two decimals in the reader's digits. */
export function decimal2(n: number): string {
  return new Intl.NumberFormat(locale(), { minimumFractionDigits: 2, maximumFractionDigits: 2 }).format(n);
}

const UNITS = ["B", "KB", "MB", "GB", "TB", "PB"];
/** Binary units, one decimal from MB up. */
export function bytes(n: number | null | undefined): string {
  if (n == null) return "—";
  let v = n;
  let u = 0;
  while (v >= 1024 && u < UNITS.length - 1) {
    v /= 1024;
    u++;
  }
  const d = u >= 2 && v < 100 ? 1 : 0;
  return `${new Intl.NumberFormat(locale(), { maximumFractionDigits: d, minimumFractionDigits: d }).format(v)} ${UNITS[u]}`;
}

export function date(iso: string | null | undefined): string {
  if (!iso) return "—";
  return new Intl.DateTimeFormat(locale(), { day: "numeric", month: "short", year: "numeric" }).format(new Date(iso));
}

/** "22 December"; with the year when it is not this one. */
export function dayMonth(iso: string, now = Date.now()): string {
  const d = new Date(iso);
  return new Intl.DateTimeFormat(locale(), { day: "numeric", month: "long", ...(d.getFullYear() === new Date(now).getFullYear() ? {} : { year: "numeric" }) }).format(d);
}

export function dateTime(iso: string | null | undefined): string {
  if (!iso) return "—";
  return new Intl.DateTimeFormat(locale(), {
    day: "numeric", month: "short", year: "numeric", hour: "2-digit", minute: "2-digit",
  }).format(new Date(iso));
}

/** "in 3 days", "5 minutes ago". */
export function relative(iso: string | null | undefined, now = Date.now()): string {
  if (!iso) return "—";
  const diff = (Date.parse(iso) - now) / 1000;
  const rtf = new Intl.RelativeTimeFormat(locale(), { numeric: "auto" });
  const abs = Math.abs(diff);
  if (abs < 60) return rtf.format(Math.round(diff), "second");
  if (abs < 3600) return rtf.format(Math.round(diff / 60), "minute");
  if (abs < 86400) return rtf.format(Math.round(diff / 3600), "hour");
  if (abs < 86400 * 45) return rtf.format(Math.round(diff / 86400), "day");
  return rtf.format(Math.round(diff / (86400 * 30)), "month");
}

export function daysUntil(iso: string, now = Date.now()): number {
  return Math.max(0, Math.ceil((Date.parse(iso) - now) / 86_400_000));
}

/** First 8 characters of a UUID, for display next to a copy button. */
export const shortId = (id: string) => id.slice(0, 8);

/** A country's name from its ISO 3166 code, in the page's language (Bangla or English). */
export function regionName(country: string): string {
  try {
    return new Intl.DisplayNames([document.documentElement.lang === "bn" ? "bn" : "en"], { type: "region" }).of(country.toUpperCase()) ?? country;
  } catch {
    return country;
  }
}

/** "Dhaka, Bangladesh" / "Dhaka, বাংলাদেশ"; null when neither is known. City stays as Cloudflare reports it. */
export function place(country?: string | null, city?: string | null): string | null {
  const c = country ? regionName(country) : null;
  return city && c ? `${city}, ${c}` : city || c || null;
}
