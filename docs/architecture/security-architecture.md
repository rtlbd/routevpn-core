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
| AuthN/AuthZ | JWT access token + rotating refresh tokens, RBAC with resource checks | Phase 2 |
| API → PostgreSQL / Valkey | Credentials from env or `_FILE` secrets. `sslmode` enforced in production unless explicitly waived. Valkey password required in production. | Implemented |
| Core ↔ Agent | mTLS with node-unique certificates, certificate pinning to the RouteVPN CA | Phase 4 |
| Agent → 3x-ui | Localhost only. Credentials stay on the node. | Phase 5 |
| Containers | Non-root (UID 65532), read-only root FS, `cap_drop: ALL`, `no-new-privileges`, distroless runtime | Implemented |
| Supply chain | Pinned toolchain and images, `go mod verify`, govulncheck, Trivy, Dependabot | Implemented |

## Data protection rules

- **Never logged:** passwords, tokens, cookies, private keys, DSNs, OTPs.
  Enforced by key-based redaction in `internal/platform/logger` and by the
  `config.Secret` type. Access logs record the path only, never query
  strings, in both the API and Nginx (verified by e2e).
- **Never stored:** client private keys (the Core accepts public keys only).
  Refresh tokens are stored only as hashes (Phase 2).
- **Never trusted from clients:** payment status, subscription status, client
  IP (unless relayed by a trusted proxy), request IDs (assigned at the edge).
- **Never exposed:** internal error details. Unknown errors become a generic
  `internal_error`, and details go to logs with the request ID. Readiness
  responses show only check names and ok/fail.

## Audit (Phase 2)

Audit records are append-only (no UPDATE/DELETE grants for the application
role) and hash-chained (`hash = H(prev_hash || canonical_record)`), so
tampering is detectable within the application's security model. See
[modules/audit-logs.md](../modules/audit-logs.md).

Further detail: [security/threat-model.md](../security/threat-model.md),
[security/security-checklist.md](../security/security-checklist.md).
