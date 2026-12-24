-- Migration 00075: the FAQ, privacy policy and terms of service
--
-- ADR-0053. The mobile apps show these three pages themselves instead of
-- opening a website, and the dashboard's host serves the same texts as
-- public pages. Administrators write them with
-- PUT /api/v1/admin/app-pages/{page}; GET /api/v1/app/pages/{page} serves
-- them.
--
-- * app_pages: one row per page, seeded here without sections (not
--   written yet: not served). sections is an array of
--   {"title": {"en", "bn"}, "text": {"en", "bn"}}, validated by the
--   application (internal/appinfo); the CHECKs bound its shape and size.
--   generation grows with every change and tells an app whether the copy
--   it stored is current. updated_at and updated_by stay NULL until an
--   administrator saves.
-- * The application role may read and update the rows, never insert or
--   delete one (ADR-0022, least privilege). The permissions are those of
--   app_info (00037): app:read and app:write.
--
-- The previous release does not read the table, so it runs against this
-- schema unchanged. See docs/modules/app-info.md.

-- +goose Up

CREATE TABLE app_pages (
    page        text        PRIMARY KEY,
    sections    jsonb       NOT NULL DEFAULT '[]',
    generation  bigint      NOT NULL DEFAULT 1,
    updated_at  timestamptz,
    updated_by  uuid        REFERENCES users (id) ON DELETE SET NULL,

    CONSTRAINT app_pages_page_valid CHECK (page IN ('faq', 'privacy', 'terms')),
    -- CASE: jsonb_array_length fails on anything but an array.
    CONSTRAINT app_pages_sections_valid CHECK (
        CASE WHEN jsonb_typeof(sections) = 'array' THEN jsonb_array_length(sections) <= 50 ELSE false END),
    CONSTRAINT app_pages_sections_size CHECK (octet_length(sections::text) <= 600000),
    CONSTRAINT app_pages_generation_positive CHECK (generation >= 1),
    CONSTRAINT app_pages_saved_has_time CHECK (generation = 1 OR updated_at IS NOT NULL)
);

COMMENT ON TABLE app_pages IS
    'The FAQ, privacy policy and terms of service the apps and the public website show (ADR-0053). One seeded row per page, never deleted.';
COMMENT ON COLUMN app_pages.page IS 'faq, privacy or terms.';
COMMENT ON COLUMN app_pages.sections IS 'Array of {"title": {"en", "bn"}, "text": {"en", "bn"}} in display order; empty: the page is not written and not served.';
COMMENT ON COLUMN app_pages.generation IS 'Grows by one with every change an administrator saves; 1 for the seeded row. The apps compare it with their stored copy.';
COMMENT ON COLUMN app_pages.updated_at IS 'When an administrator last changed the page; NULL until then.';
COMMENT ON COLUMN app_pages.updated_by IS 'Who changed the page last; NULL until then and once that account is deleted.';

INSERT INTO app_pages (page) VALUES ('faq'), ('privacy'), ('terms');

-- Least privilege: the default privileges (00020) grant DELETE and INSERT
-- too, which the application never needs for this table.
REVOKE INSERT, DELETE ON app_pages FROM routevpn_app;

-- +goose Down

DROP TABLE app_pages;
