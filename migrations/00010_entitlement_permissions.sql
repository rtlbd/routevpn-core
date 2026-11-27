-- Migration 00010: permissions for plans, subscriptions and devices
--
-- Extends the catalogue seeded in 00004 (kept equal to
-- internal/admin/permissions.go by TestCatalogueMatchesDatabase) and grants
-- the new permissions to the system roles.

-- +goose Up

INSERT INTO permissions (name, description) VALUES
    ('plans:read',          'View all plans, including archived and non-public ones'),
    ('plans:write',         'Create and edit plans and their prices'),
    ('subscriptions:read',  'View users'' subscriptions and their history'),
    ('subscriptions:write', 'Grant, extend, suspend, reactivate and cancel subscriptions'),
    ('devices:read',        'View users'' devices'),
    ('devices:revoke',      'Revoke users'' devices');

INSERT INTO role_permissions (role_id, permission)
SELECT r.id, p FROM roles r
CROSS JOIN unnest(ARRAY['plans:read', 'plans:write', 'subscriptions:read', 'subscriptions:write',
                        'devices:read', 'devices:revoke']) AS p
WHERE r.name IN ('superadmin', 'admin');

INSERT INTO role_permissions (role_id, permission)
SELECT r.id, p FROM roles r
CROSS JOIN unnest(ARRAY['plans:read', 'subscriptions:read', 'devices:read', 'devices:revoke']) AS p
WHERE r.name = 'support';

-- +goose Down
DELETE FROM role_permissions
WHERE permission IN ('plans:read', 'plans:write', 'subscriptions:read', 'subscriptions:write', 'devices:read', 'devices:revoke');
DELETE FROM permissions
WHERE name IN ('plans:read', 'plans:write', 'subscriptions:read', 'subscriptions:write', 'devices:read', 'devices:revoke');
