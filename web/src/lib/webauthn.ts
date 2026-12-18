/*
 * Passkeys (WebAuthn, ADR-0043) in the browser.
 *
 * The API sends the ceremony options in their JSON form (binary fields in
 * base64url) and takes the authenticator's answer back in the same form.
 * Browsers with WebAuthn Level 3 convert both ways themselves
 * (parseCreationOptionsFromJSON / parseRequestOptionsFromJSON / toJSON); the
 * rest get the same conversion done here.
 *
 * Nothing here logs, stores or caches options or credentials: they live in
 * local variables for the length of one request.
 */

export type JSONObject = Record<string, unknown>;

/**
 * The contract types the options and the credential as free-form objects
 * (the browser's JSON form of WebAuthn structures).
 */
export type Wire = Record<string, unknown>;

/**
 * Whether this browser can use passkeys at all. PublicKeyCredential exists
 * only in a secure context (HTTPS or localhost) of a browser with WebAuthn;
 * without it the passkey controls are hidden.
 */
export function passkeysSupported(): boolean {
  return (
    typeof window !== "undefined" &&
    typeof window.PublicKeyCredential === "function" &&
    typeof navigator !== "undefined" &&
    typeof navigator.credentials?.create === "function" &&
    typeof navigator.credentials.get === "function"
  );
}

// ---------------------------------------------------------------------------
// base64url (RFC 4648 §5, no padding)

