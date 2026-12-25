# Device Management

- **Status:** Implemented (Phase 3). Code: `internal/devices`; revocation
  outbox: `internal/provisioning/outbox.go`.
- **Purpose:** Register client devices and their keys, and enforce device
  limits.

## Keys

A device gets its X25519 key pair in one of two ways:

- **Core-held** ([ADR-0034](../architecture/architecture-decisions/0034-core-held-device-keys.md)):
  the request has no `public_key`; the Core generates the pair and keeps the
  private key sealed, so the configuration can be shown again at any time
  (see [Core-held keys](#core-held-keys)). The dashboard always does this.
- **Device-held** ([ADR-0007](../architecture/architecture-decisions/0007-client-generated-keys.md)):
  the client generates the pair and sends only the public key; the private
  key never leaves the device.

The API never accepts a private key: a request with a `private_key` field is
rejected like any unknown field (422), and the logger redacts such keys.

A public key must be (`devices.ParsePublicKey`):

- exactly 32 bytes in standard, padded base64 (44 characters, the WireGuard
  format);
- **canonical**: the top bit clear and the value below 2²⁵⁵−19, so the same
  point cannot be registered twice under different encodings;
- **not a low-order point** (including all zeros): detected with Go's
  `crypto/ecdh`, which refuses an X25519 exchange that yields the all-zero
  output. Tested against 0, 1, p−1, the two order-8 points, and non-canonical
  encodings.

A key is **unique forever**: it cannot be registered again by anyone, not
even after revocation (full unique index). A device has at most one active
key.

## Rules

- **Registration requires an active subscription** whose period has not
  ended (`403 subscription_required`) and stays within its device limit
  (`409 device_limit_reached`). A card account
  ([ADR-0031](../architecture/architecture-decisions/0031-scratch-cards-and-email-sign-in-codes.md))
  has its plan's limit too (amendment of 2026-12-18). The subscription row is locked `FOR UPDATE`
  while devices are counted and inserted, so concurrent registrations cannot
  exceed the limit (12 concurrent requests against a limit of 3 register
  exactly 3, tested). Suspended or lapsed subscriptions do not entitle.
- If a new subscription has a lower limit than the devices already
  registered, existing devices stay; new ones are refused until the count is
  below the limit.
- **Key rotation** replaces the key; the old key is revoked (`rotated`) and
  its peers are queued for removal. It does not require a subscription.
- **Revocation** by the owner or an administrator revokes the device and its
  key and queues peer removal; revoking again is a no-op. Revoked devices
  cannot be renamed or rotated.
- A user sees only their own devices; another user's device ID is
  `404 not_found`. Administrators follow the privilege hierarchy.
- Rate limits (Valkey, fail closed): 10 registrations and 10 key rotations
  per hour per account.
- Locking order: user row (shared for the owner, exclusive for
  administrators), then the subscription or device row, audit last.

## Account lifecycle

Hooks called by the users module in its transaction:

- **Account suspended:** a user-level `vpn.revoke_peers` job; devices stay
  registered.
- **Account deleted:** every device is revoked (`account_deleted`), its name
  is replaced with `deleted device` and its app version cleared; public keys
  are kept so they can never be reused; a user-level revocation job is
  queued. The devices' last address and location (`last_*`) are cleared and
  the account's connect history (`device_connections`) is deleted
  ([ADR-0049](../architecture/architecture-decisions/0049-client-ip-and-location-records.md)).

## Connect history and last location

Every successful `POST /api/v1/vpn/connect` records, in its own
transaction after the device lock (`devices.RecordConnect`):

- on the device: `last_ip`, `last_via_node`, and, only when the request
  has a recordable location, `last_country`, `last_city`, `last_lat` /
  `last_lon` (rounded to 0.1°, only from Cloudflare's coordinates) and
  `last_location_at`;
- one `device_connections` row: address, `via_node`, country, city, the
  requested region (NULL for Auto), scope, the answering node and region.

A failed connect records nothing. A request from one of the nodes'
addresses (the device's own tunnel) keeps the IP and drops the location;
Auto placement then falls back to the device's last known point or
country when it is at most 7 days old. Retention
(`RETENTION_DEVICE_CONNECTIONS_DAYS`, default 180) deletes old history and
clears the device's last address and location once nothing newer
remains.

## Revocation outbox

Phase 3 implements the producer side: every change that must remove access enqueues a
`vpn.revoke_peers` job **in the same transaction** (it exists if and only if
the change commits), on the dedicated queue `provisioning`, priority 50:

| Trigger | Target | Reason |
|---|---|---|
| device revoked (owner or admin) | device | `device_revoked` |
| key rotated | old device key | `key_rotated` |
| subscription suspended | user | `subscription_suspended` |
| subscription cancelled or expired | user | `subscription_ended` |
| account suspended | user | `account_suspended` |
| account deleted | user | `account_deleted` |
| term bandwidth limit reached (Phase 6, [usage](usage.md#enforcement)) | user | `bandwidth_exceeded` |

Since Phase 5 the worker consumes the `provisioning` queue. The handler
revokes the target's live peers that were created before the request, on
every node ([vpn-provisioning.md](vpn-provisioning.md#revocation-fan-out-vpnrevoke_peers)).
Targets without peers, including everything queued before Phase 5, are
done at once.

## API

| Endpoint | Access |
|---|---|
| `GET /api/v1/devices` (`status=active` default, `revoked`, `all`) | owner |
| `POST /api/v1/devices` (Idempotency-Key) | owner, active subscription |
| `GET`, `PATCH` (name, app version), `DELETE` (revoke) `/api/v1/devices/{id}` | owner |
| `POST /api/v1/devices/{id}/keys` (Idempotency-Key) | owner |
| `GET /api/v1/admin/users/{userID}/devices`, `GET /api/v1/admin/devices/{id}` | `devices:read` |
| `POST /api/v1/admin/devices/{id}/revoke` | `devices:revoke` |
| `GET /api/v1/devices/{id}/connections` (cursor) | owner |
| `GET /api/v1/admin/devices/{id}/connections` (cursor) | `devices:read` |

`last_seen_at` is the latest handshake reported for any of the device's
peers (session telemetry, [sessions.md](sessions.md)). It stays null until
the device first connects. The device views also carry `last_ip`,
`last_via_node`, `last_country`, `last_city` and `last_location_at`;
`last_lat` / `last_lon` are never returned. `vpn_ip`, `vpn_country` and
`vpn_seen_at` say where the tunnel itself came from
([ADR-0058](../architecture/architecture-decisions/0058-vpn-connection-origin.md)):
the latest address of the device's latest session that has one, and that
session's latest handshake. Nothing of it is copied to `devices`; it goes
with the session, and deleting the account erases it
([sessions.md](sessions.md#where-a-connection-comes-from)).

Resellers see none of this. Staff follow the session hierarchy: for an
account holding permissions the reader lacks, the admin device views carry
no address or location and the admin connect history answers `404`. The
answer to `POST /api/v1/admin/devices/{id}/revoke` carries none either for
staff who hold `devices:revoke` but not `devices:read`.

## Audit and metrics

Audit: `devices.registered`, `devices.updated`, `devices.key_rotated`,
`devices.revoked`, `admin.device_revoked`. Metric:
`routevpn_device_events_total{event}` (`registered`, `key_rotated`,
`revoked`).

## Tests

`internal/devices/devices_test.go`: key validation (valid random keys,
encodings, low-order and non-canonical points), registration rules, the
limit under concurrency, key reuse, rotation and revocation with their
jobs, ownership isolation, admin hierarchy, account suspension and deletion
hooks, fail-closed rate limits. HTTP and e2e flows in
`internal/app/api/entitlement_integration_test.go` and
`tests/e2e/entitlement_test.go`.

## Core-held keys

[ADR-0034](../architecture/architecture-decisions/0034-core-held-device-keys.md).
Code: `internal/devices/sealed.go`, `internal/devices/rotate.go`,
`internal/vpn` (`DeviceConfig`); migration `00034_device_private_keys`.

- **Generation.** `Register`, `RegisterTx` (card activation) and `RotateKey`
  with an empty public key generate a key pair with `crypto/rand`, clamped
  as `wg genkey` does. The public key passes the same checks as a client's.
- **Sealing.** `device_keys.private_key_sealed` = nonce ‖ AES-256-GCM
  ciphertext ‖ tag (60 bytes), under HKDF-SHA-256(`AUTH_TOTP_ENCRYPTION_KEY`,
  `routevpn device private keys v1`), with the key row's ID as additional
  data. The private key is cleared from memory after sealing and after each
  use. The device's `private_key_stored` field says whether the Core holds
  the current key's private key.
- **Disclosure.** `GET /api/v1/devices/{deviceID}/config` returns the
  active connection's configuration with a `PrivateKey` line, for the
  caller's own device only (another user's device is 404). It is `409
  config_unavailable` while the device has no active connection, or when the
  key is device-held. Each response is audited as `devices.config_viewed`
  (device, connection and key IDs; never the key). No staff or reseller
  endpoint returns a private key.
- **Fleet network profile.** `GET /api/v1/devices/{deviceID}/network`
  (ADR-0048, [vpn-provisioning.md](vpn-provisioning.md#fleet-profile))
  returns the device's fleet address and the fleet servers it may use,
  never a private key. Owner only like the configuration; another
  account's device and a device without a profile are both `404`.
- **Wiping.** The trigger `device_keys_wipe_revoked_private_key` clears the
  sealed key whenever a key row is revoked (rotation, device revocation,
  account deletion, any binary), and the CHECK
  `device_keys_revoked_private_key_wiped` keeps it so.
- **Secret rotation.** `admin rotate-totp-key` re-seals every stored key
  in the same transaction as TOTP secrets and card numbers
  ([key-rotation.md](../operations/key-rotation.md)).
- **Audit.** `devices.registered` and `devices.key_rotated` record
  `key_custody` (`core` or `device`).

