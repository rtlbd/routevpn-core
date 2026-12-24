// The fonts of the printed cards: the dashboard's own IBM Plex, embedded in
// the PDF. jsPDF reads TrueType only and the packages ship WOFF, which is
// the same font with each table compressed (W3C WOFF 1.0), so it is
// unpacked here. Imported only together with jsPDF; ?inline keeps the
// fonts in that lazy chunk, so making a PDF needs no further request.
import mono600 from "@fontsource/ibm-plex-mono/files/ibm-plex-mono-latin-600-normal.woff?inline";
import sans400 from "@fontsource/ibm-plex-sans/files/ibm-plex-sans-latin-400-normal.woff?inline";
import sans600 from "@fontsource/ibm-plex-sans/files/ibm-plex-sans-latin-600-normal.woff?inline";

const FONTS = [
  { family: "PlexSans", style: "normal", src: sans400 },
  { family: "PlexSans", style: "bold", src: sans600 },
  { family: "PlexMono", style: "bold", src: mono600 },
] as const;

async function inflate(data: Uint8Array<ArrayBuffer>): Promise<Uint8Array> {
  const { readable, writable } = new DecompressionStream("deflate");
  const writer = writable.getWriter();
  const [out] = await Promise.all([new Response(readable).arrayBuffer(), writer.write(data), writer.close()]);
  return new Uint8Array(out);
}

/** Unpacks a WOFF 1.0 file into the TrueType file it holds. */
export async function woffToTtf(woff: Uint8Array<ArrayBuffer>): Promise<Uint8Array> {
  const src = new DataView(woff.buffer, woff.byteOffset, woff.byteLength);
  if (src.getUint32(0) !== 0x774f4646) throw new Error("not a WOFF font");
  const count = src.getUint16(12);
  const tables = await Promise.all(
    Array.from({ length: count }, async (_, i) => {
      const at = 44 + i * 20;
      const offset = src.getUint32(at + 4);
      const packed = src.getUint32(at + 8);
      const size = src.getUint32(at + 12);
      const raw = woff.subarray(offset, offset + packed);
      // A table that compression would not shrink is stored as it is.
      return { tag: src.getUint32(at), checksum: src.getUint32(at + 16), data: packed < size ? await inflate(raw) : raw };
    }),
  );
  const padded = (n: number) => (n + 3) & ~3;
  const head = 12 + count * 16;
  const out = new Uint8Array(tables.reduce((n, t) => n + padded(t.data.length), head));
  const dst = new DataView(out.buffer);
  const power = Math.floor(Math.log2(count));
  dst.setUint32(0, src.getUint32(4));
  dst.setUint16(4, count);
  dst.setUint16(6, 2 ** power * 16);
  dst.setUint16(8, power);
  dst.setUint16(10, count * 16 - 2 ** power * 16);
  let pos = head;
  tables.forEach((t, i) => {
    const at = 12 + i * 16;
    dst.setUint32(at, t.tag);
    dst.setUint32(at + 4, t.checksum);
    dst.setUint32(at + 8, pos);
    dst.setUint32(at + 12, t.data.length);
    out.set(t.data, pos);
    pos += padded(t.data.length);
  });
  return out;
}

const binary = (bytes: Uint8Array) => {
  let s = "";
  for (let i = 0; i < bytes.length; i += 8192) s += String.fromCharCode(...bytes.subarray(i, i + 8192));
  return s;
};

/** Makes PlexSans (normal, bold) and PlexMono (bold) available to a PDF. */
export async function addCardFonts(doc: import("jspdf").jsPDF) {
  for (const f of FONTS) {
    const woff = Uint8Array.from(atob(f.src.slice(f.src.indexOf(",") + 1)), (c) => c.charCodeAt(0));
    const file = `${f.family}-${f.style}.ttf`;
    doc.addFileToVFS(file, binary(await woffToTtf(woff)));
    doc.addFont(file, f.family, f.style);
  }
}
