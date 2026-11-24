# Security Testing

## Automated (implemented)

| Check | Where |
|---|---|
| Dependency CVEs (Go modules + stdlib, reachability-aware) | `make vuln` / CI `vulncheck` (govulncheck) |
| Image CVEs (fixable HIGH/CRITICAL fail the build) | CI `docker` job (Trivy) |
| Static analysis | `go vet`, staticcheck, golangci-lint (gosec, errorlint, bodyclose, noctx, SQL close checks) |
| Secret scanning (full git history, redacted output) | `make gitleaks` / CI `gitleaks` |
| Non-root image | CI asserts `Config.User == nonroot:nonroot` |
| Secret redaction in logs | `logger` tests, `middleware` access-log test, e2e query-string leak probe in CI |
| No internal details in errors and probes | `httpx`, `health`, `api` tests, e2e |
| Spoofed client IP / request ID | `middleware` tests, e2e `TestClientCannotChooseRequestID` |
| CORS policy | `middleware` tests, config validation tests |
| Edge rate limiting returns JSON 429 | e2e |
| Internal endpoints hidden at the edge | e2e |

## Per phase (planned)

- Phase 2: auth abuse tests (brute force, refresh reuse, token tampering,
  `alg` confusion), and authorization matrix tests for every route.
- Phase 4: mTLS negative tests (wrong CA, expired cert, fingerprint/node
  mismatch, revoked cert).
- Phase 6: forged and replayed payment webhooks, voucher brute force and
  race tests.
- Phase 7: external penetration test, DAST (OWASP ZAP baseline) against
  staging, container benchmark (CIS Docker).
