# Threat Model

Method: STRIDE per trust boundary (see [security-architecture.md](../architecture/security-architecture.md)).
Status: **M** = mitigated in code today, **P** = planned (phase noted),
**A** = accepted risk.

## Assets

User credentials and sessions. Subscription and payment records. Device
public keys and peer assignments (privacy: who uses which node). Node
identities and certificates. 3x-ui credentials (node-local). Signing keys
(JWT, CA). Audit trail. Service availability.

## Assumptions

- The Docker host and its operators are trusted. Host compromise is out of
  scope beyond defence in depth (non-root, read-only containers).
- PostgreSQL backups are stored encrypted with restricted access.
- VPN nodes are **semi-trusted**: they may be seized or compromised. A
  compromised node must not be able to affect other nodes or the Core
  beyond its own peers.

## Threats

| # | Boundary | Threat (STRIDE) | Mitigation | Status |
|---|---|---|---|---|
| T1 | Internet → API | Credential stuffing / brute force (S) | Edge per-IP limit (stricter on `/api/v1/auth/`). Per-IP limits and a per-address failure counter (5 / 15 min, also for unknown addresses) in Valkey, **fail closed** (503) if Valkey is down. Argon2id (64 MiB, t=3) with bounded concurrency slows offline cracking. Per-code limits on MFA challenges (5 attempts) and **per account** (10 second-factor attempts an hour, Phase 7). Per-account counters are reserved atomically **before** the check, so concurrent attempts cannot exceed them (Phase 7 review). | **M** (tested) |
| T2 | Internet → API | Token theft and replay (S) | 15-min EdDSA access tokens checked against the session on every request. Refresh rotation; reuse after a 2 s window revokes the session. Tokens stored only as SHA-256. TOTP step replay rejected. TLS only, HSTS. A stolen session cannot enrol an authenticator: enabling 2FA needs the password (Phase 7). Staff roles need 2FA first, and enrolment needs a verified address. | **M** (tested) |
| T3 | Internet → API | IP spoofing via X-Forwarded-For to evade limits or poison audit (S/R) | Nginx overwrites XFF. The API trusts XFF only from `HTTP_TRUSTED_PROXIES` and walks right to left. In production that is the edge network's fixed subnet (`EDGE_SUBNET`: Nginx and the API only); ranges wider than /24 or /64 are refused. | **M** (tested) |
| T4 | Internet → API | Injection (SQL, header, log) (T) | Parameterised SQL only. Request and correlation IDs restricted to `[A-Za-z0-9._:-]`. JSON logs. | **M** |
| T5 | Internet → API | Mass assignment / unexpected fields (T) | Strict decoding rejects unknown fields. Separate DTOs. | **M** |
| T6 | Internet → API | Information disclosure through errors or probes (I) | Generic `internal_error`. Readiness shows names only. `/metrics` and `/readyz` hidden at the edge. `server_tokens off`. | **M** (tested) |
| T7 | Logs | Secrets in logs (I) | Key-based redaction, `config.Secret`, no query strings in API or Nginx logs. | **M** (tested, incl. e2e leak probe) |
| T8 | Internet → API | DoS via large or slow requests (D) | Body limits (Nginx and API), header/read/write timeouts, per-request deadline, `limit_conn`, statement timeout. | **M** |
| T9 | API | Horizontal or vertical privilege escalation (E) | Per-request permissions from the DB. Every admin route declared with a permission (router-walking test). Service-level checks: no self-administration, target's permissions must be a subset of the actor's, no granting of unheld permissions. Staff endpoints require 2FA. Phase 6: resellers are authorised by their own reseller record (2FA optional since ADR-0046, see A28), and see only customers they invited (tested); no administrator acts on their own payments, refunds or wallet. | **M** (tested) |
| T10 | Client → API | Forged payment or subscription status (T) | No endpoint accepts a payment status. A provider payment succeeds only when the worker's server-side `FetchPayment` says so, after a signature-verified webhook. The webhook body alone is never trusted. A mismatched amount or currency is held for review. Manual payments need `payments:write` and a unique reference, and are audited. No production provider exists yet, so checkout is 503 and webhooks 404. | **M** (tested with the test double) |
| T11 | Core ↔ Agent | Rogue node / node impersonation (S) | TLS 1.3 with node-unique client certificates from a private PKI; keys generated on the node. Every call maps the certificate fingerprint to its database row and requires it to be unrevoked, unexpired and bound to the node named in its SAN (mismatch audited). Single-use, 1-hour, hashed enrolment tokens; reuse audited; 10 enrolments per minute per address. | **M** (tested, incl. e2e) |
| T12 | Core ↔ Agent | Compromised node escalates (E) | A node certificate authenticates only that node; the Agent API offers only enrolment, renewal of its own certificate and its own heartbeats. Nodes cannot change their administrative state. Phase 5: a node can complete only commands addressed to it, and report handshakes only for its own `provisioning`/`active` peers (others are ignored and counted). Engine info is strictly validated, and the client configuration is rendered only from validated values. A node never receives another node's peers. | **M** (tested) |
| T13 | Node | 3x-ui panel exposed (I/E) | Bound to localhost. Credentials stay node-local. The Agent is the only client. Firewall guidance. | P5 |
| T14 | Data | Client private key exposure (I) | A device either brings its own key (never received: a `private_key` field is rejected by strict decoding) or the Core generates it (ADR-0034). A Core-held private key is sealed with AES-256-GCM under a key derived from `AUTH_TOTP_ENCRYPTION_KEY`, bound to its key row, wiped by a trigger when the key is revoked, re-sealed by `admin rotate-totp-key`, readable only by its owner through `GET /devices/{id}/config` (audited, `no-store`), never by staff. Logs redact such keys. **Residual:** a database copy plus that secret exposes active devices' keys; a stolen customer session can read the configuration. | **M** (tested); residual risk accepted (ADR-0034) |
| T15 | Data | Audit tampering (T/R) | UPDATE/DELETE/TRUNCATE triggers, SHA-256 hash chain, `admin audit-verify`. Since Phase 7 the services' database role has only INSERT and SELECT on the audit log and ledgers, and cannot disable triggers (grants tested); the chain is verified daily and alerted on. Each record stores the canonical form its hash covers (`hash_version`, ADR-0049): changing the version, or adding a location to a version-1 record, breaks the hash; an unknown version counts as modified. Version-2 records are written only with `AUDIT_RECORD_LOCATION=true`, so a rollback to a release that knows only version 1 does not report a false break while the switch is off. A database superuser can still rewrite the chain (anchor hashes externally if that matters). | **M** (tested) |
| T16 | Queue | Duplicate side effects from retries (T) | At-least-once queue with idempotent handlers, idempotency keys, generation fencing. | **M** (queue), P5 (handlers) |
| T17 | Supply chain | Vulnerable or malicious dependency or image (T/E) | Pinned toolchain and images, `go mod verify`, govulncheck, Trivy, Dependabot, distroless runtime. | **M** |
| T18 | Containers | Container breakout impact (E) | Non-root, read-only FS, `cap_drop: ALL`, `no-new-privileges`, internal backend network in production. The same holds for Prometheus and Alertmanager (profile `observability`). Their HTTP APIs have no authentication and publish no port in production. Alertmanager's API can silence every alert and accepts made-up ones, also a forged heartbeat. For the application that is closed by the networks: no application container (api, worker, nodegw, migrate, admin, postgres, valkey, grafana) shares a network with Alertmanager. Only Prometheus does, on `alerting` (internal in production), and Alertmanager reaches the SMTP relay and webhooks over a network of its own, `alert-egress`; `make compose-config` fails when another service joins either. What remains: a compromised Prometheus (the sender) can silence, forge or stop sending; Mailpit shares `alert-egress` in development and `make test-alerting`, never in production; administrators reach both through `docker compose exec`; every container on `backend` can read Prometheus's API (metrics and alert state; its admin and lifecycle APIs are off), and the API does so for the System page with a fixed set of queries, bounded in time and size, none taken from the caller (ADR-0047), so a compromised Prometheus can show false figures there but receives nothing; a compromised application can report false metrics about itself, and a compromised worker holds the relay's credentials and can send mail that looks like an alert, but cannot suppress a real one. | **M** |
| T19 | Valkey | Cache poisoning or data loss (T/D) | Password required (production), not internet-exposed, no business-critical data. | **M** |
| T20 | Scratch cards | Number guessing (S) | 12-digit numbers (10^11) with a Damm check digit; only an HMAC under a server-derived key stored; one error for every unusable number; numbers are also stored sealed (AES-256-GCM, key from the same secret) so unused cards can be exported again: a database copy without `AUTH_TOTP_ENCRYPTION_KEY` reveals nothing, but a copy with it reveals unused cards (keep the key out of backups); exports are audited and rate limited; the account is checked before the number on redemption; activation limited to 10/hour/address and redemption to 10/hour/account and 30/hour/address; a **fleet-wide budget of failed attempts** (all `invalid_card` answers from any client, one Valkey counter, fail closed): 250 per 15 minutes refuses activation, 1000 refuses signed-in redemption, both with `429` before the number is looked up, which bounds guessing at about 24 000 numbers a day (96 000 with accounts); the `RouteVPNCardGuessing` and `RouteVPNCardGlobalLimitReached` alerts. Residual risk: a large botnet can still find some unused cards slowly within the budget (ADR-0031), and can keep card activation refused for everyone while it guesses (A16); suspend a leaked batch. |
| T21 | Internet → API | Account enumeration (I) | Registration always 202 (the owner gets a notice instead); login gives one error for unknown address and wrong password with equal hashing cost; forgot-password and resend-code always 202; every unusable account code is the same 401. **Exception:** `auth/identify` (T54). | **M** (tested), see A4 |
| T22 | E-mail | Token leakage via e-mail links or job payloads (I) | Tokens generated by the worker at send time (payload holds only the user ID), single use, short-lived, replaced on re-request; no query strings in logs. | **M** (tested) |
| T23 | Internet → API | Session fixation / stale sessions after credential change (S) | Sessions are created only after full authentication. Password reset and a claim by e-mail code (T58) revoke all sessions; password change and 2FA changes revoke all others. A password sign-in starts its session, or its second-factor challenge, under the account's row lock and only if the hash it verified is still stored; a reset, a claim and a password change delete open challenges; a password change, 2FA management and self-deletion require under that lock that the caller's session is still active. So neither a sign-in nor a request in flight outlives a credential change (2026-12-13). | **M** (tested) |
| T24 | Data | TOTP secret disclosure from a DB dump (I) | AES-256-GCM with a key outside the database, bound to the user ID. Recovery codes hashed. | **M** (tested) |
| T25 | Client → API | Exceeding the device limit with concurrent registrations (E) | Count and insert under a `FOR UPDATE` lock on the active subscription row. | **M** (tested, 12 concurrent requests) |
| T26 | Client → API | Weak or duplicate WireGuard keys: low-order points, non-canonical encodings, reused or another user's key (S/T) | Canonical 32-byte X25519 only, low-order points rejected via `crypto/ecdh`, public keys unique forever. | **M** (tested) |
| T27 | Client → API | Duplicate side effects from retried requests (T) | Idempotency-Key store scoped to principal, method and path; unknown outcomes block rather than re-execute; natural uniqueness (one current subscription, unique keys) as a second line. | **M** (tested) |
| T28 | Client → API | Self-granted or escalated entitlements (E) | No client-writable subscription state; admin grants follow the privilege hierarchy and forbid self-administration. | **M** (tested) |
| T30 | Core ↔ Agent | Theft of the issuing CA key (S) | Held only by the separate node gateway process (not the internet-facing API); certificates minted with a stolen key are refused because only recorded certificates authenticate. Root key offline; startup refuses a root as issuing CA. | **M** |
| T31 | Core ↔ Agent | Stolen node key or certificate (S) | 30-day lifetime; a new key for every certificate (unique SPKI); revocation effective on the next call, also on open connections; re-enrolment revokes all earlier certificates. | **M** (tested) |
| T32 | Core ↔ Agent | Enrolment token leakage (I/S) | Shown once; stored as SHA-256; never in logs, audit metadata or the Idempotency-Key store (endpoint deliberately not idempotent; CI scans logs for the token prefix); expires in 1 hour; a new token revokes the previous one. | **M** (tested) |
| T33 | Core ↔ Agent | Downgrade or MITM of the Agent connection (T/I) | TLS 1.3 only (TLS 1.2 refused, tested); Agents pin the RouteVPN root; server certificate restricted to server auth and node certificates to client auth (tested both ways). | **M** (tested) |
| T34 | Internet → node gateway | DoS on the gRPC port (D) | 4 MiB messages, 64 streams per connection, 10 s handshake and call deadlines, keepalive enforcement, enrolment rate limit; firewall restricted to node addresses. | **M** (limits), host firewall (operator) |
| T29 | Data | Access retained after suspension, expiry or revocation (E) | Revocation jobs enqueued in the same transaction as the change (outbox); expiry scheduled per subscription plus a sweep. Phase 5 removes peers from nodes. Revocation bumps the peer generation, so an in-flight provisioning cannot re-activate it. Connect re-checks account, subscription, device and key under row locks. The key is read after the device lock, so a key rotated concurrently cannot connect. Revocation times use the database clock. Reconciliation repairs nodes that missed commands, including superseded snapshots. On nodes that sync by revision (ADR-0048 Phase 2B) a revocation is a change-log row in the revoking transaction, sealed into a node revision and delivered from the node's durable cursor by whichever gateway holds the stream; enforcement removals go first (priority 1, as `REMOVE_ONLY` while a snapshot is in transfer or waits for the per-node build limit, and, while the runner backs off after a failure or a contract violation, one `REMOVE_ONLY` message at most every 10 s, so a backoff delays an enforcement removal by at most about 10 s when nothing is in flight (a `PeerSync` already in flight without an answer adds up to its 20 s ack timeout); ordinary removes wait for the next delta or snapshot); a revocation that committed while the node switched to revision sync is written by its job (per peer and generation); a node that leaves revision sync is reconciled in full (and every node leaves when `NODE_SYNC_ENABLED` is turned off, the rollback switch); a peer is `revoked` only from the Agent's remove result at its generation, and results the gateway cannot record end the stream so the Agent sends them again; the Agent removes the key from its engine and reconciles its engine against its complete store every 15 minutes and on local drift (A11); restoring an old Agent store is A29. Alerts: `RouteVPNNodeSyncSealStalled`, `RouteVPNNodeSyncLagging`, and the critical `RouteVPNNodeSyncRevokePending`: a peer of a sync node revoked more than 5 minutes ago without the node's confirmed removal, whatever the cause (node offline, delivery stuck, engine failing, results lost); it reads `vpn_peers` only, so neither the node's cursor nor retention pruning the change row clears it. Nodes on the mailbox path (including the window after a node left revision sync) have the critical `RouteVPNMailboxRevokePending` (a revoking peer for 15 minutes, past the mailbox retries), and a failed removal reported for a peer already `revoked` warns (`RouteVPNNodeSyncRemoveFailed`). Fleet installations (ADR-0048 Phase 3): the outbox revokes a user's, device's or key's fleet installations like session peers, with one priority-1 change row each and no per-peer job; removes sealed beyond the next delta are sent as `REMOVE_ONLY` ahead of a delta backlog (a fleet backfill). A revocation removes the target's fleet installations by current entitlement, whatever their creation time; creators hold the entitlement rows FOR SHARE and their transactions are bounded to 8 s, and a follow-up device job 10 s after every revocation removes whatever a creator that read the old state left (the data limit, which no row lock covers, included). Every installation carries `not_after` = the subscription's `ends_at`, which the Agent enforces on its own even with the Core unreachable. A renewal bumps the generation, so a revocation's higher generation always wins on the Agent (tombstones). A device's revocation is complete only when none of its installations is provisioning, active or revoking; its fleet address is released only then, into a 24 h quarantine. | **M** (tested in the Core; Agent tombstones are the Agent's obligation) |
| T35 | Client → API | Client-supplied VPN state (T) | Connection and session state are never taken from the client. Provisioning success comes from the Agent's result, and sessions only from handshake telemetry. The client chooses only a device and an optional region, both authorised. | **M** |
| T36 | Core → client | Private key exposure in client configurations (I) | The connection's configuration has no `PrivateKey` line (tested, including e2e). Only `GET /api/v1/devices/{id}/config` adds one, for the caller's own device with a Core-held key (ADR-0034; 404 for another user's device, tested). Peer commands to nodes carry only public keys; the one private key a command carries is the engine's own server key, HPKE-sealed (T47). | **M** (tested) |
| T37 | Node → Core | A malicious node floods telemetry or events (D) | 1000 handshakes per message, 4 MiB messages, per-node debounced reconciliations (one per 10 s per reason); malformed messages are ignored. Revision sync (ADR-0048): every `node_id` an Agent sends is compared with its certificate identity; `PeerApplyStatus` holds at most 1000 results and is refused whole for another node; peer updates are filtered by the node and applied only while the gateway holds the node's stream; one `PeerSync` per node is in flight; contract violations back off one minute, and a cursor report for another node is one (counted), never a snapshot reason; an answer that claims no disagreement or no progress (`FAILED_PRECONDITION` for a delta at the very cursor it reports, `OK` for a delta with a cursor below its `to_revision`, `FAILED_PRECONDITION` for `REMOVE_ONLY`) is a violation too, as is an `OK` to `SNAPSHOT_CHUNK` *i* whose `chunks_stored` does not count chunk *i*, or an `OK` to `SNAPSHOT_END` at a cursor other than its target; every resume that follows an answer without progress backs off (1 s doubling to 30 s) on a resume backoff that only a recorded delta ack or a committed snapshot resets, so starting a fresh transfer (whose chunk acks are progress of that transfer only) never resets it; `FAILED_PRECONDITION` to a snapshot message doubles a separate retry backoff, which resets only when more chunks of that snapshot are stored than ever before on the stream (a high-water mark per snapshot ID, kept across transfers; a lower count, such as after the Agent dropped its staging, is accepted but is no progress); a contact `DELTA`, a `REMOVE_ONLY` and a `SNAPSHOT_BEGIN` that reports no more chunks reset nothing; a backoff never shortens a running one; so a lying Agent cannot make the gateway seal, read and resend at round-trip speed; snapshot reads, the expensive operation an Agent can trigger (by its cursor, `store_id` or requests), are limited in the database to one per node and minute whatever the reason, and the last read is resent without a new read while the desired revision is unchanged; only the very first snapshot of a node is exempt: the start time is also kept on the node's status row (`vpn_node_status.sync_snapshot_started_at`), so leaving revision sync (a stream without `sync_status`) and joining again with a new sync row does not bring a free snapshot (the per-reason request limits below, keyed on `vpn_node_sync.last_full_*`, do reset with a leave, but the one-per-minute build limit still bounds the reads), and the full mailbox reconciliation a leave queues is debounced (one per node per 10 s, skipped if the node synced again by then); on top, Agent requests start at most one snapshot per minute and digest mismatches one per 15 minutes per node; per node on each gateway (kept across the node's streams, so reconnecting does not refill them), token buckets bound `peer_apply` in results, not messages (80,000, then 2000/s: a 65,536-peer node's full resend after every reconnect passes), `sync_status` (10, then 1 per 5 s) and `sync_request` (5, then 1 per 10 s), dropping and counting the excess; an engine failure writes one peer event per peer and generation, and the same failure again within a minute writes nothing (resent results are idempotent and cheap); a failure to read or end a node's sync membership ends the stream `UNAVAILABLE`, so the next stream tries again; failure reasons are stored as printable text of at most 64 bytes and node text is never logged at info level; metric labels are fixed sets. | **M** (bounded, tested); residual: handshake and usage events have no per-node rate limit beyond their batch size; `Connect` itself has no per-node rate limit (each stream open writes the stream marker and queues a debounced reconciliation, bounded by the handshake cost and the debounce), and the event buckets are per gateway, so a node that alternates between gateway replicas gets one budget per replica |
| T38 | Node → Core | A node inflates or erases customers' usage (T) | Samples count only for peers on the reporting node, identified by its mTLS certificate. Others are dropped and counted. Deltas come from cumulative counters with epoch and sequence, so a replay never counts twice. Counters are bounded and totals saturate, so one bad sample cannot fail the batch. A compromised node can still misreport its **own** peers' traffic (see A12). | **M** (tested) |
| T39 | Money | Double spending: two fulfilments for one payment or code, or a wallet overdraw (T) | One success per invoice (a unique index plus the invoice row lock); webhook events deduplicated; voucher row lock with a conditional update; wallet `CHECK (balance >= 0)` plus the reseller row lock; a consistent lock order (tested for deadlocks); append-only ledgers with reconciliation. | **M** (tested under concurrency) |
| T40 | Money | Insider misuse: an administrator grants themselves service, refunds to themselves, or credits a wallet they control (E) | Self-administration is refused for payments, refunds and wallets; an administrator cannot redeem their own batch; every money action is audited with amount and reason. Collusion between two staff members is not prevented (see A13). | **M** (tested) |
| T41 | Internet → API | Webhook flooding or forgery (S/D) | 64 KiB bodies; signatures verified before anything is stored; only normalised fields kept; invalid signatures counted and alerted; edge rate limits. | **M** (with the test double) |
| T42 | Agents → gateway (HA) | A forged PROXY header makes an Agent's connection look as if it came from another address (S/R) | The gateways honour a PROXY header only from `NODEGW_PROXY_PROTOCOL_FROM` (in the overlay, the balancer's fixed address as a /32, not the host's bridge address or other containers) and require one there; from any other source a header is refused. Header read timeout 5 s. Node identity still comes from the mTLS certificate only. | **M** (tested in both directions: `TestProxyListener`) |
| T43 | Data tier (HA) | Misuse of replication or Sentinel credentials (E) | Separate least-privilege users: a PostgreSQL replication role (REPLICATION, not a superuser); a Valkey `replicator` (PSYNC, REPLCONF and PING only); a Sentinel user for the data nodes with only the commands Sentinel needs; the application's Sentinel user can only look up the primary and watch events (no FAILOVER, SET or RESET). the application's Valkey user has no Pub/Sub channels, so it cannot forge Sentinel hello messages to redirect the Sentinels and capture their credentials. Valkey passwords are stored as SHA-256 in ACL files; the replication password is in a mode-600 password file outside the data directory, so it never reaches base backups or the archive. | **M** (ACL refusals checked by hand in the Phase 8 drills) |
| T44 | Data tier (HA) | Split brain: two read-write primaries after a failover, a restore or a lost volume, so writes land in two databases (T) | `ha-failover.sh` fences the old primary (stopped, `standby.signal`, a fence mark) and refuses to promote a fenced node that was never rebuilt (its data ends at the fence); a node with an empty data directory refuses to create a cluster while its peer runs; `pitr-restore.sh` fences the other node; the backup and HA scripts refuse to act with two primaries. | **M** on one host (drilled); across hosts it needs fencing outside Docker (A1) |
| T45 | Backups | The WAL archive or base backups are tampered with, lost, or silently incomplete (T/D) | `archive-wal.sh` never overwrites a different file and tests each file; a WAL file that cannot be decompressed stops recovery instead of ending it silently; backups are verified (`pg_verifybackup`) and appear only when complete; archive failures and stale backups alert; the application role cannot write `backup_runs`. The local archive is **not** encrypted at rest; `scripts/offsite-copy.sh` encrypts every object with age before it leaves the host, never overwrites or deletes one, and stops copies alert (`RouteVPNOffsiteWALStale`, `RouteVPNOffsiteBackupStale`); `offsite-fetch.sh` checks checksums and refuses archives with foreign paths or links. Checksums give integrity, not authenticity: bucket write access, object lock and lifecycle are the operator's. | **M** (integrity, off-host copy), **P** (local encryption at rest) |
| T46 | Node → Core | A node grows the engine table without bound by reporting new engine ids in every heartbeat, slowing placement for every node (D) | At most 16 engines per report; withdrawn engines that no peer or pool refers to are deleted; placement reads only engines that are not withdrawn. Heartbeats themselves are not rate limited per node. | **M** (tested) |
| T47 | Data, Core ↔ Agent | Exposure of VPN engine server private keys (I/S) | The Core holds them for managed engines (ADR-0035). At rest: AES-256-GCM under HKDF(`AUTH_TOTP_ENCRYPTION_KEY`), bound to the row; re-sealed by `admin rotate-totp-key`. In transit through `agent_commands` (kept 24 h, in WAL and backups): HPKE-sealed to the Agent's sealing key, or to the Core's export key derived from the secret; `info` binds node, engine and direction, so a ciphertext cannot be replayed to another node or reflected (tested). The gateway never holds the secret. An exported key is accepted only if it matches the engine's reported public key. Never logged; no API returns it. **Residual:** a database copy plus that secret exposes every managed node's identity; the worker now holds the secret. | **M** (tested against a fake Agent); residual risk accepted (ADR-0035) |
| T48 | Node → Core | A node reports a forged sealing key or refuses to apply the settings (T/D) | The sealing key arrives over the node's own mTLS identity, so a node can only receive its own engines' keys. An engine whose reported key or settings differ from the Core's gets no new peers and is alerted on (`RouteVPNEngineOutOfSync`); the scan backs off to 15 minutes per engine. | **M** (tested) |
| T49 | Internet → origin | Bypassing Cloudflare: reaching the origin's address directly, around its DDoS protection and limits (S/D) | ADR-0036: Nginx closes (444) every connection whose TCP peer is outside Cloudflare's ranges, on 80 and 443, and on 443 requires Cloudflare's origin-pull client certificate; the range lists fail closed when empty. Recommended in addition: a host firewall with the same ranges. **Residual:** Cloudflare's shared origin-pull CA also signs other customers' zones (see A17). | **M** (tested: `make test-edge`) |
| T50 | Internet → origin | Forging the client address with `CF-Connecting-IP` to evade per-IP limits or poison audit and sign-in alerts (S/R) | The header is trusted only from Cloudflare's ranges (`set_real_ip_from`); any other peer is closed before it is read; Nginx then overwrites `X-Forwarded-For` for the API (T3). | **M** (tested: `make test-edge`) |
| T51 | CI → production host | A stolen deploy key, a malicious tag or a changed workflow deploys attacker-chosen code to production (S/T/E) | ADR-0037: the key's only command is the deploy (`restrict`, forced command, optional `from=`); it deploys only `vX.Y.Z` tags and images of the configured repository by digest, and checks the bundle (size, SHA-256, paths, no links); the host key is pinned in CI; the key lives in the `production` Environment, limited to `v*` tags (optional reviewers). **Residual:** the deploy user is in the `docker` group (root-equivalent), and whoever can push a `v*` tag to `main` or change `release.yml` can deploy; tag rulesets and branch protection are the control. On a host that CI deploys to, root also runs files the deploy user owns: the backup timers run the release's scripts from `/opt/routevpn/current`, root's Compose reads `state/images.env`, the gateway-certificate renewal takes its image from that file and mounts the issuing CA directory into it, root's `backup.sh` writes into the deploy user's dump directory, and operators run release scripts with `sudo`. While the deploy user is in the `docker` group this gives it nothing new; it must be narrowed together with Docker access (root-owned copies of the job scripts, a root-owned directory for the scheduled dumps, a check of the renewal image against `IMAGE_REPO@sha256:`), none of which is done (ADR-0037, amendment). | **M** (tested: `make test-deploy`); residual accepted |
| T52 | CI → production host | The registry token or the host's secrets leak through the deploy (I) | Host secrets are made on the host (`bootstrap-server.sh`) and never pass through CI. They leave it only as the age-encrypted copy the operator makes (`scripts/secrets-backup.sh`); its key is not on the host. The pull token is the job's `packages: read` `GITHUB_TOKEN`, valid only during the job, sent on stdin, used in a temporary Docker configuration that is removed after the pull, and never printed (tested: not in any output or file). | **M** (tested) |
| T53 | Internet → API name | Reaching the admin API, the dashboard or the dashboard's cookie sign-in through the external API name (`API_HOST`), e.g. from integrations, or by sending another `Host` over its connection (E/S) | ADR-0036 amendment 2: on `API_HOST` the edge answers `/api/v1/admin` with 404, has no dashboard, and refuses `X-Token-Transport` (400), so the refresh cookie is only set for `APP_HOST`; a `Host` other than the TLS server name gets Nginx's 421; any other name is closed. **Residual:** enforced at the edge only; the API process serves every route on both names and relies on its own authorisation and MFA (T-rows above) if the edge is bypassed, which T49 prevents. | **M** (tested: `make test-edge`) |
| T54 | Internet → API | Enumerating registered addresses with `POST /api/v1/auth/identify`, which the mobile app needs to choose between the password and the registration screen (I) | ADR-0031 amendment: 5 per minute per address and 10 per minute per client address, fail closed; card and deleted accounts read as absent; only `exists` and `email_verified` are returned. **Residual:** an attacker with many addresses can test about 14 000 addresses a day per client address; accepted for the app's sign-in flow (see A18). | **M** (tested); residual accepted |
| T55 | Internet → API | Using a card account with its card number: any card a card account redeemed signs it in, in the app or on the web, like a password (amendments of 2026-12-12 and 2026-12-18 to ADR-0031) (S) | The number is the credential, as for the first activation, and is not guessable (T20); 20 sign-ins an hour per card, on top of the activation limits per address and the fleet failure budget; audited `cards.signed_in_again`; the account's devices follow the plan's limit; on the web the refresh token is the HttpOnly cookie (ADR-0029). The seller or support **resets** the card, which revokes every device and session of the account. **Residual:** whoever learns the number (a seller, someone who saw the card) shares the account, its devices and their configurations until the card is reset; the account's sessions list shows every signed-in browser and app. | **M** (tested); residual accepted (A19) |
| T56 | Internet → API | Guessing a verification or reset code (S) | Six digits, 10 minutes, 5 attempts per code, 10 wrong codes per hour per address across both purposes, 20 requests a minute per client address, fail closed; only a hash is stored; a reset code is made only for e-mail accounts and a code never signs in an account with a permission, or a confirmed account with a second factor (an unconfirmed account cannot enrol one, and a claim removes what it has: T58). A verification code is refused once the address is confirmed. The per-address counter is hit before anything is checked, so it counts every request (also a malformed code or a password the policy rejects), and anyone can make both code endpoints answer `429` for an address for up to an hour with ten requests; the owner then has the reset link of `forgot-password` and, for verification, the link of the e-mail (A20). | **M** (tested) |
| T57 | Staff → apps | A changed app link (renew, support, privacy, ...) or text, or the notice or banner on the login screen (ADR-0050) or the banner on the main screen (ADR-0051), or a changed FAQ, privacy policy or terms page (ADR-0053), sends every customer of the mobile apps to a phishing page, or a text disguises itself with invisible or bidirectional characters (S/T) | ADR-0038: only `app:write` changes them, held by `superadmin` and `admin` only (not `support`), behind two-factor authentication; every change audited (`admin.app_info_changed`: author, generation, changed fields; `admin.app_page_changed`: page, author, generation); links must be `https://`, printable ASCII (no look-alike hosts except as visible `xn--`; no percent-encoded host), without credentials, with a plain host name or IP address and a valid port; texts refuse control and format characters other than ZWJ/ZWNJ (a page's text also takes line breaks); a page is plain text, never markup or links, in the app and on the website; the app checks what it is served again (its rules accept everything the Core accepts and hide anything else). **Residual:** a compromised `app:write` account reaches every app until corrected; the audit entry names the fields, not the values. | **M** (tested); residual accepted |
| T58 | Internet → API | Pre-registration: someone registers an address they do not own, with a password of their choice, and waits for the owner to confirm it; the registrant then shares the owner's account, with its device configurations and subscription (S/E) | ADR-0031, amendment of 2026-12-13 (audit finding SEC-1). A code proves control of the mailbox, not who registered. Confirming an unconfirmed address with a code (`auth/verify-email/code`, `auth/email-code/verify`) makes the caller the account's owner: the password becomes the one sent with the code, or none; every earlier session, authenticator setup and second-factor challenge and the verification link are removed; the address is told by e-mail when a password was removed, and with the `password_changed` notice when it was replaced by a different one; audited (`auth.email_verified` with `method`, `pw_set`, `had_pw`, `pw_replaced`, `sessions_revoked`). A verification code is refused once the address is confirmed. The claim is atomic with password sign-in and with requests in flight (T23). An unconfirmed account cannot enrol 2FA or hold a subscription, a device or a connection, so no other way in is left behind (the display name, locale and time zone the registrant set stay). **Residual:** the **link** of the verification e-mail confirms without changing the password, because the dashboard's registration depends on it. Every verification e-mail carries it (also the one `resend-code` sends at the owner's request), its page confirms on load, and the code endpoints can be made to answer `429` for an address by anyone (T56), which pushes the owner towards the link; the e-mail puts the code first and tells a reader who did not register the account not to open the link (A20). | **M** (tested); residual accepted (A20) |
| T59 | Data, Core → node | Exposure of a connection-probe peer's private key (I/S) | ADR-0039: the worker generates one key pair per node and keeps the private key sealed (AES-256-GCM under HKDF(`AUTH_TOTP_ENCRYPTION_KEY`, `routevpn probe peer private keys v1`), bound to the row, re-sealed by `admin rotate-totp-key`); commands carry only its public key; never logged, no API returns it. The peer holds the pool's last address and no capacity, and its handshakes and usage are dropped at the gateway. **Residual:** a database copy plus that secret lets an attacker who can reach a node's UDP port open a tunnel through that node, as a customer could; it is not a customer identity and grants no access to the Core. To replace a node's probe peer, delete its row, test the node (a new one is made) and reconcile it (`POST /admin/nodes/{id}/reconcile`; the Agent removes the old one). | **M** (tested); residual risk accepted (ADR-0039) |
| T60 | Staff → cards | An administrator reads card numbers to take over card accounts, resell them or use them; a superadmin mints working cards alone (S/E/R) | ADR-0041: the full number is shown one card at a time through `POST /api/v1/admin/cards/{cardID}/reveal`, only with `cards:reveal` (superadmin and admin, not support or finance), with an optional reason (ADR-0041, amended), audited (`admin.card_revealed`, never the number), limited to 20 an hour per administrator (fails closed), counted on the card (`reveal_count`, shown before the next reveal), `Cache-Control: no-store`, no idempotency replay, kept out of the dashboard's query cache. Only `cards:approve_own` (superadmin only) skips the second approver, recorded as `self_approved` and in the audit log; the creator still cannot redeem the batch's cards on their own account. Card suspension (`cards:write`) suspends the card's subscription only through the subscriptions service's own checks. A reseller shows only a `not_active` card of their own batches (`POST /api/v1/reseller/cards/{cardID}/reveal`: others `404`, activated `409`), under the same limit, counted and audited (`reseller.card_revealed`). A card's owner (`account`) is shown to staff only with `users:read`; a reseller sees a full address only for their own customers, a partly hidden one otherwise (tested). **Residual:** see A21, A22 and A26. | **M** (tested); residual accepted |
| T61 | Staff → database host | Through the dashboard an attacker with an administrator's session runs commands as root on the database host, replaces the database with an old or forged backup, redirects the backups to a bucket they control, or reads the destinations' keys (E/T/I/D) | ADR-0042: the API never runs anything; it queues one of nine fixed operation kinds, and the root runner (`scripts/backup-runner.sh`) validates every value again with fixed patterns (UUIDs, dump names, times) and passes them to the existing scripts, never to a shell. Only `backups:manage` starts backups and manages destinations, and only `backups:restore` restores or test-restores (superadmin and admin, behind two-factor authentication; a test restore, migration 00046, decrypts a whole dump on the host into a scratch database that is dropped afterwards, so it needs the password and a current authenticator code too, is audited as `backups.verify_requested`, and replaces nothing); a restore also needs the password, a current authenticator code (not a recovery code; the step is consumed; 10 attempts per 15 minutes), a reason and the database's name, takes a dump of the current database first and keeps the replaced one, allows one restore at a time, is audited (`backups.restore_requested`, `backups.restore_finished`) and e-mails every superadmin and the requester. Destination keys and a restore's age identity are sealed (AES-256-GCM under HKDF(`AUTH_TOTP_ENCRYPTION_KEY`, `routevpn backup secrets v1`), bound to the row, re-sealed by `admin rotate-totp-key`), never returned or logged; the identity is wiped when the runner takes it. The runner gets them through a one-off admin container that writes them only into a new file in its tmpfs, and removes them after the operation. The application role cannot write the runner's state or delete operations. The age recipient comes only from the host's `backup.env`, so copies to a new destination are still encrypted to the operator's key. **Residual:** see A23. | **M** (tested: `TestBackupsHTTPFlow`, `TestConfirmStaffAction`, the runner's end-to-end test); residual accepted |
| T62 | CI → releases | A release prepared by automation ships code or notes nobody reviewed, or the workflow that opens release pull requests is used to push or start other code (T/E) | ADR-0024, amendment of 2026-12-17: prepare-release only writes its own `release/vX.Y.Z` branch (`--force-with-lease` against the commit it read) and opens a pull request, which goes through the same required checks and review as any other; release-draft runs only for a merged pull request from this repository's `release/v*` branch, checks the version and that the tag does not exist, and only makes or updates a **draft**; the tag, which runs `release.yml` and the deploy, is created only when a person publishes the draft. The branch name reaches shell only through the environment and is matched against `vX.Y.Z` first. Only `GITHUB_TOKEN` is used, no stored secret (amendment of 2026-12-18): it is passed to git in a masked header, never stored in the checkout, and expires with the job. The job's `actions: write` starts only the pull-request workflows (`scripts/release.sh pr-workflows`), on the release branch it just pushed; they hold no secrets. **Residual:** the manually started job can push to any unprotected branch and start workflows while it runs; only people with write access can start it, and branch protection on `main` and tag rulesets on `v*` are the control. | **M** (scripts tested: `make test-release`; workflows run locally against a stand-in `gh`) |
| T63 | Internet → API | Taking over an account through passkeys: binding an attacker's passkey with a stolen session or a known password or card number, replaying or forging an assertion, a cloned authenticator, or a staff password session posing as two-factor (S/E) | ADR-0043: adding or removing needs the password (and the authenticator code when TOTP is on, unless the session was started with a passkey) or, for a card account, a card number it redeemed; verified address required; at most 10; e-mailed and audited. Ceremonies are random, bound to the account and session (registration), one use, 5 minutes, kept in Valkey. User verification required, origin and RP ID checked (`WEBAUTHN_RP_ID`, `WEBAUTHN_RP_ORIGINS`); a signature counter going backwards is refused and audited; every failure is the same `401 invalid_credentials`; per-IP limits. Only a session started with a passkey counts as two-factor (`user_sessions.passkey_id`), never a password session of an account that merely has one. Passkeys are deleted with a card reset, a password reset, a claim (T58) and account deletion. **Residual:** see A24. | **M** (tested); residual accepted |
| T64 | Staff → Core host | An administrator's session (or an attacker holding one) learns the server's kernel, OS, versions and load to pick an exploit or time an attack; the worker's host mounts are used to read or change host files (I/E) | ADR-0044: `system:read` only for superadmin and admin, in the admin area (two-factor or passkey session); read only; no configuration, addresses, credentials or environment are returned; the worker mounts only `/etc/os-release` and an empty named volume, both read-only; the figures come from the container's own `/proc`; the Valkey application user may run `INFO` (no data or passwords; other dangerous commands stay denied) |
| T65 | Staff, reseller → accounts | A reseller or an administrator creates accounts with a password they choose: for addresses they do not own (to squat them or to send mail as the service), or keeps the customer's password and uses the account later; a paid sale is recorded twice by a retry, or a failed sale leaves a half-made account (S/E/R) | ADR-0045: `users:create` (staff, behind two-factor) or an active reseller (two-factor optional, A28); the registration password policy; the account is `active` and its address counts as confirmed on the creator's word, so it is never claimable; staff roles still need its own two-factor setup and `roles:write`; the address's owner can take it over with a password reset, which ends every session; no e-mail is sent about the password; the password is never logged, audited or returned, and the idempotency store keeps only an HMAC of the request under a key derived from `AUTH_TOTP_ENCRYPTION_KEY` (a plain hash would let a database copy test guesses quickly); a plan needs `payments:write` (paid) or `subscriptions:write` (free), or the reseller's wallet, and is sold in the same transaction as the account (any failure creates nothing); `Idempotency-Key` on both endpoints; resellers limited to 50 an hour; audited (`admin.user_created` with `method`, `reseller.customer_created`, plus the sale's entry). **Residual:** see A27. | **M** (tested); residual accepted |
| T66 | Staff, reseller → wallets, cards | Reseller onboarding (ADR-0046): an administrator makes a reseller of an account they should not (their own, a customer of another reseller, a more privileged account) or credits an opening deposit nobody paid; a public plan without a reseller price is sold to resellers unexpectedly; a reseller without two-factor loses its password and the attacker spends the wallet, buys or shows card numbers, or creates customer accounts (S/E/T/R) | `resellers:write`, plus `users:create` for a new account, both checked in the route table and the service; `CheckManage` on the account (no self-administration, the role hierarchy applies); a reseller's customer cannot become a reseller; the account, role, wallet and deposit are one transaction (any failure creates nothing); the deposit is an ordinary `credit` row with a required reason, audited (`admin.reseller_wallet_credit`) with `admin.reseller_created`; `Idempotency-Key`. A plan without a reseller price is offered only when it is active and public with a price in the wallet's currency, and then at that full price (no loss to the operator); every offer shows its `price_source`, and the new-reseller dialog previews the offers; a per-reseller or per-plan reseller price overrides it. Without two-factor a reseller is still limited by its prepaid balance (never negative), the per-hour limits (card reveal 20, customer creation 50), per-request session checks (staff can suspend the reseller or the account at once), and the audit log; the dashboard asks every reseller without a second factor to turn it on. **Residual:** see A28. | **M** (tested); residual accepted |
| T67 | Node → customer data | A compromised fleet node learns, for every fleet-eligible device it serves, the public key, the fleet address (the same on every node and stable over time) and `not_after` (the subscription's end), and can link one device's traffic across nodes and time (I) | `Peer` carries only `peer_id`, generation, public key, allowed IPs, engine ID and `not_after`, never a user, device, account or plan identifier (a contract rule). Installations go only to enrolled nodes that an operator opted in (`fleet_enabled`, `PUT /admin/nodes/{id}/fleet`, `nodes:write` with MFA, audited), that sync by revision and have done so without interruption for 10 minutes, are enabled or in maintenance, report `fleet_address.v1` with one `default` engine at `10.200.0.0/16` and no IPv6, and hold no session peers. Opting a node out, Decommission, and disabling or draining it revoke its installations. Rotating a key changes the public key. **Residual:** see A30. | **M** |
| T68 | Internet → API | The fleet profile (`GET /api/v1/devices/{id}/network`) shows fleet node endpoints, server public keys and AWG obfuscation parameters to every eligible customer, who can list all fleet nodes, for example to block or target them (I/D) | Only the device's owner. Every refusal (another user's device, a revoked device, an account the mode or entitlement excludes, a device without a fleet address) is the same `404`. The profile only reads; it never allocates. Only nodes that are enabled and healthy, within the plan's tier and regions, where the device's current key has an active installation. Never a private key or a node ID. Rate limits that fail closed: 120 an hour per device and 600 per account (`429`). `Cache-Control: private, no-store` and `Vary: Authorization`; ETag with `304`. Nothing of the profile is logged. The metric `routevpn_vpn_fleet_profile_requests_total{outcome}` has no device or user labels. **Residual:** every paying customer learns every node endpoint at once (accepted). | **M** |
| T69 | Customer → IPAM | Exhausting the 65,532 IPv4 fleet addresses through mass registration, device churn or many accounts (D) | Addresses are allocated only on a fleet connect, for eligible devices with an active subscription, and capped per account under the pool lock (`VPN_FLEET_ADDRESSES_PER_USER`, default the plan's device limit; over the cap a connect takes a session peer and `routevpn_vpn_fleet_address_limited_total` counts it). Device registrations are limited to 10 an hour per user. An address is released only when none of the device's installations is provisioning, active or revoking, then kept in a 24 h quarantine during which it goes back only to a device of the same account. Addresses are reclaimed after 30 days without a handshake. When the pool is exhausted, new devices take session peers (no outage), and the profile answers the same `404` as any other refusal. Alerts: `RouteVPNFleetAddressesLow` (90 %) and `RouteVPNFleetAddressesExhausted`. **Residual:** many accounts, each at its cap, can still fill the pool; revoked devices count against the cap until their addresses are released. | **M** |
| T70 | Customer → nodes | A device key copied to other devices works on every fleet node at once (account sharing, plan evasion) (S/E) | Detection only. Handshakes on two or more nodes within one 3-minute window, in two windows in a row, record the device in `vpn_key_share_suspects` (identifiers and counts only, pruned after 24 h), set `routevpn_vpn_fleet_key_shared_devices` and fire `RouteVPNFleetKeyShared`. Nothing is blocked. **Residual:** sharing on one node is not detected, and a device switching back and forth within about 6 minutes can be counted. | **D** |
| T71 | Staff → nodes | Automatic fleet opt-in after a one-command fleet setup (ADR-0048 decision 55): the system, not an operator's request, sets `fleet_enabled`, so a node an administrator did not mean to put in the fleet, or one whose Agent reports a different engine, could start receiving every fleet-eligible device's key and address (E/I) | Only a node created with `POST /admin/nodes/setup` and `kind: fleet` (`nodes:write` **and** `nodes:enrol`, MFA, audited `admin.node_created` with `kind`) is ever opted in automatically, and only with `auto_enable`; `setup_kind` is fixed at setup and no API changes it. While that opt-in is pending, a new setup command or enrolment token for the node (which re-arms it) also needs `nodes:write`, not only `nodes:enrol`, and its audit record `admin.node_enrolment_token_issued` carries `kind` and `fleet_opt_in_pending`. The opt-in happens in the probe's transaction, only after a real connection through the node passed and the transaction checked again that its default engine is reported, not withdrawn and on `10.200.0.0/16` without a pool (the probe already refuses a fleet node on another engine); it is audited as the system (`system.node_fleet_auto_enabled`, `requested_by` = the creating administrator, not whoever issued the token the server used; that is in `admin.node_enrolment_token_issued`). An operator who changes the node's state or fleet setting before the probe cancels it. The node then still needs everything in T67 (sync, the 10-minute hold, `fleet_address.v1`, no session peers) and `VPN_FLEET_MODE`. **Residual (owner decision):** the opt-in still happens if the creating administrator lost their roles or account between the setup and the successful probe, which may be long after the setup while the node stays unhealthy; `requested_by` records them, and another operator cancels it by changing the node's state or fleet setting. | **L** |
| T72 | Internet / staff / account holder → API | Client address and location records (ADR-0049): a forged location stored as the customer's (S/T); staff reading a more privileged account's addresses and connect history (I/E); a reader of the account (also anyone holding a card number, A19) following where the customer is (I); location in logs or kept forever (I) | Resolved once per request by `internal/origin` from Cloudflare's headers behind the Cloudflare-only edge (ADR-0036); a request from a node's address keeps its IP and drops the location; country only from the centroid table, city bounded (UTF-8, 1–100 characters, no control or format characters), the same bounds as the database CHECKs; the point rounded to 0.1° and never returned. Customer endpoints check ownership (`404` for another user's device); the admin history and the admin device views apply the session hierarchy (`404`, or no address and location, for a more privileged account); resellers get no device, session or history view (negative tests). Never in logs, errors or metric labels (`Origin` and `geo.Client` redact themselves). Connect history and device locations pruned after `RETENTION_DEVICE_CONNECTIONS_DAYS` (7–3650, no "forever"), sessions 30 days after they end; account deletion erases devices', sessions' and history's location. **Residual:** spoofed values in a stack without Cloudflare, and possibly a client-sent `cf-ipcity` with the location transform off; a node whose egress differs from `public_host` is recorded with the node's location; audit records keep their location forever; a card-number holder sees the card account's locations (A19). | **M** (tested); residual accepted (A19, A31) |
| T73 | Internet → reseller API | A reseller's API key leaks from its web server or repository, or is guessed: the wallet is spent on cards, customers' addresses are read, card accounts are taken over, or the key reaches the rest of the account (S/I/E) | ADR-0052: 256 random bits, only the hash stored, shown once; off until an administrator turns it on; endpoints closed to keys unless they name a scope (table equal to the spec, tested), no staff permissions, no key management; 24-hour limits per key and per reseller under the wallet's lock; optional networks; a key gives out only unused cards it bought and cannot look a full number up; a password reset revokes all keys; revoking, the switch and suspension work at once, also for a request in flight; making a key needs the password, and the second factor when it is on, and is e-mailed; every action audited with the key's ID |
| T74 | Customer → wallet | A false, reused or foreign TrxID (ADR-0054): money that was never sent, or one payment credited twice, to two customers, or as a wallet top-up and as a manual payment (S/T) | A submission changes no balance; staff compare it with the bKash or Nagad account. One pending or approved top-up per reference, whatever the customer and the method (unique index); references of manual payments are refused and the other way round, and between manual payments, under one advisory lock per reference. All compare capital letters and digits only (`payment_reference_key`, equal to `billing.NormalizeReference` by test), so case, spaces, dashes, hidden characters, Bangla digits and a "TrxID:" in front do not make a second payment; the row of the top-up is locked, so concurrent approvals credit once. 3 pending and 10 submissions an hour per account | **M** (tested under concurrency); an approval without looking, and a reference typed with other words around it, are A33 |
| T75 | Customer → customer | Squatting: a customer submits a TrxID they saw or guessed before its owner, who is then refused (D); or finds out whether a TrxID was submitted (I) | The false top-up credits nothing: staff see that the payment came from somebody else and reject it, which frees the TrxID, and the owner submits again. 3 pending and 10 submissions an hour per account; submissions name the account in the audit log. The refusal says only that the TrxID was submitted, not by whom. | Partly mitigated (tested); the owner waits for the rejection |
| T76 | Staff → customers | The bKash or Nagad number customers send money to is changed to a private one (T) | `payments:write`, and the caller confirms with their password and an authenticator code, so a stolen staff session cannot do it (a session started with a passkey: the password); a save over settings that changed meanwhile is refused; the audit log records the old and the new number and who changed it; only signed-in customers see the numbers; the API accepts mobile numbers only, no text or link. The change itself is not announced to other staff. | Partly mitigated: audited, detected afterwards (A33) |
| T77 | Money | A customer's wallet is spent twice, goes below zero, or its balance is changed in the database (T) | Every change locks the user row, then the wallet; purchase, debit and subscription commit together; `CHECK (balance_minor >= 0)`; an append-only ledger with the balance after each row, and column-level grants for the application role; the daily `wallet_reconcile`, which compares balances, ledger, approved top-ups and payments with the wallet in both directions, and the alert `RouteVPNWalletUnreconciled`; `Idempotency-Key` on purchases, top-ups and corrections. | **M** (tested under concurrency) |

## Residual and accepted risks

- **A1:** Single-host deployment is a single point of failure.
  - The HA overlay ([high-availability.md](../operations/high-availability.md))
    removes the single instances, but runs on one host. Running it across
    hosts needs fencing outside Docker.
  - A host loss is recovered from backup (logical restores drilled in 28.6 s
    and 31 s).
  - The RPO is `archive_timeout` (5 min) only if `/archive` is copied off
    the host. The scripts do not do that.
  - Database failover is manual and replication is asynchronous: a crash can
    lose the transactions the standby had not received.
- **A2:** In-container PostgreSQL and Valkey traffic is plaintext on a
  private Docker network (`DATABASE_ALLOW_INSECURE=true` must be set
  explicitly in production). Since Phase 7, a remote database must use
  `sslmode=verify-full` or `verify-ca`: production refuses anything else.
- **A3:** Since Phase 7, Valkey's password is no longer on a command line,
  where `ps` showed it: it goes into an ACL file holding its SHA-256 at
  start. Dangerous commands are denied. The password is still in the
  containers' environment (`docker inspect`, available to Docker
  administrators, who are root-equivalent on the host anyway), as are the
  database passwords.
- **A4:** Timing side channels on `forgot-password` and on registration of an
  existing address: those paths do slightly different database work (a job
  insert, or a notice) and may be distinguishable with many precise
  measurements. Per-IP and per-address rate limits make this slow; a constant
  delay or a fully asynchronous lookup would remove it (revisit if needed).
- **A5:** The rate limiter's fixed windows allow up to twice the limit across
  a window boundary. Acceptable for brute-force protection at these limits.
- **A6:** Losing `AUTH_TOTP_ENCRYPTION_KEY` disables every authenticator (users
  fall back to recovery codes) and every scratch card. Back it up with the
  database credentials. If it may be exposed, rotate it with
  `admin rotate-totp-key` ([key-rotation.md](../operations/key-rotation.md)):
  the API is stopped for the duration, and backups taken before the rotation
  still need the old key, so a leaked old key stays useful to whoever also
  holds such a backup. Cards made before migration 00031 (no sealed number)
  cannot be re-keyed and stop working.
- **A7:** Revocation reaches a node only while its Agent is connected. A
  node that is offline keeps its peers until it reconnects; the
  reconciliation queued on reconnect then removes them. An attacker who
  cuts a node off from the Core therefore keeps revoked peers working on
  that node. Disable or firewall such a node.
  A fleet node that is cut off keeps every fleet installation it holds (up
  to 65,532 devices), not only the devices placed on it. Only expiry is
  enforced locally (`not_after`); suspension, device revocation, key
  rotation and the data limit are not. Disabling, draining or opting out a
  fleet node, and `VPN_FLEET_MODE=off`, remove installations only through
  revision sync, at most 4,096 per node per minute.
- **A8:** A crash between a handler's commit and storing its idempotent
  response blocks that key for 24 hours (409) instead of re-executing; the
  client must check state and use a new key.
- **A9:** The enrolment rate limit is per source address as the gateway sees
  it. Behind NAT or Docker's userland proxy (connections to a published port
  from the same host) all callers share one address and one limit.
- **A10:** A node's health is what its Agent reports plus heartbeat timing;
  a compromised Agent can claim to be healthy. Command results and
  reconciliation give some independent signal, but a compromised Agent can
  forge those too. Independent probing of nodes is not implemented.
  Fleet eligibility (`fleet_address.v1`, engine ID and subnet) is reported
  by the Agent, but an Agent cannot make its node a fleet node on its own:
  an operator must opt the node in (`fleet_enabled`), or have created it
  as a fleet node with the one-command setup and automatic enabling, whose
  successful probe opts it in (T71). A compromised Agent on an opted-in
  node receives every eligible device's key and address (T67).
- **A11:** Correct revocation relies on the Agent honouring generations and
  tombstones. The Core limits the damage of an Agent that does not: on
  mailbox nodes, follow-up reconciliation plus periodic reconciliation
  every 15 minutes. On nodes that sync by revision (ADR-0048) the Core
  sends no periodic reconciliation; the compensating control is the
  Agent's own engine reconcile against its complete store, every
  15 minutes and on local drift, and the pending-revocation alert
  (`RouteVPNNodeSyncRevokePending`). The desired-set digest the Core
  checks covers the Agent's **store**, not its engine: a key left in the
  engine while the store is right is found only by the Agent's local
  reconcile, not by the Core.
  On a fleet node, an Agent that ignores removes, tombstones or
  `not_after` keeps every fleet-eligible device it serves working;
  `RouteVPNNodeSyncRevokePending` still fires per installation. The
  Agent's engine-free renewal path changes only generation and
  `not_after`, and only when the public key, allowed IPs and engine are
  identical and the current generation is already applied.

- **A12:** A node reports its own peers' traffic, and a compromised node can
  under-report it (more traffic than the plan allows) or over-report it
  (a customer hits the limit early). Independent measurement is not
  possible without trusting the node. Watch per-node totals for outliers.
- **A13:** Two staff members can collude: one creates a card batch, the
  other redeems it, or one records a manual payment for the other. Audit
  entries make this visible after the fact, but do not prevent it.
- **A14:** Resellers can learn whether an e-mail address has an account,
  because inviting an existing address gives `409`. Resellers are vetted,
  use 2FA, are limited to 50 invites an hour, and are audited.
- **A15:** A valid card for another plan gives `409 conflict` instead of
  `invalid_card` on redemption. Someone holding a code can check it without spending
  it, provided they have a subscription to another plan.
- **A16:** A guesser with many addresses can use up the fleet-wide budget
  of failed card attempts (250 per 15 minutes) and keep **card activation
  refused for every customer** (`429`, at most 15 minutes at a time, for
  as long as they keep guessing). This is the price of bounding guessing
  fleet-wide; the alternative leaves it unbounded. Signed-in redemption
  keeps working until 1000 failures, which anonymous attempts alone cannot
  reach. `RouteVPNCardGlobalLimitReached` alerts; block the sources at the
  edge.

- **A17:** Cloudflare terminates TLS for the site and the API
  (ADR-0036), so it sees everything they carry in plaintext: passwords,
  tokens, TOTP codes, payment webhooks, and device configurations with
  their private keys (`GET /api/v1/devices/{id}/config`, ADR-0034).
  Cloudflare is inside the trust boundary, and its availability is the
  Core's (the node gateway is not behind it, so tunnels keep working).
  Its shared origin-pull CA is presented by every Cloudflare zone: another
  Cloudflare customer could point a zone at this origin and pass the
  origin's checks; a per-hostname origin-pull certificate of our own closes
  that ([certificate-management.md](certificate-management.md#edge-tls-cloudflare)).
- **A18:** `POST /api/v1/auth/identify` tells anyone whether an address
  has an e-mail account (T54). The mobile app needs it to choose its next
  screen; the limits slow but do not stop enumeration from many client
  addresses. Registration and password reset still do not reveal it.
- **A19:** A scratch card number signs its card account in on any device
  and on the web, like a password, and the earlier devices stay signed in
  (T55, ADR-0031 amendments of 2026-12-12 and 2026-12-18). Anyone who
  learns the number shares the account up to the plan's device limit until
  the seller or support resets the card. Customers should keep the card
  private, as they would a password. Since ADR-0049 that includes the
  account's sign-in and connect locations and its devices' connect
  history (T72). Since ADR-0054 a card account can also hold money behind
  its number, up to 50,000 BDT: whoever knows the number can spend the
  balance on plan terms for this account, not withdraw or move it. The
  account has no e-mail address, so nobody is told of a top-up or a
  purchase; they are in the wallet's list and the audit log. Customers who
  keep a balance should use an e-mail account.
- **A20:** The verification **link** confirms an address without changing
  the account's password (T58). If someone registers an address they do
  not own and the owner opens the link, the registrant still knows the
  password of a now confirmed account. The owner can reach the link in
  more ways than an e-mail they did not ask for: every verification
  e-mail for the address carries it, including the one `resend-code`
  sends when the owner asks the app for a new code; the link's page
  confirms as soon as it loads, so anything that opens it in a browser
  confirms; the registrant can keep a live "Confirm" e-mail in the
  mailbox with `resend-verification`; and anyone, without the mailbox,
  can make `verify-email/code` and `reset-password/code` answer `429` for
  the address with ten requests an hour, which pushes the owner towards
  the link. The e-mail (since 2026-12-13) gives the code first, says that
  the link is for someone who registered the account themselves and keeps
  the password chosen by the person who registered it, and tells a reader
  who did not register it not to open the link and to use the code or
  "Forgot password" instead. After the link, the registrant can sign in
  and, because the address is confirmed, enrol an authenticator; a
  password reset by the owner then signs them out but keeps that
  authenticator, and the owner needs staff to get in. A sign-in code for
  such an account only signs the owner in and removes nothing (the
  account is confirmed), and none is sent once it has a second factor.
  The link also confirms the address of a suspended account that was
  never confirmed (unchanged; after reactivation the account is active
  with the registrant's password). Confirming with a **code** does not
  carry this risk. Accepted because the dashboard registers with a
  password and confirms with the link, whose page has no password to send
  (ADR-0031, amendment of 2026-12-13). Not built: a link page that asks
  for the password (a match confirms, anything else claims the account),
  a staff action that removes an account's second factor, and an e-mail
  with the code only for `resend-code` (a new job kind, because job
  payloads are decoded strictly).

- **A21:** A superadmin or admin can show the number of **any** card,
  including one in use (T60, ADR-0041), and with it sign in as that card's
  account on another phone, which signs the customer's phone out (A19).
  Within 20 an hour they could also collect numbers of unused cards. The
  audit entry, the rate limit and the reveal count make this visible and
  slow (the reason is optional since the ADR-0041 amendment), but do not prevent it; it is a decision to trust
  administrators, made so support can read a lost number to its customer.
  Watch `admin.card_revealed` in the audit log, and keep the admin role
  for people who need it.
- **A22:** A superadmin can make working cards alone (`cards:approve_own`,
  ADR-0041), which removes ADR-0032's two-person rule for that role; an
  admin still needs a second person (A13). The batch is marked
  `self_approved` and audited. A suspended card's subscription keeps
  running towards its end while suspended.
- **A23:** An administrator with `backups:restore` can replace the
  production database with any backup the host or a destination holds,
  back to the oldest one kept (ADR-0042). The step-up, the reason, the
  e-mails to every superadmin, the audit entry (also written into the
  restored database) and the kept `routevpn_pre_restore_*` database make
  it visible and reversible, not impossible. An administrator with
  `backups:manage` can add a destination they control; what it receives is
  encrypted to the host's age recipient, which the dashboard cannot
  change, but they can also disable the operator's destinations. The
  runner is a root service driven by the database: whoever can write
  `backup_operations` as the owner (not the application role) chooses
  among its fixed operations.

Review this model at the start of each phase and whenever a new trust
boundary appears.

- **A24:** A passkey lives in the owner's password manager (iCloud
  Keychain, Google Password Manager, ...): whoever controls that account or
  an unlocked device holding it can sign in, with two-factor strength
  (T63, ADR-0043). Someone who learned the password (and code) or the
  card number can add their own passkey and keeps access after a password
  change, until the owner removes it or a password or card reset removes
  every passkey; the e-mail sent on every addition is the signal (card
  accounts get none: they see it in the passkey list). Staff who rely only on passkeys need another
  administrator if they lose them all. The backup restore step-up still
  needs an authenticator code.
- **A25:** Admins and superadmins see the Core server's kernel and OS
  version, the release and commit, and the database and Valkey versions
  (T64, ADR-0044). An attacker who takes over such a session learns which
  vulnerabilities might apply; the same session could already do far more
  damage. Keep the server patched (unattended upgrades) rather than rely on
  hiding versions.
- **A26:** A reseller sees a partly hidden address (`ra•••@gmail.com`,
  the domain in full) of someone who redeemed one of their cards without
  being their customer (ADR-0041, amended). That is less than the buyer
  showed the reseller's shop, but a rare domain can still identify a
  person or a company. The card's `account_id` (an opaque id, unchanged
  since v1) is still sent; a reseller cannot open an account that is not
  their customer with it (404).
- **A27:** Whoever creates an account with a password (an administrator or
  a reseller, T65, ADR-0045) knows it until the customer changes it, and
  nothing forces a change yet; they could sign in as the customer, see the
  devices and take a configuration. The dashboard says to hand the
  password only to the customer, and a reseller already controls its
  customers' plans. They could also turn on two-factor authentication on
  it before the customer does, and then a password reset by the address's
  owner no longer gets the owner in (there is no staff action that removes
  a second factor; staff can delete the account). Customers should change
  the password (the dashboard's profile page); a forced change at first
  sign-in is a follow-up. An account made for an address its owner does not
  know about counts as confirmed and stays until the owner resets the
  password or staff delete it.
- **A28:** Two-factor authentication is **optional for resellers**
  (ADR-0046, the owner's decision of 2026-12-19, for easier onboarding).
  A reseller's password alone therefore gives the reseller endpoints: an
  attacker who learns it can spend the wallet on terms and cards, show the
  numbers of unused cards of its batches (20 an hour) and create customer
  accounts (50 an hour) until staff notice and suspend the reseller or the
  account. The loss is bounded by the prepaid balance, everything is
  audited, and the dashboard keeps asking for a second factor. Card
  numbers are bearer value, so resellers should be told to turn it on.
  Requiring it again (for all, per reseller, or only for showing card
  numbers) is a small code change if this proves wrong.
- **A29:** Restoring an old Agent store (`agent.db` from a backup, or a VM
  snapshot reverted) on a node that syncs by revision can put back peers
  that were revoked after the copy was taken, and the Agent's engine can
  reinstall their keys from it. The Core replaces such a store at the
  Agent's first sync contact (a changed `store_id` or a lower cursor is a
  `cursor_regressed` snapshot, whose removes and tombstones win). The
  window is bounded because an Agent whose engine restarted waits for its
  first sync contact before restoring peers from its store; it is
  unbounded only while the Core is unreachable from that node, which is
  A7 again. Two cases make the window longer. The Agent waits at most
  30 s for that contact (its contactWait), while the Core starts at most
  one snapshot per node per minute: an Agent that crash-loops on a
  restored store restores its peers after 30 s on a stream whose snapshot
  is still held back, so revoked keys can be live until a snapshot
  commits (enforcement removes still in the change log go out at once as
  `REMOVE_ONLY` meanwhile, but ordinary removes and pruned revisions wait
  for the snapshot). And a VM reverted together with its saved memory
  resumes with the old engine state already live, without an engine
  restart and so without any wait; it is repaired only when the Agent
  reconnects, reports its lower cursor and the snapshot commits (within
  about a minute, longer under the build limit).
  `RouteVPNNodeSyncRevokePending` cannot show this: the peers the old
  store brings back were confirmed `revoked` before, so the Core counts
  nothing as pending. What repairs it is the `cursor_regressed` snapshot
  (its removes and tombstones replace the restored store) and the Agent's
  local engine reconcile against the replaced store; a failed removal
  reported for such a peer is counted as `remove_failed` and warns
  (`RouteVPNNodeSyncRemoveFailed`). Accepted; do not restore Agent stores,
  and re-enrol a node restored from a snapshot.
- **A30:** Every fleet node holds the public key, the fleet address and
  `not_after` of every fleet-eligible device whose plan it serves, so a
  compromised fleet node can link a device's traffic across nodes and over
  time (T67). No user, device or plan identifier reaches the node.
- **A31:** Client locations are Cloudflare's estimate and are stored as
  reported (T72, ADR-0049). They can be wrong (mobile carriers, CGNAT,
  other VPNs), forged where Cloudflare does not set the headers, or the
  node's own location when a node's egress address is not its
  `public_host`. They are shown as "as reported by Cloudflare" and are not
  evidence. Audit records keep theirs forever, like every audit field.
- **A32:** Whoever has a reseller's API key can spend up to its limit in any
  24 hours, take the unused cards the key bought before, and read the reseller's customers'
  e-mail addresses, until the key is revoked (T73, ADR-0052). There is no
  alert on unusual use; the reseller sees the last use, its address and the
  spending. Networks are optional, because many shops have no fixed
  address.
- **A33:** Wallet top-ups are approved by people (ADR-0054). Staff with
  `payments:write` can approve a TrxID that was never paid, credit another
  customer's wallet, or change the number money is sent to. They cannot
  credit themselves or for more privileged accounts, and the audit log names
  them; collusion is not prevented (as A13). A transfer counts twice if its
  reference is entered with other words or digits around the ID, or with a
  letter missing, and staff approve both. Compare the summary's
  `topped_up_month_minor` with the bKash and Nagad statements.
