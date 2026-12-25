# ER Diagrams

## Implemented (Phase 1)

```mermaid
erDiagram
  jobs ||--o{ job_attempts : "has history"
  jobs {
    uuid id PK
    text kind
    text queue
    jsonb payload
    text status "pending|running|succeeded|dead|cancelled"
    smallint priority
    int attempts
    int max_attempts
    int timeout_seconds
    timestamptz run_at
    text idempotency_key "unique per kind"
    text correlation_id
    text locked_by
    timestamptz locked_until
    text last_error
    timestamptz started_at
    timestamptz finished_at
    timestamptz created_at
    timestamptz updated_at
  }
  job_attempts {
    bigint id PK
    uuid job_id FK
    int attempt "unique with job_id"
    text worker_id
    timestamptz started_at
    timestamptz finished_at
    text outcome "running|succeeded|failed|timed_out|lease_expired|interrupted"
    text error
  }
```

## Implemented (Phase 2: identity, RBAC, audit)

Migrations `00003_identity`, `00004_rbac`, `00005_audit_logs`. Relationship
labels give the FK column and its `ON DELETE` rule. Columns, constraints and
indexes: [schema-reference.md](schema-reference.md#00003_identity).

```mermaid
erDiagram
  users ||--o| user_profiles : "user_id, CASCADE"
  users ||--o{ user_sessions : "user_id, CASCADE"
  user_sessions ||--o{ refresh_tokens : "session_id, CASCADE (token family)"
  users ||--o{ email_verification_tokens : "user_id, CASCADE"
  users ||--o{ password_reset_tokens : "user_id, CASCADE"
  users ||--o{ mfa_challenges : "user_id, CASCADE"
  users ||--o| user_totp : "user_id, CASCADE"
  users ||--o{ user_recovery_codes : "user_id, CASCADE"
  users ||--o{ user_roles : "user_id, CASCADE"
  users |o--o{ user_roles : "granted_by, SET NULL"
  roles ||--o{ user_roles : "role_id, RESTRICT"
  roles ||--o{ role_permissions : "role_id, CASCADE"
  permissions ||--o{ role_permissions : "permission, RESTRICT"
  users {
    uuid id PK
    text email UK "lower-case"
    timestamptz email_verified_at
    text password_hash "argon2id PHC or !"
    text status "pending_verification|active|suspended|deleted"
    jsonb metadata
    timestamptz last_login_at
    timestamptz suspended_at
    text suspended_reason
    timestamptz deleted_at
    timestamptz created_at
    timestamptz updated_at
  }
  user_profiles {
    uuid user_id PK, FK
    text display_name
    text locale
    text timezone
    timestamptz updated_at
  }
  user_sessions {
    uuid id PK
    uuid user_id FK
    timestamptz created_at
    timestamptz last_seen_at
    timestamptz expires_at "absolute lifetime"
    timestamptz revoked_at
    text revoked_reason
    text user_agent
    inet ip
  }
  refresh_tokens {
    uuid id PK
    uuid session_id FK "one unused per session"
    bytea token_hash UK "sha256"
    timestamptz created_at
    timestamptz expires_at
    timestamptz used_at
  }
  email_verification_tokens {
    uuid id PK
    uuid user_id FK "one unused per user"
    bytea token_hash UK "sha256"
    timestamptz created_at
    timestamptz expires_at
    timestamptz used_at
  }
  password_reset_tokens {
    uuid id PK
    uuid user_id FK "one unused per user"
    text purpose "reset|invite"
    bytea token_hash UK "sha256"
    timestamptz created_at
    timestamptz expires_at
    timestamptz used_at
  }
  mfa_challenges {
    uuid id PK
    uuid user_id FK
    bytea token_hash UK "sha256"
    timestamptz created_at
    timestamptz expires_at
    int attempts "0-10"
    timestamptz used_at
    text user_agent
    inet ip
  }
  user_totp {
    uuid user_id PK, FK
    bytea secret_ciphertext "AES-256-GCM"
    timestamptz enabled_at "NULL = not confirmed"
    bigint last_used_step "replay protection"
    timestamptz created_at
    timestamptz updated_at
  }
  user_recovery_codes {
    bigint id PK
    uuid user_id FK "unique with code_hash"
    bytea code_hash "sha256"
    timestamptz created_at
    timestamptz used_at
  }
  roles {
    uuid id PK
    text name UK
    text description
    boolean is_system
    timestamptz created_at
    timestamptz updated_at
  }
  permissions {
    text name PK "e.g. users:read"
    text description
  }
  role_permissions {
    uuid role_id PK, FK
    text permission PK, FK
  }
  user_roles {
    uuid user_id PK, FK
    uuid role_id PK, FK
    uuid granted_by FK "nullable"
    timestamptz granted_at
  }
  audit_logs {
    bigint id PK "chain order"
    timestamptz occurred_at
    text actor_type "user|system|anonymous"
    uuid actor_id "no FK"
    text action
    text target_type
    text target_id
    text request_id
    text correlation_id
    inet client_ip
    text user_agent
    jsonb metadata
    bytea prev_hash "32 bytes"
    bytea hash UK "sha256(prev_hash + record)"
  }
```

`audit_logs` has no relationships on purpose: `actor_id` refers to a user but
declares **no foreign key**, so audit rows never depend on mutable tables and
outlive the users they refer to (users are anonymised, not hard-deleted). The
table is append-only (UPDATE, DELETE and TRUNCATE are rejected by triggers)
and hash-chained through `prev_hash`/`hash`.

## Implemented (Phase 3: plans, subscriptions, devices, idempotency)

Migrations `00006_idempotency_keys`, `00007_plans`, `00008_subscriptions`,
`00009_devices` (`00010_entitlement_permissions` only seeds permissions).
Relationship labels give the FK column and its `ON DELETE` rule; `users` is
the Phase 2 table above. Columns, constraints and indexes:
[schema-reference.md](schema-reference.md#00006_idempotency_keys).

```mermaid
erDiagram
  users ||--o{ idempotency_keys : "principal_id, CASCADE"
  plans ||--o{ plan_prices : "plan_id, CASCADE"
  plans ||--o{ subscriptions : "plan_id, RESTRICT"
  users ||--o{ subscriptions : "user_id, RESTRICT (one current)"
  users |o--o{ subscriptions : "granted_by, SET NULL"
  subscriptions ||--o{ subscription_history : "subscription_id, RESTRICT"
  users ||--o{ devices : "user_id, RESTRICT"
  users |o--o{ devices : "revoked_by, SET NULL"
  devices ||--o{ device_keys : "device_id, RESTRICT (one active)"
  users {
    uuid id PK
  }
  idempotency_keys {
    bigint id PK
    uuid principal_id FK "unique with method, path, key"
    text method "POST|PUT|PATCH|DELETE"
    text path
    text key "8-200 printable ASCII"
    bytea request_hash "32 bytes"
    text status "in_progress|completed"
    timestamptz applied_at "the operation committed (00079)"
    int response_status "200-499, never 5xx"
    jsonb response_headers
    bytea response_body "max 1 MiB"
    timestamptz created_at
    timestamptz completed_at
    timestamptz expires_at
  }
  plans {
    uuid id PK
    text code UK
    text name
    text description
    text status "active|archived"
    boolean public
    int duration_days "1-3660"
    int device_limit "1-100"
    bigint bandwidth_limit_bytes "NULL = unlimited"
    text tier
    text_array allowed_regions "empty = every region"
    int sort_order
    timestamptz archived_at
    timestamptz created_at
    timestamptz updated_at
  }
  plan_prices {
    uuid plan_id PK, FK
    text currency PK "ISO 4217"
    bigint amount_minor "minor units"
  }
  subscriptions {
    uuid id PK
    uuid user_id FK "one active or suspended per user"
    uuid plan_id FK
    text status "active|suspended|expired|cancelled"
    text source "admin"
    text plan_code "snapshot"
    text plan_name "snapshot"
    int duration_days "snapshot"
    int device_limit "snapshot"
    bigint bandwidth_limit_bytes "snapshot"
    text tier "snapshot"
    text_array allowed_regions "snapshot"
    timestamptz starts_at
    timestamptz ends_at
    boolean cancel_at_period_end
    timestamptz suspended_at
    text suspend_reason
    timestamptz ended_at
    text end_reason
    uuid granted_by FK "nullable"
    timestamptz created_at
    timestamptz updated_at
  }
  subscription_history {
    bigint id PK
    uuid subscription_id FK
    text event
    text from_status
    text to_status
    timestamptz ends_at_before
    timestamptz ends_at_after
    text actor_type "user|system"
    uuid actor_id "no FK"
    text reason
    timestamptz occurred_at
  }
  devices {
    uuid id PK
    uuid user_id FK
    text name
    text platform "android|ios|windows|macos|linux"
    text app_version
    text status "active|revoked"
    timestamptz revoked_at
    text revoked_reason "user|admin|account_deleted"
    uuid revoked_by FK "nullable"
    timestamptz last_seen_at
    timestamptz created_at
    timestamptz updated_at
  }
  device_keys {
    uuid id PK
    uuid device_id FK "one active per device"
    bytea public_key UK "32 bytes, never reused"
    timestamptz created_at
    timestamptz revoked_at "NULL = active"
    text revoked_reason "rotated|device_revoked"
  }
```

`allowed_regions` is `text[]` (written `text_array` because Mermaid types
cannot contain brackets). `subscription_history.actor_id` declares no foreign
key. `subscription_history` is append-only (UPDATE, DELETE and TRUNCATE are
rejected by triggers). `device_keys.public_key` is unique across all rows,
including revoked ones.

## Implemented (Phase 4: VPN nodes)

Migration `00011_vpn_nodes` (`00012_node_permissions` only seeds
permissions). Relationship labels give the FK column and its `ON DELETE`
rule; `users` is the Phase 2 table above. Columns, constraints and indexes:
[schema-reference.md](schema-reference.md#00011_vpn_nodes).

```mermaid
erDiagram
  vpn_nodes ||--|| vpn_node_status : "node_id, CASCADE (live state)"
  vpn_nodes ||--o{ vpn_node_enrolment_tokens : "node_id, CASCADE (one live)"
  vpn_nodes ||--o{ vpn_node_certificates : "node_id, CASCADE"
  vpn_nodes ||--o{ vpn_node_heartbeats : "node_id, CASCADE"
  users |o--o{ vpn_nodes : "created_by, SET NULL"
  users |o--o{ vpn_node_enrolment_tokens : "created_by, SET NULL"
  users |o--o{ vpn_node_certificates : "revoked_by, SET NULL"
  users {
    uuid id PK
  }
  vpn_nodes {
    uuid id PK
    text name UK
    text country_code "ISO 3166-1 alpha-2"
    text city
    text region_code "same format as plan regions"
    text public_host "DNS name or IP literal"
    int vpn_port "1-65535"
    int max_peers "1-20000 (since 00013)"
    int bandwidth_mbps "1-1000000"
    text enrolment_status "pending|enrolled"
    timestamptz enrolled_at
    text admin_state "enabled|disabled|maintenance|draining"
    text admin_state_reason
    timestamptz admin_state_changed_at
    uuid created_by FK "nullable"
    timestamptz created_at
    timestamptz updated_at
  }
  vpn_node_status {
    uuid node_id PK, FK
    text health "unknown|healthy|unhealthy"
    text health_reason "heartbeat_missed|engine_degraded|engine_down"
    timestamptz health_changed_at
    int consecutive_ok
    timestamptz last_heartbeat_at
    text agent_version "semver"
    text_array capabilities "max 32"
    text stream_gateway "since 00013"
    timestamptz stream_seen_at "since 00013"
  }
  vpn_node_enrolment_tokens {
    uuid id PK
    uuid node_id FK "one unused, unrevoked per node"
    bytea token_hash UK "sha256"
    uuid created_by FK "nullable"
    timestamptz created_at
    timestamptz expires_at
    timestamptz used_at
    timestamptz revoked_at
  }
  vpn_node_certificates {
    uuid id PK
    uuid node_id FK
    text serial "hex, unique with issuer"
    bytea fingerprint UK "sha256 of DER"
    bytea spki_fingerprint UK "sha256 of key, never reused"
    text issuer
    timestamptz not_before
    timestamptz not_after
    text issued_via "enrolment|renewal"
    timestamptz created_at
    timestamptz revoked_at
    text revoked_reason "admin|superseded|re_enrolled"
    uuid revoked_by FK "nullable"
  }
  vpn_node_heartbeats {
    bigint id PK
    uuid node_id FK
    timestamptz received_at
    text engine_status "ok|degraded|down"
    text engine_message
    real cpu_percent "0-100"
    bigint memory_used_bytes
    bigint memory_total_bytes
    bigint rx_bytes_per_sec
    bigint tx_bytes_per_sec
    int active_peers
    bigint uptime_seconds
  }
```

`vpn_node_status` has exactly one row per node, inserted with the node (the
database does not enforce its existence; the application creates both in one
transaction). `capabilities` is `text[]`. `vpn_node_certificates.spki_fingerprint`
is unique across all rows, including revoked ones. `vpn_node_heartbeats` is a
time series pruned after 7 days.

## Implemented (Phase 5: VPN provisioning)

Migration `00013_provisioning` (`00014_vpn_permissions` only seeds
permissions). It also adds `stream_gateway` and `stream_seen_at` to
`vpn_node_status` and lowers `max_peers` to 20 000. Columns, constraints
and indexes: [schema-reference.md](schema-reference.md#00013_provisioning).
Phase 8 changed engines, pools and peers; see
[Phase 8](#implemented-phase-8-engines-ipv6-tiers-backup-catalogue).

```mermaid
erDiagram
  vpn_nodes ||--o| vpn_node_engines : "node_id, CASCADE (reported engine)"
  vpn_nodes ||--o| ip_pools : "node_id, CASCADE (one IPv4 pool)"
  vpn_nodes ||--o{ vpn_peers : "node_id, RESTRICT"
  ip_pools ||--o{ vpn_peers : "pool_id, RESTRICT (address)"
  users ||--o{ vpn_peers : "user_id, RESTRICT"
  devices ||--o{ vpn_peers : "device_id, RESTRICT (one live)"
  device_keys ||--o{ vpn_peers : "device_key_id, RESTRICT"
  vpn_peers ||--o{ vpn_peer_events : "peer_id, CASCADE"
  vpn_peers ||--o{ vpn_sessions : "peer_id, RESTRICT (one open)"
  vpn_nodes ||--o{ agent_commands : "node_id, CASCADE"
  users |o--o{ ip_pools : "created_by, SET NULL"
  vpn_node_engines {
    uuid node_id PK, FK
    text kind "amneziawg"
    bytea server_public_key "32 bytes"
    int listen_port
    cidr ipv4_subnet "must equal the pool"
    jsonb params "AmneziaWG parameters"
    timestamptz reported_at
  }
  ip_pools {
    uuid id PK
    uuid node_id FK "unique with family"
    smallint family "4"
    cidr cidr "/16-/29, private"
    uuid created_by FK "nullable"
  }
  vpn_peers {
    uuid id PK "connection ID, Agent peer_id"
    uuid user_id FK
    uuid device_id FK
    uuid device_key_id FK
    uuid node_id FK
    uuid pool_id FK
    inet address "/32, unique among live peers of the pool"
    text status "provisioning|active|revoking|revoked|failed"
    bigint generation
    bigint applied_generation
    text revoke_reason
    text last_error
    timestamptz activated_at
    timestamptz revoke_requested_at
    timestamptz revoked_at "starts the 24 h quarantine"
  }
  vpn_peer_events {
    bigint id PK
    uuid peer_id FK
    text event
    text from_status
    text to_status
    bigint generation
    text detail
  }
  agent_commands {
    uuid id PK "command_id"
    uuid node_id FK
    text kind "ensure_peer|revoke_peer|reconcile"
    bytea message "ConnectResponse"
    text status "pending|sent|completed|expired"
    timestamptz expires_at
    text sent_by "gateway ID"
    bytea result "CommandResult"
  }
  vpn_sessions {
    uuid id PK
    uuid peer_id FK
    uuid user_id FK
    uuid device_id FK
    uuid node_id FK
    timestamptz started_at
    timestamptz last_handshake_at
    timestamptz ended_at
    text end_reason "timeout|peer_revoked"
    inet first_ip "nullable (00081)"
    text first_country "nullable"
    inet last_ip "nullable, with first_ip"
    text last_country "nullable"
  }
```

`vpn_peers` history is kept; `agent_commands` rows are pruned after 24 h.

## Implemented (Phase 6: billing, payments, vouchers, resellers, usage, notifications)

> Since migration 00030 (ADR-0032), `voucher_batches` and `vouchers` are
> `card_batches` and `cards`, and `reseller_transactions.voucher_batch_id`
> is `card_batch_id`; 00031 adds `cards.serial` and `cards.code_sealed`. The
> diagram below shows the Phase 6 names.

Migrations `00015_billing_payments`, `00016_vouchers_resellers`,
`00017_usage` and `00018_notifications` (`00019_business_permissions` only
seeds permissions). Ledger tables are append-only. Columns, constraints and
indexes: [schema-reference.md](schema-reference.md#00015_billing_payments).

```mermaid
erDiagram
  users ||--o{ invoices : "user_id, RESTRICT"
  invoices ||--o{ invoice_lines : "invoice_id, RESTRICT (append-only)"
  plans ||--o{ invoice_lines : "plan_id, RESTRICT"
  invoices ||--o{ payments : "invoice_id, RESTRICT (one settled)"
  users ||--o{ payments : "user_id, RESTRICT"
  payments |o--o{ payment_events : "payment_id, RESTRICT (verified webhooks)"
  payments ||--o{ transactions : "payment_id, RESTRICT (append-only)"
  invoices ||--o{ transactions : "invoice_id, RESTRICT"
  users ||--o| resellers : "user_id, RESTRICT (unique)"
  resellers ||--o{ reseller_plans : "reseller_id, CASCADE"
  plans ||--o{ reseller_plans : "plan_id, RESTRICT"
  resellers ||--o{ reseller_customers : "reseller_id, RESTRICT"
  users ||--o| reseller_customers : "user_id, RESTRICT (one reseller)"
  resellers ||--o{ reseller_transactions : "reseller_id, RESTRICT (wallet ledger)"
  resellers ||--o{ reseller_api_keys : "reseller_id, RESTRICT (00073)"
  reseller_api_keys |o--o{ reseller_transactions : "api_key_id, RESTRICT (purchases with a key)"
  resellers ||--o{ reseller_card_orders : "reseller_id, RESTRICT (batch per reference)"
  plans ||--o{ voucher_batches : "plan_id, RESTRICT"
  resellers |o--o{ voucher_batches : "reseller_id, RESTRICT (bought)"
  voucher_batches ||--o{ vouchers : "batch_id, RESTRICT"
  subscriptions |o--o| vouchers : "subscription_id, RESTRICT (redeemed)"
  vpn_peers ||--o| usage_counters : "peer_id, RESTRICT (last sample)"
  vpn_peers ||--o{ usage_ledger : "peer_id, RESTRICT (deltas, append-only)"
  users ||--o{ usage_daily : "user_id, RESTRICT"
  devices ||--o{ usage_daily : "device_id, RESTRICT"
  subscriptions ||--o{ usage_terms : "subscription_id, RESTRICT"
  users ||--o| customer_wallets : "user_id, RESTRICT (00076)"
  users ||--o{ wallet_topups : "user_id, RESTRICT"
  customer_wallets ||--o{ customer_wallet_transactions : "user_id, RESTRICT (append-only)"
  wallet_topups |o--o| customer_wallet_transactions : "topup_id, RESTRICT (credited once)"
  payments |o--o{ customer_wallet_transactions : "payment_id, RESTRICT (purchase, refunds)"
  users ||--o| wallet_auto_renewals : "user_id, RESTRICT (00077)"
  subscriptions ||--o| wallet_auto_renewals : "subscription_id, RESTRICT (turned on for)"
  plans ||--o{ wallet_auto_renewals : "plan_id, RESTRICT (agreed to)"
  plans |o--o{ wallet_auto_renewals : "next_plan_id, RESTRICT (00078)"
  users ||--o{ notifications : "user_id, RESTRICT"
  invoices {
    uuid id PK
    bigint number "identity, unique"
    uuid user_id FK
    text status "open|paid|void|refunded"
    text currency
    bigint total_minor
  }
  payments {
    uuid id PK
    uuid invoice_id FK
    text provider "manual or adapter name"
    text provider_ref "unique per provider"
    bigint amount_minor
    text status "pending|succeeded|failed|review|refunded"
    bigint received_minor
    bigint refunded_minor
  }
  transactions {
    bigint id PK
    uuid payment_id FK "one payment row each"
    text kind "payment|refund"
    bigint amount_minor "signed"
  }
  resellers {
    uuid id PK
    uuid user_id FK "unique"
    text currency
    bigint balance_minor "CHECK >= 0"
    text status "active|suspended"
  }
  reseller_transactions {
    bigint id PK
    uuid reseller_id FK
    text kind "credit|adjustment|subscription|voucher_batch"
    bigint amount_minor
    bigint balance_after
    bigint margin_minor
  }
  vouchers {
    uuid id PK
    uuid batch_id FK
    bytea code_hash "SHA-256, unique"
    text code_hint "last 4"
    text status "available|redeemed|revoked"
  }
  usage_ledger {
    bigint id PK
    uuid peer_id FK "unique with epoch, sequence"
    bigint epoch
    bigint sequence
    bigint rx_bytes "delta"
    bigint tx_bytes "delta"
    bool reset
  }
  usage_terms {
    uuid subscription_id PK, FK
    int term PK
    bigint bytes
    bigint limit_bytes
    timestamptz exceeded_at
  }
  notifications {
    uuid id PK
    uuid user_id FK
    text template
    text dedup_key "unique with user, template"
    text status "pending|sent|failed|skipped"
    timestamptz read_at
  }
```

## Implemented (Phase 8: engines, IPv6, tiers, backup catalogue)

Migrations `00022_backup_catalog` and `00023_engines_ipv6_tiers`. A node
has several engines; each engine has one IPv4 pool and at most one IPv6
pool; a peer belongs to one engine and may have an IPv6 address from its
engine's IPv6 pool. Only the changed tables and columns are shown.
Columns, constraints and indexes:
[schema-reference.md](schema-reference.md#00023_engines_ipv6_tiers).

`engine_id` on `ip_pools` and `vpn_peers` is not a foreign key to
`vpn_node_engines`; the application matches them by `(node_id,
engine_id)`. Pools of one node must not overlap; the application checks
this under the node's row lock.

```mermaid
erDiagram
  vpn_nodes ||--o{ vpn_node_engines : "node_id, CASCADE (one row per engine)"
  vpn_nodes ||--o{ ip_pools : "node_id, CASCADE (one per engine and family)"
  ip_pools ||--o{ vpn_peers : "pool_id, RESTRICT (IPv4 address)"
  ip_pools |o--o{ vpn_peers : "pool_v6_id, SET NULL (IPv6 address)"
  vpn_nodes {
    uuid id PK
    text_array tiers "1-16 plan tiers, default {standard}"
  }
  vpn_node_engines {
    uuid node_id PK, FK
    text engine_id PK "default for a single engine"
    int listen_port "unique among present engines"
    cidr ipv4_subnet "must equal the IPv4 pool"
    cidr ipv6_subnet "nullable, /64-/120"
    timestamptz withdrawn_at "nullable"
  }
  ip_pools {
    uuid id PK
    uuid node_id FK "unique with engine_id, family"
    text engine_id
    smallint family "4 or 6"
    cidr cidr "IPv4 /16-/29 private, IPv6 /64-/120 in fd00::/8"
  }
  vpn_peers {
    uuid id PK
    uuid node_id FK
    text engine_id
    uuid pool_id FK
    inet address "/32"
    uuid pool_v6_id FK "nullable; required while live with address_v6"
    inet address_v6 "nullable, /128, unique among live peers of the pool"
  }
  backup_runs {
    bigint id PK
    text kind "full|incremental|logical|offsite|offsite_wal"
    text label "unique"
    timestamptz started_at
    timestamptz finished_at
    bigint bytes
    pg_lsn start_lsn "null for logical"
  }
```

`backup_runs` has no relationships. The backup scripts write it as the
database owner; the application role can only read it.

## Implemented (ADR-0048 Phase 3: fleet addresses and installations)

Migrations `00050_fleet_addresses` to `00056_validate_fleet_peer_constraints`.
A device holds one fleet address per family (`device_addresses`) from the
family's fleet pool (`vpn_fleet_pools`). A `vpn_peers` row of scope
`fleet` is one installation of the device on one fleet node's engine: it
references the fleet pools instead of a per-node pool (`pool_id` NULL),
and a device may have one live fleet row per node and engine besides its
one live session row. Only the new and changed tables are shown. Columns,
constraints and indexes:
[schema-reference.md](schema-reference.md#00050_fleet_addresses).

```mermaid
erDiagram
  devices ||--o{ device_addresses : "device_id, RESTRICT (one per family)"
  vpn_fleet_pools ||--o{ device_addresses : "pool_id, RESTRICT"
  vpn_fleet_pools |o--o{ vpn_peers : "fleet_pool_id, RESTRICT (fleet IPv4)"
  vpn_fleet_pools |o--o{ vpn_peers : "fleet_pool_v6_id, RESTRICT (fleet IPv6)"
  ip_pools |o--o{ vpn_peers : "pool_id, RESTRICT (session rows only)"
  vpn_fleet_pools {
    uuid id PK
    smallint family "4 or 6, unique"
    cidr cidr "10.200.0.0/16, or a ULA /64"
    timestamptz last_allocated_at "nullable"
  }
  device_addresses {
    uuid device_id PK, FK
    smallint family PK
    uuid pool_id FK
    inet address "unique while live"
    timestamptz released_at "nullable"
    timestamptz quarantine_until "set with released_at"
  }
  vpn_peers {
    text scope "session or fleet"
    uuid pool_id FK "nullable; NULL exactly for fleet rows"
    uuid fleet_pool_id FK "fleet rows only"
    uuid fleet_pool_v6_id FK "nullable"
    timestamptz not_after "nullable"
  }
```

## Planned domain model

**Design only.** Columns are finalised in each phase's migration, and the
diagram is updated in the same change. All phases' entities (2 to 6)
are implemented (see above); the implemented model adds token, MFA and
recovery-code tables, `plan_prices` and `idempotency_keys`, and
`audit_logs.actor_id` and `subscription_history.actor_id` have no foreign key.
Phase 4 replaced the planned `vpn_node_health` and `vpn_node_capacity` with
`vpn_node_status` (live state), `vpn_node_heartbeats` (samples) and the
capacity columns `max_peers` and `bandwidth_mbps` on `vpn_nodes`, and added
`vpn_node_enrolment_tokens` and `vpn_node_certificates`. Phase 5 implemented
`ip_pools`, `vpn_peers` and `vpn_sessions` and replaced the planned
`vpn_allocations`, `ip_allocations`, `provisioning_jobs` and
`provisioning_events`: the node and address live on `vpn_peers`, the jobs
use the durable queue, and the history is `vpn_peer_events`. It added
`vpn_node_engines` and `agent_commands`. Phase 6 made three changes to the
plan:
- `usage_counters` and `usage_daily`/`usage_terms` took the place of
  `usage_snapshots`;
- the wallet balance lives on `resellers` instead of a separate
  `reseller_wallets`;
- a voucher records its own redemption instead of using
  `voucher_redemptions`.

It also added `invoice_lines`, `payment_events`, `reseller_plans` and
`reseller_customers`.

```mermaid
erDiagram
  users ||--|| user_profiles : has
  users ||--o{ user_sessions : has
  user_sessions ||--o{ refresh_tokens : "token family"
  users }o--o{ roles : "user_roles"
  roles }o--o{ permissions : "role_permissions"
  plans ||--o{ subscriptions : "subscribed as"
  users ||--o{ subscriptions : holds
  subscriptions ||--o{ subscription_history : records
  users ||--o{ devices : owns
  devices ||--o{ device_keys : "public keys only"
  vpn_nodes ||--o{ vpn_node_health : reports
  vpn_nodes ||--|| vpn_node_capacity : has
  vpn_nodes ||--o{ ip_pools : owns
  ip_pools ||--o{ ip_allocations : allocates
  devices ||--o{ vpn_allocations : "assigned to node"
  vpn_nodes ||--o{ vpn_allocations : hosts
  vpn_allocations ||--|| vpn_peers : realises
  ip_allocations ||--|| vpn_peers : addresses
  device_keys ||--o{ vpn_peers : "public key"
  vpn_peers ||--o{ provisioning_jobs : "state machine"
  provisioning_jobs ||--o{ provisioning_events : logs
  vpn_peers ||--o{ vpn_sessions : "handshake telemetry"
  vpn_peers ||--o{ usage_snapshots : samples
  vpn_peers ||--o{ usage_ledger : deltas
  users ||--o{ payments : makes
  payments ||--o{ transactions : produces
  invoices ||--o{ transactions : settles
  resellers ||--|| reseller_wallets : has
  reseller_wallets ||--o{ reseller_transactions : ledger
  resellers ||--o{ users : "customers"
  voucher_batches ||--o{ vouchers : contains
  vouchers ||--o| voucher_redemptions : "redeemed once"
  users ||--o{ notifications : receives
  users ||--o{ audit_logs : "actor"
```

| Entity group | Phase | Module doc |
|---|---|---|
| users, user_profiles, user_sessions, refresh_tokens, roles, permissions, role_permissions, audit_logs (**implemented**, with email_verification_tokens, password_reset_tokens, mfa_challenges, user_totp, user_recovery_codes, user_roles) | 2 | auth, users, admin-rbac, audit-logs |
| plans, subscriptions, subscription_history, devices, device_keys (**implemented**, with plan_prices, idempotency_keys) | 3 | plans, subscriptions, devices |
| vpn_nodes (**implemented**, with vpn_node_status, vpn_node_enrolment_tokens, vpn_node_certificates, vpn_node_heartbeats in place of vpn_node_health and vpn_node_capacity) | 4 | nodes |
| ip_pools, vpn_peers, vpn_sessions (**implemented**, with vpn_peer_events, vpn_node_engines, agent_commands in place of ip_allocations, vpn_allocations, provisioning_jobs, provisioning_events) | 5 | ipam, vpn-provisioning, sessions |
| usage_ledger, payments, transactions, invoices, resellers, reseller_transactions, voucher_batches, vouchers, notifications (**implemented**, with invoice_lines, payment_events, reseller_plans, reseller_customers, usage_counters, usage_daily, usage_terms in place of usage_snapshots, reseller_wallets and voucher_redemptions) | 6 | usage, payments, billing, reseller, vouchers, notifications |
