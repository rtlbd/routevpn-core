---
name: agent-protocol
description: Changing the Core ↔ RouteVPN Agent contract or the node gateway — api/proto/routevpn/agent/v1/agent.proto, buf lint/breaking/generate, internal/app/nodegw (TLS 1.3 mTLS, interceptors, Connect stream), enrolment and certificate renewal, node PKI, the agent_commands mailbox, capabilities and events (handshakes, usage, drift). Use for any gRPC, certificate or command-delivery change.
---

# Core–Agent communication

## Purpose
Evolve the Agent protocol without breaking deployed Agents, and keep node
identity and command delivery secure and exactly-once in effect.

## When to use
Edits to `api/proto/**`, `api/gen/**` (regenerated only), `internal/app/nodegw`,
`internal/nodes/{agent,health,setup}.go`, `internal/provisioning/commands.go`,
`internal/platform/pki`, `cmd/admin pki`.

## Project context
- Contract: `api/proto/routevpn/agent/v1/agent.proto` (`AgentService`:
  `RegisterNode`, `RenewCertificate`, `Heartbeat`, `Connect` bidi stream).
- Semantics: `docs/grpc/agent-protocol.md`, `docs/grpc/command-reference.md`,
  `docs/grpc/node-registration.md`; PKI: `docs/operations/pki.md`,
  `docs/security/certificate-management.md`.
- ADRs: 0017 (gateway + PKI), 0018 (buf, committed generated code), 0019
  (mailbox), 0025 (`engines.v1`), 0030 (setup, probe).
- **The Agent lives in the private `routevpn-agent` repository.** A protocol
  change is a two-repository change; this repo tests its side with an
  in-process Agent double over real gRPC, and `agent-e2e.yml` runs the real
  Agent from `main`.

## Required workflow
1. Read the proto, the protocol doc and the existing handling of the nearest
   message.
2. Design the change as **additive** (new field numbers, new messages, new
   oneof members, new capability string). Agree how an Agent without the
   capability behaves.
3. Edit the proto; `make proto` (buf lint STANDARD + generate); commit
   `api/proto` and `api/gen` together. Never hand-edit `api/gen`.
4. `make proto-check` (also runs `buf breaking` against `origin/main`).
5. Implement gateway/worker side; gate new behaviour on the advertised
   capability.
6. Update the protocol and command docs; note required Agent changes in the PR.

## Technical rules
- Within v1: never remove/renumber/retype fields, never reuse field numbers
  (reserve them). Breaking changes need `v2` and an ADR.
- Every command is idempotent: `command_id` replay returns the cached result;
  `generation` + tombstones make `EnsurePeer`/`RevokePeer`/`Reconcile` safe
  under reordering. Revocation always wins.
- Mailbox (ADR-0019): `Mailbox.Execute` requires a fresh stream
  (`stream_seen_at` within 90 s) else `ErrNodeOffline`; commands have a 20 s
  deadline; durable jobs retry. One stream per node; a new one replaces the old.
- Gateway limits: TLS 1.3 only, 4 MiB messages, 64 streams/connection, 10 s
  handshake and unary deadlines, keepalive policy, connections recycled hourly.
- `RegisterNode` is the only method callable without a client certificate;
  everything else is authenticated against the DB per call, and `Connect` is
  re-checked every 20 s for revocation.

## Security requirements
- A node can act only on itself: bind every result/event to the
  authenticated node ID; ignore peers that are not the node's.
- Only `nodegw` holds the issuing CA key; never load it in api/worker.
- Enrolment tokens are single-use, hashed at rest, never logged
  (CI greps logs for `rvn_enrol_` and `PRIVATE KEY`).
- Agent input is untrusted (compromised node, threat model A10–A12): validate
  sizes, counts, keys and addresses.

## Quality checklist
- [ ] `make proto-check` clean; generated code committed
- [ ] Old Agents keep working (capability-gated)
- [ ] Gateway/nodegw tests cover auth failure and cross-node rejection
- [ ] Protocol/command docs and the threat model (if a boundary changed) updated

## Validation
`make proto-check`, `go test -race ./internal/app/nodegw/... ./internal/nodes/... ./internal/provisioning/...`,
`make test-integration`, `make e2e` (node enrolment and heartbeat). Real-Agent
behaviour is only verified by `agent-e2e` — report it as not run locally.

## Common mistakes
- Changing generated code by hand or forgetting to commit it.
- Shipping Core behaviour that assumes a new Agent before capability checks.
- Accepting a `CommandResult` for a command addressed to another node.
