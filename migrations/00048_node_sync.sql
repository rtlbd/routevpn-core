-- Migration 00048: node revision sync, the change log (ADR-0048 Phase 2)
--
-- Nodes that report the capability peersync.v1 (a later release) receive
-- their desired peers as node-scoped revisions instead of mailbox
-- commands. This migration only adds the storage; no row is written until
-- a node has a vpn_node_sync row, and none has one yet.
--
-- * vpn_node_sync: one row per sync node. desired_revision is the highest
--   revision sealed for the node; durable_revision the highest contiguous
--   revision the Agent has durably stored (a receipt, not the engine's
--   state); sent_revision, the snapshot columns and the timestamps are
--   the gateway's bookkeeping (instant-connect plan section 5.1).
--   store_id is the Agent's store identity, recorded by the gateway
--   (Phase 2B); full_requested_at and full_requested_reason mark a full
--   snapshot that was asked for and not yet served.
-- * vpn_node_changes: the change log. A transaction that changes a peer's
--   desired state inserts one row per affected sync node with revision
--   NULL ("pending"): an insert takes no lock, so transactions that touch
--   several nodes (a connect that moves a device, the idle sweep, the
--   revocation outbox) cannot deadlock on node rows, and a rolled-back
--   savepoint takes its rows with it. A sealer assigns the revisions
--   later, in its own short transaction holding the node's vpn_node_sync
--   row lock: revisions are gap-free per node and assigned in id (insert)
--   order within a seal batch; a writer that commits late is sealed in a
--   later batch, and the order of two changes of one peer is carried by
--   the peer's generation. The row carries identities and generations
--   only, never key material; peer_id has no foreign key, so the log
--   stays append-only and can name probe peers later.
--   The application may insert, read and delete (retention) rows, and may
--   update only revision and sealed_at (sealing); every other column is
--   fixed once written. A trigger (vpn_node_changes_seal_once) also
--   allows a row to be sealed exactly once: revision NULL to a value,
--   with sealed_at, and nothing else changed; un-sealing and re-sealing
--   are refused for every role, so a revision a node may hold is never
--   reassigned.
-- * vpn_peers: last_apply_error and apply_failed_at, the Agent-reported
--   failure of the latest apply, for display (last_error keeps its
--   meaning). Nullable, no default: no row changes. The CHECKs are NOT
--   VALID (docs/database/migration-policy.md): existing rows are all NULL
--   and satisfy them, new rows are checked.
--
-- The previous release neither reads nor writes any of this and runs
-- against the schema unchanged. Rolling back drops the tables and columns:
-- sync nodes then start again from a full snapshot.

-- +goose Up

CREATE TABLE vpn_node_sync (
    node_id                  uuid        PRIMARY KEY REFERENCES vpn_nodes (id) ON DELETE CASCADE,
    desired_revision         bigint      NOT NULL DEFAULT 0,
    sent_revision            bigint      NOT NULL DEFAULT 0,
    durable_revision         bigint      NOT NULL DEFAULT 0,
    snapshot_revision        bigint      NOT NULL DEFAULT 0,
    snapshot_id              uuid,
    snapshot_target_revision bigint,
    last_full_reason         text,
    last_full_at             timestamptz,
    last_ack_at              timestamptz,
    store_id                 uuid,
    full_requested_at        timestamptz,
    full_requested_reason    text,
    created_at               timestamptz NOT NULL DEFAULT now(),
    updated_at               timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT vpn_node_sync_revisions_valid CHECK (
        desired_revision >= 0 AND sent_revision >= 0 AND durable_revision >= 0 AND snapshot_revision >= 0
        AND sent_revision <= desired_revision AND durable_revision <= desired_revision
        AND snapshot_revision <= desired_revision),
    CONSTRAINT vpn_node_sync_snapshot_valid CHECK (
        (snapshot_id IS NULL) = (snapshot_target_revision IS NULL)
        AND (snapshot_target_revision IS NULL OR snapshot_target_revision BETWEEN 0 AND desired_revision)),
    CONSTRAINT vpn_node_sync_full_reason_valid CHECK (
        last_full_reason IS NULL
        OR last_full_reason IN ('cursor_unknown', 'cursor_pruned', 'cursor_regressed', 'node_mismatch', 'digest_mismatch',
                                'agent_request', 'admin')),
    CONSTRAINT vpn_node_sync_full_consistency CHECK ((last_full_reason IS NULL) = (last_full_at IS NULL)),
    CONSTRAINT vpn_node_sync_full_requested_reason_valid CHECK (
        full_requested_reason IS NULL
        OR full_requested_reason IN ('cursor_unknown', 'cursor_pruned', 'cursor_regressed', 'node_mismatch', 'digest_mismatch',
                                     'agent_request', 'admin')),
    CONSTRAINT vpn_node_sync_full_requested_consistency CHECK ((full_requested_reason IS NULL) = (full_requested_at IS NULL))
);

CREATE TRIGGER vpn_node_sync_set_updated_at BEFORE UPDATE ON vpn_node_sync
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

