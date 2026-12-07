import { readdirSync, readFileSync, statSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import en from "./en";
import bn from "./bn";

function files(dir: string): string[] {
  return readdirSync(dir).flatMap((f) => {
    const p = join(dir, f);
    return statSync(p).isDirectory() ? files(p) : /\.tsx?$/.test(p) && !p.endsWith(".test.ts") ? [p] : [];
  });
}

const has = (dict: unknown, key: string): boolean => {
  let cur: unknown = dict;
  for (const part of key.split(".")) {
    if (typeof cur !== "object" || cur === null) return false;
    const o = cur as Record<string, unknown>;
    if (part in o) cur = o[part];
    else if (`${part}_other` in o) cur = o[`${part}_other`];
    else return false;
  }
  return typeof cur === "string";
};

describe("translations", () => {
  const src = join(__dirname, "..");
  const used = new Set<string>();
  for (const f of files(src)) {
    for (const m of readFileSync(f, "utf8").matchAll(/\bt\("([a-zA-Z0-9_.]+)"/g)) used.add(m[1]!);
  }
  it("finds the keys", () => expect(used.size).toBeGreaterThan(100));
  it.each([...used])("%s exists in English and Bangla", (key) => {
    expect(has(en, key), `en: ${key}`).toBe(true);
    expect(has(bn, key), `bn: ${key}`).toBe(true);
  });
});
