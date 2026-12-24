import type { Schemas } from "@/api/client";

/**
 * The links and texts the mobile apps show (ADR-0038), as the admin page
 * edits them. The Core checks every value (internal/appinfo/validate.go)
 * and answers 422 per field; this file only shapes the forms and the
 * request body. The notice and the banners are in appscreens.ts.
 */

export type AppInfo = Schemas["AppInfo"];
type Links = Schemas["AppLinks"];
type About = Schemas["AppAbout"];

/**
 * The links the Links tab edits. `faq`, `privacy` and `terms` are the Pages
 * tab's (ADR-0053): the stored ones are served only until the page is
 * written, and every save sends them back as they are.
 */
export const LINK_KEYS = ["renew", "support", "website"] as const satisfies readonly (keyof Links)[];
export type LinkKey = (typeof LINK_KEYS)[number];

/** Limits the Core enforces, in Unicode code points. */
export const MAX_TAGLINE_CHARS = 160;
export const MAX_COMPANY_CHARS = 100;

/** The PUT body. The Core keeps the stored `login` or `home` when it is left out. */
export interface AppInfoBody {
  base_generation: number;
  links: Links;
  about: About;
  login?: Schemas["AppLoginInput"];
  home?: Schemas["AppHomeInput"];
}

/** Form state: every value as text, "" when not set. */
export type LinksForm = Record<LinkKey, string>;
export interface AboutForm {
  taglineEn: string;
  taglineBn: string;
  company: string;
}

/** A value as the API takes it: trimmed, and null when empty (not set). */
export function clean(v: string): string | null {
  const s = v.trim();
  return s === "" ? null : s;
}

/** What every save sends, unchanged: a tab puts its own part on top. */
export function storedBody(info: AppInfo): AppInfoBody {
  return { base_generation: info.generation, links: info.links, about: info.about };
}

export function toLinksForm(links: Links): LinksForm {
  const f = {} as LinksForm;
  for (const k of LINK_KEYS) f[k] = links[k] ?? "";
  return f;
}

/** Every member present, null for a link not set. */
export function toLinks(f: LinksForm, stored: Links): Links {
  const links = { ...stored };
  for (const k of LINK_KEYS) links[k] = clean(f[k]);
  return links;
}

export function toAboutForm(a: About): AboutForm {
  return { taglineEn: a.tagline.en ?? "", taglineBn: a.tagline.bn ?? "", company: a.company ?? "" };
}

export function toAbout(f: AboutForm): About {
  return { tagline: { en: clean(f.taglineEn), bn: clean(f.taglineBn) }, company: clean(f.company) };
}

/** Length as the Core counts it: Unicode code points of the trimmed text. */
export function chars(v: string): number {
  return Array.from(v.trim()).length;
}
