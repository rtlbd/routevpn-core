-- Migration 00019: permissions for payments, vouchers, resellers and usage
--
-- Extends the catalogue (kept equal to internal/admin/permissions.go by
-- TestCatalogueMatchesDatabase) and grants the new permissions to the system
-- roles. Resellers act on their own customers through /api/v1/reseller
-- (authorised by their reseller record, not by permissions), so the
-- reseller role still holds none.

-- +goose Up

INSERT INTO permissions (name, description) VALUES
    ('payments:read',   'View invoices, payments and the transaction ledger'),
    ('payments:write',  'Record manual payments and approve payments held for review'),
    ('payments:refund', 'Refund payments'),
    ('vouchers:read',   'View voucher batches and voucher status'),
    ('vouchers:write',  'Create and revoke voucher batches'),
    ('resellers:read',  'View resellers, their wallets, plans and customers'),
    ('resellers:write', 'Create, suspend and edit resellers, credit or adjust their wallets and set their plans'),
    ('usage:read',      'View users'' traffic usage');

INSERT INTO role_permissions (role_id, permission)
SELECT r.id, p FROM roles r
CROSS JOIN unnest(ARRAY['payments:read', 'payments:write', 'payments:refund', 'vouchers:read', 'vouchers:write',
                        'resellers:read', 'resellers:write', 'usage:read']) AS p
WHERE r.name IN ('superadmin', 'admin');

INSERT INTO role_permissions (role_id, permission)
SELECT r.id, p FROM roles r
CROSS JOIN unnest(ARRAY['payments:read', 'vouchers:read', 'resellers:read', 'usage:read']) AS p
WHERE r.name = 'support';

-- +goose Down
DELETE FROM role_permissions WHERE permission IN ('payments:read', 'payments:write', 'payments:refund', 'vouchers:read',
    'vouchers:write', 'resellers:read', 'resellers:write', 'usage:read');
DELETE FROM permissions WHERE name IN ('payments:read', 'payments:write', 'payments:refund', 'vouchers:read',
    'vouchers:write', 'resellers:read', 'resellers:write', 'usage:read');
