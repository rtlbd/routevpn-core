# ADR-0019: Agent commands through a PostgreSQL mailbox

- **Status:** Accepted
- **Date:** 2026-11-27

## Context

- **Who sends and who holds.** Provisioning jobs run in the worker. The
  Agent's `Connect` stream is held by a node gateway process
  ([ADR-0017](0017-node-gateway-and-node-pki.md)). There may be several of
  each, and a job does not know which gateway holds a node's stream.
- **Requirements.** A command must:
  - reach the Agent through whichever gateway holds the stream;
  - get exactly one result back to the job that sent it;
  - survive restarts of either side without being applied in a harmful
    order.

## Decision

- **`agent_commands` is the mailbox.**
  - **Worker side.** `Mailbox.Execute`:
    - checks that the node has a fresh stream (`stream_seen_at` within
      90 s), and fails fast with `ErrNodeOffline` otherwise;
    - inserts the serialised `ConnectResponse` with a UUIDv7 `command_id`
      and a 20 s deadline;
    - polls the row every 150 ms for the result.
  - **Gateway side.** Each gateway, every 250 ms:
    - claims the pending, unexpired commands of the nodes whose streams it
      holds (`FOR UPDATE SKIP LOCKED`, oldest first). It claims only for
      nodes whose stream marker names it, so a gateway left with a stale
      stream takes nothing;
    - marks them sent and writes them to the streams, without blocking: a
      command for an Agent whose send queue is full expires and is retried,
      and the other nodes are not delayed.
  - **Results.** A result is accepted only:
    - from the node the command was addressed to;
    - for a command that is still open;
    - and only the first one.

  On timeout the worker expires the command and the job retries with a new
  one.
- **Stream ownership.**
  - The gateway that opens a stream records itself in
    `vpn_node_status.stream_gateway`, before registering the stream, and
    refreshes `stream_seen_at` every 20 s.
  - A newer stream for the same node, on any gateway, supersedes the older
    one. A gateway whose refresh finds the marker naming another gateway
    closes its own stream (`ABORTED`). If two opens race, the Agent
    reconnects and the latest open wins.
  - The refresh also re-authenticates each stream's certificate and closes
    revoked ones.
- **Safety comes from idempotency, not from exactly-once delivery.**
  - Every command is idempotent on the Agent: generation fencing,
    tombstones, and a `command_id` replay cache of at least 10 minutes.
  - Reconciliation repairs anything a lost or reordered command leaves
    behind, including a snapshot superseded while in flight
    ([vpn-provisioning.md](../../modules/vpn-provisioning.md#reconciliation)).
- **Retention.** Rows are pruned after 24 hours (`agent_command_prune`).
- **Clocks.** Deadlines and debounce windows are computed from the database
  clock; the worker waits on its own monotonic clock. Host clock skew
  therefore cannot cut a wait short or drop a reconciliation.

## Consequences

- **No new infrastructure.** No broker and no gateway-to-gateway RPC.
  Gateways and workers scale independently, and nothing is lost when either
  restarts.
- **Latency.** A command takes up to about 400 ms, from one claim interval
  plus one poll interval. That is acceptable for peer changes.
- **Database load.** Polling costs one indexed query per open command every
  150 ms, plus one claim query per gateway every 250 ms. That is fine at
  the expected command rates. A move to `LISTEN/NOTIFY` is possible later
  without changing the protocol.
- **Size limit.** A command must fit one 4 MiB gRPC message, so a full
  `Reconcile` limits a node to 20 000 peers.

## Alternatives considered

- **Jobs call the gateway directly:** needs service discovery to find
  which gateway holds which stream, and couples worker and gateway
  lifecycles. Rejected.
- **Valkey pub/sub:** fire-and-forget. A command published while no
  gateway listens is lost, and results need a second channel. Rejected.
- **Run provisioning inside the gateway:** mixes long-running jobs into the
  process that terminates node TLS, and ties job capacity to stream
  placement. Rejected.

## Amendment: nodes that sync by revision (ADR-0048 Phase 2B, 2026-12-20)

Peer changes for a node whose Agent reports `peersync.v1` with the `awg`
engine backend no longer go through the mailbox
([ADR-0048](0048-instant-connect-fleet-wide-peers.md) decisions 24–28).

- **Who sends.** The gateway that holds the node's stream sends `PeerSync`
  messages itself, from the node's change log (`vpn_node_changes`,
  sealed into node revisions) and its cursor (`vpn_node_sync`). They are
  not `agent_commands` rows: the database holds the desired revisions and
  the node's durable cursor, so a message lost with a stream or a gateway
  is sent again from the cursor on the next stream, by whichever gateway
  holds it. One message per node is in flight; every gateway write is
  guarded by the node's stream marker, so a gateway that lost the stream
  writes nothing.
- **Mailbox commands for sync nodes.** Jobs are still queued, but on a
  sync node `vpn.provision_peer` and `vpn.revoke_peer` write the change
  row their (peer, generation) needs, if missing, instead of sending a
  command; `vpn.reconcile_node` sends nothing (an `admin` or
  `node_re_enrolled` one requests a snapshot). `EnsurePeer`, `RevokePeer`
  and `Reconcile` that are still claimed for a sync node's stream (queued
  before it joined) are expired instead of sent; joining also expires the
  node's pending ones. `EnsureEngine`, `ExportEngineKey` and `Probe` keep
  using the mailbox on every node.
- **Results.** A sync node's peers become `active` or `revoked` from the
  Agent's `PeerApplyStatus` events, applied by the gateway, not from
  command results.
- **Unchanged.** Nodes without a `vpn_node_sync` row (3x-ui nodes, Agents
  without `peersync.v1`) use the mailbox exactly as above. A sync node
  whose Agent stops sending `sync_status` goes back to it: its sync row
  and change log are deleted and a reconciliation is queued.
