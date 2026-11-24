# Token Security

- **Status:** Design for Phase 2 (no tokens are issued in Phase 1).

## Access tokens (JWT)

- Algorithm: **EdDSA (Ed25519)**. Verification pins the algorithm. `none`
  and HMAC algorithms are rejected.
- Required claims: `iss`, `aud`, `sub`, `sid`, `iat`, `nbf`, `exp`, `jti`.
  Lifetime is 15 minutes. Allowed skew is 30 seconds.
- Keys: a key ring loaded from files (`JWT_SIGNING_KEYS_FILE`). Each key has a
  `kid`. Exactly one key is *active* for signing. All non-expired keys
  verify.
- Rotation: add the new key as verify-only, deploy, promote it to active,
  then remove the old key once access tokens signed with it have expired
  (≥ 15 minutes later).
- Tokens carry roles for coarse checks. Sensitive operations re-check the
  database (account status, permission revocation).

## Refresh tokens

- 256 bits from `crypto/rand`, base64url, opaque (not JWTs).
- Stored as SHA-256 (high-entropy input, so a slow hash is unnecessary).
  The plaintext is never stored or logged.
- **Rotation on every use.** The old token is marked `used_at`, and its
  successor shares the `family_id`.
- **Reuse detection:** presenting a used token revokes the whole family and
  its session, records an audit event, and sends a security notification.
- A concurrent refresh with the same token: the row lock (`FOR UPDATE`) lets
  exactly one request succeed. The loser is treated as reuse only if it
  arrives after a grace window (2 s), which tolerates client retry races
  without opening a replay hole.
- Lifetime: 30 days sliding, 90 days absolute per session.

## Other single-use tokens

Password reset, email verification and node enrolment tokens are 256-bit
random values, stored hashed, single use, and short-lived (reset 30 min,
verification 24 h, enrolment 1 h). They are compared in constant time.
Reset and verification links put the token in the URL. That is acceptable
because neither the API nor Nginx logs query strings (verified by tests),
and the token is invalidated on first use.

## Client storage (Android)

Access tokens are kept in memory only. Refresh tokens live in
EncryptedSharedPreferences backed by the Android Keystore. They are never
written to logs or backups (`android:allowBackup=false` for that store).
