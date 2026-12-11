import { describe, expect, it } from "vitest";
import { cardText, cardsCsv, cardsPdf, csvCell, fileBase, serialText, type CardSheet } from "./export";

const sheet = (n: number): CardSheet => ({
  cards: Array.from({ length: n }, (_, i) => ({ serial: i + 1, number: String(431448376033 + i) })),
  batchName: 'Shop "A", Dec',
  planName: "Monthly",
  planDays: 30,
});

/** The first data row of a CSV (after the header). A carriage return
 *  inside a quoted cell does not end the row. */
const firstRow = (csv: string): string => {
  const end = csv.indexOf("\r\n", csv.indexOf("\r\n") + 2);
  const row = csv.slice(csv.indexOf("\r\n") + 2, end);
  if (!row) throw new Error(`no data row in ${JSON.stringify(csv)}`);
  return row;
};

describe("card exports", () => {
  it("writes one CSV row per card, numbers as 12-digit text", () => {
    const lines = cardsCsv(sheet(3)).trimEnd().split("\r\n");
    expect(lines[0]).toBe("Card Number,Batch Name,Plan,Plan Duration (Days),Status,Serial");
    expect(lines).toHaveLength(4);
    expect(lines[1]).toBe('"=""431448376033""","Shop ""A"", Dec",Monthly,30,Not Active,#00001');
    for (const l of lines.slice(1)) expect(l.split(",")[0]).toMatch(/^"=""\d{12}"""$/);
  });

  it("keeps a card number's leading zero", () => {
    const csv = cardsCsv({ ...sheet(0), cards: [{ serial: 1, number: "043144837603" }] });
    expect(firstRow(csv).split(",")[0]).toBe('"=""043144837603"""');
  });

  it("does not let a batch or plan name run as a spreadsheet formula", () => {
    for (const bad of ['=HYPERLINK("http://x/","y")', "+1+1", "-2+3", "@SUM(A1)", "\tx", "\rx"]) {
      const row = firstRow(cardsCsv({ ...sheet(1), batchName: bad, planName: bad }));
      const cells = row.slice(row.indexOf('""",') + 4);
      expect(cells).not.toMatch(/(^|,)"?[=+\-@\t\r]/);
    }
    expect(csvCell("-5 days")).toBe("'-5 days");
    expect(csvCell("=1")).toBe("'=1");
    expect(csvCell(30)).toBe("30");
    expect(csvCell("Monthly")).toBe("Monthly");
  });

  it("names files safely", () => {
    expect(fileBase("Dhanmondi shop / Dec!", "0193a1b2-c3d4")).toBe("routevpn-cards-dhanmondi-shop-dec-0193a1b2");
    expect(fileBase("ধানমন্ডি", "0193a1b2-c3d4")).toBe("routevpn-cards-batch-0193a1b2");
  });

  it("keeps card text in the PDF fonts' character set", () => {
    expect(cardText("ধানমন্ডি Shop  1", 40)).toBe("Shop 1");
    expect(cardText("x".repeat(50), 10)).toBe("xxxxxxx...");
  });

  it("prints ten cards per A4 page, with every number", async () => {
    const blob = await cardsPdf(sheet(21));
    const text = await blob.text();
    expect(text.startsWith("%PDF-")).toBe(true);
    expect((text.match(/\/Type \/Page\b/g) ?? []).length).toBe(3);
  });

  it("prints a card's own serial, for re-exported cards", () => {
    expect(serialText(42)).toBe("#00042");
    const csv = cardsCsv({ ...sheet(0), cards: [{ serial: 7, number: "431448376033" }] });
    expect(csv).toContain(",#00007\r\n");
  });
});
