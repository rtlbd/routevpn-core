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

`--days` is at most 397 for `issue-server` and 1825 for
`issue-intermediate`. A certificate never outlives the CA that signs it: the
CLI shortens it to the CA's last day.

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
   admin pki issue-server --ca-dir ./issuing --out ./nodegw --dns nodegw.example.com --ip 203.0.113.10 --days 397
   ```

   Use the DNS name and/or address Agents will dial. `--days 397` is the
   longest the CLI issues; without it the gateway certificate ends after 90
   days, and nothing renews it by itself
   ([below](#renewing-the-gateway-certificate)). Move `root/root.key` to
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
| Renew the gateway server certificate (397 days from the bootstrap, 90 by the CLI's default; alert at 14 days left) | [Renewing the gateway certificate](#renewing-the-gateway-certificate). Nothing does it by itself. |
| Rotate the issuing CA (2 years) | [certificate-management.md](../security/certificate-management.md#rotation-of-the-issuing-ca); requires a gateway restart. Do it before the issuing CA ends: no gateway certificate can last longer than it. |
| Node certificate renewal | Automatic: Agents call `RenewCertificate` after `renew_after`. |
| Revoke a node certificate | `POST /api/v1/admin/nodes/{id}/certificates/{certificateID}/revoke` (permission `nodes:enrol`); effective on the next call. |
| Re-enrol a node | Issue a new enrolment token for it and run the Agent's enrolment again; earlier certificates are revoked. |
| Check expiries | `routevpn_nodegw_certificate_expiry_timestamp_seconds` on the gateway's ops listener, or `openssl x509 -noout -enddate -in server.crt`. |

## Renewing the gateway certificate

The gateway's server certificate is issued once. **Nothing renews it by
itself**, and Agents refuse an expired one.

**When.** Its last day:

```sh
sudo openssl x509 -noout -enddate -in /etc/routevpn/secrets/pki/nodegw/server.crt
```

Renew it some weeks before. Put the day in a calendar: the reminders below
reach you only if you read deploy logs or have set up alert delivery
([monitoring.md](monitoring.md#alert-delivery)).
- `scripts/bootstrap-server.sh` prints the day in its closing list.
- The deploy command prints a warning at every deploy from 30 days before.
- The alert `RouteVPNNodeGatewayCertificateExpiring` fires 14 days before.

**How, on a host that CI deploys to**
([ci-deploy.md](ci-deploy.md#the-gateway-certificate)):

```sh
sudo /opt/routevpn/current/scripts/bootstrap-server.sh --renew-gateway-cert
```

The command:
- issues a new key and certificate for 397 days from the issuing CA on the
  host, with the admin CLI of the deployed Core image, in a container
  without network. The image is the one named in
  `/opt/routevpn/state/images.env`, which the deploy user writes
  (`--image` names another; see the
  [ADR-0037 amendment](../architecture/architecture-decisions/0037-ci-deploy-over-ssh.md)
  on what root runs there);
- keeps the DNS names and addresses of the current certificate (others:
  `--gateway HOST`, `--gateway-ip IP[,IP]`);
- checks that the certificate chains to the root CA and that the key
  belongs to it. If not, it changes nothing;
- writes both into the two files that are there, so their owner, mode and
  the container's mounts stay as they are. It saves the previous pair
  first. If a write fails it puts the previous pair back and says so; if
  that fails too, it says that the two files may not fit each other, keeps
  the previous pair in `secrets/pki/nodegw/.renew.XXXXXX/` (`previous.key`,
  `previous.crt`) and prints that path and the commands that put it back.
  Do not restart `nodegw` or deploy until the two files fit;
- prints the new last day, and warns when that is earlier than 397 days
  because the issuing CA ends first.

`nodegw` looks at the files when a client connects, at most every 30
seconds, and serves the new certificate from then on. No restart and no
deploy are needed, and connected Agents stay connected. To see what it
serves:

```sh
openssl s_client -connect nodegw.example.com:9443 </dev/null 2>/dev/null | openssl x509 -noout -enddate
```

Afterwards make a new [copy of the secrets](ci-deploy.md#the-copy-of-the-secrets):
the old copy holds the old certificate.

**How, anywhere else:** issue the certificate into a new directory and
overwrite the two files **in place**, the key first:

```sh
admin pki issue-server --ca-dir "$SECRETS_DIR/pki/issuing" --out ./new --dns nodegw.example.com --days 397
cat new/server.key > "$SECRETS_DIR/pki/nodegw/server.key"   # keeps inode, owner and mode
cat new/server.crt > "$SECRETS_DIR/pki/nodegw/server.crt"
rm -r new
```

Compose file secrets are bind mounts of a single file: a file put in place
by rename (`mv`, `install`) is not seen inside the container until `nodegw`
is restarted ([deployment.md](deployment.md#rotating-the-gateway-tls-certificate)).

**If nobody renews it:**
- An Agent that connects after the last day refuses the certificate. A node
  whose connection breaks (a restart on either side, a network fault) stays
  disconnected: it receives no commands, so no new peer and no revocation
  reaches it, and it reports no usage. Tunnels that exist keep working.
- `nodegw` refuses to start with an expired certificate. After a restart it
  stays down.
- A deploy would therefore fail, and so would its rollback. The deploy
  command checks first: with an expired certificate it refuses to deploy,
  changes nothing and prints the renewal command.

Renewing after the last day works the same way: the command does not need
`nodegw` to run. Start `nodegw` again afterwards if it is down
(`$COMPOSE up -d nodegw`, [ci-deploy.md](ci-deploy.md#operating-the-deployed-stack)).

**The issuing CA ends too** (after 2 years by default). A renewal in its
last 397 days gives a certificate that ends with the CA, and the command
says so. Rotate the issuing CA before that day; it needs the offline root
key and a gateway restart
([certificate-management.md](../security/certificate-management.md#rotation-of-the-issuing-ca)).

## Compromise

See [certificate-management.md](../security/certificate-management.md#compromise-response).
