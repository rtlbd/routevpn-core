import type { Schemas } from "@/api/client";

/**
 * The links and texts the mobile apps show (ADR-0038), as the admin page
 * edits them. The Core checks every value (internal/appinfo/validate.go)
 * and answers 422 per field; this file only shapes the form and the
 * request body.
 */

export type AppInfo = Schemas["AppInfo"];
type Links = Schemas["AppLinks"];
type About = Schemas["AppAbout"];

/** The links in the order the API lists them. */
export const LINK_KEYS = ["renew", "support", "faq", "privacy", "terms", "website"] as const satisfies readonly (keyof Links)[];
export type LinkKey = (typeof LINK_KEYS)[number];

/** Limits the Core enforces, in Unicode code points. */
export const MAX_TAGLINE_CHARS = 160;
export const MAX_COMPANY_CHARS = 100;

/** Form state: every value as text, "" when not set. */
export interface AppInfoForm {
  links: Record<LinkKey, string>;
  taglineEn: string;
  taglineBn: string;
  company: string;
}

export interface AppInfoBody {
  base_generation: number;
  links: Links;
  about: About;
}

export function toForm(info: { links: Links; about: About }): AppInfoForm {
  const links = {} as Record<LinkKey, string>;
  for (const k of LINK_KEYS) links[k] = info.links[k] ?? "";
  return {
    links,
    taglineEn: info.about.tagline.en ?? "",
    taglineBn: info.about.tagline.bn ?? "",
    company: info.about.company ?? "",
  };
}

/** A value as the API takes it: trimmed, and null when empty (not set). */
export function clean(v: string): string | null {
  const s = v.trim();
  return s === "" ? null : s;
}

/** The PUT body: every member present, null for a value not set. */
export function toBody(form: AppInfoForm, baseGeneration: number): AppInfoBody {
  const links = {} as Links;
  for (const k of LINK_KEYS) links[k] = clean(form.links[k]);
  return {
    base_generation: baseGeneration,
    links,
    about: { tagline: { en: clean(form.taglineEn), bn: clean(form.taglineBn) }, company: clean(form.company) },
  };
}

/** Whether saving form would change what info holds (values compared as the API stores them). */
export function changes(form: AppInfoForm, info: { links: Links; about: About }): boolean {
  const b = toBody(form, 0);
  return (
    LINK_KEYS.some((k) => b.links[k] !== info.links[k]) ||
    b.about.tagline.en !== info.about.tagline.en ||
    b.about.tagline.bn !== info.about.tagline.bn ||
    b.about.company !== info.about.company
  );
}

/** Length as the Core counts it: Unicode code points of the trimmed text. */
export function chars(v: string): number {
  return Array.from(v.trim()).length;
}

/**
 * Whether v may be rendered as a clickable link. The Core stores only
 * https:// URLs; the page checks again so that no other scheme ever
 * becomes an href.
 */
export function isHttpsLink(v: string | null | undefined): v is string {
  if (!v || !v.startsWith("https://")) return false;
  try {
    return new URL(v).protocol === "https:";
  } catch {
    return false;
  }
}
