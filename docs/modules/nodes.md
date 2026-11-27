# VPN Node Management

- **Status:** Implemented (Phase 4). Code: `internal/nodes`; Agent-facing
  gRPC: `internal/app/nodegw`; PKI: `internal/platform/pki`.
- **Purpose:** Keep the fleet inventory, enrol nodes with their own
  certificates, and track each node's health from heartbeats.

Decision records: [ADR-0017](../architecture/architecture-decisions/0017-node-gateway-and-node-pki.md)
(node gateway and PKI), [ADR-0018](../architecture/architecture-decisions/0018-agent-protocol-tooling.md)
(protocol tooling). Protocol: [agent-protocol.md](../grpc/agent-protocol.md).
Enrolment and certificates: [node-registration.md](../grpc/node-registration.md).

## Data model

Migration 00011 ([schema-reference.md](../database/schema-reference.md)):

| Table | Holds |
|---|---|
| `vpn_nodes` | Inventory and administrative state: unique `name`, `country_code` (ISO 3166-1 alpha-2), `city`, `region_code` (same format as plan regions), `public_host` (DNS name or IP address), `vpn_port`, capacity (`max_peers`, `bandwidth_mbps`), enrolment status, `admin_state` with reason |
| `vpn_node_status` | Live state, one row per node: `health`, `health_reason`, `consecutive_ok`, `last_heartbeat_at`, the Agent's version and capabilities. Separate so heartbeats never rewrite the inventory row. |
| `vpn_node_enrolment_tokens` | SHA-256 of single-use tokens, expiry, used or revoked time |
| `vpn_node_certificates` | Every issued client certificate: serial, SHA-256 fingerprint (identity lookup), SPKI fingerprint (unique: a key is used once), validity, revocation |
| `vpn_node_heartbeats` | Heartbeat samples (engine status, CPU, memory, throughput, active peers, uptime), kept 7 days |

Nodes are never deleted (no endpoint); disable them instead.

