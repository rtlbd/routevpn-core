# Threat Model

Method: STRIDE per trust boundary (see [security-architecture.md](../architecture/security-architecture.md)).
Status: **M** = mitigated in code today, **P** = planned (phase noted),
**A** = accepted risk.

## Assets

User credentials and sessions. Subscription and payment records. Device
public keys and peer assignments (privacy: who uses which node). Node
identities and certificates. 3x-ui credentials (node-local). Signing keys
(JWT, CA). Audit trail. Service availability.

## Assumptions

- The Docker host and its operators are trusted. Host compromise is out of
  scope beyond defence in depth (non-root, read-only containers).
- PostgreSQL backups are stored encrypted with restricted access.
- VPN nodes are **semi-trusted**: they may be seized or compromised. A
  compromised node must not be able to affect other nodes or the Core
  beyond its own peers.

## Threats

| # | Boundary | Threat (STRIDE) | Mitigation | Status |
|---|---|---|---|---|
| T1 | Internet → API | Credential stuffing / brute force (S) | Edge per-IP rate limit. Per-account and per-IP counters with lockout. Argon2id slows offline cracking. | M (edge), P2 |
| T2 | Internet → API | Token theft and replay (S) | 15-min access tokens. Refresh rotation with reuse detection revokes the family. TLS only, HSTS. | P2 |
| T3 | Internet → API | IP spoofing via X-Forwarded-For to evade limits or poison audit (S/R) | Nginx overwrites XFF. The API trusts XFF only from `HTTP_TRUSTED_PROXIES` and walks right to left. | **M** (tested) |
| T4 | Internet → API | Injection (SQL, header, log) (T) | Parameterised SQL only. Request and correlation IDs restricted to `[A-Za-z0-9._:-]`. JSON logs. | **M** |
| T5 | Internet → API | Mass assignment / unexpected fields (T) | Strict decoding rejects unknown fields. Separate DTOs. | **M** |
| T6 | Internet → API | Information disclosure through errors or probes (I) | Generic `internal_error`. Readiness shows names only. `/metrics` and `/readyz` hidden at the edge. `server_tokens off`. | **M** (tested) |
| T7 | Logs | Secrets in logs (I) | Key-based redaction, `config.Secret`, no query strings in API or Nginx logs. | **M** (tested, incl. e2e leak probe) |
| T8 | Internet → API | DoS via large or slow requests (D) | Body limits (Nginx and API), header/read/write timeouts, per-request deadline, `limit_conn`, statement timeout. | **M** |
| T9 | API | Horizontal or vertical privilege escalation (E) | RBAC + resource-level checks, deny by default, route-permission coverage test. | P2 |
| T10 | Client → API | Forged payment or subscription status (T) | Status derived only from verified provider webhooks or API lookups. Client input ignored. | P6 |
| T11 | Core ↔ Agent | Rogue node / node impersonation (S) | mTLS with node-unique certs. Fingerprint ↔ node binding. Single-use enrolment tokens. Short-lived certs and a denylist. | P4 |
| T12 | Core ↔ Agent | Compromised node escalates (E) | The Agent can affect only its own peers. The Core validates every event against that node's peers. No Core credentials on the node beyond its own cert. | P4 |
| T13 | Node | 3x-ui panel exposed (I/E) | Bound to localhost. Credentials stay node-local. The Agent is the only client. Firewall guidance. | P5 |
| T14 | Data | Client private key exposure (I) | Never received or stored (ADR-0007). | Design, enforced P3 |
| T15 | Data | Audit tampering (T/R) | Append-only grants, UPDATE/DELETE trigger, hash chain, verification job. | P2 |
| T16 | Queue | Duplicate side effects from retries (T) | At-least-once queue with idempotent handlers, idempotency keys, generation fencing. | **M** (queue), P5 (handlers) |
| T17 | Supply chain | Vulnerable or malicious dependency or image (T/E) | Pinned toolchain and images, `go mod verify`, govulncheck, Trivy, Dependabot, distroless runtime. | **M** |
| T18 | Containers | Container breakout impact (E) | Non-root, read-only FS, `cap_drop: ALL`, `no-new-privileges`, internal backend network in production. | **M** |
| T19 | Valkey | Cache poisoning or data loss (T/D) | Password required (production), not internet-exposed, no business-critical data. | **M** |
| T20 | Vouchers | Code guessing (S) | 128-bit codes, hashed storage, rate-limited redemption. | P6 |

## Residual and accepted risks

- **A1:** Single-host deployment is a single point of failure (Phase 7 HA).
- **A2:** In-container PostgreSQL and Valkey traffic is plaintext on a
  private Docker network (`DATABASE_ALLOW_INSECURE=true` must be set
  explicitly in production). Use TLS when the database is remote.
- **A3:** Valkey's password is visible in `docker inspect` on the host when
  passed via the compose command line. Use an ACL file mounted as a secret
  in production.

Review this model at the start of each phase and whenever a new trust
boundary appears.
