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
// A4 portrait, 10 cards per page (2 x 5), each the size of a bank card
// (85.6 x 54 mm), with light cut guides between them. Each card has the
// logo, the plan and its duration, and the number inside a framed area
// meant to be covered with a scratch-off label after printing.

const INK: [number, number, number] = [22, 25, 28];
const SIGNAL: [number, number, number] = [62, 207, 142];
const MUTED: [number, number, number] = [110, 116, 124];
const LINE: [number, number, number] = [200, 204, 210];

const CARD_W = 85.6;
const CARD_H = 54;
const COLS = 2;
const ROWS = 5;
const GAP_X = 8;
const GAP_Y = 2.5;

type Doc = import("jspdf").jsPDF;

/** The RouteVPN mark (the favicon), drawn as vectors at x, y with size s (mm). */
function logo(doc: Doc, x: number, y: number, s: number) {
  const k = s / 32; // the mark is drawn on a 32-unit grid
  doc.setFillColor(...INK);
  doc.roundedRect(x, y, s, s, 6 * k, 6 * k, "F");
  doc.setDrawColor(...SIGNAL);
  doc.setLineWidth(2.6 * k);
  doc.setLineCap("round");
  doc.setLineJoin("round");
  const c = 4.5 * 0.5523; // a quarter circle of radius 4.5 as a Bézier curve
  // M8 23 V9 H15.5 a4.5 4.5 0 0 1 0 9 H8
  doc.lines(
    [
      [0, -14],
      [7.5, 0],
      [c, 0, 4.5, 4.5 - c, 4.5, 4.5],
      [0, c, -(4.5 - c), 4.5, -4.5, 4.5],
      [-7.5, 0],
    ].map((seg) => seg.map((v) => v * k)),
    x + 8 * k,
    y + 23 * k,
    [1, 1],
    "S",
    false,
  );
  // m7 0 l6 5 (from 15,18)
  doc.line(x + 15 * k, y + 18 * k, x + 21 * k, y + 23 * k);
}

function card(doc: Doc, x: number, y: number, number: string, s: CardSheet, serial: number) {
  // Outline.
  doc.setDrawColor(...LINE);
  doc.setLineWidth(0.3);
  doc.roundedRect(x, y, CARD_W, CARD_H, 3, 3, "S");
  // Header: logo, name, plan.
  logo(doc, x + 5, y + 4.5, 7);
  doc.setTextColor(...INK);
  doc.setFont("helvetica", "bold");
  doc.setFontSize(11);
  doc.text("RouteVPN", x + 14, y + 9.6);
  doc.setFont("helvetica", "normal");
  doc.setFontSize(6.5);
  doc.setTextColor(...MUTED);
  doc.text("PREPAID VPN CARD", x + 14, y + 12.4);
  doc.setFont("helvetica", "bold");
  doc.setFontSize(15);
  doc.setTextColor(...INK);
  doc.text(`${s.planDays} DAYS`, x + CARD_W - 5, y + 10, { align: "right" });
  doc.setFont("helvetica", "normal");
  doc.setFontSize(6.5);
  doc.setTextColor(...MUTED);
  doc.text(cardText(s.planName, 32), x + CARD_W - 5, y + 13, { align: "right" });

  // The scratch-off area: a framed band with the number inside.
  const zx = x + 5;
  const zy = y + 17;
  const zw = CARD_W - 10;
  const zh = 13;
  doc.setFillColor(242, 243, 245);
  doc.setDrawColor(...MUTED);
  doc.setLineWidth(0.25);
  doc.setLineDashPattern([1, 0.8], 0);
  doc.roundedRect(zx, zy, zw, zh, 2, 2, "FD");
  doc.setLineDashPattern([], 0);
  doc.setFont("courier", "bold");
  doc.setFontSize(17);
  doc.setTextColor(...INK);
  // Centred by hand: jsPDF leaves character spacing out of its centring.
  const spacing = 0.9;
  const width = doc.getTextWidth(number) + spacing * (number.length - 1);
  doc.text(number, x + (CARD_W - width) / 2, zy + zh / 2 + 2.1, { charSpace: spacing });
  doc.setFont("helvetica", "normal");
  doc.setFontSize(5.8);
  doc.setTextColor(...MUTED);
  doc.text("SCRATCH GENTLY TO REVEAL YOUR 12-DIGIT CARD NUMBER", x + CARD_W / 2, zy + zh + 3, { align: "center" });

  // How to use.
  doc.setFontSize(6.3);
  doc.setTextColor(...INK);
  const steps = [
    "1. Open the RouteVPN app and choose Activate card.",
    "2. Enter the 12-digit number. Your plan starts on activation.",
    "Works on one device. Keep this card: the seller can move it to a new device.",
  ];
  steps.forEach((line, i) => doc.text(line, x + 5, y + 37.5 + i * 3.1));
  // Footer: batch and serial.
  doc.setDrawColor(...SIGNAL);
  doc.setLineWidth(0.8);
  doc.line(x + 5, y + CARD_H - 5.2, x + 14, y + CARD_H - 5.2);
  doc.setFontSize(5.5);
  doc.setTextColor(...MUTED);
  doc.text(cardText(s.batchName, 40), x + 16, y + CARD_H - 4.6);
  doc.text(serialText(serial), x + CARD_W - 5, y + CARD_H - 4.6, { align: "right" });
}

