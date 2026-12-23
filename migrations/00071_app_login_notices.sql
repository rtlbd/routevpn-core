-- Migration 00071: the notice and the banner on the apps' login screen
--
-- ADR-0050. The Android app's login screen can show a one-line notice at
-- the top (maintenance, an outage) and a banner above the version (an
-- offer, news). Administrators set both with PUT /api/v1/admin/app-info;
-- GET /api/v1/app/config serves them.
--
-- * app_info: a notice exists when notice_en or notice_bn is set, a banner
--   when banner_style is set; every column starts NULL (neither is shown).
--   The CHECKs repeat the essentials of internal/appinfo: links are
--   https:// URLs of printable ASCII, texts are one line without control
--   characters, a value never exists without its notice or banner.
--
-- Expand only: the previous release neither reads nor writes the new
-- columns, so a save by it leaves them as they are. The table has one row,
-- so the CHECKs are validated at once. See docs/modules/app-info.md.

-- +goose Up

ALTER TABLE app_info
    ADD COLUMN notice_en        text,
    ADD COLUMN notice_bn        text,
    ADD COLUMN notice_url       text,
    ADD COLUMN notice_ends_at   timestamptz,
    ADD COLUMN banner_style     text,
    ADD COLUMN banner_icon      text,
    ADD COLUMN banner_country   text,
    ADD COLUMN banner_title_en  text,
    ADD COLUMN banner_title_bn  text,
    ADD COLUMN banner_text_en   text,
    ADD COLUMN banner_text_bn   text,
    ADD COLUMN banner_url       text,
    ADD COLUMN banner_ends_at   timestamptz,

    ADD CONSTRAINT app_info_notice_en_valid CHECK (
        notice_en IS NULL OR (char_length(notice_en) BETWEEN 1 AND 60 AND notice_en !~ '[\x01-\x1f\x7f-\x9f\u2028\u2029]')),
    ADD CONSTRAINT app_info_notice_bn_valid CHECK (
        notice_bn IS NULL OR (char_length(notice_bn) BETWEEN 1 AND 60 AND notice_bn !~ '[\x01-\x1f\x7f-\x9f\u2028\u2029]')),
    ADD CONSTRAINT app_info_notice_url_valid CHECK (
        notice_url IS NULL OR (notice_url ~ '^https://[!-~]+$' AND octet_length(notice_url) <= 2048)),
    ADD CONSTRAINT app_info_notice_complete CHECK (
        num_nonnulls(notice_en, notice_bn) > 0 OR num_nonnulls(notice_url, notice_ends_at) = 0),
    ADD CONSTRAINT app_info_banner_style_valid CHECK (banner_style IS NULL OR banner_style IN ('offer', 'news')),
    ADD CONSTRAINT app_info_banner_icon_valid CHECK (banner_icon IS NULL OR banner_icon IN ('tag', 'moon', 'flag')),
    ADD CONSTRAINT app_info_banner_country_valid CHECK (banner_country IS NULL OR banner_country ~ '^[A-Z]{2}$'),
    ADD CONSTRAINT app_info_banner_flag_country CHECK ((banner_icon IS NOT DISTINCT FROM 'flag') = (banner_country IS NOT NULL)),
    ADD CONSTRAINT app_info_banner_title_en_valid CHECK (
        banner_title_en IS NULL OR (char_length(banner_title_en) BETWEEN 1 AND 30 AND banner_title_en !~ '[\x01-\x1f\x7f-\x9f\u2028\u2029]')),
    ADD CONSTRAINT app_info_banner_title_bn_valid CHECK (
        banner_title_bn IS NULL OR (char_length(banner_title_bn) BETWEEN 1 AND 30 AND banner_title_bn !~ '[\x01-\x1f\x7f-\x9f\u2028\u2029]')),
    ADD CONSTRAINT app_info_banner_text_en_valid CHECK (
        banner_text_en IS NULL OR (char_length(banner_text_en) BETWEEN 1 AND 60 AND banner_text_en !~ '[\x01-\x1f\x7f-\x9f\u2028\u2029]')),
    ADD CONSTRAINT app_info_banner_text_bn_valid CHECK (
        banner_text_bn IS NULL OR (char_length(banner_text_bn) BETWEEN 1 AND 60 AND banner_text_bn !~ '[\x01-\x1f\x7f-\x9f\u2028\u2029]')),
    ADD CONSTRAINT app_info_banner_url_valid CHECK (
        banner_url IS NULL OR (banner_url ~ '^https://[!-~]+$' AND octet_length(banner_url) <= 2048)),
    ADD CONSTRAINT app_info_banner_complete CHECK (
        CASE WHEN banner_style IS NULL
            THEN num_nonnulls(banner_icon, banner_country, banner_title_en, banner_title_bn,
                              banner_text_en, banner_text_bn, banner_url, banner_ends_at) = 0
            ELSE num_nonnulls(banner_title_en, banner_title_bn) > 0
        END);

COMMENT ON COLUMN app_info.notice_en IS 'Notice at the top of the login screen, in English: one line of at most 60 characters, or NULL. There is a notice when notice_en or notice_bn is set.';
COMMENT ON COLUMN app_info.notice_bn IS 'The same notice in Bengali, or NULL.';
COMMENT ON COLUMN app_info.notice_url IS 'What a tap on the notice opens: an https:// URL, or NULL for nothing.';
COMMENT ON COLUMN app_info.notice_ends_at IS 'From when the notice is no longer shown, or NULL for no end.';
COMMENT ON COLUMN app_info.banner_style IS 'Colour of the banner on the login screen: offer (green) or news (blue). NULL: there is no banner.';
COMMENT ON COLUMN app_info.banner_icon IS 'Picture on the banner: tag, moon, flag (of banner_country), or NULL for none.';
COMMENT ON COLUMN app_info.banner_country IS 'ISO 3166-1 alpha-2 country of the flag; set exactly when banner_icon is flag.';
COMMENT ON COLUMN app_info.banner_title_en IS 'Title of the banner in English, at most 30 characters, or NULL. A banner has a title in at least one language.';
COMMENT ON COLUMN app_info.banner_title_bn IS 'Title of the banner in Bengali, or NULL.';
COMMENT ON COLUMN app_info.banner_text_en IS 'Line under the title in English, at most 60 characters, or NULL.';
COMMENT ON COLUMN app_info.banner_text_bn IS 'Line under the title in Bengali, or NULL.';
COMMENT ON COLUMN app_info.banner_url IS 'What a tap on the banner opens: an https:// URL, or NULL for nothing.';
COMMENT ON COLUMN app_info.banner_ends_at IS 'From when the banner is no longer shown, or NULL for no end.';

-- +goose Down

ALTER TABLE app_info
    DROP COLUMN notice_en,
    DROP COLUMN notice_bn,
    DROP COLUMN notice_url,
    DROP COLUMN notice_ends_at,
    DROP COLUMN banner_style,
    DROP COLUMN banner_icon,
    DROP COLUMN banner_country,
    DROP COLUMN banner_title_en,
    DROP COLUMN banner_title_bn,
    DROP COLUMN banner_text_en,
    DROP COLUMN banner_text_bn,
    DROP COLUMN banner_url,
    DROP COLUMN banner_ends_at;
