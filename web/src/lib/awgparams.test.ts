import { describe, expect, it } from "vitest";
import { formatParams, parseParams, sameParams } from "./awgparams";

describe("parseParams", () => {
  it("keeps only managed parameters, in configuration order, from a pasted [Interface]", () => {
    // A 32-byte value made here (no key material in the repository).
    const hpk = btoa(String.fromCharCode(...Array.from({ length: 32 }, (_, i) => i)));
    const text = [
      "[Interface]",
      "PrivateKey = not-a-real-key=",
      "Address = 10.8.0.2/32",
      "DNS = 1.1.1.1",
      "H1 = 1418453081",
      "jc = 4",
      "Jmin=40",
      "  Jmax =  70  ",
      "# a comment",
      `HeaderProtectionKey = ${hpk}`,
      "",
      "[Peer]",
      "PublicKey = also-not-real=",
    ].join("\n");
    const p = parseParams(text);
    expect(p.params).toEqual([
      { key: "Jc", value: "4" },
      { key: "Jmin", value: "40" },
      { key: "Jmax", value: "70" },
      { key: "H1", value: "1418453081" },
      // A base64 value keeps its trailing "=": the line splits at the first one.
      { key: "HeaderProtectionKey", value: hpk },
    ]);
    // Only names of dropped keys, never their values.
    expect(hpk.endsWith("=")).toBe(true);
    expect(p.ignored).toEqual(["PrivateKey", "Address", "DNS", "PublicKey"]);
    expect(JSON.stringify(p)).not.toContain("not-a-real-key");
    expect(p.invalid).toEqual([]);
  });

  it("reports malformed lines and repeated keys", () => {
    const p = parseParams("Jc = 4\nnonsense\n= 5\nJc = 5");
    expect(p.invalid).toEqual([2, 3]);
    expect(p.repeated).toEqual(["Jc"]);
    expect(p.params).toEqual([{ key: "Jc", value: "5" }]);
  });

  it("round-trips with formatParams", () => {
    const params = [
      { key: "S1", value: "52" },
      { key: "Jc", value: "4" },
      { key: "RandomTrailers", value: "on" },
    ];
    const text = formatParams(params);
    expect(text).toBe("Jc = 4\nS1 = 52\nRandomTrailers = on");
    expect(sameParams(parseParams(text).params, params)).toBe(true);
  });
});

describe("sameParams", () => {
  it("ignores order and compares values", () => {
    expect(sameParams([{ key: "Jc", value: "4" }, { key: "S1", value: "1" }], [{ key: "S1", value: "1" }, { key: "Jc", value: "4" }])).toBe(true);
    expect(sameParams([{ key: "Jc", value: "4" }], [{ key: "Jc", value: "5" }])).toBe(false);
    expect(sameParams([{ key: "Jc", value: "4" }], [])).toBe(false);
  });
});
