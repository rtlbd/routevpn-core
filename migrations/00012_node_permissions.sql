-- Migration 00012: permissions for VPN node management
--
-- Extends the catalogue (kept equal to internal/admin/permissions.go by
-- TestCatalogueMatchesDatabase) and grants the new permissions to the system
-- roles.

-- +goose Up

INSERT INTO permissions (name, description) VALUES
    ('nodes:read',  'View VPN nodes, their certificates and health'),
    ('nodes:write', 'Create and edit VPN nodes and change their administrative state'),
    ('nodes:enrol', 'Issue node enrolment tokens and revoke node certificates');

INSERT INTO role_permissions (role_id, permission)
SELECT r.id, p FROM roles r
CROSS JOIN unnest(ARRAY['nodes:read', 'nodes:write', 'nodes:enrol']) AS p
WHERE r.name IN ('superadmin', 'admin');

INSERT INTO role_permissions (role_id, permission)
SELECT r.id, 'nodes:read' FROM roles r
WHERE r.name = 'support';

-- +goose Down
DELETE FROM role_permissions WHERE permission IN ('nodes:read', 'nodes:write', 'nodes:enrol');
DELETE FROM permissions WHERE name IN ('nodes:read', 'nodes:write', 'nodes:enrol');
