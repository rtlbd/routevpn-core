import { x25519 } from "@noble/curves/ed25519.js";
import { describe, expect, it } from "vitest";
import { confFileName, generateKeyPair, withPrivateKey } from "./wg";

const unb64 = (s: string) => Uint8Array.from(atob(s), (c) => c.charCodeAt(0));

describe("generateKeyPair", () => {
  it("produces a clamped key whose public half matches", () => {
    const { privateKey, publicKey } = generateKeyPair();
    const sk = unb64(privateKey);
    expect(sk).toHaveLength(32);
    expect(sk[0]! & 7).toBe(0);
    expect(sk[31]! & 128).toBe(0);
    expect(sk[31]! & 64).toBe(64);
    expect(publicKey).toHaveLength(44);
    expect(Buffer.from(x25519.getPublicKey(sk)).toString("base64")).toBe(publicKey);
  });
  it("matches the RFC 7748 test vector", () => {
    const sk = Uint8Array.from(Buffer.from("77076d0a7318a57d3c16c17251b26645df4c2f87ebc0992ab177fba51db92c2a", "hex"));
    expect(Buffer.from(x25519.getPublicKey(sk)).toString("hex")).toBe("8520f0098930a754748b7ddcb43ef75a0dbf3a0d26381af4eba4a98eaa9b4e6a");
  });
});

describe("withPrivateKey", () => {
  it("adds the key as the first line of [Interface] only", () => {
    const text = "[Interface]\nAddress = 10.0.0.2/32\n\n[Peer]\nPublicKey = abc=\n";
    expect(withPrivateKey(text, "KEY=")).toBe("[Interface]\nPrivateKey = KEY=\nAddress = 10.0.0.2/32\n\n[Peer]\nPublicKey = abc=\n");
  });
});

describe("confFileName", () => {
  it("is short and safe", () => {
    expect(confFileName("Rahim's Laptop (Work)")).toBe("routevpn-rahim-s-laptop.conf");
    expect(confFileName("ফোন")).toBe("routevpn.conf");
  });
});
