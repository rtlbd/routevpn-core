# certs/ — the edge's TLS files (Cloudflare in front)

The site and the API are served only through Cloudflare
([ADR-0036](../docs/architecture/architecture-decisions/0036-cloudflare-edge.md)).
The production Nginx (`deployments/compose.production.yaml`) mounts this
directory read-only at `/etc/nginx/certs` (override with `TLS_CERT_DIR`).
The node gateway (port 9443) does not use it: it has its own PKI.

| File | What | In git |
|---|---|---|
| `fullchain.pem` | the Cloudflare Origin Certificate for the site and API hostname | **placeholder** only |
| `privkey.pem` | its private key | **placeholder** only |
| `origin-pull-ca.pem` | Cloudflare's Authenticated Origin Pulls CA (public): Nginx accepts only connections that present a client certificate it signed | the real, public certificate |

The placeholders are not PEM: Nginx refuses to start with them, so a server
without the real files fails closed instead of serving a wrong certificate.

## On the server

With the CI deploy ([ci-deploy.md](../docs/operations/ci-deploy.md)),
`scripts/bootstrap-server.sh` installs the certificate and key in
`/etc/routevpn/certs` (`TLS_CERT_DIR`) and does steps 1 and 2 for you; each
deploy copies `origin-pull-ca.pem` from the release there. By hand:

1. In Cloudflare: SSL/TLS → Origin Server → Create Certificate (the site and
   API hostnames). Save the certificate as `fullchain.pem` and the key as
   `privkey.pem` here, on the server only.
2. Permissions: `chown root:101 privkey.pem && chmod 0640 privkey.pem`
   (101 is the Nginx container's group); `fullchain.pem` and
   `origin-pull-ca.pem` `0644`.
3. In Cloudflare: SSL/TLS mode **Full (strict)** and **Authenticated Origin
   Pulls** on. The other settings are in
   [certificate-management.md](../docs/security/certificate-management.md#edge-tls-cloudflare).

`origin-pull-ca.pem` is Cloudflare's shared (zone-level) origin-pull CA,
SHA-256 fingerprint
`9A:1A:C2:B4:BE:15:F9:F2:7E:EE:20:A7:34:CB:A4:E9:89:8F:61:00:1B:3B:D7:C8:4B:69:B5:6A:3E:25:A2:B9`,
valid until 2029-11-01. Every Cloudflare customer's zone can present a
certificate it signed; the Cloudflare IP check and Full (strict) narrow
that, and a per-hostname origin-pull certificate of your own removes it
(replace this file with that certificate's CA, in the repository, together
with the fingerprint in `scripts/check-certs.sh`: the CI deploy copies it
from each release).

## Never commit the real files

`.gitignore` ignores `*.pem`; these three are tracked on purpose, so a real
key put here **would** show up as a change. `scripts/check-certs.sh` (CI:
`make certs-check`) fails unless `fullchain.pem` and `privkey.pem` are the
placeholders and `origin-pull-ca.pem` is the certificate above; gitleaks
also catches private keys.
