import type { Schemas } from "@/api/client";
import { clean, chars } from "@/lib/appinfo";

/**
 * The FAQ, privacy policy and terms of service (ADR-0053): what the admin
 * page edits and the public pages show. The Core checks every value
 * (internal/appinfo/pages.go) and answers 422 per field.
 */
export type TextPage = Schemas["AdminAppPage"];
export type Section = Schemas["AppPageSection"];
type Text = Section["title"];

export const TEXT_PAGES = ["faq", "privacy", "terms"] as const satisfies readonly TextPage["page"][];
export type TextPageName = (typeof TEXT_PAGES)[number];

/** Limits the Core enforces; the lengths are Unicode code points. */
export const MAX_SECTIONS = 50;
export const MAX_SECTION_TITLE_CHARS = 120;
export const MAX_SECTION_TEXT_CHARS = 4000;

/** One section in the form; `key` stays with it while it is moved. */
export interface SectionForm {
  key: number;
  titleEn: string;
  titleBn: string;
  textEn: string;
  textBn: string;
}
export interface PageForm {
  sections: SectionForm[];
}

export function toPageForm(p: TextPage): PageForm {
  return {
    sections: p.sections.map((s, key) => ({ key, titleEn: s.title.en ?? "", titleBn: s.title.bn ?? "", textEn: s.text.en ?? "", textBn: s.text.bn ?? "" })),
  };
}

export function toPageBody(f: PageForm, base: TextPage) {
  return {
    base_generation: base.generation,
    sections: f.sections.map((s): Section => ({ title: { en: clean(s.titleEn), bn: clean(s.titleBn) }, text: { en: clean(s.textEn), bn: clean(s.textBn) } })),
  };
}

export function addSection(list: SectionForm[]): SectionForm[] {
  const key = Math.max(-1, ...list.map((s) => s.key)) + 1;
  return [...list, { key, titleEn: "", titleBn: "", textEn: "", textBn: "" }];
}

/** The list with the section at `from` moved to position `to`. */
export function moveSection(list: SectionForm[], from: number, to: number): SectionForm[] {
  const out = [...list];
  out.splice(to, 0, ...out.splice(from, 1));
  return out;
}

export const isTooLong = (s: SectionForm) =>
  [s.titleEn, s.titleBn].some((v) => chars(v) > MAX_SECTION_TITLE_CHARS) || [s.textEn, s.textBn].some((v) => chars(v) > MAX_SECTION_TEXT_CHARS);

/** The text in the reader's language, or in the other one when it is not written. */
export function pick(text: Text, lang: string): { lang: "en" | "bn"; value: string } {
  const first = lang === "bn" ? "bn" : "en";
  const other = first === "bn" ? "en" : "bn";
  return text[first] ? { lang: first, value: text[first] } : { lang: other, value: text[other] ?? "" };
}

export type Block = { kind: "list"; items: string[] } | { kind: "text"; text: string };

/**
 * A section's text as blocks: neighbouring lines that start with "- " are a
 * list; other lines are a paragraph up to the next empty line. The app
 * shows the same lines as bullets (PageText).
 */
export function toBlocks(text: string): Block[] {
  const out: Block[] = [];
  let open = false; // Whether the last block still takes lines.
  for (const line of text.split("\n")) {
    const last = open ? out.at(-1) : undefined;
    if (line.startsWith("- ")) {
      if (last?.kind === "list") last.items.push(line.slice(2));
      else out.push({ kind: "list", items: [line.slice(2)] });
    } else if (line.trim() === "") {
      open = false;
      continue;
    } else if (last?.kind === "text") last.text += `\n${line}`;
    else out.push({ kind: "text", text: line });
    open = true;
  }
  return out;
}
