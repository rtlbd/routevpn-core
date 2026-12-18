import { afterEach, describe, expect, it, vi } from "vitest";
import {
  PasskeyError,
  createPasskey,
  creationOptions,
  credentialJSON,
  decodeCreationOptions,
  decodeRequestOptions,
  deviceKind,
  encodeCredential,
  fromBase64url,
  getPasskey,
  passkeyFailure,
  passkeysSupported,
  requestOptions,
  toBase64url,
} from "./webauthn";

const bytes = (...b: number[]) => new Uint8Array(b);
const view = (b: ArrayBuffer | ArrayBufferView | BufferSource) =>
  Array.from(ArrayBuffer.isView(b) ? new Uint8Array(b.buffer, b.byteOffset, b.byteLength) : new Uint8Array(b as ArrayBuffer));

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("base64url", () => {
  it("encodes without padding and with the URL alphabet", () => {
    expect(toBase64url(bytes())).toBe("");
    expect(toBase64url(bytes(0xfb, 0xff))).toBe("-_8");
    expect(toBase64url(bytes(1, 2, 3, 4).buffer)).toBe("AQIDBA");
    expect(toBase64url(new TextEncoder().encode("hello"))).toBe("aGVsbG8");
  });

  it("encodes only the bytes a view covers", () => {
    const whole = bytes(9, 1, 2, 9);
    expect(toBase64url(whole.subarray(1, 3))).toBe(toBase64url(bytes(1, 2)));
  });

  it("round-trips every byte value and long inputs", () => {
    const all = new Uint8Array(70_000).map((_, i) => i % 256);
    expect(view(fromBase64url(toBase64url(all)))).toEqual(Array.from(all));
  });

  it("decodes padded and unpadded forms", () => {
    expect(view(fromBase64url("-_8"))).toEqual([0xfb, 0xff]);
    expect(view(fromBase64url("-_8="))).toEqual([0xfb, 0xff]);
    expect(view(fromBase64url("AQIDBA"))).toEqual([1, 2, 3, 4]);
  });

  it("rejects what is not base64url", () => {
    expect(() => fromBase64url("ab+/")).toThrow(TypeError);
    expect(() => fromBase64url("a b")).toThrow(TypeError);
    expect(() => fromBase64url("abcde")).toThrow(TypeError);
  });
});

const creationJSON = {
  rp: { id: "localhost", name: "RouteVPN" },
  user: { id: "AQID", name: "a@example.com", displayName: "a@example.com" },
  challenge: "BAUG",
  pubKeyCredParams: [{ type: "public-key", alg: -7 }],
  timeout: 300000,
  attestation: "none",
  authenticatorSelection: { residentKey: "required", requireResidentKey: true, userVerification: "required" },
  excludeCredentials: [{ type: "public-key", id: "CQo", transports: ["internal", "hybrid"] }],
};

