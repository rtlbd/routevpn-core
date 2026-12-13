-- Migration 00037: links and texts the mobile apps show
--
-- ADR-0038. The mobile apps show links (renew, support, FAQ, privacy
-- policy, terms, website) and texts (a tagline in English and Bengali,
-- the company name) that must change without an app release.
-- GET /api/v1/app/config serves them; administrators change them with
-- PUT /api/v1/admin/app-info.
--
-- * app_info: one row, "default", seeded here with generation 1 and the
--   company "Route Technologies"; every other value starts NULL (the app
--   hides an entry that is not set). Typed nullable columns, validated by
--   the application (internal/appinfo); the CHECKs are a second guard:
--   links are https:// URLs of printable ASCII, at most 2048 bytes; texts
--   are one line without control characters, at most 160 (tagline) or
--   100 (company) characters. generation grows with every change.
--   updated_at and updated_by stay NULL until an administrator saves.
-- * The application role may read and update the row, never insert or
--   delete one: the seeded row always exists (ADR-0022, least privilege).
-- * Permissions app:read and app:write, granted to superadmin and admin.
--
-- The previous release does not read the table, so it runs against this
-- schema unchanged. See docs/modules/app-info.md.

-- +goose Up

CREATE TABLE app_info (
    name        text        PRIMARY KEY,
    renew_url   text,
    support_url text,
    faq_url     text,
    privacy_url text,
    terms_url   text,
    website_url text,
    tagline_en  text,
    tagline_bn  text,
    company     text,
    generation  bigint      NOT NULL DEFAULT 1,
    updated_at  timestamptz,
    updated_by  uuid        REFERENCES users (id) ON DELETE SET NULL,

    CONSTRAINT app_info_name_valid CHECK (name ~ '^[a-z0-9][a-z0-9_-]{0,31}$'),
    CONSTRAINT app_info_generation_positive CHECK (generation >= 1),
    CONSTRAINT app_info_renew_url_valid CHECK (
        renew_url IS NULL OR (renew_url ~ '^https://[!-~]+$' AND octet_length(renew_url) <= 2048)),
    CONSTRAINT app_info_support_url_valid CHECK (
        support_url IS NULL OR (support_url ~ '^https://[!-~]+$' AND octet_length(support_url) <= 2048)),
    CONSTRAINT app_info_faq_url_valid CHECK (
        faq_url IS NULL OR (faq_url ~ '^https://[!-~]+$' AND octet_length(faq_url) <= 2048)),
    CONSTRAINT app_info_privacy_url_valid CHECK (
        privacy_url IS NULL OR (privacy_url ~ '^https://[!-~]+$' AND octet_length(privacy_url) <= 2048)),
    CONSTRAINT app_info_terms_url_valid CHECK (
        terms_url IS NULL OR (terms_url ~ '^https://[!-~]+$' AND octet_length(terms_url) <= 2048)),
    CONSTRAINT app_info_website_url_valid CHECK (
        website_url IS NULL OR (website_url ~ '^https://[!-~]+$' AND octet_length(website_url) <= 2048)),
    CONSTRAINT app_info_tagline_en_valid CHECK (
        tagline_en IS NULL OR (char_length(tagline_en) BETWEEN 1 AND 160 AND tagline_en !~ '[\x01-\x1f\x7f-\x9f\u2028\u2029]')),
    CONSTRAINT app_info_tagline_bn_valid CHECK (
        tagline_bn IS NULL OR (char_length(tagline_bn) BETWEEN 1 AND 160 AND tagline_bn !~ '[\x01-\x1f\x7f-\x9f\u2028\u2029]')),
    CONSTRAINT app_info_company_valid CHECK (
        company IS NULL OR (char_length(company) BETWEEN 1 AND 100 AND company !~ '[\x01-\x1f\x7f-\x9f\u2028\u2029]')),
    CONSTRAINT app_info_saved_has_time CHECK (generation = 1 OR updated_at IS NOT NULL)
);

COMMENT ON TABLE app_info IS
    'Links and texts the mobile apps show, served by GET /api/v1/app/config (ADR-0038). Only the row "default" is used; it is seeded and never deleted.';
COMMENT ON COLUMN app_info.renew_url IS 'Where a customer renews or buys a plan: an https:// URL, or NULL when not set.';
COMMENT ON COLUMN app_info.support_url IS 'How to reach support: an https:// URL, or NULL when not set.';
COMMENT ON COLUMN app_info.faq_url IS 'Frequently asked questions: an https:// URL, or NULL when not set.';
COMMENT ON COLUMN app_info.privacy_url IS 'The privacy policy: an https:// URL, or NULL when not set.';
COMMENT ON COLUMN app_info.terms_url IS 'The terms of service: an https:// URL, or NULL when not set.';
COMMENT ON COLUMN app_info.website_url IS 'The website: an https:// URL, or NULL when not set.';
COMMENT ON COLUMN app_info.tagline_en IS 'One-line tagline in English, at most 160 characters, or NULL.';
COMMENT ON COLUMN app_info.tagline_bn IS 'One-line tagline in Bengali, at most 160 characters, or NULL.';
COMMENT ON COLUMN app_info.company IS 'The company behind the service, one line of at most 100 characters, or NULL.';
COMMENT ON COLUMN app_info.generation IS 'Grows by one with every change an administrator saves; 1 for the seeded row.';
COMMENT ON COLUMN app_info.updated_at IS 'When an administrator last changed the row; NULL until then.';
COMMENT ON COLUMN app_info.updated_by IS 'Who changed the row last; NULL until then and once that account is deleted.';

INSERT INTO app_info (name, generation, company) VALUES ('default', 1, 'Route Technologies');

-- Least privilege: the default privileges (00020) grant DELETE and INSERT
-- too, which the application never needs for this table.
REVOKE INSERT, DELETE ON app_info FROM routevpn_app;

INSERT INTO permissions (name, description) VALUES
    ('app:read',  'View the links and texts the mobile apps show'),
    ('app:write', 'Change the links and texts the mobile apps show');

INSERT INTO role_permissions (role_id, permission)
SELECT r.id, p FROM roles r
CROSS JOIN unnest(ARRAY['app:read', 'app:write']) AS p
WHERE r.name IN ('superadmin', 'admin');

-- +goose Down

DELETE FROM role_permissions WHERE permission IN ('app:read', 'app:write');
DELETE FROM permissions WHERE name IN ('app:read', 'app:write');
DROP TABLE app_info;
