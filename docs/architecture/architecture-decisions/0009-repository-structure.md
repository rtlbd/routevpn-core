# ADR-0009: Repository structure deviations

- **Status:** Accepted
- **Date:** 2026-11-24

## Context

The engineering brief proposed a layout. A few additions were needed during
Phase 1. The brief requires such deviations to be documented.

## Decision

| Deviation | Reason |
|---|---|
| `cmd/migrate` added | One-shot schema migration job (ADR-0004) |
| `internal/app/api`, `internal/app/worker` added | Composition roots that wire dependencies and lifecycle. They keep `main` packages trivial and make process wiring testable. |
| Extra `internal/platform/*` packages: `bootstrap`, `buildinfo`, `health`, `httpx` (+`middleware`), `ops`, `probe`, `reqctx`, `server`, `startup` | Cross-cutting infrastructure that did not fit the five listed platform packages without mixing concerns |
| `internal/platform/database/dbtest` | Shared helper that creates isolated, migrated databases for integration tests |
| `migrations/embed.go` | Embeds SQL files into the binaries |
| `configs/` holds third-party component config (Nginx, Prometheus, Grafana). `deployments/` holds deployment manifests (production compose override). | Separates runtime configuration from topology |
| `tests/e2e` (build tag `e2e`) | Black-box tests against a running stack. Unit and integration tests stay next to their code. |
| Domain module packages contain only a `doc.go` until their phase | Reserves boundaries without placeholder logic (no fake implementations) |
| OpenAPI canonical file at `api/openapi/openapi.yaml`, copy at `docs/api/openapi.yaml` | Both locations were required. A test enforces they are byte-identical. |

## Consequences

The layout table in [system-architecture.md](../system-architecture.md#code-layout)
is authoritative and must be updated whenever packages are added.
