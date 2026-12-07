import { x25519 } from "@noble/curves/ed25519.js";

const b64 = (u: Uint8Array) => btoa(String.fromCharCode(...u));

/**
 * A WireGuard/AmneziaWG key pair generated in the browser (ADR-0007: keys
 * are generated on the client). The private key is never sent anywhere and
 * never stored: it lives only as long as the page that shows the config.
 */
export function generateKeyPair(): { privateKey: string; publicKey: string } {
  const sk = crypto.getRandomValues(new Uint8Array(32));
  // RFC 7748 clamping, as `wg genkey` does.
  sk[0]! &= 248;
  sk[31]! &= 127;
  sk[31]! |= 64;
  const pk = x25519.getPublicKey(sk);
  const out = { privateKey: b64(sk), publicKey: b64(pk) };
  sk.fill(0);
  return out;
}

/** Inserts the PrivateKey line into the server's config text (which has none). */
export function withPrivateKey(text: string, privateKey: string): string {
  return text.replace(/^\[Interface\]\r?\n/m, `[Interface]\nPrivateKey = ${privateKey}\n`);
}

/** A safe file name for the config ("routevpn-laptop.conf"). */
export function confFileName(deviceName: string): string {
  const slug = deviceName
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .slice(0, 15)
    .replace(/^-+|-+$/g, "");
  return `routevpn${slug ? "-" + slug : ""}.conf`;
}

export function download(name: string, text: string) {
  const url = URL.createObjectURL(new Blob([text], { type: "text/plain" }));
  const a = Object.assign(document.createElement("a"), { href: url, download: name });
  a.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}
