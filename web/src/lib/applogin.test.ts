import { describe, expect, it } from "vitest";
import type { AppInfo } from "./appinfo";
import { loginChanges, toLogin, toLoginBody, toLoginForm, utcToLocal, type AppLogin } from "./applogin";

const none: AppLogin = { notice: null, banner: null };
const full: AppLogin = {
  notice: { text: { en: "Maintenance tonight", bn: null }, url: null, ends_at: "2026-12-24T21:00:00Z" },
  banner: {
    style: "news", icon: "flag", country_code: "JP", title: { en: "Japan is live", bn: "জাপান চালু" },
    text: { en: null, bn: null }, url: "https://routevpn.example/japan", ends_at: "2027-01-01T00:00:30Z",
  },
};

describe("login screen form", () => {
  it("turns the stored values into the form and back", () => {
    expect(toLogin(toLoginForm(full))).toEqual(full);
    expect(toLogin(toLoginForm(none))).toEqual(none);
    expect(utcToLocal(null)).toBe("");
    expect(utcToLocal("nonsense")).toBe("");
  });

  it("removes what has no text, link or end", () => {
    const f = toLoginForm(full);
    f.noticeEn = "  ";
    f.noticeEnds = "";
    f.titleEn = f.titleBn = f.bannerUrl = f.bannerEnds = "";
    expect(toLogin(f)).toEqual(none);
  });

  it("sends a link without a text, for the Core to refuse", () => {
    const f = toLoginForm(none);
    f.noticeUrl = "https://routevpn.example/";
    expect(toLogin(f).notice).toEqual({ text: { en: null, bn: null }, url: "https://routevpn.example/", ends_at: null });
  });

  it("sends a country only with the flag", () => {
    const f = toLoginForm(full);
    f.country = " jp ";
    expect(toLogin(f).banner?.country_code).toBe("JP");
    f.icon = "moon";
    expect(toLogin(f).banner?.country_code).toBeNull();
  });

  it("sees a change only where the stored value would differ", () => {
    const f = toLoginForm(full);
    f.noticeEn = " Maintenance tonight ";
    expect(loginChanges(f, full)).toBe(false);
    f.noticeBn = "আজ রাত";
    expect(loginChanges(f, full)).toBe(true);
    // The style alone is no banner.
    const g = toLoginForm(none);
    g.style = "news";
    expect(loginChanges(g, none)).toBe(false);
  });

  it("sends the stored links and texts unchanged", () => {
    const info = {
      links: { renew: "https://routevpn.example/renew", support: null, faq: null, privacy: null, terms: null, website: null },
      about: { tagline: { en: null, bn: null }, company: "Route Technologies" }, login: full, generation: 7, updated_at: null, updated_by: null,
    } satisfies AppInfo;
    expect(toLoginBody(toLoginForm(none), info)).toEqual({ base_generation: 7, links: info.links, about: info.about, login: none });
  });
});
