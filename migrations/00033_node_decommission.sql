-- Migration 00033: node decommissioning
--
-- A node that will never come back is retired with
-- POST /admin/nodes/{id}/decommission. The row stays (peers, sessions, the
-- usage ledger and the audit log reference it, all ON DELETE RESTRICT);
-- decommissioned_at marks it retired. In the same transaction the Core:
--
-- * marks every live peer of the node revoked itself (the node's Agent will
--   never confirm a RevokePeer again), with reason node_decommissioned for
--   peers that were still provisioning or active;
-- * revokes the node's active certificates (reason decommissioned) and its
--   unused enrolment tokens, so the node gateway refuses the Agent.
--
-- A decommissioned node stays disabled for good: the CHECK below also stops
-- an older binary from enabling it again during a rolling deploy.
-- See docs/modules/nodes.md#decommissioning.

-- +goose Up

ALTER TABLE vpn_nodes
    ADD COLUMN decommissioned_at   timestamptz,
    ADD COLUMN decommissioned_by   uuid CONSTRAINT vpn_nodes_decommissioned_by_fkey REFERENCES users (id) ON DELETE SET NULL,
    ADD COLUMN decommission_reason text,
    -- When and why are recorded together; who only with them.
    ADD CONSTRAINT vpn_nodes_decommission_consistency CHECK (
        (decommissioned_at IS NULL) = (decommission_reason IS NULL)
        AND (decommissioned_by IS NULL OR decommissioned_at IS NOT NULL)),
    ADD CONSTRAINT vpn_nodes_decommission_reason_length CHECK (
        decommission_reason IS NULL OR length(decommission_reason) BETWEEN 1 AND 500),
    ADD CONSTRAINT vpn_nodes_decommissioned_disabled CHECK (
        decommissioned_at IS NULL OR (admin_state = 'disabled' AND NOT auto_enable));

CREATE INDEX vpn_nodes_decommissioned_by_idx ON vpn_nodes (decommissioned_by) WHERE decommissioned_by IS NOT NULL;

COMMENT ON COLUMN vpn_nodes.decommissioned_at IS 'Set when the node was retired for good (never cleared); see migration 00033.';

-- Peers the Core revoked because their node was decommissioned.
ALTER TABLE vpn_peers DROP CONSTRAINT vpn_peers_revoke_reason_valid,
    ADD CONSTRAINT vpn_peers_revoke_reason_valid CHECK (revoke_reason IS NULL OR revoke_reason IN (
        'disconnected', 'moved', 'admin', 'device_revoked', 'key_rotated', 'subscription_suspended',
        'subscription_ended', 'account_suspended', 'account_deleted', 'bandwidth_exceeded', 'idle',
        'node_decommissioned'
    ));

-- Certificates revoked by decommissioning.
ALTER TABLE vpn_node_certificates DROP CONSTRAINT vpn_node_certificates_revoked_reason_valid,
    ADD CONSTRAINT vpn_node_certificates_revoked_reason_valid CHECK (
        revoked_reason IS NULL OR revoked_reason IN ('admin', 'superseded', 're_enrolled', 'decommissioned'));

-- No new table: the columns inherit routevpn_app's row privileges on
-- vpn_nodes (00020).

-- +goose Down

-- Refuse rather than silently forget that nodes were retired: the earlier
-- schema could not keep them out of service.
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM vpn_nodes WHERE decommissioned_at IS NOT NULL)
       OR EXISTS (SELECT 1 FROM vpn_peers WHERE revoke_reason = 'node_decommissioned')
       OR EXISTS (SELECT 1 FROM vpn_node_certificates WHERE revoked_reason = 'decommissioned') THEN
        RAISE EXCEPTION 'migration 00033 down: decommissioned nodes exist';
    END IF;
END
$$;
-- +goose StatementEnd

ALTER TABLE vpn_node_certificates DROP CONSTRAINT vpn_node_certificates_revoked_reason_valid,
    ADD CONSTRAINT vpn_node_certificates_revoked_reason_valid CHECK (
        revoked_reason IS NULL OR revoked_reason IN ('admin', 'superseded', 're_enrolled'));

ALTER TABLE vpn_peers DROP CONSTRAINT vpn_peers_revoke_reason_valid,
    ADD CONSTRAINT vpn_peers_revoke_reason_valid CHECK (revoke_reason IS NULL OR revoke_reason IN (
        'disconnected', 'moved', 'admin', 'device_revoked', 'key_rotated', 'subscription_suspended',
        'subscription_ended', 'account_suspended', 'account_deleted', 'bandwidth_exceeded', 'idle'
    ));

DROP INDEX vpn_nodes_decommissioned_by_idx;
ALTER TABLE vpn_nodes
    DROP CONSTRAINT vpn_nodes_decommissioned_disabled,
    DROP CONSTRAINT vpn_nodes_decommission_reason_length,
    DROP CONSTRAINT vpn_nodes_decommission_consistency,
    DROP COLUMN decommission_reason,
    DROP COLUMN decommissioned_by,
    DROP COLUMN decommissioned_at;
