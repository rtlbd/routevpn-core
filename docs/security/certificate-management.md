# Certificate Management

## Edge TLS (Cloudflare)

The site and the API are served only through Cloudflare
([ADR-0036](../architecture/architecture-decisions/0036-cloudflare-edge.md)).
Cloudflare terminates the visitor's TLS; Nginx terminates Cloudflare's
connection to the origin.

**Origin (Nginx, `configs/nginx/site-https.conf.template`, rendered with
`APP_HOST` and `API_HOST`):**
- TLS 1.2/1.3 (Mozilla intermediate: ECDHE AEAD ciphers, no session
  tickets), HSTS for 2 years with `includeSubDomains`.
- Certificate: the **Cloudflare Origin Certificate** in the repository's
  `certs/` (`fullchain.pem`, `privkey.pem`), mounted read-only at
  `/etc/nginx/certs` (`TLS_CERT_DIR` overrides the directory). The
  certificate is committed (it is public); the key is a placeholder in git
  that Nginx refuses, and the real key exists on the server only
  (`certs/README.md`). Key mode `0640`, group 101 (the container's
  Nginx group). An Origin Certificate is valid for up to 15 years and is
  trusted only by Cloudflare: no ACME renewal.
- **Authenticated Origin Pulls:** `ssl_verify_client on` with
  `certs/origin-pull-ca.pem`, Cloudflare's public origin-pull CA (SHA-256
  `9A:1A:C2:B4:BE:15:F9:F2:7E:EE:20:A7:34:CB:A4:E9:89:8F:61:00:1B:3B:D7:C8:4B:69:B5:6A:3E:25:A2:B9`,
  valid until 2029-11-01). Without Cloudflare's client certificate a
  request gets 400.
- **Cloudflare's ranges only:** a TCP peer outside them is closed (444) on
  ports 80 and 443. The ranges come from `scripts/cloudflare-ips.sh`
  (Cloudflare's published lists, written to
  `configs/nginx/cloudflare-realip.conf` and `cloudflare-geo.conf`); as
  committed the files hold none, so the edge refuses everything until the
  script has run. Rerun it when Cloudflare changes its ranges, then
  `docker compose exec nginx nginx -s reload`.
- The client's address is `CF-Connecting-IP`, from Cloudflare's ranges only.
- `make test-edge` checks all of this with the real image (CI: docker
  workflow); `make certs-check` keeps real keys out of git (CI: lint).

**Cloudflare zone settings:**

| Setting | Value | Why |
|---|---|---|
| DNS records of `APP_HOST` (dashboard) and `API_HOST` (external API) | Proxied (orange cloud) | the only way in; the Origin Certificate must cover both |
| DNS record of the node gateway (`NODE_SETUP_GATEWAY`) | **DNS only** (grey cloud) | Agents' mTLS on 9443 must reach the origin directly |
| SSL/TLS encryption mode | **Full (strict)** | Cloudflare checks the Origin Certificate |
| Authenticated Origin Pulls | On (zone-level) | the origin asks for Cloudflare's client certificate |
| Minimum TLS version | 1.2 | as the origin |
| Always Use HTTPS | On | |
| Rocket Loader, Email Address Obfuscation, Web Analytics (automatic setup), Mirage, Zaraz | **Off** | they inject scripts the dashboard's CSP (`script-src 'self'`) blocks |
| Bot Fight Mode, challenges | Not on `API_HOST` (or at least not on `/api/v1/node-setup/*` and the payment webhooks) | the setup script is fetched with `curl` from new nodes; payment providers and API clients cannot answer a challenge |
| Caching | Default (static assets only); never cache `/api/*` | API responses are per user |
| Network → IP Geolocation | On | adds `CF-IPCountry`, the country auto placement falls back to (ADR-0040) |
| Rules → Managed Transforms → "Add visitor location headers" | On | adds `cf-iplatitude` and `cf-iplongitude` for auto placement (ADR-0040) and `cf-ipcity`, recorded with the country (ADR-0049); region and continent are ignored |

Cloudflare's shared origin-pull CA is used by every Cloudflare zone, so
another Cloudflare customer could point a zone at this origin and pass both
checks. A per-hostname origin-pull certificate of our own removes that:
upload it in Cloudflare and replace `certs/origin-pull-ca.pem` with its CA
(and `ORIGIN_PULL_CA_SHA256` in `scripts/check-certs.sh`).

