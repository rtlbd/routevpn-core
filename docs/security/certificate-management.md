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
  `docker compose exec nginx nginx -s reload`. Alert when expiry is under
  14 days (blackbox exporter, Phase 7).

## Internal PKI for Core ↔ Agent mTLS (Phase 4)

```mermaid
flowchart TB
  ROOT[RouteVPN Root CA<br/>offline, 10y, P-384]
  INT[Node Issuing CA<br/>online in Core, 2y]
  CORE[Core gRPC server/client certs<br/>90d]
  NODE[Node client certs<br/>30d, SAN spiffe://routevpn/node/ID]
  ROOT --> INT --> CORE
  INT --> NODE
```

| Item | Policy |
|---|---|
| Root CA | Generated offline, key kept in offline storage or an HSM. Only signs intermediates. |
| Issuing CA | Key held by the Core as a `_FILE` secret (later KMS/HSM). Signs node and Core certs. |
| Node certs | Key generated on the node. 30-day lifetime. Renewed at 2/3 of lifetime over the existing mTLS channel. |
| Core certs | 90 days, renewed by an operator job. Both old and new are valid during overlap. |
| Revocation | Fingerprint denylist in PostgreSQL, checked on handshake. Short lifetimes limit exposure. CRL/OCSP are not needed for a closed PKI. |
| Trust | Agents trust only the RouteVPN root (pinned bundle), never the system roots, for Core connections. |

### Rotation of the issuing CA

1. Create a new intermediate under the root.
2. Distribute a bundle containing both intermediates. Agents trust via the root.
3. Switch signing to the new intermediate.
4. When every node certificate signed by the old intermediate has expired
   or been renewed (≤ 30 days), retire it.

## Compromise response

- **Node key:** add the fingerprint to the denylist, disable the node, issue
  a new enrolment token, re-enrol, and reconcile.
- **Issuing CA:** emergency rotation per the procedure above, with a
  shortened overlap. Re-enrol all nodes.
- **Edge key:** revoke with the CA, reissue, reload Nginx.
