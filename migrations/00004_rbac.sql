-- Migration 00004: role-based access control
--
-- Permissions are a fixed catalogue defined in code
-- (internal/admin/permissions.go) and seeded here; a test keeps both equal.
-- Roles group permissions; system roles are seeded and cannot be edited or
-- deleted through the API. See docs/modules/admin-rbac.md.

-- +goose Up

CREATE TABLE permissions (
    name        text PRIMARY KEY,
    description text NOT NULL,

    CONSTRAINT permissions_name_format CHECK (name ~ '^[a-z]+(:[a-z_]+)+$'),
    CONSTRAINT permissions_description_length CHECK (length(description) BETWEEN 1 AND 200)
);

CREATE TABLE roles (
    id          uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    name        text        NOT NULL,
    description text        NOT NULL DEFAULT '',
    is_system   boolean     NOT NULL DEFAULT false,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),

    CONSTRAINT roles_name_format CHECK (name ~ '^[a-z][a-z0-9_-]{1,49}$'),
    CONSTRAINT roles_description_length CHECK (length(description) <= 200)
);

CREATE UNIQUE INDEX roles_name_uq ON roles (name);

CREATE TRIGGER roles_set_updated_at
    BEFORE UPDATE ON roles
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE role_permissions (
    role_id    uuid NOT NULL REFERENCES roles (id) ON DELETE CASCADE,
    permission text NOT NULL REFERENCES permissions (name) ON DELETE RESTRICT,
    PRIMARY KEY (role_id, permission)
);

CREATE INDEX role_permissions_permission_idx ON role_permissions (permission);

CREATE TABLE user_roles (
    user_id    uuid        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    -- RESTRICT: a role that is still assigned cannot be deleted.
    role_id    uuid        NOT NULL REFERENCES roles (id) ON DELETE RESTRICT,
    granted_by uuid        REFERENCES users (id) ON DELETE SET NULL,
    granted_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, role_id)
);

CREATE INDEX user_roles_role_idx ON user_roles (role_id);
CREATE INDEX user_roles_granted_by_idx ON user_roles (granted_by) WHERE granted_by IS NOT NULL;

INSERT INTO permissions (name, description) VALUES
    ('users:read',      'View user accounts, profiles and roles'),
    ('users:create',    'Create (invite) user accounts'),
    ('users:write',     'Edit user profiles and admin metadata'),
    ('users:suspend',   'Suspend and reactivate user accounts'),
    ('users:delete',    'Delete (anonymise) user accounts'),
    ('roles:read',      'View roles and permissions'),
    ('roles:write',     'Create, edit and delete custom roles'),
    ('roles:assign',    'Assign roles to users'),
    ('sessions:read',   'View a user''s sessions'),
    ('sessions:revoke', 'Revoke a user''s sessions'),
    ('audit:read',      'View the audit log');

INSERT INTO roles (name, description, is_system) VALUES
    ('superadmin', 'Full access, including role management', true),
    ('admin',      'Full user administration; cannot edit roles', true),
    ('support',    'Read users and manage their sessions', true),
    ('reseller',   'Reseller account (permissions added in Phase 6)', true),
    ('customer',   'Regular VPN customer', true);

INSERT INTO role_permissions (role_id, permission)
SELECT r.id, p.name FROM roles r CROSS JOIN permissions p WHERE r.name = 'superadmin';

INSERT INTO role_permissions (role_id, permission)
SELECT r.id, p.name FROM roles r CROSS JOIN permissions p
WHERE r.name = 'admin' AND p.name <> 'roles:write';

INSERT INTO role_permissions (role_id, permission)
SELECT r.id, p.name FROM roles r CROSS JOIN permissions p
WHERE r.name = 'support' AND p.name IN ('users:read', 'sessions:read', 'sessions:revoke');

-- +goose Down
DROP TABLE IF EXISTS user_roles;
DROP TABLE IF EXISTS role_permissions;
DROP TABLE IF EXISTS roles;
DROP TABLE IF EXISTS permissions;
