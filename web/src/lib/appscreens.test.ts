import { describe, expect, it } from "vitest";
import { inLang, isShown, toBanner, toBannerForm, toNotice, toNoticeForm, utcToLocal, type AppBanner, type AppNotice } from "./appscreens";

const notice: AppNotice = { text: { en: "Maintenance tonight", bn: null }, url: null, ends_at: "2026-12-24T21:00:00Z" };
const banner: AppBanner = {
  style: "news", icon: "flag", country_code: "JP", title: { en: "Japan is live", bn: "জাপান চালু" },
  text: { en: null, bn: null }, url: "https://routevpn.example/japan", ends_at: "2027-01-01T00:00:30Z",
};

describe("notice and banner forms", () => {
  it("turn the stored values into the form and back", () => {
    expect(toNotice(toNoticeForm(notice))).toEqual(notice);
    expect(toBanner(toBannerForm(banner))).toEqual(banner);
    expect(toNotice(toNoticeForm(null))).toBeNull();
    expect(toBanner(toBannerForm(null))).toBeNull();
    expect(utcToLocal(null)).toBe("");
    expect(utcToLocal("nonsense")).toBe("");
  });

  it("remove what has no text, link or end", () => {
    expect(toNotice({ ...toNoticeForm(notice), textEn: "  ", ends: "" })).toBeNull();
    // The colour and the picture alone are no banner.
    expect(toBanner({ ...toBannerForm(banner), titleEn: "", titleBn: "", url: "", ends: "" })).toBeNull();
  });

  it("send a link without a text, for the Core to refuse", () => {
    expect(toNotice({ ...toNoticeForm(null), url: "https://routevpn.example/" })).toEqual({ text: { en: null, bn: null }, url: "https://routevpn.example/", ends_at: null });
  });

  it("send a country only with the flag", () => {
    const f = { ...toBannerForm(banner), country: " jp " };
    expect(toBanner(f)?.country_code).toBe("JP");
    expect(toBanner({ ...f, icon: "moon" })?.country_code).toBeNull();
  });
});

describe("what the app shows", () => {
  it("shows what exists until its end", () => {
    expect(isShown(null)).toBe(false);
    expect(isShown({ ends_at: null })).toBe(true);
    expect(isShown({ ends_at: "2020-01-01T00:00:00Z" })).toBe(false);
    expect(isShown({ ends_at: "2999-01-01T00:00:00Z" })).toBe(true);
  });

  it("falls back to the other language", () => {
    expect(inLang({ en: "Offer", bn: "অফার" }, "bn")).toBe("অফার");
    expect(inLang({ en: "Offer", bn: null }, "bn")).toBe("Offer");
    expect(inLang({ en: null, bn: "অফার" }, "en")).toBe("অফার");
    expect(inLang({ en: null, bn: null }, "en")).toBeNull();
  });
});