COMMENT ON TABLE vpn_node_sync IS 'Revision sync state of a node on the peersync.v1 path (ADR-0048); one row per sync node.';
COMMENT ON COLUMN vpn_node_sync.desired_revision IS 'Highest revision sealed for this node; +1 per change row sealed.';
COMMENT ON COLUMN vpn_node_sync.durable_revision IS 'Highest contiguous revision the Agent has durably stored (a receipt, not the engine state).';
COMMENT ON COLUMN vpn_node_sync.last_full_reason IS 'Why the last full snapshot was sent; set with last_full_at.';
COMMENT ON COLUMN vpn_node_sync.store_id IS 'The Agent''s store identity, recorded by the node gateway (Phase 2B); NULL until reported.';
COMMENT ON COLUMN vpn_node_sync.full_requested_at IS 'When a full snapshot was requested and not yet served; set with full_requested_reason.';
COMMENT ON COLUMN vpn_node_sync.full_requested_reason IS 'Why the pending full snapshot was requested (same reasons as last_full_reason); NULL when none is pending.';

CREATE TABLE vpn_node_changes (
    id         bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    node_id    uuid        NOT NULL REFERENCES vpn_nodes (id) ON DELETE CASCADE,
    revision   bigint,
    peer_id    uuid        NOT NULL,
    generation bigint      NOT NULL,
    kind       text        NOT NULL,
    priority   smallint    NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now(),
    sealed_at  timestamptz,
    CONSTRAINT vpn_node_changes_kind_valid CHECK (kind IN ('upsert', 'remove')),
    CONSTRAINT vpn_node_changes_priority_valid CHECK (priority IN (0, 1)),
    CONSTRAINT vpn_node_changes_generation_positive CHECK (generation >= 1),
    CONSTRAINT vpn_node_changes_sealed_consistency CHECK (
        (revision IS NULL) = (sealed_at IS NULL) AND (revision IS NULL OR revision >= 1))
);

CREATE UNIQUE INDEX vpn_node_changes_node_revision_uq ON vpn_node_changes (node_id, revision)
    WHERE revision IS NOT NULL;
CREATE INDEX vpn_node_changes_pending_idx ON vpn_node_changes (node_id, id) WHERE revision IS NULL;
CREATE INDEX vpn_node_changes_created_idx ON vpn_node_changes (created_at);
-- The per-(peer, generation) lookup of the Phase 2B mailbox fallback.
CREATE INDEX vpn_node_changes_peer_generation_idx ON vpn_node_changes (peer_id, generation);

COMMENT ON TABLE vpn_node_changes IS 'Node-scoped change log of desired peer state (ADR-0048); revision NULL until sealed. Identities and generations only.';

-- Insert, read and delete (retention); only the sealer's two columns may
-- be updated.
REVOKE UPDATE ON vpn_node_changes FROM routevpn_app;
GRANT UPDATE (revision, sealed_at) ON vpn_node_changes TO routevpn_app;

-- Seal once: an UPDATE may only move a pending row to sealed (revision
-- NULL to a value, sealed_at set) and change nothing else; the CHECK
-- vpn_node_changes_sealed_consistency keeps the pair consistent. Un-sealing
-- or re-numbering a revision a node may already hold is refused for every
-- role, the owner included. Like the other trigger functions (00005,
-- 00015, 00021) it runs with the caller's rights and touches no table, so
-- it sets no search_path; PostgreSQL refuses to call a trigger function
-- outside a trigger, so the default EXECUTE grant is harmless.
-- +goose StatementBegin
CREATE FUNCTION vpn_node_changes_seal_once() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.revision IS NULL AND NEW.revision IS NOT NULL AND NEW.sealed_at IS NOT NULL
       AND to_jsonb(NEW) - 'revision' - 'sealed_at' = to_jsonb(OLD) - 'revision' - 'sealed_at' THEN
        RETURN NEW;
    END IF;
    RAISE EXCEPTION 'vpn_node_changes is sealed once: row % may only go from pending to sealed', OLD.id
        USING ERRCODE = 'insufficient_privilege';
END;
$$;
-- +goose StatementEnd

COMMENT ON FUNCTION vpn_node_changes_seal_once() IS
    'Trigger function: a vpn_node_changes row may only be sealed once (revision NULL to a value, with sealed_at), nothing else changed (migration 00048).';

CREATE TRIGGER vpn_node_changes_seal_once
    BEFORE UPDATE ON vpn_node_changes
    FOR EACH ROW EXECUTE FUNCTION vpn_node_changes_seal_once();

ALTER TABLE vpn_peers
    ADD COLUMN last_apply_error text,
    ADD COLUMN apply_failed_at timestamptz;

ALTER TABLE vpn_peers ADD CONSTRAINT vpn_peers_last_apply_error_length CHECK (
    last_apply_error IS NULL OR char_length(last_apply_error) <= 500) NOT VALID;
ALTER TABLE vpn_peers ADD CONSTRAINT vpn_peers_apply_failure_consistency CHECK (
    (last_apply_error IS NULL) = (apply_failed_at IS NULL)) NOT VALID;

-- +goose Down

ALTER TABLE vpn_peers DROP CONSTRAINT vpn_peers_apply_failure_consistency;
ALTER TABLE vpn_peers DROP CONSTRAINT vpn_peers_last_apply_error_length;
ALTER TABLE vpn_peers
    DROP COLUMN apply_failed_at,
    DROP COLUMN last_apply_error;

DROP TRIGGER vpn_node_changes_seal_once ON vpn_node_changes;
DROP FUNCTION vpn_node_changes_seal_once();
DROP INDEX vpn_node_changes_peer_generation_idx;
DROP TABLE vpn_node_changes;
DROP TABLE vpn_node_sync;
