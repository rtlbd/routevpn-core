# Agent Protocol (Core ↔ RouteVPN Agent)

- **Status:** v1 partially implemented (Phase 4): `RegisterNode`,
  `RenewCertificate` and `Heartbeat`. The `Connect` stream and the peer
  commands are added in Phase 5 as additive changes.
- **Contract (canonical):** [`api/proto/routevpn/agent/v1/agent.proto`](../../api/proto/routevpn/agent/v1/agent.proto),
  linted with `buf` (`STANDARD` rules). Generated Go code is committed under
  `api/gen/go/routevpn/agent/v1` (package `agentv1`) and checked for drift in
  CI (`make proto-check`). This document explains the semantics.
- **Server:** the node gateway process (`cmd/nodegw`, [ADR-0017](../architecture/architecture-decisions/0017-node-gateway-and-node-pki.md)).
  Tooling: [ADR-0018](../architecture/architecture-decisions/0018-agent-protocol-tooling.md).

## Transport and security

- gRPC over HTTP/2 with **TLS 1.3 only** (TLS 1.2 handshakes fail). The
  Agent trusts only the RouteVPN root CA (pinned bundle), never the system
  roots, and checks the gateway's name or IP against its certificate.
- The gateway requests a client certificate and verifies it against the
  RouteVPN root when one is presented. **`RegisterNode` is the only method
  that may be called without one**; every other method needs a certificate
  issued to the calling node, checked against the database on every call
  (unknown, revoked, expired or mis-bound certificates → `UNAUTHENTICATED`).
  A node can never act as another node.
- Message size limit 4 MiB in both directions, at most 64 concurrent
  streams per connection, handshake timeout 10 s, server-side deadline 10 s
  per call. Keepalive: the server pings every 30 s; client pings more often
  than every 10 s are refused. Connections are closed after one hour (with
  30 s grace) so Agents spread across gateway replicas; Agents reconnect.
- Streaming calls are refused (`UNIMPLEMENTED`) until Phase 5.
- Enrolment, certificates and keys: [node-registration.md](node-registration.md),
  [certificate-management.md](../security/certificate-management.md).

## Connection model

Nodes may be behind NAT and must not expose a management port, so the
**Agent dials out** to the gateway (default port 9443, a separate service,
not routed through Nginx):

1. `RegisterNode` once, with an enrolment token, over TLS without a client
   certificate.
2. `Heartbeat` every `heartbeat_interval` (15 s) with mutual TLS.
3. `RenewCertificate` after `renew_after` (two thirds of the lifetime), with
   a new key pair.
4. On errors the Agent retries with exponential backoff (1 s → 60 s, with
   jitter).

Phase 5 adds the bidirectional `Connect` stream: the Core pushes commands on
it (`EnsurePeer`, `RevokePeer`, `GetPeer`, `ListPeers`, `GetStatistics`,
`Reconcile`, see [command-reference.md](command-reference.md)) and the Agent
replies with results and events. Commands in flight during a disconnect are
retried by the Core's durable jobs; they are idempotent.

## Methods (Phase 4)

| Method | Client certificate | Request | Response |
|---|---|---|---|
| `RegisterNode` | not required | `enrolment_token`, `csr_der` (PKCS#10, ECDSA P-256/P-384 or Ed25519), `agent_version`, `capabilities` | `node_id`, `certificate` (leaf DER, chain DER, `not_after`, `renew_after`), `heartbeat_interval` |
| `RenewCertificate` | required | `csr_der` for a **new** key pair | `certificate` |
| `Heartbeat` | required | `agent_version`, `engine_status` (`OK`, `DEGRADED`, `DOWN`), `engine_message` (≤ 200 characters, no secrets), `metrics` (CPU %, memory used/total, rx/tx bytes per second, active peers, uptime), `capabilities` | `server_time`, `heartbeat_interval`, `admin_state`, `health`, `certificate_renew_after` |

The Core ignores everything in a CSR except its public key: subject, SANs
and extensions of the issued certificate are set by the Core.

Health semantics (unknown → healthy → unhealthy → recovery) are described in
[modules/nodes.md](../modules/nodes.md#states). The response tells the Agent
its administrative state, so a node in `maintenance` or `draining` knows it
(enforcement is on the Core side).

## Errors

| gRPC code | When | Agent should |
|---|---|---|
| `UNAUTHENTICATED` | Enrolment token unknown, used, revoked or expired; no client certificate; certificate unknown, revoked, expired or bound to another node | Stop; an operator must issue a new token (re-enrolment) |
| `INVALID_ARGUMENT` | Malformed CSR or unsupported key type; malformed version or capabilities; heartbeat without `metrics`, with `ENGINE_STATUS_UNSPECIFIED`, out-of-range values, or a too-long message | Fix the request; do not retry unchanged |
| `ALREADY_EXISTS` | The CSR's key was already used for a certificate | Generate a new key pair |
| `FAILED_PRECONDITION` | Agent version below the minimum; renewal before half of the lifetime | Upgrade; renew later (after `renew_after`) |
| `RESOURCE_EXHAUSTED` | More than 10 `RegisterNode` calls per minute from one address | Back off |
| `UNAVAILABLE` | Rate limiter or issuing CA temporarily unusable; also TLS handshake failures seen by the client (wrong CA, TLS 1.2, a certificate from another CA) | Retry with backoff; check trust configuration |
| `DEADLINE_EXCEEDED` | The call took longer than 10 s | Retry |
| `INTERNAL` | Unexpected server error (details only in the gateway log) | Retry with backoff |

## Versioning

- The package is versioned (`routevpn.agent.v1`). Only additive changes are
  allowed within v1; field numbers are never reused.
- `RegisterNodeRequest` and `HeartbeatRequest` carry `agent_version` and
  `capabilities`. The gateway rejects Agents below `NODEGW_MIN_AGENT_VERSION`
  (semantic versions; a pre-release sorts before its release). Phase 5 will
  not send commands an Agent did not advertise.

## Observability

- Gateway metrics: `routevpn_nodegw_requests_total{method,code}`,
  `routevpn_nodegw_request_duration_seconds{method}`,
  `routevpn_nodegw_certificate_expiry_timestamp_seconds{certificate}`; node
  metrics in [modules/nodes.md](../modules/nodes.md#audit-and-metrics).
- Every call is logged with method, status code, duration, remote address
  and node ID (successful heartbeats at debug level). Request bodies are
  never logged: they carry enrolment tokens and CSRs.
- Phase 5 commands will carry the originating job's correlation ID in
  metadata (`x-correlation-id`).
