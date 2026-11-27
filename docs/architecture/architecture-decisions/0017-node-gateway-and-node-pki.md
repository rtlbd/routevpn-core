# ADR-0017: A separate node gateway and a private PKI for node identity

- **Status:** Accepted
- **Date:** 2026-11-27

## Context

RouteVPN Agents on VPN nodes must reach the Core to enrol, renew their
credentials and report heartbeats (later also to receive commands). Nodes may
sit behind NAT and must expose no management port. Each node needs an
identity that cannot be used by another node, can be revoked at once, and
does not depend on a long-lived shared secret. Signing node certificates
requires an online CA key, which is the most sensitive secret in the system.

## Decision

- **Separate process.** A new binary, `nodegw` (`cmd/nodegw`,
  `internal/app/nodegw`), serves the Agent protocol over gRPC on its own
  port (default 9443). It is the only process that loads the issuing CA key.
  The REST API manages nodes (inventory, state, enrolment tokens, certificate
  revocation) but cannot sign certificates. The worker runs the health sweep.
- **Agents dial out.** The Core never connects to a node.
- **Transport.** TLS 1.3 only. The gateway requests a client certificate and
  verifies it against the RouteVPN root CA when one is presented
  (`VerifyClientCertIfGiven`); `RegisterNode` is the only method allowed
  without one, every other method is refused with `Unauthenticated`.
- **PKI.** An offline root CA (ECDSA P-384, path length 1) signs an online
  issuing CA (ECDSA P-384, path length 0), which signs node client
  certificates and the gateway's server certificate. Node certificates carry
  exactly one URI SAN `spiffe://routevpn/node/{node_id}`, `ExtKeyUsage`
  client authentication only, and a 30-day lifetime by default. The Core
  decides every field; only the CSR's public key is used. The operator CLI
  (`admin pki`) creates the root, the issuing CA and the server certificate
  without database access.
- **Keys are generated on the node** and never seen by the Core. **Every
  certificate uses a new key pair** (enforced by a unique index on the
  SubjectPublicKeyInfo hash), at enrolment and at renewal.
- **Enrolment** uses a single-use token (32 random bytes, prefixed
  `rvn_enrol_`, valid one hour, stored only as SHA-256). Issuing a new token
  invalidates the node's previous unused one. Reuse of a known token is
  audited.
- **Authentication on every call.** The gateway maps the presented
  certificate's SHA-256 fingerprint to its database row and checks that it
  is unrevoked, unexpired and bound to the node named in its SAN. Revocation
  therefore takes effect on the next call, also on open connections, without
  CRLs or OCSP.
- **Renewal** is allowed after half of the current certificate's lifetime;
  other active certificates of the node (except the presented one) are then
  revoked as superseded, so a node has at most two valid certificates.
  Re-enrolment revokes all previous certificates of the node.
- **Server certificate rotation** without restart: the gateway re-reads its
  certificate and key when the files change (checked at most every 30 s) and
  keeps the old pair if the new one is invalid.

## Consequences

- Compromise of the public REST API does not expose the issuing CA key.
- One more process to deploy, monitor and secure (its own port, firewall
  rule, alerts on certificate expiry).
- A database lookup per Agent call (heartbeats every 15 s per node): cheap at
  the planned fleet size, and it makes revocation immediate.
- Rotating the issuing CA or the trust bundle needs a gateway restart.
- The root CA key never touches a running system; losing it means creating a
  new hierarchy and re-enrolling every node.

## Alternatives considered

- **gRPC listener inside the API process:** simpler deployment, but the
  issuing CA key would live in the internet-facing process. Rejected.
- **Pre-shared node tokens instead of certificates:** a long-lived bearer
  secret per node, no hardware-bound key, replay if leaked. Rejected.
- **CRL/OCSP for revocation:** unnecessary in a closed PKI where the server
  can check its own database on every call.
- **Allow key reuse on renewal:** simpler agents, but a stolen key would stay
  valid across renewals. Rejected.
- **TLS termination in Nginx with client certificates forwarded in a
  header:** adds a trust boundary that can be spoofed if misconfigured;
  mTLS terminates in the gateway instead.
