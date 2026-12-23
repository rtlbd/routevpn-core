import type { Schemas } from "@/api/client";
import { clean, type AppInfo } from "./appinfo";
import { localToUtc } from "./backups";

/**
 * The notice and the banner on the mobile app's login screen (ADR-0050),
 * as the admin page edits them. The Core checks every value
 * (internal/appinfo/login.go) and answers 422 per field; this file only
 * shapes the form and the request body.
 */

export type AppLogin = Schemas["AppLogin"];
type LoginInput = Schemas["AppLoginInput"];
type Style = Schemas["AppBanner"]["style"];
type Icon = NonNullable<Schemas["AppBanner"]["icon"]>;

export const STYLES = ["offer", "news"] as const satisfies readonly Style[];
export const ICONS = ["tag", "moon", "flag"] as const satisfies readonly Icon[];

/** Limits the Core enforces, in Unicode code points. */
export const MAX_NOTICE_CHARS = 60;
export const MAX_BANNER_TITLE_CHARS = 30;
export const MAX_BANNER_TEXT_CHARS = 60;

/** Form state: every value as text, "" when not set; ends in local time. */
export interface AppLoginForm {
  noticeEn: string;
  noticeBn: string;
  noticeUrl: string;
  noticeEnds: string;
  style: Style;
  icon: Icon | "";
  country: string;
  titleEn: string;
  titleBn: string;
  textEn: string;
  textBn: string;
  bannerUrl: string;
  bannerEnds: string;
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

export function toLoginForm({ notice, banner }: AppLogin): AppLoginForm {
  return {
    noticeEn: notice?.text.en ?? "",
    noticeBn: notice?.text.bn ?? "",
    noticeUrl: notice?.url ?? "",
    noticeEnds: utcToLocal(notice?.ends_at),
    style: banner?.style ?? "offer",
    icon: banner?.icon ?? "",
    country: banner?.country_code ?? "",
    titleEn: banner?.title.en ?? "",
    titleBn: banner?.title.bn ?? "",
    textEn: banner?.text.en ?? "",
    textBn: banner?.text.bn ?? "",
    bannerUrl: banner?.url ?? "",
    bannerEnds: utcToLocal(banner?.ends_at),
  };
}

/**
 * The notice and banner the form describes; null for one whose texts, link
 * and end are all empty. One with only a link or an end is sent, so that
 * the Core names the missing text instead of the page dropping it.
 */
export function toLogin(f: AppLoginForm): AppLogin {
  const text = { en: clean(f.noticeEn), bn: clean(f.noticeBn) };
  const title = { en: clean(f.titleEn), bn: clean(f.titleBn) };
  const line = { en: clean(f.textEn), bn: clean(f.textBn) };
  const notice = { text, url: clean(f.noticeUrl), ends_at: localToUtc(f.noticeEnds) };
  const banner = {
    style: f.style,
    icon: f.icon || null,
    country_code: f.icon === "flag" ? (clean(f.country)?.toUpperCase() ?? null) : null,
    title,
    text: line,
    url: clean(f.bannerUrl),
    ends_at: localToUtc(f.bannerEnds),
  };
  const any = (...v: (string | null)[]) => v.some((x) => x !== null);
  return {
    notice: any(text.en, text.bn, notice.url, notice.ends_at) ? notice : null,
    banner: any(title.en, title.bn, line.en, line.bn, banner.url, banner.ends_at) ? banner : null,
  };
}

/** The PUT body: the stored links and texts as they are, with the form's notice and banner. */
export function toLoginBody(form: AppLoginForm, base: AppInfo): { base_generation: number; links: AppInfo["links"]; about: AppInfo["about"]; login: LoginInput } {
  return { base_generation: base.generation, links: base.links, about: base.about, login: toLogin(form) };
}

/** Whether saving form would change what is stored. */
export function loginChanges(form: AppLoginForm, stored: AppLogin): boolean {
  // Through the form and back, so that key order and time notation do not count.
  return JSON.stringify(toLogin(form)) !== JSON.stringify(toLogin(toLoginForm(stored)));
}
