import { afterEach, describe, expect, it, vi } from "vitest";
import {
  PASSWORD_ALPHABET,
  REFERENCE_ALPHABET,
  adminBody,
  generatePassword,
  planEndsAt,
  randomString,
  resellerBody,
  signInText,
  suggestReference,
  type AdminForm,
} from "./people";

afterEach(() => vi.restoreAllMocks());

describe("generatePassword", () => {
  it("is 16 characters from the unambiguous alphabet", () => {
    for (let i = 0; i < 200; i++) {
      const pw = generatePassword();
      expect(pw).toHaveLength(16);
      for (const c of pw) expect(PASSWORD_ALPHABET).toContain(c);
    }
  });

  it("leaves out characters that read alike", () => {
    for (const c of "0O o1lIi") expect(PASSWORD_ALPHABET).not.toContain(c);
    expect(new Set(PASSWORD_ALPHABET).size).toBe(PASSWORD_ALPHABET.length);
  });

  it("draws from crypto.getRandomValues", () => {
    const spy = vi.spyOn(crypto, "getRandomValues");
    generatePassword();
    expect(spy).toHaveBeenCalled();
  });

  it("differs between calls", () => {
    expect(new Set(Array.from({ length: 50 }, () => generatePassword())).size).toBe(50);
  });
});

describe("randomString", () => {
  it("drops bytes that would bias the draw", () => {
    // 55 characters: bytes from 220 up are rejected, 0 and 55 both give "A".
    const feed = [255, 220, 0, 55, 54, 221, 1];
    const bytes = (n: number) => Uint8Array.from({ length: n }, () => feed.shift() ?? 0);
    expect(randomString(4, PASSWORD_ALPHABET, bytes)).toBe(`AA${PASSWORD_ALPHABET[54]}B`);
  });

  it("is roughly uniform", () => {
    const counts = new Map<string, number>();
    const s = randomString(55_000, PASSWORD_ALPHABET);
    for (const c of s) counts.set(c, (counts.get(c) ?? 0) + 1);
    expect(counts.size).toBe(PASSWORD_ALPHABET.length);
    for (const n of counts.values()) expect(n).toBeGreaterThan(700); // expected 1000
  });

  it("rejects an unusable alphabet", () => {
    expect(() => randomString(4, "a")).toThrow();
  });
});

describe("suggestReference", () => {
  it("looks like BK- and six characters", () => {
    const re = new RegExp(`^BK-[${REFERENCE_ALPHABET}]{6}$`);
    for (let i = 0; i < 50; i++) expect(suggestReference()).toMatch(re);
  });
});

describe("signInText", () => {
  const labels = { title: "RouteVPN account", email: "Email", password: "Password", signIn: "Sign in" };

  it("lists the address, the password and the sign-in page", () => {
    expect(signInText(labels, { email: "rafiq@example.com", password: "Xk7pQ2mN9rT4wV6z", origin: "https://vpn.example" })).toBe(
      "RouteVPN account\nEmail: rafiq@example.com\nPassword: Xk7pQ2mN9rT4wV6z\nSign in: https://vpn.example/login",
    );
  });

  it("does not double the slash", () => {
    expect(signInText(labels, { email: "a@b.c", password: "p", origin: "https://vpn.example/" })).toMatch(/Sign in: https:\/\/vpn\.example\/login$/);
  });

  it("uses the given language", () => {
    const bn = { title: "RouteVPN অ্যাকাউন্ট", email: "ইমেইল", password: "পাসওয়ার্ড", signIn: "সাইন ইন" };
    expect(signInText(bn, { email: "a@b.c", password: "p", origin: "https://x" }).split("\n")).toEqual([
      "RouteVPN অ্যাকাউন্ট",
      "ইমেইল: a@b.c",
      "পাসওয়ার্ড: p",
      "সাইন ইন: https://x/login",
    ]);
  });
});

describe("planEndsAt", () => {
  it("adds the term length", () => {
    expect(planEndsAt(30, Date.parse("2026-12-18T10:00:00Z"))).toBe("2027-01-17T10:00:00.000Z");
  });
});

describe("request bodies", () => {
  const form: AdminForm = { email: " a@b.c ", name: "  ", password: "", planId: "p1", sale: "paid", currency: "BDT", reference: " BK-1 ", note: "", reason: "staff" };

  it("invites without a password, and never sends a plan", () => {
    expect(adminBody(form)).toEqual({ email: "a@b.c" });
    expect(resellerBody({ email: "a@b.c", name: "Rafiq", password: "", planId: "p1" })).toEqual({ email: "a@b.c", name: "Rafiq" });
  });

  it("sends a paid sale with its own fields only", () => {
    expect(adminBody({ ...form, password: " secret pw 12 ", note: "cash" })).toEqual({
      email: "a@b.c",
      password: " secret pw 12 ",
      plan: { plan_id: "p1", sale: "paid", currency: "BDT", reference: "BK-1", note: "cash" },
    });
  });

  it("sends a free grant with its own fields only", () => {
    expect(adminBody({ ...form, password: "secret-pw-123", sale: "free" })).toEqual({
      email: "a@b.c",
      password: "secret-pw-123",
      plan: { plan_id: "p1", sale: "free", reason: "staff" },
    });
  });

  it("leaves the plan out when none is chosen", () => {
    expect(adminBody({ ...form, password: "secret-pw-123", planId: "" })).toEqual({ email: "a@b.c", password: "secret-pw-123" });
    expect(resellerBody({ email: "a@b.c", name: "", password: "secret-pw-123", planId: "p2" })).toEqual({ email: "a@b.c", password: "secret-pw-123", plan_id: "p2" });
  });
});