describe("options", () => {
  it("decodes registration options", () => {
    const o = decodeCreationOptions(creationJSON);
    expect(view(o.challenge)).toEqual([4, 5, 6]);
    expect(view(o.user.id)).toEqual([1, 2, 3]);
    expect(o.user.name).toBe("a@example.com");
    expect(o.rp).toEqual({ id: "localhost", name: "RouteVPN" });
    expect(o.authenticatorSelection?.residentKey).toBe("required");
    expect(o.attestation).toBe("none");
    expect(o.excludeCredentials).toHaveLength(1);
    expect(view(o.excludeCredentials![0]!.id)).toEqual([9, 10]);
    expect(o.excludeCredentials![0]!.transports).toEqual(["internal", "hybrid"]);
  });

  it("decodes sign-in options without a credential list (discoverable)", () => {
    const o = decodeRequestOptions({ challenge: "BAUG", rpId: "localhost", userVerification: "required", timeout: 300000 });
    expect(view(o.challenge)).toEqual([4, 5, 6]);
    expect(o.rpId).toBe("localhost");
    expect(o.userVerification).toBe("required");
    expect(o.allowCredentials).toBeUndefined();
  });

  it("decodes a credential list in sign-in options", () => {
    const o = decodeRequestOptions({ challenge: "BAUG", allowCredentials: [{ type: "public-key", id: "CQo" }] });
    expect(view(o.allowCredentials![0]!.id)).toEqual([9, 10]);
  });

  it("refuses options without the binary fields", () => {
    expect(() => decodeCreationOptions({ ...creationJSON, challenge: undefined })).toThrow(TypeError);
    expect(() => decodeCreationOptions({ ...creationJSON, user: undefined })).toThrow(TypeError);
    expect(() => decodeRequestOptions({})).toThrow(TypeError);
    expect(() => decodeRequestOptions({ challenge: "BAUG", allowCredentials: "x" })).toThrow(TypeError);
  });

  it("prefers the browser's own parser when it has one", () => {
    const parseCreationOptionsFromJSON = vi.fn(() => ({ native: "create" }));
    const parseRequestOptionsFromJSON = vi.fn(() => ({ native: "get" }));
    vi.stubGlobal("PublicKeyCredential", Object.assign(function PublicKeyCredential() {}, { parseCreationOptionsFromJSON, parseRequestOptionsFromJSON }));
    expect(creationOptions(creationJSON)).toEqual({ native: "create" });
    expect(requestOptions({ challenge: "BAUG" })).toEqual({ native: "get" });
    expect(parseCreationOptionsFromJSON).toHaveBeenCalledWith(creationJSON);
  });

  it("converts by hand when the browser has no parser", () => {
    vi.stubGlobal("PublicKeyCredential", function PublicKeyCredential() {});
    expect(view(creationOptions(creationJSON).challenge)).toEqual([4, 5, 6]);
    expect(view(requestOptions({ challenge: "BAUG" }).challenge)).toEqual([4, 5, 6]);
  });
});

const buf = (...b: number[]) => bytes(...b).buffer;

function attestationCredential(): PublicKeyCredential {
  return {
    id: "CQo",
    rawId: buf(9, 10),
    type: "public-key",
    authenticatorAttachment: "platform",
    getClientExtensionResults: () => ({ credProps: { rk: true } }),
    response: {
      clientDataJSON: buf(1),
      attestationObject: buf(2),
      getTransports: () => ["internal", "hybrid"],
      getAuthenticatorData: () => buf(3),
      getPublicKey: () => buf(4),
      getPublicKeyAlgorithm: () => -7,
    },
  } as unknown as PublicKeyCredential;
}

function assertionCredential(userHandle: ArrayBuffer | null): PublicKeyCredential {
  return {
    id: "CQo",
    rawId: buf(9, 10),
    type: "public-key",
    authenticatorAttachment: null,
    getClientExtensionResults: () => ({}),
    response: { clientDataJSON: buf(1), authenticatorData: buf(3), signature: buf(5), userHandle },
  } as unknown as PublicKeyCredential;
}

describe("credentials", () => {
  it("serialises a registration as toJSON() does", () => {
    expect(encodeCredential(attestationCredential())).toEqual({
      id: "CQo",
      rawId: "CQo",
      type: "public-key",
      authenticatorAttachment: "platform",
      clientExtensionResults: { credProps: { rk: true } },
      response: {
        clientDataJSON: "AQ",
        attestationObject: "Ag",
        transports: ["internal", "hybrid"],
        authenticatorData: "Aw",
        publicKey: "BA",
        publicKeyAlgorithm: -7,
      },
    });
  });

  it("serialises a sign-in as toJSON() does", () => {
    expect(encodeCredential(assertionCredential(buf(7)))).toEqual({
      id: "CQo",
      rawId: "CQo",
      type: "public-key",
      clientExtensionResults: {},
      response: { clientDataJSON: "AQ", authenticatorData: "Aw", signature: "BQ", userHandle: "Bw" },
    });
    expect(encodeCredential(assertionCredential(null)).response).not.toHaveProperty("userHandle");
  });

  it("uses the credential's own toJSON() when it works", () => {
    const c = { ...assertionCredential(buf(7)), toJSON: () => ({ own: true }) } as unknown as PublicKeyCredential;
    expect(credentialJSON(c)).toEqual({ own: true });
  });

  it("falls back to its own serialisation when toJSON() throws", () => {
    const c = {
      ...assertionCredential(buf(7)),
      toJSON: () => {
        throw new TypeError("Illegal invocation");
      },
    } as unknown as PublicKeyCredential;
    expect(credentialJSON(c)).toMatchObject({ id: "CQo", response: { signature: "BQ" } });
  });
});

