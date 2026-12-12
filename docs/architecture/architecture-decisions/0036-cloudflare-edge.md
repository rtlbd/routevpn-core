# ADR-0036: The site and the API are served only through Cloudflare

- **Status:** Accepted
- **Date:** 2026-12-12

## Context

The production Core runs on one host behind Nginx
([deployment.md](../../operations/deployment.md)). The operator puts it
behind Cloudflare (proxied DNS) for DDoS protection and caching of the
dashboard's static files. Until now Nginx terminated TLS with an ACME
certificate from `TLS_CERT_DIR` and accepted every client. Behind a proxy
that has three consequences:

- every request arrives from a Cloudflare address, so the edge's per-IP rate
  limits, its access log and the API (`X-Forwarded-For`, sign-in alerts,
  audit entries) see Cloudflare instead of the client;
- anyone who learns the origin's address can bypass Cloudflare and its
  protection;
- the node gateway (gRPC, mTLS with the Core's own CA on port 9443) cannot
  pass through Cloudflare's proxy: Cloudflare would terminate the TLS the
  client certificate belongs to, and 9443 is not a port it proxies.

## Decision

1. **The site and the API are reachable only through Cloudflare.** The
   production Nginx (`configs/nginx/site-https.conf`):
   - closes the connection (444) unless the TCP peer is in Cloudflare's
     published ranges (`geo` on `$realip_remote_addr`), on ports 80 and 443;
   - on 443, also requires Cloudflare's origin-pull client certificate
     (**Authenticated Origin Pulls**, `ssl_verify_client on`);
   - takes the client's address from `CF-Connecting-IP`, trusted from
     Cloudflare's ranges only, so rate limits, logs and the API see the
     real client.
2. **The TLS files live in the repository's `certs/`**: `fullchain.pem` and
   `privkey.pem` (the Cloudflare Origin Certificate) are committed as
   placeholders and replaced on the server; `origin-pull-ca.pem` is
   Cloudflare's public origin-pull CA. `TLS_CERT_DIR` still overrides the
   directory. `scripts/check-certs.sh` (CI) fails if a placeholder is
   replaced in git. The placeholders are not PEM, so Nginx does not start
   with them.
3. **Cloudflare's ranges** are written by `scripts/cloudflare-ips.sh` from
   Cloudflare's published lists into `configs/nginx/cloudflare-realip.conf`
   and `cloudflare-geo.conf`. As committed they list no range, so the edge
   refuses everything until the script has run: it fails closed.
4. **The node gateway is not behind Cloudflare.** Its hostname is a
   DNS-only record, set as `NODE_SETUP_GATEWAY`; its PKI is unchanged.
5. The Cloudflare zone runs SSL mode **Full (strict)**, Authenticated Origin
   Pulls on, and no feature that rewrites pages or injects scripts (they
   break the dashboard's CSP): see
   [certificate-management.md](../../security/certificate-management.md#edge-tls-cloudflare).

**Amendment (2026-12-12).** The Origin Certificate itself is public, so
`certs/fullchain.pem` now holds the real one (`rtlbd.com`, `*.rtlbd.com`,
valid until 2041-12-05). Only `privkey.pem` stays a placeholder.
`scripts/check-certs.sh` accepts certificates only in `fullchain.pem`, and
fails on a key or anything else there and on anything but the placeholder in
`privkey.pem`. Without the key, Nginx still does not start.

## Consequences

- Better: the origin cannot be reached around Cloudflare (two independent
  checks); per-IP limits and every recorded address are the client's again;
  the Origin Certificate lasts up to 15 years, so the edge needs no ACME
  renewal.
- **Cloudflare sees all site and API traffic in plaintext**: passwords,
  tokens, TOTP codes, and device configurations with their private keys
  (`GET /api/v1/devices/{id}/config`, ADR-0034). Cloudflare is now inside
  the trust boundary ([threat-model.md](../../security/threat-model.md)).
- The Core depends on Cloudflare for its availability; the node gateway does
  not (Agents keep working while Cloudflare is down).
- Cloudflare's shared origin-pull CA signs a certificate every Cloudflare
  zone can present; together with the range check that still admits another
  Cloudflare customer pointing a zone at this origin. A per-hostname
  origin-pull certificate of our own closes that (a follow-up; replace
  `origin-pull-ca.pem` with its CA).
- Cloudflare's ranges must be refreshed when Cloudflare changes them; until
  the deploy job does it on every deployment, an operator reruns the script.
- `make test-edge` (CI) checks the behaviour with the real Nginx image.
- Building this found two existing faults in the production files, fixed
  with it: the override's `../configs/...` mounts resolved outside the
  checkout (Compose resolves them from the project directory), and the
  Nginx healthcheck followed the HTTP→HTTPS redirect to a port the container
  does not listen on, so the service never became healthy.
  `scripts/check-compose-mounts.sh` (`make compose-config`) now checks the
  mounts.

## Alternatives considered

- **Firewall-only allowlist on the host.** Recommended in addition, but
  outside the repository and easy to lose on a rebuilt host; the Nginx
  checks travel with the code and are tested.
- **Cloudflare Tunnel (cloudflared) with no public port.** Removes the
  open port altogether, but adds a daemon and an outbound dependency to the
  stack; possible later without changing the TLS layout.
- **Keep ACME certificates.** Works behind Cloudflare too, but renewal is
  another moving part, and the Origin Certificate is only trusted by
  Cloudflare, which is the point.
- **Put the node gateway behind Cloudflare (Spectrum or gRPC proxying).**
  Cloudflare would terminate the mTLS that authenticates every node.
