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

## Planned domain model

**Design only.** Columns are finalised in each phase's migration, and the
diagram is updated in the same change.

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
| users, user_profiles, user_sessions, refresh_tokens, roles, permissions, role_permissions, audit_logs | 2 | auth, users, admin-rbac, audit-logs |
| plans, subscriptions, subscription_history, devices, device_keys | 3 | plans, subscriptions, devices |
| vpn_nodes, vpn_node_health, vpn_node_capacity | 4 | nodes |
| ip_pools, ip_allocations, vpn_allocations, vpn_peers, provisioning_jobs, provisioning_events, vpn_sessions | 5 | ipam, vpn-provisioning, sessions |
| usage_snapshots, usage_ledger, payments, transactions, invoices, resellers, reseller_wallets, reseller_transactions, voucher_batches, vouchers, voucher_redemptions, notifications | 6 | usage, payments, billing, reseller, vouchers, notifications |
