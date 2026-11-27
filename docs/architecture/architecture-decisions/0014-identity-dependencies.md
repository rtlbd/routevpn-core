# ADR-0014: Identity dependencies

- **Status:** Accepted
- **Date:** 2026-11-27

## Context

Phase 2 needs password hashing, JWT signing and verification, TOTP and
symmetric encryption. Each dependency is attack surface and maintenance;
cryptographic code should come from well-reviewed sources.

## Decision

| Need | Choice |
|---|---|
| Argon2id | `golang.org/x/crypto/argon2` (Go team) |
| JWT (EdDSA) | `github.com/golang-jwt/jwt/v5`, with the algorithm pinned to EdDSA and issuer, audience and expiry required |
| Ed25519, AES-256-GCM, SHA-256, HMAC-SHA1 | Go standard library |
| TOTP (RFC 6238) and recovery codes | implemented in `internal/auth/totp.go` (about 60 lines on top of `crypto/hmac`), tested against the RFC 6238 vectors |
| SMTP | standard library `net/smtp` with mandatory STARTTLS by default |

## Consequences

- Two new modules (`golang-jwt/jwt/v5`, `golang.org/x/crypto`), both pinned
  in `go.mod`, verified by `go mod verify` and scanned by govulncheck.
- Owning the TOTP code means owning its correctness; the RFC vectors, replay
  and skew tests cover it.
- `net/smtp` is frozen upstream but sufficient for a single relay; replacing it
  later only touches `internal/platform/mail`.

## Alternatives considered

- **A TOTP library (e.g. pquerna/otp):** more features than needed (HOTP,
  QR rendering) and another dependency for a small, well-specified algorithm.
- **go-jose / lestrrat-go/jwx:** larger APIs (JWE, JWKS) that Phase 2 does not
  need.
- **bcrypt:** not memory-hard; Argon2id is the current recommendation (OWASP).
