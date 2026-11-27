-- Migration 00014: permissions for VPN peers
--
-- VPN sessions (handshake telemetry about peers) are read with peers:read;
-- sessions:read (Phase 2) is about sign-in sessions.
--
-- Extends the catalogue (kept equal to internal/admin/permissions.go by
-- TestCatalogueMatchesDatabase) and grants the new permissions to the system
-- roles.

-- +goose Up

INSERT INTO permissions (name, description) VALUES
    ('peers:read',   'View VPN peers (device connections on nodes), their history and VPN sessions'),
    ('peers:revoke', 'Revoke VPN peers');

INSERT INTO role_permissions (role_id, permission)
SELECT r.id, p FROM roles r
CROSS JOIN unnest(ARRAY['peers:read', 'peers:revoke']) AS p
WHERE r.name IN ('superadmin', 'admin', 'support');

-- +goose Down
DELETE FROM role_permissions WHERE permission IN ('peers:read', 'peers:revoke');
DELETE FROM permissions WHERE name IN ('peers:read', 'peers:revoke');
