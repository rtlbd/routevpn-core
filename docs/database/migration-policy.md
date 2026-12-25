# Migration Policy

Tooling: goose v3 Provider API, with SQL files embedded in every binary
([ADR-0004](../architecture/architecture-decisions/0004-migrations-with-goose-and-separate-migrate-binary.md)).

## Writing a migration

1. Create `migrations/NNNNN_short_description.sql`, where `NNNNN` is the
   next zero-padded number. CI rejects names that do not match
   `^[0-9]{5}_[a-z0-9_]+\.sql$`.
2. Include both `-- +goose Up` and `-- +goose Down`. Wrap plpgsql bodies in
   `-- +goose StatementBegin` / `-- +goose StatementEnd`.
3. Each migration runs in a transaction (goose default). For
   `CREATE INDEX CONCURRENTLY`, use `-- +goose NO TRANSACTION` in a
   migration that contains only that index. A failed concurrent build
   leaves an `INVALID` index of the same name behind and goose does not
   record the version, so start the Up with
   `DROP INDEX CONCURRENTLY IF EXISTS <name>;` before the `CREATE`: a
   re-run then removes the leftover and builds it again (00052–00055,
   00058–00060). A Down that builds a unique index again refuses first, in a
   `DO` block, while rows exist that would break it (00055). A Down that
   would drop data a later Up cannot restore (fleet addresses, reclaim
   marks, an operator's opt-in) also refuses while such rows exist
   (00050, 00061, 00062).
4. Name every constraint, and comment important tables and columns.
5. Add a section to [schema-reference.md](schema-reference.md), and update
   [er-diagram.md](er-diagram.md) if relationships change.
6. Never edit a migration that has been merged to `main`. Write a new one.

## Expand / contract (zero-downtime)

Instances of the previous release keep running while the new schema is
applied, and the readiness `schema` check accepts a schema *newer* than the
binary. So every migration must be backward compatible with the release
before it:

| Change | Do | Do not |
|---|---|---|
| Add column | nullable, or with a constant default | `NOT NULL` without a default on a populated table |
| Rename column/table | add new → dual-write → backfill → switch reads → drop old (across releases) | `ALTER … RENAME` in one step |
| Drop column | stop using it in release N, drop in N+1 | drop in the same release that stops using it |
| Add constraint | `NOT VALID` first, then `VALIDATE CONSTRAINT` in a later migration | long exclusive locks on big tables |
| Add index on a large table | `CREATE INDEX CONCURRENTLY` (NO TRANSACTION) | plain `CREATE INDEX` |
| Change enum-like CHECK | add values first, remove later | remove values still written by the old release |

## Applying

- Compose: the `migrate` service runs `migrate up` before `api` and `worker`.
- Manually: `docker compose run --rm migrate /app/migrate up|status|version`.
- Concurrent `migrate up` runs are serialised by a PostgreSQL advisory lock.
- **Rollback** (`down`, `down-to N`) is refused in production without
  `--confirm`. Take a backup first ([backup-restore.md](../operations/backup-restore.md)).
  Prefer roll-forward fixes.

## Validation

- `make migrate-validate` and the CI `migrations` job: up → `version` shows
  no pending → `down-to 0` → up again → `status`.
- `TestMigrationsUpDownUpAndSchemaChecker` asserts that every migration is
  reversible (no tables remain after `down-to 0`), that re-running `up` is a
  no-op, and that the schema checker reports correctly before and after.
- `TestDatabaseConstraintsRejectInvalidState` asserts the job table's CHECK
  constraints.

## Migration log

| Version | Name | Phase | Summary |
|---|---|---|---|
| 00001 | foundation | 1 | `set_updated_at()` trigger function |
| 00002 | background_jobs | 1 | `jobs`, `job_attempts` |
| 00003 | identity | 2 | `users`, `user_profiles`, `user_sessions`, `refresh_tokens`, `email_verification_tokens`, `password_reset_tokens`, `mfa_challenges`, `user_totp`, `user_recovery_codes` |
| 00004 | rbac | 2 | `permissions`, `roles`, `role_permissions`, `user_roles`; seeds the permission catalogue and five system roles |
| 00005 | audit_logs | 2 | `audit_logs` with append-only triggers |
| 00006 | idempotency_keys | 3 | `idempotency_keys` (stored responses for `Idempotency-Key`, unique per principal, method, path and key) |
| 00007 | plans | 3 | `plans`, `plan_prices`, `plan_regions_valid(text[])` |
| 00008 | subscriptions | 3 | `subscriptions`, `subscription_history` with append-only triggers |
| 00009 | devices | 3 | `devices`, `device_keys` |
| 00010 | entitlement_permissions | 3 | seeds six `plans:*`, `subscriptions:*` and `devices:*` permissions and grants them to `superadmin`, `admin` and `support` |
| 00011 | vpn_nodes | 4 | `vpn_nodes`, `vpn_node_status`, `vpn_node_enrolment_tokens`, `vpn_node_certificates`, `vpn_node_heartbeats` |
| 00012 | node_permissions | 4 | seeds three `nodes:*` permissions; grants all three to `superadmin` and `admin`, and `nodes:read` to `support` |
| 00013 | provisioning | 5 | `vpn_node_engines`, `ip_pools`, `vpn_peers`, `vpn_peer_events`, `vpn_sessions`, `agent_commands`; stream columns on `vpn_node_status`; `max_peers` ≤ 20 000 |
| 00014 | vpn_permissions | 5 | seeds `peers:read` and `peers:revoke`; grants both to `superadmin`, `admin` and `support` |
| 00015 | billing_payments | 6 | `invoices`, `invoice_lines`, `payments`, `payment_events`, `transactions`; `ledger_reject_change()` append-only triggers; subscription sources `payment`, `voucher`, `reseller` |
| 00016 | vouchers_resellers | 6 | `resellers`, `reseller_plans`, `reseller_customers`, `voucher_batches`, `vouchers`, `reseller_transactions` (append-only) |
| 00017 | usage | 6 | `usage_counters`, `usage_ledger` (append-only), `usage_daily`, `usage_terms`; revoke reason `bandwidth_exceeded` |
| 00018 | notifications | 6 | `notifications` |
| 00019 | business_permissions | 6 | seeds eight `payments:*`, `vouchers:*`, `resellers:*` and `usage:read` permissions; all to `superadmin` and `admin`, the four `:read` to `support` |
| 00020 | app_role | 7 | `routevpn_app` group role and its privileges: append-only tables INSERT/SELECT only, no DDL; default privileges; PUBLIC CONNECT revoked |
| 00021 | retention | 7 | indexes for pruning; `usage_ledger_guard()` and the SECURITY DEFINER `prune_usage_ledger()` |
| 00022 | backup_catalog | 8 | `backup_runs` (written by the backup scripts as owner; read-only for `routevpn_app`) |
| 00023 | engines_ipv6_tiers | 8 | engines keyed by `(node_id, engine_id)` with `ipv6_subnet` and `withdrawn_at`; `ip_pools` per engine and family (IPv6 `/64`–`/120`); `engine_id`, `pool_v6_id`, `address_v6` on `vpn_peers`; `vpn_nodes.tiers` |
| 00025 | offsite_backups | after 8 | `backup_runs` kinds `offsite` and `offsite_wal`, written by `scripts/offsite-copy.sh` |
| 00026 | signin_notices | after 8 | `notifications` templates `new_sign_in` and `refresh_token_reused` |
| 00027 | pricing | after 8 | `plan_reseller_prices` (default reseller price per plan and currency), `customer_plan_prices` (a customer's own price); `reseller_plans` becomes the reseller's own price |
| 00029 | scratch_cards | ADR-0031 | `users.kind` (`email`, `card`), card batches, `vouchers.rebind_allowed_at` and `reset_count`, `card_reset` revocation reasons, `email_login_codes` |
| 00030 | card_manager | ADR-0032 | `voucher_batches` and `vouchers` become `card_batches` and `cards` (name, suspension, soft removal, no expiry, up to 10 000 cards); legacy voucher batches removed; `card` subscription source, `card_redeemed` template, `card_batch` wallet kind, `cards:*` permissions |
| 00031 | card_serials | ADR-0032 (amended) | `cards.serial` (place in the batch, unique per batch) and `cards.code_sealed` (AES-GCM sealed number, so unused cards can be exported again) |
| 00032 | card_batch_approval | ADR-0032 (amended) | `card_batches.approved_at` / `approved_by`: a staff batch is pending until a second administrator approves it (not its creator, also a constraint); existing and reseller batches approved; rolling back removes pending batches |
| 00033 | node_decommission | — ([nodes.md](../modules/nodes.md#decommissioning)) | `vpn_nodes.decommissioned_at` / `decommissioned_by` / `decommission_reason` (a decommissioned node stays disabled, also a constraint); revoke reasons `node_decommissioned` (peers) and `decommissioned` (certificates); rolling back refuses while a node is decommissioned |
| 00034 | device_private_keys | ADR-0034 | `device_keys.private_key_sealed` (sealed private key of a Core-generated device key), wiped by a trigger when the key is revoked; rolling back refuses while stored keys exist |
| 00035 | engine_settings | ADR-0035 | `vpn_engine_settings` (the AmneziaWG parameter set the Core pushes), `vpn_managed_engines` (sealed server private keys and sync state), `vpn_node_status.sealing_public_key`, `agent_commands` kinds `ensure_engine` / `export_engine_key`, notification template `vpn_configuration_changed`; rolling back refuses while sealed server keys exist |
| 00036 | account_email_codes | ADR-0031 (amended) | `account_email_codes` (six-digit codes for e-mail verification and password reset, hashed, one live code per account and purpose); revoke reason `card_signin` for `devices` and `user_sessions`; rolling back maps `card_signin` to `card_reset` |
| 00037 | app_info | ADR-0038 | `app_info` (one seeded row `default`: the links and texts the mobile apps show, with `generation`; the application may only read and update it), permissions `app:read` / `app:write` for `superadmin` and `admin` |
| 00038 | node_heartbeat_round_trip | agent-protocol.md | `vpn_node_heartbeats.round_trip_ms` (nullable: the node's latency, how long the Agent's previous Heartbeat call took) with the CHECK `vpn_node_heartbeats_round_trip_valid` (0–60000, added `NOT VALID`) |
| 00039 | probe_peers | ADR-0039 | `vpn_probe_peers` (the connection probe's permanent peer per node and engine: sealed X25519 private key, the pools' probe addresses, `installed_at`); a new table, so the previous release runs against it unchanged; rolling back drops it (a probe makes the peer again) |
| 00040 | node_host_details | agent-protocol.md | `vpn_node_heartbeats` load averages, swap and root-filesystem columns (nullable, all or none, CHECKs added `NOT VALID`); `vpn_node_status` host facts (`os_name`, `kernel_release`, `architecture`, `cpu_model`, `cpu_cores`, `panel_version`, `xray_version`, nullable); the previous release runs against it unchanged; rolling back drops them |
| 00041 | auto_placement | ADR-0040 | `vpn_nodes.latitude` / `longitude` (nullable, a pair, in range); `vpn_node_status.cpu_ewma`, `memory_ratio`, `uplink_ratio_ewma`, `load_updated_at`, `booted_at` (smoothed load from heartbeats); every CHECK added `NOT VALID`; rolling back drops them (entered positions are lost) |
| 00042 | card_full_control | ADR-0041 | `cards.suspended_at`, `suspended_by`, `suspend_reason`, `subscription_suspended`, `revealed_at`, `revealed_by`, `reveal_count` (nullable or defaulted; CHECKs added `NOT VALID`); `card_batches.self_approved` and the relaxed `card_batches_not_self_approved`; permissions `cards:reveal` (superadmin, admin) and `cards:approve_own` (superadmin); the previous release runs against it unchanged; rolling back is refused while a card is suspended and forgets the approver of self-approved batches |
| 00043 | backup_management | ADR-0042 | New tables `backup_destinations`, `backup_operations`, `backup_runner_state`, `backup_settings`; nullable `backup_runs.destination_id` (FK and CHECK added `NOT VALID`, then validated); template `database_restore` (CHECK `NOT VALID`); permissions `backups:read`, `backups:manage`, `backups:restore` (superadmin, admin); the previous release runs against it unchanged; rolling back loses the destinations, the settings and the operation history |
| 00044 | passkeys | ADR-0043 | New table `user_passkeys`; nullable `user_sessions.passkey_id` (FK `ON DELETE SET NULL` added `NOT VALID`, then validated; partial index); templates `passkey_added`, `passkey_removed` (CHECK `NOT VALID`); the previous release runs against it unchanged; rolling back deletes every passkey and the pending notices of the two templates |
| 00045 | system | ADR-0044 | New tables `core_processes` (one row per Core process, upserted every 30 s), `core_host` (one row) and `core_host_samples` (one row per minute, pruned by `data_retention` after `SYSTEM_SAMPLES_DAYS`); permission `system:read` (superadmin, admin); the previous release runs against it unchanged; rolling back loses only the samples' history |
| 00046 | backup_verify | ADR-0042 (amendment 2026-12-19) | `backup_operations.kind` accepts `verify_logical` (CHECK dropped and added again, validated at once); unique partial index `backup_operations_one_verify` (one test restore at a time); the previous release runs against it unchanged; rolling back deletes the `verify_logical` operations |
| 00047 | node_engine_backend | ADR-0048, agent-protocol.md | `vpn_node_status.engine_backend` and `awg_version` (nullable text, the heartbeat's `HostInfo.engine_backend` / `awg_version`; CHECK `vpn_node_status_engine_text_length`, ≤ 200 characters, validated at once: one row per node); the previous release runs against it unchanged; rolling back drops them |
| 00048 | node_sync | ADR-0048 (decisions 25, 27, 28) | New tables `vpn_node_sync` (one row per node that syncs by revision; none until Phase 2B) and `vpn_node_changes` (the node change log: pending rows written in the peer's transaction, revisions assigned by a sealer; `routevpn_app` may UPDATE only `revision` and `sealed_at`, and the trigger `vpn_node_changes_seal_once` lets them go only from NULL to a value, once; index `vpn_node_changes_peer_generation_idx`; pruned by `data_retention` after `RETENTION_NODE_CHANGES_DAYS`, 1–3650, with a 4× cap for sealed rows); `vpn_node_sync` also records `store_id` and a requested full sync (`full_requested_at`/`_reason`, CHECKed like `last_full_reason`); `vpn_peers.last_apply_error` and `apply_failed_at` (nullable, CHECKs added `NOT VALID`); the previous release runs against it unchanged; rolling back drops them (sync nodes start again from a full snapshot) |
| 00049 | node_snapshot_started | ADR-0048 | `vpn_node_status.sync_snapshot_started_at` (nullable timestamptz, no default, no constraint): the last revision sync snapshot start of the node, kept across a leave so the per-node snapshot build limit holds for a node that leaves and joins again; no new grant; the previous release runs against it unchanged; rolling back drops it (the limit falls back to `vpn_node_sync.last_full_at`) |
| 00050 | fleet_addresses | ADR-0048 Phase 3 | New tables `vpn_fleet_pools` (one row per family; IPv4 seeded and fixed at `10.200.0.0/16`, IPv6 a ULA `/64` the API inserts once; `routevpn_app` may SELECT and INSERT, and UPDATE only `last_allocated_at`, which lets the allocator lock the row) and `device_addresses` (a device's fleet address per family, unique while live, `released_at` / `quarantine_until` for the 24 h quarantine; no DELETE); the previous release runs against it unchanged; rolling back drops them |
| 00051 | fleet_peers | ADR-0048 Phase 3 | `vpn_peers.scope` (`session` default / `fleet`), `fleet_pool_id`, `fleet_pool_v6_id` (FKs), `not_after`; `pool_id` nullable; CHECKs `vpn_peers_scope_valid`, `vpn_peers_scope_pools_valid`, `vpn_peers_live_v6_has_any_pool` (replaces `vpn_peers_live_v6_has_pool`); revoke reasons `node_drained`, `fleet_disabled`; peer event `renewed`; every constraint added `NOT VALID`; the previous release runs against it unchanged while no fleet row exists; rolling back refuses while fleet rows, the new reasons or `renewed` events exist |
| 00052 | peers_live_session_index | ADR-0048 Phase 3 | `vpn_peers_one_live_session_per_device_uq` (`CONCURRENTLY`, NO TRANSACTION) |
| 00053 | peers_live_fleet_index | ADR-0048 Phase 3 | `vpn_peers_one_live_per_device_node_engine_uq` (`CONCURRENTLY`, NO TRANSACTION) |
| 00054 | peers_session_live_index | ADR-0048 Phase 3 | `vpn_peers_session_live_idx` for session-only capacity counts (`CONCURRENTLY`, NO TRANSACTION) |
| 00055 | drop_peers_one_live_per_device | ADR-0048 Phase 3 | drops `vpn_peers_one_live_per_device_uq` (`CONCURRENTLY`), replaced for session rows by 00052; rolling back refuses while fleet rows exist |
| 00056 | validate_fleet_peer_constraints | ADR-0048 Phase 3 | `VALIDATE CONSTRAINT` for the seven constraints of 00051; rolling back does nothing |
| 00057 | node_fleet_capability | ADR-0048 Phase 3 (step 3C) | `vpn_node_status.fleet_capable_since` and `fleet_capable_lost_at` (nullable, no default; CHECK `vpn_node_status_fleet_capability_valid`, validated at once: one row per node): the `fleet_address.v1` period the heartbeat records for the 10-minute capability hysteresis; no new grant; the previous release runs against it unchanged; rolling back drops them |
| 00058 | peers_fleet_address_index | ADR-0048 Phase 3 (step 3C) | `vpn_peers_fleet_live_address_uq` UNIQUE `(node_id, engine_id, address)` over provisioning and active fleet rows (`DROP … IF EXISTS` then `CREATE … CONCURRENTLY`, NO TRANSACTION); empty until Phase 3D; rolling back drops it |
| 00059 | peers_session_idle_index | ADR-0048 Phase 3 (step 3D) | `vpn_peers_session_active_last_used_idx` `(last_used_at)` over active session rows, for the idle sweep (`DROP … IF EXISTS` then `CREATE … CONCURRENTLY`, NO TRANSACTION); 00024's index stays for the previous release; rolling back drops it |
| 00060 | peers_fleet_not_after_index | ADR-0048 Phase 3 (step 3D) | `vpn_peers_fleet_not_after_idx` `(not_after)` over live fleet rows, for the late-renewal gauge (`CONCURRENTLY`, NO TRANSACTION); rolling back drops it |
| 00061 | fleet_reclaim_key_share | ADR-0048 Phase 3 (step 3D) | `device_addresses.reclaim_requested_at` (nullable, no default) with CHECK `device_addresses_reclaim_live` (`NOT VALID`, then validated); new table `vpn_key_share_suspects` (full CRUD for `routevpn_app` through the default privileges); the previous release runs against it unchanged; rolling back drops them |
| 00062 | node_fleet_enabled | ADR-0048 Phase 3 (decision 51, security review S1) | `vpn_nodes.fleet_enabled` boolean NOT NULL DEFAULT false (constant default, no rewrite): the operator's opt-in, required for fleet eligibility; no new grant; the previous release runs against it unchanged; rolling back refuses while a node is opted in |
| 00063 | peers_fleet_not_after_check | ADR-0048 Phase 3 (decision 37, security review L3) | CHECK `vpn_peers_fleet_not_after_set` (`scope <> 'fleet' OR not_after IS NOT NULL`) added `NOT VALID`; every release that writes fleet rows sets `not_after`; rolling back drops it |
| 00064 | validate_peers_fleet_not_after | ADR-0048 Phase 3 (security review L3) | `VALIDATE CONSTRAINT vpn_peers_fleet_not_after_set` (SHARE UPDATE EXCLUSIVE); rolling back does nothing |
| 00065 | fleet_health | ADR-0048 Phase 3 (decision 50, security review B2) | New table `vpn_fleet_health` (one row, the worker's last fleet health measurement; `routevpn_app` SELECT, INSERT, UPDATE, DELETE revoked); the previous release ignores it; rolling back drops it |
| 00066 | node_setup_kind | ADR-0048 decision 55, ADR-0030 (amendment 2026-12-21) | `vpn_nodes.setup_kind` text NULL with CHECK `vpn_nodes_setup_kind_valid` (`standard`, `fleet`): the one-command setup's kind, `NULL` for other nodes; no new grant; the previous release runs against it unchanged; rolling back drops it (fleet nodes become ordinary ones to the Core) |
| 00067 | node_name_active_unique | — (node replacement) | `vpn_nodes_name_active_uq` UNIQUE `(name) WHERE decommissioned_at IS NULL` (`DROP … IF EXISTS` then `CREATE … CONCURRENTLY`, NO TRANSACTION); the previous release runs against it unchanged; rolling back drops it |
| 00068 | drop_node_name_unique | — (node replacement) | drops `vpn_nodes_name_uq` (`CONCURRENTLY`), so a new node may take a decommissioned node's name; the previous release answers 500 instead of 409 for an active node's name while it runs against this schema; rolling back refuses while two nodes share a name |
| 00069 | client_location | — (ADR-0049) | country and city on `audit_logs` (with `hash_version`, existing records stay version 1), sign-in and latest location on `user_sessions`, last address and location on `devices`, new append-only `device_connections`; CHECKs added `NOT VALID`; rolling back refuses while version-2 audit records exist; version-2 records are written only with `AUDIT_RECORD_LOCATION=true`, and once they exist a release from before 00069 reports the audit chain broken |
| 00070 | client_location_validate | — (ADR-0049) | validates 00069's CHECKs and builds `devices_last_location_idx` (`CONCURRENTLY`) for retention |
| 00071 | app_login_notices | — (ADR-0050) | nullable `notice_*` and `banner_*` columns with CHECKs on the one-row `app_info`; the previous release ignores them and its saves keep them; rolling back loses the notice and the banner |
| 00072 | app_home_banner | — (ADR-0051) | nullable `home_banner_*` columns with CHECKs on the one-row `app_info`; the previous release ignores them and its saves keep them; rolling back loses the main screen's banner |
| 00073 | reseller_api_keys | — (ADR-0052) | `resellers.api_enabled` (constant default) and `api_daily_limit_minor`, new `reseller_api_keys` (only the last use and the revocation may be updated, nothing deleted) and append-only `reseller_card_orders`, nullable `reseller_transactions.api_key_id`; CHECKs and the FK added `NOT VALID`; the previous release runs against it unchanged; rolling back loses all keys and references |
| 00074 | reseller_api_keys_validate | — (ADR-0052) | validates 00073's constraints and builds `reseller_transactions_api_idx` (`CONCURRENTLY`) for the spending limits |
| 00075 | app_pages | — (ADR-0053) | `app_pages` (three seeded rows `faq`, `privacy`, `terms` without sections; the application may only read and update them); the previous release does not read it; rolling back loses the texts |
| 00076 | customer_wallets | — (ADR-0054) | New tables `wallet_settings` (one seeded row), `customer_wallets`, `wallet_topups` and the append-only `customer_wallet_transactions`, with column-level grants for `routevpn_app`; the function `payment_reference_key(text)` and the index `payments_manual_reference_key_idx` over it (a plain `CREATE INDEX`: `payments` is small, and staff enter manual payments by hand); a longer description of `payments:write`; `notifications_template_valid` accepts `wallet_topped_up` and `wallet_topup_rejected` (`NOT VALID`); the previous release runs against it unchanged; rolling back loses the wallets, their ledger and those notifications |
| 00077 | wallet_auto_renewals | — (ADR-0055) | New table `wallet_auto_renewals` (one row per customer who turned automatic renewal on, with column-level grants for `routevpn_app`); `notifications_template_valid` accepts `subscription_renewed`, `renewal_needs_money` and `renewal_needs_agreement` (`NOT VALID`); the previous release runs against it unchanged and renews nothing; rolling back loses the settings and those notifications |
| 00078 | plan_changes | — (ADR-0056) | `subscriptions` gets `terms_from`, `terms_first_bytes` (both nullable) and `terms_base` (default 0), `wallet_auto_renewals` the nullable `next_*` columns with an UPDATE grant; `subscription_history_event_valid` accepts `plan_changed` (`NOT VALID`); the previous release runs against it unchanged: it never buys the next plan, and renews the current one when automatic renewal was on beside the change; when it turns that off, a trigger drops the change; it cannot show or take back a change beside a renewal that is off, nor does it clear one when the customer agrees to another plan, so after a rollback set `next_*` to NULL in all rows before this release is deployed again; it counts the traffic of a changed subscription from its start; rolling back loses changes that wait and restarts the numbering of traffic terms |
| 00079 | idempotency_applied | — (ADR-0057) | `idempotency_keys` gets the nullable `applied_at`; the previous release ignores it, so until the last API of that release is stopped, a request it answers is not protected against an answer lost during the commit. Rolling back forgets which requests of the last 24 hours were carried out without their answer being stored |
| 00080 | reseller_ledger_time_idx | — | builds `reseller_transactions_time_idx` (`CONCURRENTLY`) for the monthly figures of a reseller; the previous release runs against it unchanged; rolling back loses nothing |
| 00081 | vpn_session_origin | — (ADR-0058) | `vpn_sessions` gets the nullable `first_ip`, `first_country`, `last_ip` and `last_country` with `NOT VALID` constraints; the previous release runs against it unchanged and stores no address, but an account **it** deletes keeps the addresses of its sessions until they are pruned, so after a rollback, or once the last API of that release is stopped, clear the four columns of deleted accounts (`UPDATE vpn_sessions s SET first_ip = NULL, first_country = NULL, last_ip = NULL, last_country = NULL FROM users u WHERE u.id = s.user_id AND u.status = 'deleted' AND s.first_ip IS NOT NULL`); rolling the migration back loses the addresses |
| 00082 | vpn_session_origin_validate | — (ADR-0058) | validates them and builds `vpn_sessions_device_origin_idx` (`CONCURRENTLY`); the previous release runs against it unchanged; rolling back loses nothing |
