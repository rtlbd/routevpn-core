# Rotating `AUTH_TOTP_ENCRYPTION_KEY`

`AUTH_TOTP_ENCRYPTION_KEY` ([configuration.md](configuration.md#authentication-api))
is the only key that encrypts data stored in the database. Replacing it
without re-encrypting that data locks every staff member out of two-factor
sign-in and makes every scratch card unusable. The admin CLI re-encrypts
the data:

```sh
admin rotate-totp-key --new-key-file PATH [--dry-run] [--abandon-unsealed-cards]
```

Rotate the key when it may have been exposed (a leaked secrets directory or
backup that held it, an operator with access to it leaving) or when your
key policy requires it.

## What the key protects

| Table.column | What | How | Additional data |
|---|---|---|---|
| `user_totp.secret_ciphertext` | TOTP secret of every enrolled (or enrolling) user | AES-256-GCM under the key (`internal/auth.SecretBox`) | `routevpn.totp.v1:<user id>` |
| `cards.code_hash` | Card number, to look it up | HMAC-SHA-256 under the card key, HKDF-SHA-256(key, `routevpn voucher card numbers v1`) (`internal/cards.DeriveKey`) | — |
| `cards.code_sealed` | Card number, so unused cards can be exported again | AES-256-GCM under HKDF-SHA-256(card key, `routevpn card numbers sealed v1`) | the card ID |
| `device_keys.private_key_sealed` | Private key of a Core-generated device key (ADR-0034), so its configuration can be shown again | AES-256-GCM under HKDF-SHA-256(key, `routevpn device private keys v1`) (`internal/devices.KeySealer`) | the key row's ID |
| `vpn_managed_engines.private_key_sealed` | Server private key of a Core-managed VPN engine (ADR-0035), so a reinstalled node gets it back | AES-256-GCM under HKDF-SHA-256(key, `routevpn engine private keys v1`) (`internal/engines.SealerFor`) | the engine row's ID |
| `vpn_probe_peers.private_key_sealed` | Private key of the connection probe's permanent peer on a node (ADR-0039), so the probe can open a tunnel with it | AES-256-GCM under HKDF-SHA-256(key, `routevpn probe peer private keys v1`) (`internal/devices.NewProbeKeySealer`) | the probe peer row's ID |
| `backup_destinations.secret_sealed` | Secret access key of an off-host backup destination (ADR-0042) | AES-256-GCM under HKDF-SHA-256(key, `routevpn backup secrets v1`) (`internal/backups.SecretBox`) | the table and the row's ID |
| `backup_operations.secret_sealed` | A queued or running restore's age identity (ADR-0042); wiped when the backup runner takes it | as above | the table and the row's ID |
| `idempotency_keys.request_hash` | Keyed hash of a request sent with `Idempotency-Key` (ADR-0045), so a retry is matched without keeping a guessable hash of a password | HMAC-SHA-256 under HKDF-SHA-256(key, `routevpn idempotency request hash v1`) (`internal/platform/idempotency`). Not rotated: the rows expire within 24 hours, and until then a retry with an old key is refused as a different request | — |

The worker also derives its engine-key **export** key pair from the key
(HKDF-SHA-256, `routevpn engine key export v1`). Nothing stored depends on
it: after a rotation, Agents simply seal exported keys to the new public
key.

Nothing else uses the key. Recovery codes (`user_recovery_codes`), refresh
and e-mail tokens, MFA challenges and sign-in codes are unkeyed SHA-256
hashes, and the legacy vouchers of migration 00016 used an unkeyed SHA-256.

A card's hash cannot be recomputed without its number, so a card is re-keyed
by opening its sealed number. **Cards made before migration 00031 have no
sealed number** and cannot be re-keyed: after the rotation their numbers
are no longer recognised (activation, rebinding, redemption and reset by
number all fail as for an unknown number). The command refuses to rotate
while such cards exist in a batch that is not removed, unless you pass
`--abandon-unsealed-cards`. Cards in removed batches are already unusable
and do not block the rotation.

## How the command works

1. It reads the **configured** key the way the API does
   (`AUTH_TOTP_ENCRYPTION_KEY` or `AUTH_TOTP_ENCRYPTION_KEY_FILE`, exactly
   one) and the **new** key from the file given by `--new-key-file` (same
   format: 32 bytes, standard base64; surrounding white space is ignored).
   Neither key is ever accepted as an argument, printed or logged, and no
   plaintext is printed: the output has counts only.
2. If the two keys are equal it only verifies that every value opens under
   that key and writes nothing (see [Running it again](#running-it-again)).
3. With `--dry-run` it opens every value in one read-only snapshot, takes no
   locks, writes nothing, prints the counts and reports what would block
   the rotation. The services may keep running.
4. Otherwise it refuses if any database session of the API or the worker
   (`application_name = routevpn-api` or `routevpn-worker`) is open, then,
   in **one transaction**:
   - takes `EXCLUSIVE` locks on `user_totp`, `cards`, `device_keys`,
     `vpn_managed_engines`, `vpn_probe_peers`, `backup_destinations` and
     `backup_operations`, in that order (waiting at most 10 s): nothing
     else can write them, or lock rows in them, until the transaction ends;
     plain reads continue;
   - opens every value: each one opens under the configured key, already
     opens under the new key (an earlier run), or is **unreadable**;
   - refuses, writing nothing, if any value is unreadable or (without
     `--abandon-unsealed-cards`) a live card has no sealed number;
   - re-encrypts every value under the configured key (fresh nonces, same
     additional data; card hashes recomputed) and leaves values already
     under the new key unchanged;
   - writes the audit entry `auth.totp_key_rotated` (actor `system`,
     metadata `via=cli` and the counts) and commits.

   Either every value is under the new key or, on any error, none was
   changed. Tables are read and written 1000 rows per statement in key
   order, so memory stays bounded; the time is proportional to the number
   of cards and TOTP enrolments, and the locks are held for all of it.
5. It prints the counts per table and the next steps.

Why one transaction and not resumable batches: `user_totp` holds one row per
enrolled user and `cards` at most 10 000 rows per batch, and the API must be
stopped anyway (below), so a long transaction costs nothing extra while it
makes a half-rotated database impossible. If a run is interrupted (killed,
connection lost), PostgreSQL rolls it back and the data stays under the
configured key.

### Why the API and the worker must be stopped

The API and the worker read the key once at startup. While the API runs
with the old key it would write new TOTP enrolments, card batches and
device keys under the old key after the rotation commits, and it could no
longer open anything rotated. The worker does the same with the server keys
of VPN engines it adopts (ADR-0035) and the keys of the probe peers it
makes (ADR-0039). The lock keeps those writes out
*during* the transaction; stopping the services keeps them out *after* it.
Stop **every** API and worker instance (all HA replicas).

The node gateway never uses the key and may keep running. While the worker
is stopped, no job runs: peers are neither provisioned nor revoked, and
e-mails wait. They catch up when it starts again.

## Procedure (Docker Compose)

`$COMPOSE` is your compose command, and `$SECRETS_DIR` the directory of the
compose secrets (`./secrets` in development):

- **On a host that CI deploys to** ([ci-deploy.md](ci-deploy.md#operating-the-deployed-stack)),
  as root, from the running release and with the deployed images:

  ```sh
  cd -P /opt/routevpn/current
  export COMPOSE="docker compose --env-file /etc/routevpn/.env --env-file /opt/routevpn/state/images.env -f compose.yaml -f deployments/compose.production.yaml"
  export SECRETS_DIR=/etc/routevpn/secrets
  ```

  Without `images.env` the `admin` service would look for
  `routevpn-core:dev`. Without `cd -P` Compose would see another project
  directory, take PostgreSQL's configuration as changed and make its
  container again in step 7. No deploy may run meanwhile: it would start
  the API and the worker. Do not push a tag until step 7 is done.
- **On a manual checkout** ([deployment.md](deployment.md)): from the
  checkout,
  `docker compose --env-file /etc/routevpn/.env -f compose.yaml -f deployments/compose.production.yaml`
  and `SECRETS_DIR=/etc/routevpn/secrets`.

The `admin` service does not mount the TOTP key, so the commands below mount
the current key and the new key file for this run only. Both files must be
readable by the container user (uid 65532), like the existing secret.

1. **Back up first.** Take a fresh backup
   ([backup-restore.md](backup-restore.md)) and make sure you have a copy of
   the current key that is not in `$SECRETS_DIR`: on a host that CI deploys
   to, a current [copy of the secrets](ci-deploy.md#the-copy-of-the-secrets).

2. **Create the new key** next to the current one, and store a copy in your
   secret store **before** going on (once the rotation commits, the data is
   unreadable without it):

   ```sh
   (umask 077; openssl rand -base64 32 > "$SECRETS_DIR/totp_encryption_key.new")
   # In production, the owner and mode of the current key:
   chown 65532:65532 "$SECRETS_DIR/totp_encryption_key.new" && chmod 0400 "$SECRETS_DIR/totp_encryption_key.new"
   ```

3. **Dry run** (services may keep running):

   ```sh
   $COMPOSE run --rm -T \
     -v "$SECRETS_DIR/totp_encryption_key:/run/secrets/totp_encryption_key:ro" \
     -v "$SECRETS_DIR/totp_encryption_key.new:/run/secrets/totp_encryption_key.new:ro" \
     -e AUTH_TOTP_ENCRYPTION_KEY_FILE=/run/secrets/totp_encryption_key \
     admin rotate-totp-key --new-key-file /run/secrets/totp_encryption_key.new --dry-run
   ```

   Example output:

   ```text
   dry run (nothing written):
     user_totp.secret_ciphertext       3 rows: 3 under the configured key, 0 already under the new key, 0 unreadable
     cards.code_hash, cards.code_sealed 5 cards: 5 under the configured key, 0 already under the new key, 0 unreadable, 0 without a sealed number (0 of them in batches that are not removed)
     device_keys.private_key_sealed     2 rows: 2 under the configured key, 0 already under the new key, 0 unreadable
     vpn_managed_engines.private_key_sealed 1 rows: 1 under the configured key, 0 already under the new key, 0 unreadable
     vpn_probe_peers.private_key_sealed 1 rows: 1 under the configured key, 0 already under the new key, 0 unreadable
     backup_destinations, backup_operations secret_sealed 2 values: 2 under the configured key, 0 already under the new key, 0 unreadable
   ```

   - `unreadable` above 0: the configured key is not the key the data was
     written with (or rows were tampered with). Do not go on; find the right
     key first.
   - Cards without a sealed number in batches that are not removed: decide
     whether to remove those batches (and replace the cards for their
     holders) or to accept that the numbers stop working
     (`--abandon-unsealed-cards`). Find them with
     `SELECT b.id, b.name, count(*) FROM cards c JOIN card_batches b ON b.id = c.batch_id
      WHERE c.code_sealed IS NULL AND b.removed_at IS NULL GROUP BY 1, 2;`

4. **Stop the API and the worker** (all replicas): `$COMPOSE stop api worker`.
   Until step 7 Nginx answers API requests with `503 service_unavailable`
   (`Retry-After: 5`), and no background job runs.
   On the database host also stop the dashboard's backup runner, which
   opens sealed values with the key file:
   `sudo systemctl stop routevpn-backup-runner.timer routevpn-backup-runner.service`
   (start the timer again after step 7; it starts the service).

5. **Rotate**: the same command as step 3 without `--dry-run` (plus
   `--abandon-unsealed-cards` if you decided so). It exits 0 and prints
   `rotated and committed (audited as auth.totp_key_rotated)`, the counts
   and the next steps. Any other result wrote nothing: the API and the
   worker can be started again with the **old** key.

6. **Install the new key** as the secret:

   ```sh
   mv "$SECRETS_DIR/totp_encryption_key" "$SECRETS_DIR/totp_encryption_key.old"
   mv "$SECRETS_DIR/totp_encryption_key.new" "$SECRETS_DIR/totp_encryption_key"
   ```

   For a deployment outside Compose, set `AUTH_TOTP_ENCRYPTION_KEY(_FILE)`
   of every API and worker instance to the new key.

7. **Start the API and the worker**: `$COMPOSE up -d --no-build --wait api worker`
   (waits for the health checks). Check that a staff member can sign in with their
   authenticator and, if you use cards, that a batch export
   (`POST /api/v1/admin/card-batches/{batchID}/export`) still works.

8. **Retire the old key.** Move `totp_encryption_key.old` off the server to
   offline storage. Keep it for as long as you keep backups or WAL archives
   taken before the rotation: restoring one of those
   ([backup-restore.md](backup-restore.md), [disaster-recovery.md](disaster-recovery.md))
   needs the old key in `AUTH_TOTP_ENCRYPTION_KEY`, after which you can
   rotate again. Then destroy it.

9. **Make a new copy of the secrets** on a host that CI deploys to
   (`sudo scripts/secrets-backup.sh --out ...`,
   [ci-deploy.md](ci-deploy.md#the-copy-of-the-secrets)). The previous copy
   holds the old key: it fits only the backups taken before the rotation.
   Keep it as long as you keep those, and no longer.

From a source checkout or a binary (`bin/admin`, `make build`) set the
usual database variables and run
`AUTH_TOTP_ENCRYPTION_KEY_FILE=... admin rotate-totp-key --new-key-file ...`.

## Running it again

Running the command again is safe:

| Situation | Result |
|---|---|
| Rotation committed, configuration not yet switched (same command again) | Every value already opens under the new key: `already rotated ... nothing was written`, exit 0, no audit entry |
| Configuration switched to the new key, command run with the same new key file | The keys are equal: verification only, `nothing to rotate`, exit 0 |
| Some values under each key (for example an API instance kept running and enrolled a user under the old key after the commit) | Only the values under the configured key are re-encrypted; the others are left alone |

## Recovery

| What happened | What to do |
|---|---|
| The command failed or was interrupted | Nothing was written (one transaction). Fix the cause (start with `--dry-run`) or start the API and the worker with the old key. |
| `could not lock user_totp, cards, device_keys, vpn_managed_engines, vpn_probe_peers, backup_destinations and backup_operations within 10s` or `database sessions of routevpn-api` / `routevpn-worker` `are open` | An API or worker instance (or a stuck session) is still connected. Stop it, check `SELECT pid, application_name, state FROM pg_stat_activity`, and retry. |
| The API was started with the new key but the rotation never committed | Second-factor sign-in fails with an internal error (the API logs `TOTP secret cannot be decrypted`) and card numbers are unknown. Put the old key back, restart the API, and rotate. Nothing was lost. |
| The rotation committed but the API was started with the old key | The same symptoms. Install the new key and restart the API. |
| The new key was lost after the rotation committed | The TOTP secrets and card numbers cannot be recovered. Restore the backup from step 1 (it is under the old key), or start with a fresh key and let users fall back to recovery codes and re-enrol; card holders need replacement cards. |

## Related

- [configuration.md](configuration.md#authentication-api): the variable.
- [security/threat-model.md](../security/threat-model.md): T20, T24, A6.
- `cmd/admin/rotate.go`, `internal/auth/totp_rotate.go`, `internal/cards/rotate.go`.
