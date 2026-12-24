// Scratch card exports (ADR-0032). Both files are made in the browser from
// the creation response, or from an export of a batch's unused cards;
// nothing is sent anywhere.

export type ExportFormat = "pdf" | "csv";

/** A card number and its serial in the batch (printed as #00042). */
export interface SheetCard {
  serial: number;
  number: string;
}

export interface CardSheet {
  cards: SheetCard[];
  batchName: string;
  planName: string;
  planDays: number;
}

const quote = (s: string) => (/[",\n\r]/.test(s) ? `"${s.replace(/"/g, '""')}"` : s);

/** A CSV cell. Text that a spreadsheet would run as a formula (a batch
 *  name is chosen by a reseller) gets a leading apostrophe, so it is shown
 *  as text instead ("CSV injection"). */
export const csvCell = (v: string | number) => {
  const s = String(v);
  return quote(typeof v === "string" && /^[=+\-@\t\r]/.test(s) ? `'${s}` : s);
};

/** The card number as a text formula, ="012345678901": Excel, LibreOffice
 *  and Google Sheets then keep all 12 digits, a leading zero included,
 *  instead of showing 4.31448E+11 or dropping the zero. */
export const csvNumber = (n: string) => quote(`="${n}"`);

/** The serial as printed on the card. */
export const serialText = (serial: number) => `#${String(serial).padStart(5, "0")}`;

/** CSV: one row per card. Status is "Not Active": only cards never
 *  activated are exported. */
export function cardsCsv(s: CardSheet): string {
  const head = ["Card Number", "Batch Name", "Plan", "Plan Duration (Days)", "Status", "Serial"];
  const rows = s.cards.map((c) =>
    [csvNumber(c.number), ...[s.batchName, s.planName, s.planDays, "Not Active", serialText(c.serial)].map(csvCell)].join(","),
  );
  return [head.join(","), ...rows].join("\r\n") + "\r\n";
}

export const fileBase = (batchName: string, id: string) =>
  `routevpn-cards-${batchName.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-|-$/g, "").slice(0, 40) || "batch"}-${id.slice(0, 8)}`;

export function saveBlob(name: string, blob: Blob) {
  const url = URL.createObjectURL(blob);
  const a = Object.assign(document.createElement("a"), { href: url, download: name });
  document.body.appendChild(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 2000);
}

export function saveCsv(s: CardSheet, id: string) {
  // A byte order mark so spreadsheet programs read UTF-8 batch names.
  saveBlob(`${fileBase(s.batchName, id)}.csv`, new Blob(["﻿" + cardsCsv(s)], { type: "text/csv;charset=utf-8" }));
}

// --- PDF ----------------------------------------------------------------------------------
//
// A4 portrait, 60 cards per page (4 x 15) of 48 x 18 mm, edge to edge with
// dashed tear lines between them, to be cut or perforated after printing.
// Each card has the logo, the plan and its duration on a dark band, the
// number in a white area to be covered with a scratch-off layer, and the
// batch name and serial below it, so a card can be named without its
// number. Card text is English whatever the dashboard's language.

type RGB = [number, number, number];
const NAVY: RGB = [21, 33, 47];
const BLUE_NAVY: RGB = [30, 68, 104];
const WHITE: RGB = [255, 255, 255];
const PALE: RGB = [195, 204, 216];
const SLATE: RGB = [74, 85, 99];
const TINT: RGB = [230, 241, 236];
const TEAR: RGB = [139, 147, 157];
const GREEN: RGB = [59, 126, 95];
const GREEN_DARK: RGB = [42, 94, 77];
const RED: RGB = [214, 78, 88];
const BLUE: RGB = [59, 130, 240];
const BLUE_LIGHT: RGB = [91, 155, 255];

const CARD_W = 48;
const CARD_H = 18;
const COLS = 4;
const ROWS = 15;
const PAD = 4;
const BAND = 5.8;
const STRIPE = 0.4;
const SCRATCH = { y: 7.3, h: 6.6 };

type Doc = import("jspdf").jsPDF;

function font(doc: Doc, family: "PlexSans" | "PlexMono", style: "normal" | "bold", mm: number, color: RGB) {
  doc.setFont(family, style);
  doc.setFontSize((mm * 72) / 25.4);
  doc.setTextColor(...color);
}

/** The RouteVPN app's mark (a shield, a disc and a keyhole), drawn as
 *  vectors on a 100-unit grid; the shield is h mm high from x, y. */
function mark(doc: Doc, x: number, y: number, h: number) {
  const k = h / 89; // the shield spans 15..85 by 6..95
  const at = (gx: number, gy: number): [number, number] => [x + (gx - 15) * k, y + (gy - 6) * k];
  const shape = (color: RGB, start: [number, number], segs: number[][]) => {
    doc.setFillColor(...color);
    doc.lines(segs.map((g) => g.map((v) => v * k)), ...at(...start), [1, 1], "F", true);
  };
  const leftTop = [[-8, 7, -20, 11, -32, 12], [-2, 0.2, -3, 1.2, -3, 3.5], [0, 26.5], [0, 24, 15, 40, 35, 47]];
  const right = [[8, 7, 20, 11, 32, 12], [2, 0.2, 3, 1.2, 3, 3.5], [0, 26.5], [0, 24, -15, 40, -35, 47]];
  // The dark half reaches under the light one, so no gap shows between them.
  shape(GREEN_DARK, [50, 6], [...right, [-2, 0], [0, -86], [2, -3]]);
  shape(GREEN, [50, 6], leftTop);
  doc.setFillColor(...RED);
  doc.circle(...at(50, 46), 20 * k, "F");
  doc.setFillColor(...WHITE);
  doc.circle(...at(50, 41), 6 * k, "F");
  shape(WHITE, [46.8, 45], [[6.4, 0], [1.8, 11], [0.3, 1.5, -1.2, 1.5, -1.2, 1.5], [-7.6, 0], [-1.5, 0, -1.2, -1.5, -1.2, -1.5]]);
}

/** The dark band, navy turning blue to the right. Each step is drawn up to
 *  the right edge, over the one before, so no seams show between them. */
function band(doc: Doc, x: number, y: number) {
  const steps = 24;
  const from = 0.35;
  doc.setFillColor(...NAVY);
  doc.rect(x, y, CARD_W, BAND, "F");
  for (let i = 1; i <= steps; i++) {
    const mix = (c: 0 | 1 | 2) => Math.round(NAVY[c] + ((BLUE_NAVY[c] - NAVY[c]) * i) / steps);
    const left = CARD_W * (from + ((1 - from) * (i - 0.5)) / steps);
    doc.setFillColor(mix(0), mix(1), mix(2));
    doc.rect(x + left, y, CARD_W - left, BAND, "F");
  }
  let sx = x;
  for (const [color, share] of [[GREEN, 0.6], [RED, 0.1], [BLUE, 0.3]] as const) {
    doc.setFillColor(...color);
    doc.rect(sx, y + BAND, CARD_W * share, STRIPE, "F");
    sx += CARD_W * share;
  }
}

function card(doc: Doc, x: number, y: number, c: SheetCard, s: CardSheet) {
  const right = x + CARD_W - PAD;
  doc.setFillColor(...TINT);
  doc.rect(x, y, CARD_W, CARD_H, "F");
  band(doc, x, y);

  // Logo and name on the left; the plan's name and duration on the right.
  mark(doc, x + PAD, y + 1, 3.8);
  const name = x + 7.8;
  font(doc, "PlexSans", "bold", 2.4, WHITE);
  doc.text("Route", name, y + 3.74);
  const vpn = name + doc.getTextWidth("Route");
  doc.setTextColor(...BLUE_LIGHT);
  doc.text("VPN", vpn, y + 3.74);
  const nameEnd = vpn + doc.getTextWidth("VPN");
  const days = `${s.planDays} DAYS`;
  font(doc, "PlexSans", "bold", 2.2, WHITE);
  doc.text(days, right, y + 3.67, { align: "right" });
  const planEnd = right - doc.getTextWidth(days) - 0.8;
  font(doc, "PlexSans", "normal", 1.8, PALE);
  doc.text(cardText(s.planName, (t) => doc.getTextWidth(t) <= planEnd - nameEnd - 2), planEnd, y + 3.67, { align: "right" });

  // The scratch-off area with the number, in groups of four.
  doc.setFillColor(...WHITE);
  doc.roundedRect(x + PAD, y + SCRATCH.y, CARD_W - 2 * PAD, SCRATCH.h, 1, 1, "F");
  font(doc, "PlexMono", "bold", 2.7, NAVY);
  // Centred by hand: jsPDF leaves character spacing out of its centring.
  const number = c.number.replace(/(\d{4})(?=\d)/g, "$1 ");
  const spacing = 0.5;
  const width = doc.getTextWidth(number) + spacing * (number.length - 1);
  doc.text(number, x + (CARD_W - width) / 2, y + SCRATCH.y + SCRATCH.h / 2 + 0.94, { charSpace: spacing });

  // Batch and serial, outside the scratch-off area.
  const serial = serialText(c.serial);
  font(doc, "PlexSans", "bold", 1.75, NAVY);
  doc.text(serial, right, y + 16.35, { align: "right" });
  const room = right - doc.getTextWidth(serial) - 2 - (x + PAD);
  font(doc, "PlexSans", "normal", 1.75, SLATE);
  doc.text(cardText(s.batchName, (t) => doc.getTextWidth(t) <= room), x + PAD, y + 16.35);
}

/** Shortens text until it fits on the card. The embedded fonts cover
 *  Latin-1 only, so other characters (a Bangla batch name, say) are left
 *  out. */
export function cardText(text: string, fits: (t: string) => boolean): string {
  const latin = text.replace(/[^\x20-\x7e\xa0-\xff]/g, "").replace(/\s+/g, " ").trim();
  if (fits(latin)) return latin;
  for (let n = latin.length - 1; n > 0; n--) {
    const cut = latin.slice(0, n).trimEnd() + "...";
    if (fits(cut)) return cut;
  }
  return "";
}

/** Dashed lines around and between the first n cards of a page. */
function tearLines(doc: Doc, left: number, top: number, n: number) {
  doc.setDrawColor(...TEAR);
  doc.setLineWidth(0.2);
  doc.setLineDashPattern([0.9, 0.6], 0);
  for (let r = 0; r <= Math.ceil(n / COLS); r++) {
    // The line under a last row that is not full spans that row's cards,
    // and the row above it to its end.
    const cards = Math.min(COLS, r === 0 ? n : n - (r - 1) * COLS);
    doc.line(left, top + r * CARD_H, left + cards * CARD_W, top + r * CARD_H);
  }
  for (let c = 0; c <= Math.min(COLS, n); c++) {
    const rows = Math.ceil((n - Math.max(0, c - 1)) / COLS);
    doc.line(left + c * CARD_W, top, left + c * CARD_W, top + rows * CARD_H);
  }
  doc.setLineDashPattern([], 0);
}

/** Builds the printable PDF. jsPDF and the fonts are loaded only when they
 *  are needed. */
export async function cardsPdf(s: CardSheet): Promise<Blob> {
  const [{ jsPDF }, { addCardFonts }] = await Promise.all([import("jspdf"), import("./pdfFonts")]);
  const doc = new jsPDF({ unit: "mm", format: "a4", orientation: "portrait", compress: true });
  await addCardFonts(doc);
  doc.setProperties({ title: `RouteVPN cards: ${s.batchName}`, creator: "RouteVPN", subject: `${s.cards.length} scratch cards` });
  const left = (doc.internal.pageSize.getWidth() - COLS * CARD_W) / 2;
  const top = (doc.internal.pageSize.getHeight() - ROWS * CARD_H) / 2;
  const perPage = COLS * ROWS;
  for (let start = 0; start < s.cards.length; start += perPage) {
    if (start > 0) doc.addPage();
    const page = s.cards.slice(start, start + perPage);
    page.forEach((c, i) => card(doc, left + (i % COLS) * CARD_W, top + Math.floor(i / COLS) * CARD_H, c, s));
    tearLines(doc, left, top, page.length);
  }
  return doc.output("blob");
}

export async function savePdf(s: CardSheet, id: string) {
  saveBlob(`${fileBase(s.batchName, id)}.pdf`, await cardsPdf(s));
}
