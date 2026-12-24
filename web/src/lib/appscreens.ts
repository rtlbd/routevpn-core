import type { Schemas } from "@/api/client";
import { clean } from "./appinfo";
import { isPast, localToUtc } from "./backups";

/**
 * The notice and the banners on the mobile app's screens, as the admin page
 * edits them: the login screen has both (ADR-0050), the main (VPN) screen a
 * banner of its own (ADR-0051). The Core checks every value and answers 422
 * per field; this file only shapes the forms and the request body.
 */

export type AppNotice = Schemas["AppNotice"];
export type AppBanner = Schemas["AppBanner"];
type Style = AppBanner["style"];
type Icon = NonNullable<AppBanner["icon"]>;

export const STYLES = ["offer", "news"] as const satisfies readonly Style[];
export const ICONS = ["tag", "moon", "flag"] as const satisfies readonly Icon[];

/** Limits the Core enforces, in Unicode code points. */
export const MAX_NOTICE_CHARS = 60;
export const MAX_BANNER_TITLE_CHARS = 30;
export const MAX_BANNER_TEXT_CHARS = 60;

/** Form state: every value as text, "" when not set; ends in local time. */
export interface NoticeForm {
  textEn: string;
  textBn: string;
  url: string;
  ends: string;
}
export interface BannerForm extends NoticeForm {
  style: Style;
  icon: Icon | "";
  country: string;
  titleEn: string;
  titleBn: string;
}

/** An RFC 3339 time as a `datetime-local` value in the browser's zone, to the second. */
export function utcToLocal(iso: string | null | undefined): string {
  if (!iso) return "";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "";
  const p = (n: number) => String(n).padStart(2, "0");
  const minutes = `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}T${p(d.getHours())}:${p(d.getMinutes())}`;
  return d.getSeconds() ? `${minutes}:${p(d.getSeconds())}` : minutes;
}

/** The form for a stored notice; the empty form for null. */
export function toNoticeForm(n: AppNotice | null): NoticeForm {
  return { textEn: n?.text.en ?? "", textBn: n?.text.bn ?? "", url: n?.url ?? "", ends: utcToLocal(n?.ends_at) };
}

/** The form for a stored banner; the empty form for null. */
export function toBannerForm(b: AppBanner | null): BannerForm {
  return {
    style: b?.style ?? "offer",
    icon: b?.icon ?? "",
    country: b?.country_code ?? "",
    titleEn: b?.title.en ?? "",
    titleBn: b?.title.bn ?? "",
    textEn: b?.text.en ?? "",
    textBn: b?.text.bn ?? "",
    url: b?.url ?? "",
    ends: utcToLocal(b?.ends_at),
  };
}

const any = (...v: (string | null)[]) => v.some((x) => x !== null);

/**
 * The notice the form describes; null when text, link and end are all
 * empty. One with only a link or an end is sent, so that the Core names the
 * missing text instead of the page dropping it.
 */
export function toNotice(f: NoticeForm): AppNotice | null {
  const n = { text: { en: clean(f.textEn), bn: clean(f.textBn) }, url: clean(f.url), ends_at: localToUtc(f.ends) };
  return any(n.text.en, n.text.bn, n.url, n.ends_at) ? n : null;
}

/** The banner the form describes; null as for a notice (a colour or picture alone is no banner). */
export function toBanner(f: BannerForm): AppBanner | null {
  const b = {
    style: f.style,
    icon: f.icon || null,
    country_code: f.icon === "flag" ? (clean(f.country)?.toUpperCase() ?? null) : null,
    title: { en: clean(f.titleEn), bn: clean(f.titleBn) },
    text: { en: clean(f.textEn), bn: clean(f.textBn) },
    url: clean(f.url),
    ends_at: localToUtc(f.ends),
  };
  return any(b.title.en, b.title.bn, b.text.en, b.text.bn, b.url, b.ends_at) ? b : null;
}

/** Whether the app shows it now: it exists and has not ended. */
export function isShown(x: { ends_at: string | null } | null): boolean {
  return x !== null && (x.ends_at === null || !isPast(x.ends_at));
}

/** A text as the app picks it: its own language, else the other one. */
export function inLang(text: { en: string | null; bn: string | null }, lang: "en" | "bn"): string | null {
  return text[lang] ?? text[lang === "en" ? "bn" : "en"];
}
