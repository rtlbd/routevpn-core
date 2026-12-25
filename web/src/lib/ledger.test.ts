import { describe, expect, it } from "vitest";
import i18n from "@/i18n";
import { byDay } from "./ledger";

const at = (y: number, m: number, d: number, h = 12) => ({ created_at: new Date(y, m, d, h).toISOString() });

describe("byDay", () => {
  it("groups by local day and names today and yesterday, also on the first of a month", async () => {
    await i18n.changeLanguage("en");
    const now = new Date(2026, 11, 1, 0, 30).getTime();
    const rows = [at(2026, 11, 1, 0), at(2026, 10, 30, 23), at(2026, 10, 30, 1), at(2026, 10, 29), at(2025, 10, 29)];
    expect(byDay(rows, now).map((d) => [d.day, d.label, d.rows.length])).toEqual([
      ["today", "1 December", 1],
      ["yesterday", "30 November", 2],
      ["date", "29 November", 1],
      ["date", "29 November 2025", 1],
    ]);
    expect(byDay([], now)).toEqual([]);
  });
});
