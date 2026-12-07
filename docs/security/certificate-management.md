# Certificate Management

## Edge TLS (implemented configuration)

- Nginx terminates TLS with `configs/nginx/site-https.conf` (Mozilla
  intermediate: TLS 1.2/1.3, ECDHE AEAD ciphers, no session tickets, HSTS
  for 2 years with `includeSubDomains`).
- Certificates are mounted read-only from `TLS_CERT_DIR` (`fullchain.pem`,
  `privkey.pem`, key mode `0640` readable by the container user's group or
  `0644` on a root-only directory).
- Renewal: ACME (for example certbot or lego on the host, DNS-01 or
  HTTP-01) every 60 days for 90-day certificates. Reload with
  `docker compose exec nginx nginx -s reload`.
- Monitoring: in production the API probes the certificate Nginx
  **serves** every 5 minutes over the edge network
  (`EDGE_TLS_PROBE_ADDR`, `EDGE_TLS_SERVER_NAME`), so a renewed file that
  Nginx was not reloaded with still alerts. `RouteVPNEdgeCertificateExpiring`
  (under 14 days), `RouteVPNEdgeCertificateExpiringSoon` (under 3 days,
  critical), `RouteVPNEdgeCertificateInvalid` (does not verify: expired,
  untrusted chain or wrong name) and `RouteVPNEdgeCertificateProbeFailing`
  ([monitoring.md](../operations/monitoring.md)). The probe runs inside the
  host: a CDN or load balancer in front of Nginx, and DNS, are not checked;
  an external uptime check covers those. The node gateway's own
  certificates are alerted on (`RouteVPNNodeGatewayCertificateExpiring`).

## Internal PKI for Core ↔ Agent mTLS (implemented, Phase 4)

```mermaid
flowchart TB
  ROOT[RouteVPN Root CA<br/>offline, ECDSA P-384, 10 y, path length 1]
  INT[Node Issuing CA<br/>held by the node gateway, ECDSA P-384, 2 y, path length 0]
  CORE[Node gateway server certificate<br/>ECDSA P-256, 90 d, server auth]
  NODE[Node client certificates<br/>key generated on the node, 30 d, client auth,<br/>SAN spiffe://routevpn/node/ID]
  ROOT --> INT --> CORE
  INT --> NODE
```

| Item | Policy |
|---|---|
| Root CA | Created offline with `admin pki init-root`. Its key stays in offline storage (or an HSM) and is never mounted into a container. Signs only intermediates. |
| Issuing CA | Created with `admin pki issue-intermediate`. Its key is a secret file read only by the node gateway (`NODEGW_ISSUING_CA_KEY_FILE`); the API and worker never load it. At startup the gateway refuses a root CA as issuing CA, a key that does not match the certificate, and an issuing CA that does not chain to the trust bundle. |
| Gateway server certificate | `admin pki issue-server` (DNS names and/or IP addresses the Agents dial). Server authentication only. Hot-reloaded when its files change (checked at most every 30 s); an invalid new pair is ignored and logged. |
| Node certificates | Signed from a CSR at enrolment and renewal; the key is generated on the node and never seen by the Core; **a new key for every certificate**. Default lifetime 30 days (`NODEGW_NODE_CERT_TTL`), renewal allowed after half and expected at two thirds of the lifetime. Profile: [node-registration.md](../grpc/node-registration.md#certificate-profile). |
| Revocation | Checked on **every call** against `vpn_node_certificates` (fingerprint lookup), not only at the handshake, so it applies to open connections at once. No CRL/OCSP (closed PKI). Short lifetimes limit exposure further. |
| Trust | The gateway verifies node certificates against the root only (`NODEGW_CLIENT_CA_FILE`). Agents trust only the root bundle, never system roots, for the gateway. |
| Expiry monitoring | `routevpn_nodegw_certificate_expiry_timestamp_seconds{certificate="server"\|"issuing_ca"\|"trust_anchor"}`; alert `RouteVPNNodeGatewayCertificateExpiring` at 14 days. |

Operator procedures (creating the hierarchy, rotation, file permissions):
[operations/pki.md](../operations/pki.md).

### Rotation of the issuing CA

1. On the offline host, create a new intermediate with
   `admin pki issue-intermediate` into a new directory.
2. Issue a new gateway server certificate from it (`admin pki issue-server`).
3. Replace the gateway's issuing CA and server certificate files and
   restart the gateway (the issuing CA is read only at startup).
4. New node certificates come from the new intermediate. Existing node
   certificates stay valid: Agents present their own chain, and the gateway
   verifies against the root. They are replaced at their next renewal
   (≤ 30 days).
5. Destroy the old intermediate's key.

## Compromise response

- **Node key:** revoke the node's certificates
  (`POST /api/v1/admin/nodes/{id}/certificates/{certificateID}/revoke`),
  disable the node, issue a new enrolment token and re-enrol (which revokes
  every earlier certificate and queues a reconciliation).
- **Issuing CA:** emergency rotation per the procedure above. Certificates
  an attacker mints with the stolen key are refused by the gateway, which
  accepts only certificates it recorded in its database; rotate anyway,
  because they still verify against the root. If the database may also be
  affected, re-enrol every node (this revokes their old certificates). If
  the root may be compromised, create a new hierarchy, update the Agents'
  trust bundle and re-enrol.
- **Edge key:** revoke with the CA, reissue, reload Nginx.
