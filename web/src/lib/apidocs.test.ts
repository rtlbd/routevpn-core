import { readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import bn from "@/i18n/bn";
import en from "@/i18n/en";
import { DOCS, DOC_ERRORS, DOC_LIMITS, LANGS, SAMPLE_IDS, sample, samplePath } from "./apidocs";
import { API_DOC_PAGES } from "./search";

/*
 * Keeps the guide equal to the contract. schema.d.ts already types the
 * bodies and answers; what it does not carry (the permission an operation
 * asks of a key, the status of an error code) is read from the documents.
 */
const root = join(__dirname, "../../..");
const spec = readFileSync(join(root, "api/openapi/openapi.yaml"), "utf8").split("\n");

/** The lines of a mapping: from `head` to the next line indented as much or less. */
function block(lines: string[], head: string): string[] {
  const at = lines.indexOf(head);
  if (at < 0) return [];
  const depth = head.length - head.trimStart().length;
  const end = lines.findIndex((l, i) => i > at && l.trim() !== "" && l.length - l.trimStart().length <= depth);
  return lines.slice(at, end < 0 ? undefined : end);
}
const operation = (d: (typeof DOCS)[number]) => block(block(spec, `  ${d.path}:`), `    ${d.method.toLowerCase()}:`).join("\n");

const text = (dict: unknown, key: string) => key.split(".").reduce<unknown>((o, k) => (o as Record<string, unknown> | undefined)?.[k], dict);

describe("the API guide", () => {
  it("has a page for every request and no other", () => {
    expect([...DOCS.map((d) => d.id), "start", "safe", "limits", "errors"].sort()).toEqual([...API_DOC_PAGES].sort());
  });

  it.each(DOCS.map((d) => [d.id, d] as const))("%s names the permission and the headers of the contract", (_, d) => {
    const op = operation(d);
    expect(op, `${d.method} ${d.path}`).not.toBe("");
    expect(/resellerKey: \[(\w+)\]/.exec(op)?.[1]).toBe(d.scope);
    expect(d.idem).toBe(op.includes("parameters/IdempotencyKey"));
  });

  it("gives the status the API gives each error", () => {
    const table = readFileSync(join(root, "docs/api/error-codes.md"), "utf8");
    for (const [status, code] of DOC_ERRORS) expect(table, code).toMatch(new RegExp("^\\| `" + code + "` \\| " + status + " \\|", "m"));
  });

  it("gives the server's limits", () => {
    const source = (path: string) => readFileSync(join(root, path), "utf8");
    const rule = (path: string, name: string) => new RegExp(`${name}\\s*= ratelimit\\.Rule\\{[^}]*Limit: (\\d+), Window: time\\.(\\w+)`).exec(source(path))?.slice(1).join(" ");
    const limits = Object.fromEntries(DOC_LIMITS);
    expect(rule("internal/reseller/reseller.go", "ruleAPIKey")).toBe(`${limits.key} Minute`);
    expect(rule("internal/reseller/reseller.go", "ruleInvite")).toBe(`${limits.customer} Hour`);
    expect(rule("internal/cards/cards.go", "ruleExportActor")).toBe(`${limits.export} Hour`);
    expect(source("configs/nginx/nginx.conf")).toContain(`zone=api_per_ip:10m rate=${limits.ip}r/s;`);
  });

  it.each([["en", en], ["bn", bn]] as const)("is written in full in %s", (_, dict) => {
    const keys = [
      ...API_DOC_PAGES.map((p) => `${p}.title`),
      ...DOC_ERRORS.map(([, c]) => `errors.${c}`),
      ...DOC_LIMITS.flatMap(([l]) => [`limits.what.${l}`, `limits.most.${l}`]),
      ...DOCS.flatMap((d) => [
        `${d.id}.lead`,
        ...Object.keys(d.body ?? {}).map((k) => `${d.id}.body.${k}`),
        ...d.fields.map((k) => `${d.id}.fields.${k.replace(".", "_")}`),
        ...(d.note ? [`${d.id}.note`] : []),
      ]),
    ];
    for (const k of keys) expect(typeof text(dict.apiDocs, k), k).toBe("string");
  });

  it("explains only answer fields it shows", () => {
    for (const d of DOCS) for (const f of d.fields) expect(JSON.stringify(d.answer), `${d.id}.${f}`).toContain(`"${f.split(".").pop()}":`);
  });
});

describe("samples", () => {
  const base = "https://api.example.com/api/v1";
  const all = DOCS.flatMap((d) => LANGS.map(([l]) => [d.id, l, d] as const));
  it.each(all)("%s in %s has the address, the key's variable, every field and header", (_, lang, d) => {
    const s = sample(d, lang, base);
    expect(s).toContain(`"${base}${samplePath(d)}"`);
    expect(s).not.toMatch(/[{}]\w+ID\}|undefined|rvk_/);
    expect(s).toContain("API_KEY");
    expect(s, "a time limit").toMatch(/30/);
    for (const [k, v] of Object.entries(d.body ?? {})) {
      expect(s).toContain(`"${k}"`);
      expect(s).toContain(String(v));
    }
    expect(s.includes("Idempotency-Key")).toBe(d.idem);
  });

  it("fills every path parameter", () => {
    for (const d of DOCS) expect(samplePath(d)).not.toContain("{");
    expect(samplePath({ path: "/api/v1/reseller/card-batches/{batchID}" })).toBe(`/reseller/card-batches/${SAMPLE_IDS.batchID}`);
  });
});
