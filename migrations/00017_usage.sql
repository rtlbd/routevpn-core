-- Migration 00017: usage accounting
--
-- Agents report each peer's cumulative byte counters (the engine's
-- persistent per-client counters) with an epoch that increases whenever the
-- counters restart from zero, and a sequence that increases with every
-- report within an epoch. usage_counters keeps the last report per peer;
-- every accepted report appends the delta to usage_ledger (append-only,
-- unique per peer, epoch and sequence, so a redelivered report never counts
-- twice). usage_daily aggregates per user, device and UTC day;
-- usage_terms totals each subscription term against the plan's bandwidth
-- limit. See docs/modules/usage.md.

-- +goose Up

CREATE TABLE usage_counters (
    peer_id     uuid        PRIMARY KEY REFERENCES vpn_peers (id) ON DELETE RESTRICT,
    epoch       bigint      NOT NULL,
    sequence    bigint      NOT NULL,
    rx_bytes    bigint      NOT NULL,
    tx_bytes    bigint      NOT NULL,
    reported_at timestamptz NOT NULL,

    CONSTRAINT usage_counters_values_valid CHECK (epoch >= 0 AND sequence >= 0 AND rx_bytes >= 0 AND tx_bytes >= 0)
);

CREATE TABLE usage_ledger (
    id              bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    peer_id         uuid        NOT NULL REFERENCES vpn_peers (id) ON DELETE RESTRICT,
    user_id         uuid        NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    device_id       uuid        NOT NULL REFERENCES devices (id) ON DELETE RESTRICT,
    node_id         uuid        NOT NULL REFERENCES vpn_nodes (id) ON DELETE RESTRICT,
    -- The subscription the traffic counted against (NULL if none was current).
    subscription_id uuid        REFERENCES subscriptions (id) ON DELETE RESTRICT,
    epoch           bigint      NOT NULL,
    sequence        bigint      NOT NULL,
    rx_bytes        bigint      NOT NULL,
    tx_bytes        bigint      NOT NULL,
    -- True when the counters went down within an epoch (reset or wrap):
    -- the delta is then the new value, counted from zero.
    reset           boolean     NOT NULL DEFAULT false,
    recorded_at     timestamptz NOT NULL DEFAULT now(),

    CONSTRAINT usage_ledger_values_valid CHECK (epoch >= 0 AND sequence >= 0 AND rx_bytes >= 0 AND tx_bytes >= 0)
);

CREATE UNIQUE INDEX usage_ledger_report_uq ON usage_ledger (peer_id, epoch, sequence);
CREATE INDEX usage_ledger_user_idx ON usage_ledger (user_id, recorded_at);
CREATE INDEX usage_ledger_node_idx ON usage_ledger (node_id, recorded_at);
CREATE INDEX usage_ledger_device_idx ON usage_ledger (device_id);
CREATE INDEX usage_ledger_subscription_idx ON usage_ledger (subscription_id) WHERE subscription_id IS NOT NULL;

CREATE TRIGGER usage_ledger_no_update_delete
    BEFORE UPDATE OR DELETE ON usage_ledger
    FOR EACH ROW EXECUTE FUNCTION ledger_reject_change();
CREATE TRIGGER usage_ledger_no_truncate
    BEFORE TRUNCATE ON usage_ledger
    FOR EACH STATEMENT EXECUTE FUNCTION ledger_reject_change();

-- Per user, device and UTC day (derived from usage_ledger, updated in the
-- same transaction).
CREATE TABLE usage_daily (
    user_id   uuid   NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    device_id uuid   NOT NULL REFERENCES devices (id) ON DELETE RESTRICT,
    day       date   NOT NULL,
    rx_bytes  bigint NOT NULL,
    tx_bytes  bigint NOT NULL,
    PRIMARY KEY (user_id, day, device_id),

    CONSTRAINT usage_daily_values_valid CHECK (rx_bytes >= 0 AND tx_bytes >= 0)
);

CREATE INDEX usage_daily_day_idx ON usage_daily (day);
CREATE INDEX usage_daily_device_idx ON usage_daily (device_id);

-- Traffic per subscription term (term k covers starts_at + k*duration_days
-- up to the next term) against the snapshot's bandwidth limit.
CREATE TABLE usage_terms (
    subscription_id uuid        NOT NULL REFERENCES subscriptions (id) ON DELETE RESTRICT,
    term            integer     NOT NULL,
    bytes           bigint      NOT NULL,
    limit_bytes     bigint,
    exceeded_at     timestamptz,
    updated_at      timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (subscription_id, term),

    CONSTRAINT usage_terms_values_valid CHECK (term >= 0 AND bytes >= 0 AND (limit_bytes IS NULL OR limit_bytes > 0)),
    CONSTRAINT usage_terms_exceeded_consistency CHECK (exceeded_at IS NULL OR (limit_bytes IS NOT NULL AND bytes >= limit_bytes))
);

-- Peers can now be revoked because a term's limit was reached.
ALTER TABLE vpn_peers DROP CONSTRAINT vpn_peers_revoke_reason_valid,
    ADD CONSTRAINT vpn_peers_revoke_reason_valid CHECK (revoke_reason IS NULL OR revoke_reason IN (
        'disconnected', 'moved', 'admin', 'device_revoked', 'key_rotated', 'subscription_suspended',
        'subscription_ended', 'account_suspended', 'account_deleted', 'bandwidth_exceeded'
    ));

-- +goose Down
ALTER TABLE vpn_peers DROP CONSTRAINT vpn_peers_revoke_reason_valid,
    ADD CONSTRAINT vpn_peers_revoke_reason_valid CHECK (revoke_reason IS NULL OR revoke_reason IN (
        'disconnected', 'moved', 'admin', 'device_revoked', 'key_rotated', 'subscription_suspended',
        'subscription_ended', 'account_suspended', 'account_deleted'
    ));
DROP TABLE usage_terms;
DROP TABLE usage_daily;
DROP TABLE usage_ledger;
DROP TABLE usage_counters;