The node gateway's own certificates are separate (below) and alerted on
(`RouteVPNNodeGatewayCertificateExpiring`). The Origin Certificate's expiry
is not monitored by the stack; with up to 15 years' validity, put the date
in the operator calendar.

### Visitor location headers (ADR-0040)

When a customer connects with "auto", the API may place the device on a
nearby region (`SCHEDULER_AUTO_MODE`,
[configuration.md](../operations/configuration.md#auto-placement-api-adr-0040)).
It reads the client's approximate location from three request headers
Cloudflare adds with the two zone settings above:

| Header | From | Used |
|---|---|---|
| `CF-IPCountry` | IP Geolocation | the country's centroid, when there are no coordinates; `XX` (unknown) and `T1` (Tor) mean no location |
| `cf-iplatitude`, `cf-iplongitude` | "Add visitor location headers" | the position, when both are present and in range |
| `cf-ipcity` | "Add visitor location headers" | the city (UTF-8, 1–100 characters, no control or format characters, else dropped), recorded with the country (ADR-0049) |

- **Nginx forwards them unchanged.** `proxy_pass` passes request headers by
  default, and `configs/nginx/proxy.conf` only overwrites
  `X-Forwarded-For`, `X-Forwarded-Proto`, `X-Request-ID`, `Host` and
  `Connection`. Do not clear the `cf-ip*` headers there. They are not in
  the access log format (`configs/nginx/nginx.conf`), and must not be
  added: the location is never logged, by the edge or the API. Since
  [ADR-0049](../architecture/architecture-decisions/0049-client-ip-and-location-records.md)
  the API records the country and city (not the position, except a
  device's rounded last point for placement) on audit records, sessions,
  devices and the connect history.
- **Without the settings** (or in development, without Cloudflare) the
  location is unknown: auto placement cannot prefer nearby regions. Nothing
  fails.
- **Spoofing.** A client can send these headers itself, and Cloudflare
  does not promise to overwrite all of them. For placement that is
  harmless (it only steers the client's own placement among the nodes its
  plan allows), but a spoofed value is recorded as that client's location
  (ADR-0049), so it is shown as "as reported by Cloudflare" and is not
  evidence.
- **A device connected to the VPN** calls the API through its node, so
  Cloudflare geolocates the node. The API treats a request from one of the
  nodes' public addresses (`public_host`, reloaded every 5 minutes in the
  background by `internal/origin`'s node set) as having no location: the
  address is recorded, the location is not. Until the set has loaded once
  after start, every request is treated that way.

## Internal PKI for Core ↔ Agent mTLS (implemented, Phase 4)

```mermaid
flowchart TB
  ROOT[RouteVPN Root CA<br/>offline, ECDSA P-384, 10 y, path length 1]
  INT[Node Issuing CA<br/>held by the node gateway, ECDSA P-384, 2 y, path length 0]
  CORE[Node gateway server certificate<br/>ECDSA P-256, 397 d from bootstrap-server.sh, 90 d by default from the CLI,<br/>server auth]
  NODE[Node client certificates<br/>key generated on the node, 30 d, client auth,<br/>SAN spiffe://routevpn/node/ID]
  ROOT --> INT --> CORE
  INT --> NODE
```

| Item | Policy |
|---|---|
| Root CA | Created offline with `admin pki init-root`. Its key stays in offline storage (or an HSM) and is never mounted into a container. Signs only intermediates. |
| Issuing CA | Created with `admin pki issue-intermediate`. Its key is a secret file read only by the node gateway (`NODEGW_ISSUING_CA_KEY_FILE`); the API and worker never load it. At startup the gateway refuses a root CA as issuing CA, a key that does not match the certificate, and an issuing CA that does not chain to the trust bundle. |
| Gateway server certificate | `admin pki issue-server` (DNS names and/or IP addresses the Agents dial). Server authentication only. Hot-reloaded when its files change (checked at most every 30 s); an invalid new pair is ignored and logged. Nothing renews it: `bootstrap-server.sh --renew-gateway-cert` on a host that CI deploys to ([pki.md](../operations/pki.md#renewing-the-gateway-certificate)). |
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
