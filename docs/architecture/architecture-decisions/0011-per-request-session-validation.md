# ADR-0011: Validate the session on every request

- **Status:** Accepted
- **Date:** 2026-11-27

## Context

Access tokens are JWTs so that they can be verified without shared state.
A purely stateless check means that logout, session revocation, suspension,
deletion and role changes take effect only when the token expires (15
minutes). For a VPN control plane where staff suspend abusive accounts and
users revoke stolen devices, a 15-minute window is too long, and permissions
embedded in the token would be stale for the same period.

## Decision

- Access tokens carry identity only (`sub`, `sid`), no roles or permissions.
- `Authenticate` verifies the signature and claims, then loads the session and
  account in one indexed query (session active, not expired, belonging to the
  token's subject; account `active` or `pending_verification`) and the
  account's permissions in a second query, on **every** authenticated request.
- `last_seen_at` is written at most every 5 minutes to keep reads read-only.
- Refresh tokens remain opaque and single use; the JWT stays useful as a
  tamper-proof carrier of the session ID and a cheap first filter (invalid
  signatures never reach the database).

## Consequences

- Revocation, suspension and permission changes are immediate (tested).
- Two small primary-key/index lookups per authenticated request. At Phase 2
  scale this is negligible next to the request's own work; if it becomes
  significant, a short-lived (seconds) cache keyed by session ID can be added
  without changing the API.
- The API cannot authenticate requests while PostgreSQL is down. It cannot do
  useful work then anyway, and readiness already reports it.
- A forged access token (stolen signing key) still needs an existing session
  ID of the same user, which limits the blast radius of a key leak.

## Alternatives considered

- **Stateless JWT with roles, plus a revocation list in Valkey:** two sources
  of truth, and a Valkey outage would silently disable revocation.
- **Opaque access tokens looked up in the database:** equivalent cost, but
  loses the signature pre-filter and the standard bearer format clients expect.
- **Short (1–2 minute) JWTs without checks:** more refresh traffic and still a
  revocation window.
