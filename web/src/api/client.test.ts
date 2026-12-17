import { afterEach, describe, expect, it, vi } from "vitest";
import { idem, randomUUID } from "./client";

const UUID_V4 = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;

describe("randomUUID", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("uses crypto.randomUUID where it exists", () => {
    expect(randomUUID()).toMatch(UUID_V4);
    expect(idem()["Idempotency-Key"]).toMatch(UUID_V4);
  });

  it("works without crypto.randomUUID, as over plain HTTP by another name than localhost", () => {
    const { getRandomValues } = crypto;
    vi.stubGlobal("crypto", { getRandomValues: getRandomValues.bind(crypto) });
    const a = randomUUID();
    expect(a).toMatch(UUID_V4);
    expect(randomUUID()).not.toBe(a);
    expect(idem()["Idempotency-Key"]).toMatch(UUID_V4);
  });
});