**Deviation from the plan:** AmneziaWG obfuscation parameters (Jc, Jmin,
Jmax, S1, S2, H1–H4) are not stored yet. Published constraints differ between
sources and AmneziaWG 2.0 changed their meaning (header ranges, S3/S4), so
they are added in Phase 5 after the 3x-ui/AmneziaWG verification gate
([control-plane.md](../architecture/control-plane.md#3x-ui-and-amneziawg-compatibility--verification-gate)).

## States

```mermaid
stateDiagram-v2
  direction LR
  state "enrolment" as E {
    [*] --> pending: created by an operator
    pending --> enrolled: RegisterNode with a valid token
    enrolled --> enrolled: re-enrolment (new token)
  }
```

**Administrative state** (operator only; nodes cannot change it):

| State | Meaning (enforced by the scheduler in Phase 5) |
|---|---|
| `disabled` | Default for new nodes. No new peers. |
| `enabled` | Receives new peers. Only an enrolled node can be enabled (`409 conflict` otherwise; also a database CHECK). |
| `maintenance` | No new peers. |
| `draining` | No new peers; existing peers stay until they are moved. |

All four may be reached from any other; setting the current state again
changes nothing. A reason (≤ 500 characters) can be recorded.

**Health** (derived from heartbeats only):

```mermaid
stateDiagram-v2
  [*] --> unknown: enrolled (or re-enrolled)
  unknown --> healthy: first heartbeat with engine OK
  unknown --> unhealthy: heartbeat with engine DEGRADED/DOWN
  healthy --> unhealthy: engine DEGRADED/DOWN, or 3 missed heartbeats (45 s)
  unhealthy --> healthy: 3 consecutive good heartbeats → vpn.reconcile_node queued
```

- Agents send a heartbeat every 15 s (`HeartbeatInterval`, returned to the
  Agent). The worker's `node_health_sweep` runs every 10 s and marks nodes
  whose last heartbeat is older than 45 s `unhealthy` with reason
  `heartbeat_missed`; for nodes that are already unhealthy it resets the
  recovery count. Detection therefore takes 45–55 s.
- An engine problem (`degraded` or `down`) makes the node unhealthy at once
  (reasons `engine_degraded`, `engine_down`).
- Recovery from `unhealthy` needs 3 consecutive good heartbeats and queues a
  `vpn.reconcile_node` job (reason `node_recovered`) on the `provisioning`
  queue in the same transaction. Re-enrolment of an enrolled node queues one
  with reason `node_re_enrolled`. The Phase 5 handler compares the node's
  peers with the database; until then the jobs wait durably (the job-backlog
  alert excludes this queue).
- A node that never sent a heartbeat stays `unknown`.
- `health_changed_at` records the last change of health or reason.

## Rules

- An enrolment token is single use, valid 1 hour, stored as SHA-256, shown
  once in the API response, and never written to logs, audit metadata or the
  Idempotency-Key store (the token endpoint is deliberately not idempotent).
  Issuing a new token revokes the node's previous unused one.
- Unknown, used, revoked and expired tokens are all rejected the same way.
  Reuse of a known token is audited (`nodes.enrolment_rejected` with the
  reason); attempts are limited to 10 per minute per source address (Valkey,
  fail closed).
- Enrolment consumes the token in the same transaction that records the
  certificate; a failed attempt (bad CSR, reused key, old Agent) leaves the
  token usable. Concurrent attempts with one token produce exactly one
  certificate (tested with 8 parallel attempts).
- Every certificate uses a new key (database unique index on the SPKI hash).
- Re-enrolment revokes all earlier certificates of the node (`re_enrolled`),
  resets health to `unknown` and queues a reconciliation.
- Every gateway call is authenticated against the database: unknown,
  revoked, expired or mis-bound certificates are refused (`Unauthenticated`).
  A certificate whose SAN names another node than its database row is a
  security incident and is audited (`nodes.identity_mismatch`).
- Renewal: allowed once half of the current certificate's lifetime has
  passed; earlier certificates except the presented one become `superseded`.
- The Agent version must be a semantic version not below
  `NODEGW_MIN_AGENT_VERSION` (pre-releases sort before their release);
  capabilities are lower-case identifiers, at most 32.
- Locking order: `vpn_nodes` row (always `FOR NO KEY UPDATE`, which does
  not block the foreign-key checks of concurrent heartbeats), then token or
  certificate rows, then the `vpn_node_status` row, `audit.Record` last.
  Heartbeats lock the status row and re-check their certificate under that
  lock, so a heartbeat that raced a revocation or re-enrolment is refused
  instead of overwriting the new state. The sweep skips rows locked by an
  in-flight heartbeat. A concurrency test runs heartbeats against
  re-enrolments and edits of the same node.

## Admin API

| Endpoint | Permission |
|---|---|
| `GET /api/v1/admin/nodes` (`admin_state`, `health`, `region_code`) | `nodes:read` |
| `POST /api/v1/admin/nodes` (Idempotency-Key) | `nodes:write` |
| `GET`, `PATCH /api/v1/admin/nodes/{id}` | `nodes:read` / `nodes:write` |
| `POST /api/v1/admin/nodes/{id}/enable` \| `disable` \| `maintenance` \| `drain` (optional `reason`) | `nodes:write` |
| `POST /api/v1/admin/nodes/{id}/enrolment-token` | `nodes:enrol` |
| `GET /api/v1/admin/nodes/{id}/certificates` | `nodes:read` |
| `POST /api/v1/admin/nodes/{id}/certificates/{certificateID}/revoke` | `nodes:enrol` |
| `GET /api/v1/admin/nodes/{id}/heartbeats?limit=` (1–500, default 100) | `nodes:read` |

`support` holds `nodes:read`; `admin` and `superadmin` hold all three.
Details: [endpoint-reference.md](../api/endpoint-reference.md).

**Not in Phase 4:** the client-facing server list (`GET /api/v1/vpn/servers`)
comes with provisioning and node selection in Phase 5.

## Agent API (node gateway)

`RegisterNode`, `RenewCertificate`, `Heartbeat` — see
[agent-protocol.md](../grpc/agent-protocol.md).

## Background tasks

| Task | Interval | Does |
|---|---|---|
| `node_health_sweep` | 10 s | Marks silent nodes unhealthy; refreshes the `routevpn_nodes` gauge |
| `node_heartbeat_prune` | 1 h | Deletes heartbeats older than 7 days (batches of 10 000) and enrolment tokens expired more than 7 days ago |

## Audit and metrics

Audit: `admin.node_created`, `admin.node_updated`, `admin.node_state_changed`,
`admin.node_enrolment_token_issued`, `admin.node_certificate_revoked`,
`nodes.enrolled`, `nodes.enrolment_rejected`, `nodes.certificate_renewed`,
`nodes.identity_mismatch`. Heartbeats and health transitions are not audited
(logs and metrics instead).

Metrics: `routevpn_nodes{health,admin_state}` (enrolled nodes),
`routevpn_node_events_total{event}`, `routevpn_node_health_transitions_total{health,reason}`,
gateway metrics in [monitoring.md](monitoring.md).

## Tests

- `internal/nodes/nodes_test.go`: validation and normalisation, authorization
  for every operation, state rules, token issuance, expiry, revocation and
  single use (with audit and metrics), concurrent enrolment, key reuse across
  nodes and on renewal, authentication failures (unknown, revoked, expired,
  identity mismatch), renewal policy and supersession, re-enrolment, the
  health state machine, the sweep, the fleet gauge and pruning.
- `internal/app/nodegw/nodegw_test.go`: real gRPC over TLS 1.3 with a test
  PKI — enrolment, mTLS heartbeats, revocation on an open connection,
  TLS 1.2 refused, foreign CA and server certificates refused as client
  certificates, rate limiting, server certificate reload, process start and
  stop.
- `internal/app/api/node_integration_test.go`: the admin API end to end.
- `tests/e2e/node_test.go`: against the Compose stack.
