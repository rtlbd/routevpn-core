# Node Registration and Identity

- **Status:** Design (Phase 4).

## Enrolment

```mermaid
sequenceDiagram
  participant Op as Operator
  participant API as Core admin API
  participant DB
  participant AG as Agent (new node)
  participant CA as RouteVPN CA (in Core)
  Op->>API: POST /api/v1/admin/nodes {name, region, endpoint}
  API->>DB: vpn_nodes(state=pending_enrolment)
  Op->>API: POST /api/v1/admin/nodes/{id}/enrolment-token
  API->>DB: store SHA-256(token), expires in 1h, single use
  API-->>Op: token (shown once)
  Op->>AG: install agent with token + Core CA bundle
  AG->>AG: generate Ed25519/ECDSA P-256 key pair locally + CSR
  AG->>API: RegisterNode(token, CSR, agent_version, capabilities) over server-auth TLS
  API->>DB: verify + consume token (single use), bind node_id
  API->>CA: sign CSR (SAN URI spiffe://routevpn/node/{node_id}, 30-day validity)
  API->>DB: store certificate fingerprint, serial, not_after
  API-->>AG: client certificate + chain
  AG->>API: reconnect with mTLS → Connect stream, Heartbeat
```

## Rules

- The node's private key is generated on the node and never leaves it.
- An enrolment token is single use, short-lived, and stored only as a hash.
  Reuse attempts are audited.
- The node ID in the certificate SAN must match the node row bound to that
  certificate's fingerprint. Mismatches are rejected and audited.
- A node in `disabled` state may still connect (so it can be drained and
  reconciled), but receives no new peers.
- Revocation: an admin can revoke a node certificate (fingerprint
  denylist checked on every handshake). Short certificate lifetimes limit
  exposure.
- Renewal: the Agent requests a new certificate (`RenewCertificate`, Phase 4)
  when 2/3 of its lifetime has elapsed, authenticated with its current
  certificate. See [certificate-management.md](../security/certificate-management.md).
