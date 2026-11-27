// Package provisioning — Peer provisioning: explicit state machine, durable
// provisioning jobs, idempotent EnsurePeer/RevokePeer commands to node
// Agents, retries and reconciliation.
//
// Status: PARTIAL. Phase 3 implements only the producer side of peer
// revocation (outbox.go): domain modules enqueue vpn.revoke_peers jobs in the
// same transaction as the change that requires them. The consumer (Agent
// commands, reconciliation) arrives in Phase 5
// (docs/roadmap/implementation-plan.md).
//
// Design: docs/modules/vpn-provisioning.md
package provisioning
