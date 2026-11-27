// Package provisioning makes each node's peer set match the database.
//
//   - outbox.go: producers enqueue vpn.revoke_peers and vpn.reconcile_node
//     jobs in the same transaction as the change that requires them.
//   - commands.go: the Agent command mailbox between workers and the node
//     gateway (agent_commands).
//   - peers.go, jobs.go: the peer state machine (provisioning → active →
//     revoking → revoked, or failed) and the idempotent job handlers
//     vpn.provision_peer, vpn.revoke_peer, vpn.revoke_peers and
//     vpn.reconcile_node. Every command carries the peer's generation, so
//     retries and reordering are safe and revocation always wins.
//
// Design: docs/modules/vpn-provisioning.md, docs/architecture/control-plane.md.
package provisioning
