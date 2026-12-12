# Security Architecture

## Trust zones

```mermaid
flowchart LR
  subgraph Z0[Untrusted: internet]
    C[Clients]
  end
  subgraph Z1[Edge]
    N[Nginx: TLS, rate limit]
  end
  subgraph Z2[Application]
    API[api]
    W[worker]
  end
  subgraph Z3[Data: backend network, no egress in production]
    PG[(PostgreSQL)]
    VK[(Valkey)]
  end
  subgraph Z4[Node: semi-trusted]
    AG[Agent] --> X[3x-ui localhost]
  end
  C -->|TLS 1.2+| N --> API --> PG & VK
  W --> PG
  W <-->|mTLS| AG
```

| Boundary | Control | Status |
|---|---|---|
| Internet → Nginx | TLS 1.2/1.3 (Mozilla intermediate), HSTS, per-IP `limit_req`/`limit_conn`, 1 MiB body limit, `/readyz` and `/metrics` blocked | Implemented (`configs/nginx`) |
| Nginx → API | Forwarding headers overwritten by Nginx. API trusts `X-Forwarded-For` only from `HTTP_TRUSTED_PROXIES`. Request IDs assigned at the edge. | Implemented |
| API request handling | Strict JSON decoding (unknown fields rejected), body limit, per-request deadline, security headers, allow-list CORS without credentials, panic recovery without detail leakage | Implemented |
| AuthN/AuthZ | EdDSA JWT access tokens validated against the session on every request, rotating single-use refresh tokens with reuse detection, optional TOTP (required for staff), RBAC with per-route permissions and service-level hierarchy checks, fail-closed rate limits | Implemented (Phase 2) |
| API → PostgreSQL / Valkey | Credentials from env or `_FILE` secrets. `sslmode` enforced in production unless explicitly waived. Valkey password required in production. | Implemented |
| Core ↔ Agent | Mutual TLS 1.3 with node-unique certificates from the private RouteVPN PKI, per-call certificate checks against the database, Agents pin the RouteVPN root ([ADR-0017](architecture-decisions/0017-node-gateway-and-node-pki.md)) | **Implemented** (Phase 4) |
| Agent → 3x-ui | Localhost only. Credentials stay on the node. | Phase 5 |
| Containers | Non-root (UID 65532), read-only root FS, `cap_drop: ALL`, `no-new-privileges`, distroless runtime | Implemented |
| Supply chain | Pinned toolchain and images, `go mod verify`, govulncheck, Trivy, Dependabot | Implemented |

## Data protection rules

- **Never logged:** passwords, tokens, cookies, private keys, DSNs, OTPs.
  Enforced by key-based redaction in `internal/platform/logger` and by the
  `config.Secret` type. Access logs record the path only, never query
  strings, in both the API and Nginx (verified by e2e).
- **Never stored in clear:** client private keys. A device either keeps
  its own (the Core accepts its public key only) or the Core generates it
  and stores it sealed with AES-256-GCM (ADR-0034).
  Passwords are stored as Argon2id, refresh/e-mail/MFA tokens and recovery
  codes as SHA-256, TOTP secrets encrypted with AES-256-GCM.
- **Never trusted from clients:** payment status, subscription status, client
  IP (unless relayed by a trusted proxy), request IDs (assigned at the edge).
- **Never exposed:** internal error details. Unknown errors become a generic
  `internal_error`, and details go to logs with the request ID. Readiness
  responses show only check names and ok/fail.

## Audit

Audit records are written in the same transaction as the change, are
append-only (triggers reject UPDATE, DELETE and TRUNCATE, and since Phase 7
the services' database role has only INSERT and SELECT on them,
[ADR-0022](architecture-decisions/0022-least-privilege-database-roles.md);
the chain is verified daily) and hash-chained (`hash = SHA-256(prev_hash ||
canonical_record)`), so tampering is detectable with `admin audit-verify`.
See [modules/audit-logs.md](../modules/audit-logs.md) and
[ADR-0013](architecture-decisions/0013-hash-chained-append-only-audit-log.md).

Further detail: [security/threat-model.md](../security/threat-model.md),
[security/security-checklist.md](../security/security-checklist.md).
