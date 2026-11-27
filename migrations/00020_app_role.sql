-- Least-privilege application role (ADR-0022).
--
-- Migrations run as the database owner. The API, worker, node gateway and
-- admin CLI connect as a login role that is a member of routevpn_app, which
-- may only read and write rows: no DDL, no TRUNCATE, and on the append-only
-- tables (audit log, subscription history, money and usage ledgers) no
-- UPDATE or DELETE either. The append-only triggers remain as a second line
-- of defence (they also bind the owner).
--
-- routevpn_app is a cluster-wide NOLOGIN group role, created here if it does
-- not exist. The owner therefore needs CREATEROLE, or the role must be created
-- by a superuser beforehand. The login role and its password are provisioned
-- by `migrate up` when DATABASE_APP_USER is set (cmd/migrate).

-- +goose Up

-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'routevpn_app') THEN
        BEGIN
            CREATE ROLE routevpn_app NOLOGIN;
        EXCEPTION WHEN duplicate_object OR unique_violation THEN
            NULL; -- created concurrently (several databases on one cluster)
        END;
    END IF;
END
$$;
-- +goose StatementEnd

-- Only routevpn_app (and the owner) may connect. Skipped, with a notice, when
-- the migrating role does not own the database (some managed services).
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_database d WHERE d.datname = current_database()
               AND (pg_has_role(current_user, d.datdba, 'MEMBER')
                    OR (SELECT rolsuper FROM pg_roles WHERE rolname = current_user))) THEN
        EXECUTE format('REVOKE CONNECT, TEMPORARY ON DATABASE %I FROM PUBLIC', current_database());
        -- CONNECT only: the services never need temporary tables, and a role
        -- that can create them can shadow tables inside functions that run
        -- with more rights (00021).
        EXECUTE format('GRANT CONNECT ON DATABASE %I TO routevpn_app', current_database());
    ELSE
        RAISE NOTICE 'not the database owner: CONNECT for PUBLIC left unchanged';
    END IF;
END
$$;
-- +goose StatementEnd

-- PostgreSQL 15+ already denies CREATE on public to PUBLIC; older servers
-- granted it.
REVOKE CREATE ON SCHEMA public FROM PUBLIC;
GRANT USAGE ON SCHEMA public TO routevpn_app;

GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO routevpn_app;
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO routevpn_app;

-- Append-only: rows can be added and read, never changed or removed.
REVOKE UPDATE, DELETE ON audit_logs, subscription_history, transactions, invoice_lines,
    reseller_transactions, usage_ledger FROM routevpn_app;

-- The schema version is read for readiness, never written by the application.
REVOKE INSERT, UPDATE, DELETE ON goose_db_version FROM routevpn_app;

-- Tables and sequences created by later migrations get the same row-level
-- access by default. A migration that adds an append-only table must revoke
-- UPDATE and DELETE explicitly (TestAppRolePrivileges enforces this).
ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO routevpn_app;
ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT USAGE, SELECT ON SEQUENCES TO routevpn_app;

-- +goose Down

ALTER DEFAULT PRIVILEGES IN SCHEMA public REVOKE USAGE, SELECT ON SEQUENCES FROM routevpn_app;
ALTER DEFAULT PRIVILEGES IN SCHEMA public REVOKE SELECT, INSERT, UPDATE, DELETE ON TABLES FROM routevpn_app;
REVOKE ALL ON ALL SEQUENCES IN SCHEMA public FROM routevpn_app;
REVOKE ALL ON ALL TABLES IN SCHEMA public FROM routevpn_app;
REVOKE USAGE ON SCHEMA public FROM routevpn_app;
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_database d WHERE d.datname = current_database()
               AND (pg_has_role(current_user, d.datdba, 'MEMBER')
                    OR (SELECT rolsuper FROM pg_roles WHERE rolname = current_user))) THEN
        EXECUTE format('REVOKE CONNECT ON DATABASE %I FROM routevpn_app', current_database());
        EXECUTE format('GRANT CONNECT, TEMPORARY ON DATABASE %I TO PUBLIC', current_database());
    END IF;
END
$$;
-- +goose StatementEnd
-- The cluster-wide role is not dropped: other databases on the cluster may
-- still use it. Drop it by hand once no database grants anything to it.
