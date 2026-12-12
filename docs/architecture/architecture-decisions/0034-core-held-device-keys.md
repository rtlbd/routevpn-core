# ADR-0034: The Core can generate and keep device keys

- **Status:** Accepted. Supersedes [ADR-0007](0007-client-generated-keys.md)
  in part: devices may still bring their own key.
- **Date:** 2026-12-12

## Context

Under ADR-0007 a device generated its own X25519 key pair and the Core saw
only the public key. The dashboard generated the key in the browser and
showed the configuration **once**. A customer who lost the file or the
phone, or simply wanted the QR code again, had to create a new
configuration.

The product owner asked for the 3x-ui experience: the customer opens the
panel and sees the device's QR code and `.conf` file at any time. 3x-ui
does this by keeping the client's private key on the server. The cost of
re-issuing a configuration for every request was judged higher than the
risk of the Core holding device private keys, if they are encrypted at
rest.

## Decision

- **Two ways to get a key.** `POST /api/v1/devices`,
  `POST /api/v1/devices/{deviceID}/keys` and `POST /api/v1/cards/activate`
  accept `public_key` as before. Without it, the Core generates the key
  pair (`internal/devices.generateKeyPair`, clamped as `wg genkey` does)
  and keeps the private key. The dashboard now always lets the Core
  generate the key. An app may still bring its own key; its private key
  then never reaches the Core, as under ADR-0007.
- **Encrypted at rest.** The private key is stored in
  `device_keys.private_key_sealed`: AES-256-GCM under a key derived from
  `AUTH_TOTP_ENCRYPTION_KEY` with HKDF-SHA-256 (label
  `routevpn device private keys v1`), with the key row's ID as additional
  data, so a sealed key moved to another row does not open. No new secret
  is needed. `admin rotate-totp-key` re-seals these keys with TOTP secrets
  and card numbers, in the same transaction.
- **Shown on request.** `GET /api/v1/devices/{deviceID}/config` returns the
  complete configuration file, `PrivateKey` line included, for the
  caller's own device while it has an active connection. Every response is
  audited as `devices.config_viewed` and sent with `Cache-Control:
  no-store`. A device that holds its own key gets `409 config_unavailable`.
  Staff and resellers cannot read a customer's private key: there is no
  admin endpoint for it; the admin device view shows only
  `private_key_stored`.
- **Wiped when revoked.** A revoked key is never accepted again, so its
  private key is useless. A database trigger clears
  `private_key_sealed` when `revoked_at` is set, whatever code path revokes
  the key (rotation, device revocation, account deletion, an older binary
  during a rolling deploy). A CHECK keeps revoked rows without one.
- **Still never logged.** The logger redacts `private_key` keys, and a
  request that sends a `private_key` field is still rejected (422). The
  configuration response is not stored by the Idempotency-Key store (it is
  a GET).

## Consequences

- **A larger blast radius.** Anyone who obtains both a database copy (or a
  backup) and `AUTH_TOTP_ENCRYPTION_KEY` can decrypt the private keys of
  active devices and impersonate those devices' tunnels. The secret already
  protected TOTP secrets and card numbers; it now protects VPN access too.
  Keep it out of backups, as `docs/security/secrets-management.md` says.
  Revoking a device or giving it a new key ends the exposure for that
  device.
- **A stolen dashboard session can read configurations.** Before, it could
  create a new configuration (which disconnects the real device); now it
  can also read the current one silently. The audit log records each view.
- A customer who lost a phone still revokes the device (or creates a new
  configuration), so the lost phone's configuration stops working.
- The browser no longer needs a curve library (`@noble/curves` removed).
- Devices registered before this change keep their device-held keys
  (`private_key_stored: false`); one "New configuration" moves them to a
  Core-held key.

## Alternatives considered

- **Keep ADR-0007 and re-issue on demand:** the safest, and what the
  dashboard did. Rejected by the product owner as too much friction.
- **A separate encryption secret for device keys:** better isolation, but
  one more secret to provision, back up and rotate on every deployment.
  Rejected for now; the HKDF label keeps the derived key separate, so a
  later move to its own secret needs only a re-seal.
- **Store the complete configuration file:** it would go stale when the
  node's parameters, the DNS or the MTU change. Rejected: the file is
  rendered on each request, and only the private key is stored.
