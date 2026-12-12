/**
 * AmneziaWG parameters as the VPN settings editor handles them: text in
 * configuration-file form ("Key = Value", one per line), as found in the
 * [Interface] section of a working client configuration.
 *
 * Only the parameters the Core manages are kept (ADR-0035). Everything else
 * — PrivateKey, Address, DNS, [Peer] lines — is dropped here and never sent;
 * only the names of dropped keys are reported, never their values.
 */

/** The managed parameters in configuration-file order (internal/nodes). */
export const AWG_PARAM_KEYS = [
  "Jc", "Jmin", "Jmax", "S1", "S2", "S3", "S4", "H1", "H2", "H3", "H4", "I1", "I2", "I3", "I4", "I5",
  "HeaderProtectionKey", "ContentPaddingAddition",
  "RekeyAfterTime", "RekeyTimeout", "RejectAfterTime", "KeepaliveTimeout", "MaxHandshakeAttempts",
  "RandomTrailers", "DisableCookies",
] as const;

export type Param = { key: string; value: string };

const canonical = new Map(AWG_PARAM_KEYS.map((k) => [k.toLowerCase(), k]));

export interface Parsed {
  params: Param[];
  /** Keys that are not managed parameters (names only). */
  ignored: string[];
  /** Managed keys given more than once (the last value is kept). */
  repeated: string[];
  /** 1-based numbers of lines that are not "Key = Value". */
  invalid: number[];
}

/** Parses editor text. Blank lines, comments and section headers are skipped. */
export function parseParams(text: string): Parsed {
  const values = new Map<string, string>();
  const ignored = new Set<string>();
  const repeated = new Set<string>();
  const invalid: number[] = [];
  text.split(/\r?\n/).forEach((raw, i) => {
    const line = raw.trim();
    if (line === "" || line.startsWith("#") || line.startsWith(";") || /^\[.*\]$/.test(line)) return;
    const eq = line.indexOf("=");
    if (eq <= 0) {
      invalid.push(i + 1);
      return;
    }
    const name = line.slice(0, eq).trim();
    const value = line.slice(eq + 1).trim();
    const key = canonical.get(name.toLowerCase());
    if (!key) {
      ignored.add(name);
      return;
    }
    if (values.has(key)) repeated.add(key);
    values.set(key, value);
  });
  const params = AWG_PARAM_KEYS.filter((k) => values.has(k)).map((k) => ({ key: k, value: values.get(k) ?? "" }));
  return { params, ignored: [...ignored], repeated: [...repeated], invalid };
}

/** Renders parameters as editor text, in configuration-file order. */
export function formatParams(params: readonly Param[]): string {
  const order = (k: string) => {
    const i = (AWG_PARAM_KEYS as readonly string[]).indexOf(k);
    return i < 0 ? AWG_PARAM_KEYS.length : i;
  };
  return [...params].sort((a, b) => order(a.key) - order(b.key)).map((p) => `${p.key} = ${p.value}`).join("\n");
}

/** Whether two parameter lists hold the same values, in any order. */
export function sameParams(a: readonly Param[], b: readonly Param[]): boolean {
  if (a.length !== b.length) return false;
  const m = new Map(b.map((p) => [p.key, p.value]));
  return a.every((p) => m.get(p.key) === p.value);
}