/** Shortens text for the card. The standard PDF fonts cover Latin-1 only,
 *  so other characters (a Bangla batch name, say) are left out. */
export function cardText(text: string, max: number): string {
  const latin = text.replace(/[^\x20-\x7e\xa0-\xff]/g, "").replace(/\s+/g, " ").trim();
  return latin.length > max ? latin.slice(0, max - 3) + "..." : latin;
}

function cutGuides(doc: Doc, left: number, top: number) {
  doc.setDrawColor(...LINE);
  doc.setLineWidth(0.15);
  doc.setLineDashPattern([0.6, 1.2], 0);
  const width = COLS * CARD_W + (COLS - 1) * GAP_X;
  const height = ROWS * CARD_H + (ROWS - 1) * GAP_Y;
  const midX = left + CARD_W + GAP_X / 2;
  doc.line(midX, top - 4, midX, top + height + 4);
  for (let r = 1; r < ROWS; r++) {
    const yy = top + r * CARD_H + (r - 0.5) * GAP_Y;
    doc.line(left - 4, yy, left + width + 4, yy);
  }
  doc.setLineDashPattern([], 0);
}

/** Builds the printable PDF. jsPDF is loaded only when it is needed. */
export async function cardsPdf(s: CardSheet): Promise<Blob> {
  const { jsPDF } = await import("jspdf");
  const doc = new jsPDF({ unit: "mm", format: "a4", orientation: "portrait", compress: true });
  doc.setProperties({ title: `RouteVPN cards: ${s.batchName}`, creator: "RouteVPN", subject: `${s.cards.length} scratch cards` });
  const pageW = doc.internal.pageSize.getWidth();
  const pageH = doc.internal.pageSize.getHeight();
  const left = (pageW - (COLS * CARD_W + (COLS - 1) * GAP_X)) / 2;
  const top = (pageH - (ROWS * CARD_H + (ROWS - 1) * GAP_Y)) / 2;
  const perPage = COLS * ROWS;
  s.cards.forEach((c, i) => {
    const slot = i % perPage;
    if (slot === 0) {
      if (i > 0) doc.addPage();
      cutGuides(doc, left, top);
    }
    const col = slot % COLS;
    const row = Math.floor(slot / COLS);
    card(doc, left + col * (CARD_W + GAP_X), top + row * (CARD_H + GAP_Y), c.number, s, c.serial);
  });
  return doc.output("blob");
}

export async function savePdf(s: CardSheet, id: string) {
  saveBlob(`${fileBase(s.batchName, id)}.pdf`, await cardsPdf(s));
}
