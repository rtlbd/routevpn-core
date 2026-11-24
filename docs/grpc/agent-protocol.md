# Agent Protocol (Core ↔ RouteVPN Agent)

- **Status:** Design (Phase 4). The `.proto` file will live at
  `api/proto/routevpn/agent/v1/agent.proto`, be linted with `buf`, and have
  its generated code committed. This document is the normative description
  until then. After that, the proto is canonical and this document explains
  the semantics.

## Transport and security

- gRPC over HTTP/2 with **mutual TLS 1.3**. Both sides present certificates
  issued by the private RouteVPN CA. The Core verifies the node certificate
  chain and maps its SPKI fingerprint to exactly one `vpn_nodes` row. A
  node can never act as another node.
- Message size limit 4 MiB. Deadlines on every call (default 10 s for unary
  calls). Keepalive pings every 30 s.
- See [node-registration.md](node-registration.md) and
  [security/certificate-management.md](../security/certificate-management.md).

## Connection model

Nodes may be behind NAT and must not expose a management port, so the
**Agent dials out** to the Core's gRPC endpoint (`:8443` on a separate
listener, not routed through the public REST Nginx site):

1. `RegisterNode` (first contact with an enrolment token, see node-registration).
2. Steady state: the Agent keeps a bidirectional `Connect` stream open. The
   Core pushes commands on it, and the Agent replies with results and sends
   events (handshakes, peer drift, health) on the same stream. `Heartbeat`
   is a unary call every 15 s, used for liveness even when the stream is
   broken.
3. On disconnect, the Agent reconnects with exponential backoff (1 s → 60 s,
   with jitter). Commands that were in flight are retried by the Core's
   durable jobs. They are idempotent.

The operations required by the brief map onto this model as follows:

| Operation | Shape | Direction |
|---|---|---|
| `RegisterNode` | unary | Agent → Core |
| `Heartbeat` | unary | Agent → Core |
| `StreamEvents` | the `Connect` bidi stream (events Agent → Core) | both |
| `EnsurePeer`, `RevokePeer`, `GetPeer`, `ListPeers`, `GetStatistics`, `Reconcile` | commands carried on `Connect` (Core → Agent), each with a `command_id` and a typed result | Core → Agent |

## Service sketch (to become the proto)

```proto
syntax = "proto3";
package routevpn.agent.v1;

service AgentService {
  rpc RegisterNode(RegisterNodeRequest) returns (RegisterNodeResponse);
  rpc Heartbeat(HeartbeatRequest) returns (HeartbeatResponse);
  rpc Connect(stream AgentMessage) returns (stream CoreMessage);
}

message CoreMessage {            // Core → Agent
  string command_id = 1;         // UUID, idempotency key for the Agent
  google.protobuf.Timestamp deadline = 2;
  oneof command {
    EnsurePeer ensure_peer = 10;
    RevokePeer revoke_peer = 11;
    GetPeer get_peer = 12;
    ListPeers list_peers = 13;
    GetStatistics get_statistics = 14;
    Reconcile reconcile = 15;
  }
}

message AgentMessage {           // Agent → Core
  oneof body {
    CommandResult result = 1;    // correlates by command_id
    Event event = 2;             // handshake, peer_missing, engine_restarted, ...
  }
}

message Peer {
  string peer_id = 1;            // Core UUID; the Agent maps it to the engine's client ID
  bytes public_key = 2;          // 32 bytes. Never a private key.
  repeated string allowed_ips = 3;
  uint64 generation = 4;         // monotonically increasing per peer
}
message EnsurePeer { Peer peer = 1; }
message RevokePeer { string peer_id = 1; uint64 generation = 2; }
message PeerStats {
  string peer_id = 1;
  uint64 rx_bytes = 2;           // cumulative engine counters
  uint64 tx_bytes = 3;
  string counter_epoch = 4;      // changes when counters reset
  google.protobuf.Timestamp latest_handshake = 5;
}
```

Full command semantics: [command-reference.md](command-reference.md).

## Versioning

- The package is versioned (`routevpn.agent.v1`). Only additive changes are
  allowed within v1. Field numbers are never reused.
- `RegisterNodeRequest` carries `agent_version` and `capabilities`. The Core
  rejects agents below a minimum version and avoids sending commands the
  agent did not advertise.

## Observability

- gRPC server metrics: request count, latency, stream count. Command metrics:
  sent, acknowledged, failed, by type.
- Every command carries the originating job's `correlation_id` in metadata
  (`x-correlation-id`), and the Agent logs it.
