# ADR-0006: VPN engine abstraction; 3x-ui behind the Agent

- **Status:** Accepted. 3x-ui AWG compatibility is **pending verification**
  (Phase 5 gate).
- **Date:** 2026-11-24

## Context

The data plane is AmneziaWG, managed through 3x-ui on each node. The Core
must stay independent of the engine. 3x-ui credentials and its management
API must never be exposed to clients or the internet.

## Decision

- The Core domain talks to an engine-neutral interface (`EnsurePeer`,
  `RevokePeer`, `GetPeer`, `ListPeers`, `GetStatistics`). It is implemented
  in the Core by a gRPC client to the node Agent.
- The **Agent** runs on each node. It implements the gRPC service and holds a
  `VPNEngine` interface whose first implementation is a **3x-ui adapter**
  over 3x-ui's local HTTP API, bound to `127.0.0.1`.
- 3x-ui's own database is node-local runtime state. The Core never reads it
  as business data, and reconciliation always treats the Core as
  authoritative.

## Verification status (as of 2026-11-24)

- Upstream 3x-ui (MHSanaei/3x-ui) **v3.7.0** release notes list "native
  AmneziaWG protocol support" (PR #6105). It runs outside Xray, because Xray
  has no AmneziaWG inbound. Follow-up commits add AWG DKMS module installation
  and IPv6 support.
- **Not yet verified by us:** the endpoint list, authentication method,
  request and response schemas, idempotency, traffic counter semantics, and
  handshake telemetry availability. Phase 5 begins with the checklist in
  [control-plane.md](../control-plane.md#3x-ui-and-amneziawg-compatibility--verification-gate).
  Results, and the pinned version and checksum, will be appended to this ADR
  before adapter code is merged.

## Consequences

- Replacing 3x-ui (for example with direct `awg` management) changes only
  the Agent adapter.
- If 3x-ui turns out not to expose per-peer handshake or traffic data, the
  Agent will read it from `awg show` directly while still using 3x-ui for
  configuration.

## Alternatives considered

- **Core calls 3x-ui directly:** exposes panel credentials and the
  management API across the network, and couples the domain to 3x-ui.
  Rejected.
- **Skip 3x-ui and manage AWG directly from day one:** viable fallback, but
  3x-ui was mandated by the product requirements.
