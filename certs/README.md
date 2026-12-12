# certs/ — the edge's TLS files (Cloudflare in front)

The site and the API are served only through Cloudflare
([ADR-0036](../docs/architecture/architecture-decisions/0036-cloudflare-edge.md)).
The production Nginx (`deployments/compose.production.yaml`) mounts this
directory read-only at `/etc/nginx/certs` (override with `TLS_CERT_DIR`).
The node gateway (port 9443) does not use it: it has its own PKI.

| File | What | In git |
|---|---|---|
| `fullchain.pem` | the Cloudflare Origin Certificate for `APP_HOST` and `API_HOST` (app.rtlbd.com, api.rtlbd.com) | the real certificate (public): `rtlbd.com`, `*.rtlbd.com`, valid until 2041-12-05 |
| `privkey.pem` | its private key | **placeholder** only, never the key |
| `origin-pull-ca.pem` | Cloudflare's Authenticated Origin Pulls CA (public): Nginx accepts only connections that present a client certificate it signed | the real, public certificate |

A certificate holds no secret, so `fullchain.pem` is committed. The key is
not: the placeholder is not PEM, so Nginx refuses to start until the real key
is on the server, and the edge fails closed instead of serving without it.

## On the server

Only the private key is placed on the server; the certificate comes from
the repository.

- With the CI deploy ([ci-deploy.md](../docs/operations/ci-deploy.md)):
  `scripts/bootstrap-server.sh --origin-key origin.key` (or paste the key
  when asked) installs this `fullchain.pem` and the key in
  `/etc/routevpn/certs` (`TLS_CERT_DIR`). It refuses a key that does not
  belong to the certificate. Each deploy copies `origin-pull-ca.pem` from
  the release there.
- By hand: put the key here as `privkey.pem` (it replaces the placeholder;
  never commit it), `chown root:101 privkey.pem && chmod 0640 privkey.pem`
  (101 is the Nginx container's group).

In Cloudflare: SSL/TLS mode **Full (strict)** and **Authenticated Origin
Pulls** on. The other settings are in
[certificate-management.md](../docs/security/certificate-management.md#edge-tls-cloudflare).

A new Origin Certificate (another hostname, or a new key) replaces
`fullchain.pem` in the repository; its key goes to the server as above.

`origin-pull-ca.pem` is Cloudflare's shared (zone-level) origin-pull CA,
SHA-256 fingerprint
`9A:1A:C2:B4:BE:15:F9:F2:7E:EE:20:A7:34:CB:A4:E9:89:8F:61:00:1B:3B:D7:C8:4B:69:B5:6A:3E:25:A2:B9`,
valid until 2029-11-01. Every Cloudflare customer's zone can present a
certificate it signed; the Cloudflare IP check and Full (strict) narrow
that, and a per-hostname origin-pull certificate of your own removes it
(replace this file with that certificate's CA, in the repository, together
with the fingerprint in `scripts/check-certs.sh`: the CI deploy copies it
from each release).

## Never commit the private key

`.gitignore` ignores `*.pem`; these three are tracked on purpose, so a key
put here **would** show up as a change. `scripts/check-certs.sh` (CI:
`make certs-check`) fails unless `privkey.pem` is the placeholder,
`fullchain.pem` is the placeholder or certificates only (no key, nothing
else), and `origin-pull-ca.pem` is the certificate above; gitleaks also
catches private keys.
