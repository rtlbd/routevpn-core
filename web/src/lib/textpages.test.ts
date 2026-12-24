import { describe, expect, it } from "vitest";
import { addSection, moveSection, pick, toBlocks, toPageBody, toPageForm, type TextPage } from "./textpages";

const page: TextPage = {
  page: "faq",
  sections: [
    { title: { en: "Devices", bn: null }, text: { en: "- one\n- two", bn: "- এক" } },
    { title: { en: "Servers", bn: "সার্ভার" }, text: { en: null, bn: "Auto" } },
  ],
  generation: 4,
  updated_at: null,
  updated_by: null,
};

describe("text page forms", () => {
  it("turn a page into a form and back", () => {
    expect(toPageBody(toPageForm(page), page)).toEqual({ base_generation: 4, sections: page.sections });
  });

  it("send trimmed values, null for empty ones", () => {
    const form = toPageForm(page);
    form.sections[0] = { ...form.sections[0]!, titleEn: "  Phones ", textBn: " \n " };
    expect(toPageBody(form, page).sections[0]).toEqual({ title: { en: "Phones", bn: null }, text: { en: "- one\n- two", bn: null } });
  });

  it("keep a key per section while they are added and moved", () => {
    const three = addSection(toPageForm(page).sections);
    expect(three.map((s) => s.key)).toEqual([0, 1, 2]);
    expect(moveSection(three, 0, 2).map((s) => s.key)).toEqual([1, 2, 0]);
    expect(moveSection(three, 2, 0).map((s) => s.key)).toEqual([2, 0, 1]);
    expect(addSection([]).map((s) => s.key)).toEqual([0]);
  });
});

describe("text page reading", () => {
  it("falls back to the other language", () => {
    expect(pick({ en: "Devices", bn: null }, "bn")).toEqual({ lang: "en", value: "Devices" });
    expect(pick({ en: "Devices", bn: "ডিভাইস" }, "bn")).toEqual({ lang: "bn", value: "ডিভাইস" });
    expect(pick({ en: null, bn: "ডিভাইস" }, "en")).toEqual({ lang: "bn", value: "ডিভাইস" });
  });

  it("splits a text into paragraphs and lists", () => {
    expect(toBlocks("We keep:\n- your name\n- your plan\nand nothing\nelse.\n\n\nNew paragraph\n-not a bullet\n\n- a\n\n- b")).toEqual([
      { kind: "text", text: "We keep:" },
      { kind: "list", items: ["your name", "your plan"] },
      { kind: "text", text: "and nothing\nelse." },
      { kind: "text", text: "New paragraph\n-not a bullet" },
      { kind: "list", items: ["a"] },
      { kind: "list", items: ["b"] },
    ]);
  });
});
