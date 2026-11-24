# Data Flows

## 1. Public HTTP request (implemented)

```mermaid
sequenceDiagram
  participant C as Client
  participant N as Nginx
  participant M as Middleware chain
  participant H as Handler
  participant DB as PostgreSQL
  C->>N: HTTPS request
  N->>N: assign $request_id, per-IP limit_req, body size limit
  N->>M: proxy (X-Request-ID, X-Forwarded-For = peer address)
  M->>M: RequestID → ClientIP (trusted proxies only) → Observe → Recover
  M->>M: SecurityHeaders → CORS → BodyLimit → Timeout(ctx deadline)
  M->>H: request with ctx {request_id, correlation_id, client_ip}
  H->>DB: queries with ctx (statement_timeout also applies)
  H-->>C: {"data":…} or {"error":{code,message,request_id}}
  M->>M: access log line (no query string) + HTTP metrics (route pattern)
```

## 2. Durable job lifecycle (implemented)

```mermaid
sequenceDiagram
  participant P as Producer (API handler, in its DB tx)
  participant DB as jobs / job_attempts
  participant W as Worker runner
  participant H as Job handler
  P->>DB: INSERT job (same transaction as the domain change)
  Note over P,DB: idempotency_key dedupes per kind
  loop every WORKER_POLL_INTERVAL (immediately again after a full batch)
    W->>DB: claim: SELECT … FOR UPDATE SKIP LOCKED → status=running,<br/>attempts+1, locked_by, locked_until = now()+timeout+grace,<br/>INSERT job_attempts(running)
  end
  W->>H: Handle(ctx with timeout + correlation_id)
  alt success
    W->>DB: status=succeeded (fenced by worker+attempt)
  else retryable error
    W->>DB: status=pending, run_at = now()+backoff, last_error
  else Permanent(err) or attempts exhausted
    W->>DB: status=dead (dead-letter), finished_at
  end
  Note over W,DB: Reaper (every WORKER_REAPER_INTERVAL): running jobs past<br/>locked_until → pending (or dead), attempt outcome=lease_expired
```

A stale worker whose lease expired cannot overwrite the result of a newer
attempt. Every completion is fenced on `(id, locked_by, attempts)`
(`ErrLeaseLost`).

## 3. Peer provisioning (planned, Phase 5)

```mermaid
sequenceDiagram
  participant A as Android
  participant API
  participant DB as PostgreSQL
  participant W as Worker
  participant AG as Agent (node)
  participant X as 3x-ui
  A->>API: POST /api/v1/vpn/connect {device_id, Idempotency-Key}
  API->>API: authZ, subscription active? device owned + not revoked?
  API->>DB: tx: scheduler picks node, IPAM allocates IP,<br/>vpn_peers(state=requested), enqueue ProvisionPeer
  API-->>A: 202 {peer_id, state: requested}
  W->>DB: claim ProvisionPeer
  W->>AG: EnsurePeer(peer_id, public_key, allowed_ips, generation) [mTLS]
  AG->>X: create/update AWG client (idempotent by peer_id)
  AG-->>W: applied (generation)
  W->>DB: vpn_peers.state=active
  A->>API: GET /api/v1/vpn/connect/{peer_id}
  API-->>A: client config (server public key, endpoint, IP, AWG params; no private key)
  Note over A,AG: Client generated its own key pair. Only the public key ever left the device.
  AG-->>API: StreamEvents: handshake observed → vpn_sessions
```

## 4. Usage collection (planned, Phase 6)

The Agent reports cumulative per-peer counters together with a counter
epoch (which changes when the engine restarts or a peer is recreated). The
Core stores raw snapshots in `usage_snapshots` and appends deltas to
`usage_ledger`:

- same epoch and counter ≥ previous: delta = current − previous
- new epoch, or counter < previous (reset): delta = current (counting from zero)
- deltas are idempotent per `(peer_id, epoch, sequence)`, so redelivered
  reports never double-count.
