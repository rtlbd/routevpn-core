import { describe, expect, it } from "vitest";
import { chars, clean, LINK_KEYS, storedBody, toAbout, toAboutForm, toLinks, toLinksForm, type AppInfo } from "./appinfo";

const info: AppInfo = {
  links: { renew: "https://routevpn.example/renew", support: null, faq: null, privacy: "https://routevpn.example/privacy", terms: null, website: null },
  about: { tagline: { en: "Fast and private", bn: null }, company: "Route Technologies" },
  login: { notice: null, banner: null },
  home: { banner: null },
  generation: 4,
  updated_at: null,
  updated_by: null,
};

describe("app info forms", () => {
  it("turn null into empty text and back", () => {
    const links = toLinksForm(info.links);
    expect(links.support).toBe("");
    expect(links.renew).toBe("https://routevpn.example/renew");
    expect(toLinks(links)).toEqual(info.links);
    const about = toAboutForm(info.about);
    expect(about.taglineBn).toBe("");
    expect(toAbout(about)).toEqual(info.about);
  });

  it("send every member, trimmed, with null for empty values", () => {
    const links = toLinks({ ...toLinksForm(info.links), faq: "  https://routevpn.example/faq \n", renew: "   " });
    expect(Object.keys(links)).toEqual([...LINK_KEYS]);
    expect(links.faq).toBe("https://routevpn.example/faq");
    expect(links.renew).toBeNull();
    expect(toAbout({ taglineEn: "Fast and private", taglineBn: " যেখানেই থাকুন ", company: "" })).toEqual({
      tagline: { en: "Fast and private", bn: "যেখানেই থাকুন" }, company: null,
    });
  });

  it("leaves login and home out of the common part of a save", () => {
    expect(storedBody(info)).toEqual({ base_generation: 4, links: info.links, about: info.about });
  });

  it("counts code points of the trimmed text, as the Core does", () => {
    expect(clean("  ")).toBeNull();
    expect(chars("  abc  ")).toBe(3);
    // Bengali with a zero-width joiner: every code point counts.
    expect(chars("\u09B0\u200D\u09CD\u09AF")).toBe(4);
    // A character outside the BMP is one code point (two UTF-16 units).
    expect(chars("a\u{1F600}")).toBe(2);
  });
});
