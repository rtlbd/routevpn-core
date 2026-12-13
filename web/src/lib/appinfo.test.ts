import { describe, expect, it } from "vitest";
import { changes, chars, clean, isHttpsLink, LINK_KEYS, toBody, toForm } from "./appinfo";

const info = {
  links: { renew: "https://routevpn.example/renew", support: null, faq: null, privacy: "https://routevpn.example/privacy", terms: null, website: null },
  about: { tagline: { en: "Fast and private", bn: null }, company: "Route Technologies" },
};

describe("app info form", () => {
  it("turns null into empty text and back", () => {
    const f = toForm(info);
    expect(f.links.support).toBe("");
    expect(f.links.renew).toBe("https://routevpn.example/renew");
    expect(f.taglineBn).toBe("");
    expect(toBody(f, 4)).toEqual({ base_generation: 4, links: info.links, about: info.about });
  });

  it("sends every member, trimmed, with null for empty values", () => {
    const f = toForm(info);
    f.links.faq = "  https://routevpn.example/faq \n";
    f.links.renew = "   ";
    f.company = "";
    f.taglineBn = " যেখানেই থাকুন ";
    const b = toBody(f, 2);
    expect(Object.keys(b.links)).toEqual([...LINK_KEYS]);
    expect(b.links.faq).toBe("https://routevpn.example/faq");
    expect(b.links.renew).toBeNull();
    expect(b.about).toEqual({ tagline: { en: "Fast and private", bn: "যেখানেই থাকুন" }, company: null });
  });

  it("sees a change only where the stored value would differ", () => {
    const f = toForm(info);
    expect(changes(f, info)).toBe(false);
    f.company = "  Route Technologies  ";
    expect(changes(f, info)).toBe(false);
    f.links.terms = "https://routevpn.example/terms";
    expect(changes(f, info)).toBe(true);
    const g = toForm(info);
    g.taglineEn = "";
    expect(changes(g, info)).toBe(true);
  });

  it("counts code points of the trimmed text, as the Core does", () => {
    expect(clean("  ")).toBeNull();
    expect(chars("  abc  ")).toBe(3);
    // Bengali with a zero-width joiner: every code point counts.
    expect(chars("\u09B0\u200D\u09CD\u09AF")).toBe(4);
    // A character outside the BMP is one code point (two UTF-16 units).
    expect(chars("a\u{1F600}")).toBe(2);
  });

  it("makes only https URLs clickable", () => {
    expect(isHttpsLink("https://routevpn.example/faq")).toBe(true);
    expect(isHttpsLink("http://routevpn.example/")).toBe(false);
    expect(isHttpsLink("javascript:alert(1)")).toBe(false);
    expect(isHttpsLink("HTTPS://routevpn.example/")).toBe(false);
    expect(isHttpsLink("https://")).toBe(false);
    expect(isHttpsLink(null)).toBe(false);
  });
});
