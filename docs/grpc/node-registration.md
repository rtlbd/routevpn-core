# Node Registration and Identity

- **Status:** Implemented (Phase 4). Code: `internal/nodes/agent.go`,
  `internal/app/nodegw`, `internal/platform/pki`.

## Enrolment

```mermaid
sequenceDiagram
  participant Op as Operator
  participant API as Core admin API
  participant DB
  participant AG as Agent (new node)
  participant GW as Node gateway (holds the issuing CA)
  Op->>API: POST /api/v1/admin/nodes {name, region, host, port, capacity}
  API->>DB: vpn_nodes (pending, disabled) + vpn_node_status (unknown)
  Op->>API: POST /api/v1/admin/nodes/{id}/enrolment-token
  API->>DB: store SHA-256(token), expires in 1 h, revoke the previous unused token
  API-->>Op: token (shown once)
  Op->>AG: install the Agent with the token and the root CA bundle
  AG->>AG: generate a key pair locally (P-256, P-384 or Ed25519) and a CSR
  AG->>GW: RegisterNode(token, CSR, agent_version, capabilities) over TLS 1.3 (no client certificate)
  GW->>DB: lock node, lock token, check unused/unrevoked/unexpired
  GW->>GW: sign: SAN spiffe://routevpn/node/{id}, client auth only, 30 days
  GW->>DB: consume token, revoke earlier certificates, record certificate, enrolled, health unknown
  GW-->>AG: node_id, certificate + chain, renew_after, heartbeat_interval
  AG->>GW: Heartbeat with mutual TLS (every 15 s)
  Op->>API: POST /api/v1/admin/nodes/{id}/enable
```

## Rules

- The node's private key is generated on the node and never leaves it.
  **Every certificate needs a new key pair** (unique index on the SPKI hash);
  reusing one returns `ALREADY_EXISTS`.
- Tokens: `rvn_enrol_` followed by 43 base64url characters (32 random
  bytes), single use, valid 1 hour, stored only as SHA-256. Unknown, used,
  revoked and expired tokens are indistinguishable to the caller
  (`UNAUTHENTICATED`). Reuse of a known token is audited with its reason.
  `RegisterNode` is limited to 10 calls per minute per source address.
- A failed enrolment (bad CSR, reused key, old Agent) does not consume the
  token. Concurrent attempts with one token yield one certificate.
- The node ID in the certificate SAN must match the node row the
  certificate's fingerprint is recorded for. Mismatches are rejected and
  audited.
- A node in any administrative state may connect (so a disabled or draining
  node can still report and later be reconciled); it receives no new peers
  unless `enabled`.
- **Revocation:** `POST /api/v1/admin/nodes/{id}/certificates/{certificateID}/revoke`.
  The gateway checks the database on every call, so the next call on any
  connection is refused.
- **Re-enrolment** (for example after a key compromise): issue a new token
  for the enrolled node and enrol again. On success all earlier certificates
  are revoked (`re_enrolled`), health resets to `unknown`, and a
  `vpn.reconcile_node` job is queued.
- **Renewal:** `RenewCertificate` with a CSR for a new key, authenticated
  with the current certificate, allowed once half of its lifetime has passed
  (`FAILED_PRECONDITION` earlier). Agents renew at `renew_after` (two
  thirds). Other active certificates of the node, except the presented one,
  become `superseded`; the presented one stays valid until it expires, so a
  node never holds more than two valid certificates.

## Certificate profile

| Field | Value |
|---|---|
| Subject | `O=RouteVPN, OU=node, CN=node-{node_id}` |
| SAN | exactly one URI: `spiffe://routevpn/node/{node_id}` |
| Key usage | digital signature |
| Extended key usage | client authentication only |
| Basic constraints | not a CA |
| Validity | `NODEGW_NODE_CERT_TTL` (default 30 days, 2 h–90 days), back-dated 5 minutes for clock skew, never beyond the issuing CA's expiry |
| Serial | random 127-bit |

The full PKI is described in [certificate-management.md](../security/certificate-management.md).
