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

## Planned domain model

**Design only.** Columns are finalised in each phase's migration, and the
diagram is updated in the same change. Phase 2 entities are implemented (see
above); the implemented model adds token, MFA and recovery-code tables, and
`audit_logs.actor_id` has no foreign key.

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
| plans, subscriptions, subscription_history, devices, device_keys | 3 | plans, subscriptions, devices |
| vpn_nodes, vpn_node_health, vpn_node_capacity | 4 | nodes |
| ip_pools, ip_allocations, vpn_allocations, vpn_peers, provisioning_jobs, provisioning_events, vpn_sessions | 5 | ipam, vpn-provisioning, sessions |
| usage_snapshots, usage_ledger, payments, transactions, invoices, resellers, reseller_wallets, reseller_transactions, voucher_batches, vouchers, voucher_redemptions, notifications | 6 | usage, payments, billing, reseller, vouchers, notifications |
