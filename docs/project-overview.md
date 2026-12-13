# Project Overview

## What RouteVPN Core is

RouteVPN Core is the **control plane** of the RouteVPN service. It owns all
business state and decides what every VPN node should be doing:

- users, roles and permissions
- plans and subscriptions
- devices and their keys: always the public key, and the sealed private key
  when the Core generated the pair
- the VPN node fleet: identity, health, capacity
- IP address allocation
- peer provisioning and reconciliation
- usage accounting, payments, resellers, scratch cards, notifications, audit trail

It is **not** the data plane. VPN traffic never passes through the Core.
Tunnels are terminated by **AmneziaWG (AWG)** on each node. The AWG engine is
managed locally by **3x-ui**, which the **RouteVPN Agent** (a separate Go
binary on each node) drives. The Core sends desired state to Agents over
**gRPC with mutual TLS**. Agents apply it idempotently and report
health, peer state and usage counters back to the Core.

```mermaid
flowchart LR
  A[Android client] -- HTTPS/REST --> N[Nginx]
  N --> API[Core API]
  API --- PG[(PostgreSQL)]
  API --- VK[(Valkey)]
  W[Worker] --- PG
  NGW[Node gateway] --- PG
  AG[RouteVPN Agent] -- "gRPC + mTLS (dials out)" --> NGW
  AG -- localhost HTTP --> X[3x-ui]
  X --> AWG[AmneziaWG]
  A -. AWG tunnel .-> AWG
```

## Principles

| Principle | Consequence |
|---|---|
| PostgreSQL is the single source of truth | Valkey holds only data that can be lost. 3x-ui's database is a node-local runtime cache, never business data. |
| A key a device brings never leaves it | The Core then holds only the public key. When no key is sent (the dashboard never sends one), the Core generates the pair and keeps the private key sealed, so its owner can show the configuration again ([ADR-0034](architecture/architecture-decisions/0034-core-held-device-keys.md)). |
| Asynchronous, idempotent provisioning | Every node operation is a durable job with explicit state transitions. Retries are safe. |
| Telemetry, not assumptions | A peer counts as connected only when the engine reports a handshake. |
| Engine independence | Domain logic depends on a `VPNEngine` interface, not on 3x-ui. |
| Modular monolith | One API binary and one worker binary with strict internal module boundaries. No microservices in V1. |
| Security by design | mTLS internally, TLS externally, Argon2id, rotating refresh tokens, RBAC, audit logging, least-privilege containers. |

## Repository layout

See [architecture/system-architecture.md](architecture/system-architecture.md#code-layout).

## Current status

| Phase | Scope | Status |
|---|---|---|
| 1 | Foundation: config, logging, PostgreSQL, Valkey, migrations, durable job queue, API/worker processes, health/readiness/metrics, Docker, Compose, Nginx, CI, docs | **Implemented** |
| 2 | Identity: auth, users, RBAC, audit | Planned |
| 3 | Plans, subscriptions, devices | Planned |
| 4 | Node infrastructure and Agent protocol | Planned |
| 5 | IPAM, scheduler, 3x-ui adapter, provisioning, sessions | Planned |
| 6 | Payments, usage, reseller, vouchers, notifications | Planned |
| 7 | Production hardening | Planned |

Full detail: [roadmap/implementation-plan.md](roadmap/implementation-plan.md).
We make **no production-readiness claim** at this stage. See
[roadmap/known-limitations.md](roadmap/known-limitations.md).