const domError = (name: string) => Object.assign(new Error(name), { name });

describe("failures", () => {
  it("tells a cancelled prompt from other failures", () => {
    expect(passkeyFailure(domError("NotAllowedError")).kind).toBe("cancelled");
    expect(passkeyFailure(domError("AbortError")).kind).toBe("cancelled");
    expect(passkeyFailure(domError("InvalidStateError")).kind).toBe("exists");
    expect(passkeyFailure(domError("SecurityError")).kind).toBe("failed");
    expect(passkeyFailure(new TypeError("bad")).kind).toBe("failed");
    expect(passkeyFailure("weird").kind).toBe("failed");
    const e = new PasskeyError("exists");
    expect(passkeyFailure(e)).toBe(e);
  });

  it("runs a registration through navigator.credentials", async () => {
    const create = vi.fn(async () => attestationCredential());
    vi.stubGlobal("navigator", { credentials: { create, get: vi.fn() } });
    const out = (await createPasskey(creationJSON)) as unknown as { response: { attestationObject: string } };
    expect(out.response.attestationObject).toBe("Ag");
    const arg = (create.mock.calls[0] as unknown as [CredentialCreationOptions])[0];
    expect(view(arg.publicKey!.challenge)).toEqual([4, 5, 6]);
  });

  it("turns a cancelled sign-in into a quiet PasskeyError", async () => {
    vi.stubGlobal("navigator", { credentials: { create: vi.fn(), get: vi.fn(async () => Promise.reject(domError("NotAllowedError"))) } });
    await expect(getPasskey({ challenge: "BAUG" })).rejects.toMatchObject({ name: "PasskeyError", kind: "cancelled" });
  });

  it("treats a null answer as cancelled and bad options as failed", async () => {
    vi.stubGlobal("navigator", { credentials: { create: vi.fn(), get: vi.fn(async () => null) } });
    await expect(getPasskey({ challenge: "BAUG" })).rejects.toMatchObject({ kind: "cancelled" });
    await expect(getPasskey({})).rejects.toMatchObject({ kind: "failed" });
  });
});

describe("support and device names", () => {
  it("needs PublicKeyCredential", () => {
    vi.stubGlobal("PublicKeyCredential", undefined);
    expect(passkeysSupported()).toBe(false);
    vi.stubGlobal("PublicKeyCredential", function PublicKeyCredential() {});
    vi.stubGlobal("navigator", { credentials: { create: () => null, get: () => null } });
    expect(passkeysSupported()).toBe(true);
  });

  it.each([
    ["Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 Version/18.0 Mobile/15E148 Safari/604.1", 5, "iphone"],
    ["Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 Version/18.0 Safari/605.1.15", 5, "ipad"],
    ["Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 Version/18.0 Safari/605.1.15", 0, "mac"],
    ["Mozilla/5.0 (Linux; Android 15; Pixel 8) AppleWebKit/537.36 Chrome/131.0 Mobile Safari/537.36", 5, "androidPhone"],
    ["Mozilla/5.0 (Linux; Android 15; SM-X710) AppleWebKit/537.36 Chrome/131.0 Safari/537.36", 5, "androidTablet"],
    ["Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/131.0 Safari/537.36", 0, "windows"],
    ["Mozilla/5.0 (X11; CrOS x86_64 14541.0.0) AppleWebKit/537.36 Chrome/131.0 Safari/537.36", 0, "chromebook"],
    ["Mozilla/5.0 (X11; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0", 0, "linux"],
    ["curl/8.0", 0, null],
  ] as const)("%s (touch points %s) → %s", (ua, touch, kind) => {
    expect(deviceKind(ua, touch)).toBe(kind);
  });
});
