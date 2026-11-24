# Authentication & Identity

- **Status:** Planned (Phase 2). No code yet. The package boundary is reserved at `internal/auth`.
- **Purpose:** Prove who a caller is and issue and revoke credentials.

This is the design baseline. It will be refined into a detailed design at the start of its phase and must be updated whenever the implementation diverges.

## Scope

- Registration with email + password (email verification required before VPN access)
- Login and logout. Logout revokes the session's refresh-token family.
- Password hashing with **Argon2id** (`m=64 MiB, t=3, p=2`, 16-byte salt, 32-byte key; parameters stored in the PHC string so they can be raised later; rehash on login when parameters change)
- Short-lived JWT access tokens (EdDSA/Ed25519, 15 min, `kid` header for key rotation)
- Rotating opaque refresh tokens (256-bit random, stored as SHA-256 hash, single use, family-based **reuse detection** that revokes the whole family)
- Password reset and email verification with single-use, hashed, expiring tokens
- Optional TOTP 2FA (RFC 6238) with hashed recovery codes
- Session listing and remote revocation
- Brute-force protection: per-account and per-IP counters in Valkey with progressive delays. Account lockout is recorded in PostgreSQL.
- Account suspension check on every token refresh

## Data model

Tables (final columns are defined in the phase's migration and recorded in [schema-reference.md](../database/schema-reference.md)):

- users (credentials columns)
- `user_sessions`
- `refresh_tokens`
- `password_reset_tokens`
- `email_verification_tokens`
- `user_totp`

## Invariants and security rules

- Passwords, tokens and OTP codes are never logged (logger redaction plus review).
- Refresh tokens are stored only as hashes. Presenting a rotated token revokes its family.
- Login error messages do not reveal whether an account exists.
- Constant-time comparison of all secrets.
- Suspended accounts cannot refresh. Access tokens expire within 15 minutes.

## API surface (planned)

- `POST /api/v1/auth/register`
- `POST /api/v1/auth/login`
- `POST /api/v1/auth/refresh`
- `POST /api/v1/auth/logout`
- `POST /api/v1/auth/password/forgot`
- `POST /api/v1/auth/password/reset`
- `POST /api/v1/auth/email/verify`
- `POST /api/v1/auth/2fa/enroll|verify|disable`
- `GET/DELETE /api/v1/profile/sessions`

## Background jobs

- SendNotification (verification and reset emails)
- CleanupExpiredSessions

All jobs use the durable queue ([ADR-0003](../architecture/architecture-decisions/0003-postgresql-job-queue.md)) and must be idempotent.

## Required tests

- Argon2id hash/verify and parameter upgrade
- refresh rotation and reuse detection (family revocation)
- concurrent refresh race (exactly one succeeds)
- lockout thresholds
- token expiry and clock skew
- no secret appears in logs

Plus authorization tests for every endpoint and documentation of all endpoints in OpenAPI.
