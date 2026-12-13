# ADR-0007: Client-generated WireGuard/AWG keys

- **Status:** Superseded in part by [ADR-0034](0034-core-held-device-keys.md)
  (2026-12-12): the Core may generate a device's key and keep it sealed;
  devices that bring their own key still follow this ADR.
- **Date:** 2026-11-24

## Context

A server that holds client private keys can impersonate clients and is a
high-value target.

## Decision

- The Android client generates its Curve25519 key pair locally and keeps
  the private key in the Android Keystore-backed storage.
- Device registration (Phase 3) accepts **only the public key**: 32 bytes,
  base64, validated, and rejected if it is the all-zero or a low-order
  point. The Core stores public keys in `device_keys` and distributes them
  to nodes.
- The Core-generated client configuration omits `PrivateKey`. The client
  inserts its own.
- Key rotation means registering a new public key. The old key is revoked
  on the node through a `RevokePeer` job.
- Request validation rejects any payload field named like a private key, and
  the logger redacts `private_key` keys.

## Consequences

- A database breach cannot decrypt or impersonate client tunnels.
- "Lost key" recovery is re-registration, not export.
- Pre-shared keys (if used later) must also be client- or node-generated and
  must never be logged.

## Alternatives considered

- **Server-generated keys delivered over TLS:** simpler for clients, but
  violates the security requirement. Rejected.
