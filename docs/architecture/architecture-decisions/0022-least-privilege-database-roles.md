# ADR-0022: Least-privilege database roles

- **Status:** Accepted
- **Date:** 2026-11-27

## Context

Until Phase 7, every process connected to PostgreSQL as the database owner.
A bug or an injection in any service could therefore:
- change the schema;
- disable the append-only triggers on the audit log and the ledgers, then
  rewrite them;
- truncate tables.

The append-only guarantees rested on triggers alone, and the owner can
disable them.

## Decision

1. **Two kinds of role.**
   - **The owner**, `POSTGRES_USER` in compose, owns the schema and runs
     migrations. Only `migrate` connects as it.
   - **The application login role**, `POSTGRES_APP_USER`, default
     `routevpn_app_user`. The api, worker, nodegw and the admin CLI connect
     as it. It is a member of the NOLOGIN group role `routevpn_app`.
2. **Privileges** (migration 00020):
   - `routevpn_app` gets SELECT, INSERT, UPDATE and DELETE on every table,
     and USAGE and SELECT on every sequence;
   - **only SELECT and INSERT** on the append-only tables (`audit_logs`,
     `subscription_history`, `transactions`, `invoice_lines`,
     `reseller_transactions`, `usage_ledger`);
   - **only SELECT** on `goose_db_version`;
   - no DDL, no TRUNCATE, no TRIGGER or REFERENCES privileges, no CREATE on
     the schema;
   - CONNECT and TEMPORARY on the database are revoked from PUBLIC, and
     CONNECT alone is granted to `routevpn_app`, when the migrating role owns
     the database. The services never use temporary tables. A role that can
     create them can shadow tables inside SECURITY DEFINER functions (see
     Consequences);
   - default privileges give later tables the same row access.
     `TestAppRolePrivileges` pins every table's privileges, so a new
     append-only table that forgets its REVOKE fails the build.
3. **Provisioning.** With `DATABASE_APP_USER` and `DATABASE_APP_PASSWORD`
   set, `migrate up` creates or updates the login role and its membership,
   on every deploy.
   - The password is sent as a SCRAM-SHA-256 verifier computed by
     `migrate`, so the plaintext never reaches the server or its logs.
   - `migrate` refuses to turn into the application role:
     - itself;
     - a role that has, directly or through membership, superuser,
       CREATEROLE, CREATEDB, replication or BYPASSRLS rights;
     - a member of `pg_read_server_files`, `pg_write_server_files`,
       `pg_execute_server_program`, `pg_read_all_data` or
       `pg_write_all_data`;
     - an existing role that owns objects or belongs to any role but
       `routevpn_app`.
   - The password must be printable ASCII: the verifier is computed without
     SASLprep.
   - `migrate up` then fails if any table is not readable by
     `routevpn_app`. Default privileges apply only to tables created by the
     role that ran 00020, so a migration run as another role would leave
     the services without access.
4. **Enforcement at startup.** Some services connect as a role that the
   provisioning rules above would refuse, or as one that owns schema
   objects. Such a service:
   - is **refused in production**, unless
     `DATABASE_ALLOW_PRIVILEGED_ROLE=true`;
   - only logs a warning elsewhere.
5. **Tests run as the application role.** `dbtest` migrates as the owner
   and hands tests a pool connected as `routevpn_test_app`. The full
   integration suite therefore exercises the production privileges. Tests
   that tamper on purpose use an owner pool.

## Consequences

- **Append-only, twice over.** The append-only tables are protected by
  grants **and** by triggers. A compromised service cannot rewrite history
  or change the schema; the owner's credentials are needed.
- **One more secret.** Operators manage `POSTGRES_APP_PASSWORD`. An
  existing `.env` must gain it: `scripts/gen-dev-env.sh` adds it, and the
  upgrade notes cover production.
- **Owner needs CREATEROLE.** The owner must be allowed to create roles,
  or a DBA creates `routevpn_app` and the login role beforehand. Managed
  services usually grant CREATEROLE to the admin user.
- **Restores.** A pg_dump archive holds the table grants. The restore
  script recreates the group role on a fresh cluster and re-applies the
  database-level CONNECT grant, which pg_dump does not dump.
- **The usage-ledger prune.** It needs DELETE on an append-only table, so
  it goes through a SECURITY DEFINER function
  ([ADR-0023](0023-data-retention.md)). Such a function runs with the
  owner's rights, so it must not resolve names through anything the caller
  controls.
  - It schema-qualifies its table and lists `pg_temp` last in its
    `search_path`. PostgreSQL otherwise searches the caller's temporary
    schema first.
  - The Phase 7 review showed the earlier version could be hijacked: a
    temporary `usage_ledger` with a trigger made the application role a
    superuser.
  - `TestPruneUsageLedgerCannotBeHijacked` pins the fix, with TEMPORARY
    deliberately granted. Future SECURITY DEFINER functions follow the same
    rules.

## Alternatives considered

- **Triggers only.** Rejected: the table owner can disable them.
- **Row-level security.** It does not help against the owner, and the
  application has no per-row tenancy to express.
- **A separate read-only reporting role.** Deferred until a reporting
  consumer exists.