export function toBase64url(data: ArrayBuffer | ArrayBufferView): string {
  const bytes = ArrayBuffer.isView(data) ? new Uint8Array(data.buffer, data.byteOffset, data.byteLength) : new Uint8Array(data);
  let bin = "";
  for (let i = 0; i < bytes.length; i += 0x8000) bin += String.fromCharCode(...bytes.subarray(i, i + 0x8000));
  return btoa(bin).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

export function fromBase64url(s: string): ArrayBuffer {
  if (!/^[A-Za-z0-9_-]*={0,2}$/.test(s) || s.replace(/=+$/, "").length % 4 === 1) throw new TypeError("not base64url");
  const b64 = s.replace(/=+$/, "").replace(/-/g, "+").replace(/_/g, "/");
  const bin = atob(b64 + "=".repeat((4 - (b64.length % 4)) % 4));
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out.buffer;
}

// ---------------------------------------------------------------------------
// Options: JSON form → what navigator.credentials wants

const isObject = (v: unknown): v is JSONObject => typeof v === "object" && v !== null && !Array.isArray(v);

function str(v: unknown, what: string): string {
  if (typeof v !== "string") throw new TypeError(`passkey options: ${what} missing`);
  return v;
}

function descriptors(v: unknown): PublicKeyCredentialDescriptor[] | undefined {
  if (v === undefined || v === null) return undefined;
  if (!Array.isArray(v)) throw new TypeError("passkey options: credential list is not a list");
  return v.map((d: unknown) => {
    if (!isObject(d)) throw new TypeError("passkey options: bad credential descriptor");
    return { ...d, type: "public-key", id: fromBase64url(str(d.id, "credential id")) } as PublicKeyCredentialDescriptor;
  });
}

/** Registration options, converted by hand (for browsers without Level 3). */
export function decodeCreationOptions(json: JSONObject): PublicKeyCredentialCreationOptions {
  const user = json.user;
  if (!isObject(user)) throw new TypeError("passkey options: user missing");
  const { excludeCredentials, ...rest } = json;
  const out = {
    ...rest,
    challenge: fromBase64url(str(json.challenge, "challenge")),
    user: { ...user, id: fromBase64url(str(user.id, "user id")) },
  } as unknown as PublicKeyCredentialCreationOptions;
  const ex = descriptors(excludeCredentials);
  if (ex) out.excludeCredentials = ex;
  return out;
}

/** Sign-in options, converted by hand (for browsers without Level 3). */
export function decodeRequestOptions(json: JSONObject): PublicKeyCredentialRequestOptions {
  const { allowCredentials, ...rest } = json;
  const out = { ...rest, challenge: fromBase64url(str(json.challenge, "challenge")) } as unknown as PublicKeyCredentialRequestOptions;
  const allow = descriptors(allowCredentials);
  if (allow) out.allowCredentials = allow;
  return out;
}

type PKC = typeof PublicKeyCredential;
const native = (): Partial<PKC> | undefined => (typeof window !== "undefined" ? (window.PublicKeyCredential as PKC | undefined) : undefined);

export function creationOptions(json: JSONObject): PublicKeyCredentialCreationOptions {
  const P = native();
  if (typeof P?.parseCreationOptionsFromJSON === "function") {
    return P.parseCreationOptionsFromJSON(json as unknown as PublicKeyCredentialCreationOptionsJSON);
  }
  return decodeCreationOptions(json);
}

export function requestOptions(json: JSONObject): PublicKeyCredentialRequestOptions {
  const P = native();
  if (typeof P?.parseRequestOptionsFromJSON === "function") {
    return P.parseRequestOptionsFromJSON(json as unknown as PublicKeyCredentialRequestOptionsJSON);
  }
  return decodeRequestOptions(json);
}

// ---------------------------------------------------------------------------
// Credential → JSON form

/** The authenticator's answer serialised by hand, as PublicKeyCredential.toJSON() does. */
export function encodeCredential(c: PublicKeyCredential): JSONObject {
  const r = c.response;
  const response: JSONObject = { clientDataJSON: toBase64url(r.clientDataJSON) };
  if ("attestationObject" in r) {
    const a = r as AuthenticatorAttestationResponse;
    response.attestationObject = toBase64url(a.attestationObject);
    if (typeof a.getTransports === "function") response.transports = a.getTransports();
    if (typeof a.getAuthenticatorData === "function") response.authenticatorData = toBase64url(a.getAuthenticatorData());
    if (typeof a.getPublicKey === "function") {
      const pk = a.getPublicKey();
      if (pk) response.publicKey = toBase64url(pk);
    }
    if (typeof a.getPublicKeyAlgorithm === "function") response.publicKeyAlgorithm = a.getPublicKeyAlgorithm();
  } else {
    const g = r as AuthenticatorAssertionResponse;
    response.authenticatorData = toBase64url(g.authenticatorData);
    response.signature = toBase64url(g.signature);
    if (g.userHandle) response.userHandle = toBase64url(g.userHandle);
  }
  const out: JSONObject = {
    id: c.id,
    rawId: toBase64url(c.rawId),
    type: c.type,
    response,
    clientExtensionResults: typeof c.getClientExtensionResults === "function" ? c.getClientExtensionResults() : {},
  };
  if (c.authenticatorAttachment) out.authenticatorAttachment = c.authenticatorAttachment;
  return out;
}

export function credentialJSON(c: PublicKeyCredential): JSONObject {
  if (typeof c.toJSON === "function") {
    try {
      const j: unknown = c.toJSON();
      if (isObject(j)) return j;
    } catch {
      // Credentials made by some password-manager extensions cannot
      // serialise themselves; do it by hand.
    }
  }
  return encodeCredential(c);
}

// ---------------------------------------------------------------------------
// Ceremonies

/**
 * A ceremony that ended in the browser rather than at the API.
 *   cancelled  the user closed the prompt, or it timed out (NotAllowedError):
 *              nothing to show
 *   exists     this authenticator already holds a passkey for the account
 *              (InvalidStateError on registration)
 *   failed     anything else (bad options, wrong origin, no authenticator)
 */
export class PasskeyError extends Error {
  readonly kind: "cancelled" | "exists" | "failed";
  constructor(kind: PasskeyError["kind"]) {
    super(`passkey ${kind}`);
    this.name = "PasskeyError";
    this.kind = kind;
  }
}

export function passkeyFailure(e: unknown): PasskeyError {
  if (e instanceof PasskeyError) return e;
  const name = typeof e === "object" && e !== null && "name" in e ? (e as { name: unknown }).name : undefined;
  if (name === "NotAllowedError" || name === "AbortError") return new PasskeyError("cancelled");
  if (name === "InvalidStateError") return new PasskeyError("exists");
  return new PasskeyError("failed");
}

const asObject = (v: object): JSONObject => {
  if (!isObject(v)) throw new PasskeyError("failed");
  return v;
};

/** Registers a new passkey with the options from the API; returns the credential for it. */
export async function createPasskey(publicKey: object): Promise<Wire> {
  try {
    const cred = await navigator.credentials.create({ publicKey: creationOptions(asObject(publicKey)) });
    if (!cred) throw new PasskeyError("cancelled");
    return credentialJSON(cred as PublicKeyCredential) as Wire;
  } catch (e) {
    throw passkeyFailure(e);
  }
}

/** Asks the authenticator for a passkey with the options from the API; returns the assertion. */
export async function getPasskey(publicKey: object): Promise<Wire> {
  try {
    const cred = await navigator.credentials.get({ publicKey: requestOptions(asObject(publicKey)) });
    if (!cred) throw new PasskeyError("cancelled");
    return credentialJSON(cred as PublicKeyCredential) as Wire;
  } catch (e) {
    throw passkeyFailure(e);
  }
}

// ---------------------------------------------------------------------------
// A default name for a new passkey

export type DeviceKind = "iphone" | "ipad" | "androidPhone" | "androidTablet" | "mac" | "windows" | "chromebook" | "linux";

/**
 * What kind of device this is, from the user agent, for the default name of
 * a passkey made here. iPadOS reports itself as a Mac; a touch screen tells
 * them apart.
 */
export function deviceKind(ua: string, touchPoints = 0): DeviceKind | null {
  if (/iPhone|iPod/.test(ua)) return "iphone";
  if (/iPad/.test(ua) || (/Macintosh/.test(ua) && touchPoints > 1)) return "ipad";
  if (/Android/.test(ua)) return /Mobile/.test(ua) ? "androidPhone" : "androidTablet";
  if (/CrOS/.test(ua)) return "chromebook";
  if (/Macintosh|Mac OS X/.test(ua)) return "mac";
  if (/Windows/.test(ua)) return "windows";
  if (/Linux/.test(ua)) return "linux";
  return null;
}
