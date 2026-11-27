# PKI Runbook (Core ↔ Agent mTLS)

The node gateway (`nodegw`) authenticates RouteVPN Agents with client
certificates from a private RouteVPN PKI. This runbook creates and maintains
that PKI. Design and policy: [certificate-management.md](../security/certificate-management.md),
[ADR-0017](../architecture/architecture-decisions/0017-node-gateway-and-node-pki.md).

All commands are subcommands of the admin CLI. They need **no database and
no configuration**, never overwrite existing files, write private keys with
mode `0600` and certificates with `0644`:

```sh
admin pki init-root          --out DIR [--name NAME] [--days 3650]
admin pki issue-intermediate --root-dir DIR --out DIR [--name NAME] [--days 730]
admin pki issue-server       --ca-dir DIR --out DIR --dns NAMES [--ip ADDRS] [--name NAME] [--days 90]
```

Run them from a source checkout (`go run ./cmd/admin pki ...`), from a built
binary (`bin/admin`, `make build`), or from the image
(`docker run --rm --user "$(id -u):$(id -g)" -v "$PWD/pki:/pki" --entrypoint /app/admin IMAGE pki ...`).

| Files | Contents | Where it goes |
|---|---|---|
| `root.crt` | Root CA certificate (trust bundle) | Gateway (`NODEGW_CLIENT_CA_FILE`) and every Agent |
| `root.key` | Root CA key | **Offline only.** Never on a server. |
| `issuing.crt`, `issuing.key` | Issuing CA certificate and key | Gateway only (`NODEGW_ISSUING_CA_CERT_FILE`, `NODEGW_ISSUING_CA_KEY_FILE`) |
| `server.crt`, `server.key` | Gateway TLS chain (leaf + issuing CA) and key | Gateway only (`NODEGW_TLS_CERT_FILE`, `NODEGW_TLS_KEY_FILE`) |

## Development

`./scripts/gen-dev-env.sh` creates a development hierarchy in
`secrets/pki/{root,issuing,nodegw}` (server certificate for `nodegw`,
`localhost` and `127.0.0.1`) and Compose mounts it. The script needs Go.
The development root key sits next to the other files: never use this PKI
outside development.

## Production setup

1. **Root CA, on an offline machine** (air-gapped laptop or HSM-backed
   host):

   ```sh
   admin pki init-root --out ./root --name "RouteVPN Root CA"
   admin pki issue-intermediate --root-dir ./root --out ./issuing --name "RouteVPN Node Issuing CA 2026"
   admin pki issue-server --ca-dir ./issuing --out ./nodegw --dns nodegw.example.com --ip 203.0.113.10
   ```

   Use the DNS name and/or address Agents will dial. Move `root/root.key` to
   offline storage (encrypted, with a second copy) and remove it from the
   working machine.
2. **Copy to the Core host** into `${SECRETS_DIR}/pki/` with the layout
   Compose expects: `root/root.crt`, `issuing/issuing.crt`,
   `issuing/issuing.key`, `nodegw/server.crt`, `nodegw/server.key`. The
   containers run as UID 65532: make the two key files readable by that user
   only (for example `chown 65532:65532` and mode `0400`); certificates may
   be `0444`. The root key is never copied.
3. **Start the gateway:** `docker compose -f compose.yaml -f deployments/compose.production.yaml up -d nodegw`.
   It refuses to start if the issuing key does not match its certificate,
   if a root CA was configured as issuing CA, or if the issuing CA does not
   chain to `root.crt`. Check `docker compose logs nodegw` for
   `routevpn node gateway started`.
4. **Firewall:** allow the gRPC port (default 9443) only from the VPN
   nodes' addresses. The gateway is not behind Nginx; mutual TLS terminates
   in it.
5. **Agents** get `root.crt` and the gateway address. They enrol with a
   token from `POST /api/v1/admin/nodes/{id}/enrolment-token`.

## Routine operations

| Task | Procedure |
|---|---|
| Renew the gateway server certificate (90 days; alert at 14 days left) | `admin pki issue-server` into a new directory, then **overwrite** `server.crt` and `server.key` **in place** (for example `cat new.crt > server.crt`). The gateway reloads them within 30 s. Compose file secrets are bind mounts of a single file: replacing the file by rename is not seen inside the container (restart `nodegw` in that case). |
| Rotate the issuing CA (2 years) | [certificate-management.md](../security/certificate-management.md#rotation-of-the-issuing-ca); requires a gateway restart. |
| Node certificate renewal | Automatic: Agents call `RenewCertificate` after `renew_after`. |
| Revoke a node certificate | `POST /api/v1/admin/nodes/{id}/certificates/{certificateID}/revoke` (permission `nodes:enrol`); effective on the next call. |
| Re-enrol a node | Issue a new enrolment token for it and run the Agent's enrolment again; earlier certificates are revoked. |
| Check expiries | `routevpn_nodegw_certificate_expiry_timestamp_seconds` on the gateway's ops listener, or `openssl x509 -noout -enddate -in server.crt`. |

## Compromise

See [certificate-management.md](../security/certificate-management.md#compromise-response).
