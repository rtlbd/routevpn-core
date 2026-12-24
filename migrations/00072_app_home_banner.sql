-- Migration 00072: the banner on the apps' main (VPN) screen
--
-- ADR-0051. The Android app's main screen can show a banner below the
-- plan (an offer, news). It is separate from the login screen's (00071):
-- customers see this one, new visitors that one. Administrators set it
-- with PUT /api/v1/admin/app-info; GET /api/v1/app/config serves it.
--
-- * app_info: the columns and CHECKs of the login screen's banner again,
--   as home_banner_*: there is a banner when home_banner_style is set;
--   every column starts NULL (none is shown). The CHECKs repeat the
--   essentials of internal/appinfo.
--
-- Expand only: the previous release neither reads nor writes the new
-- columns, so a save by it leaves them as they are. The table has one row,
-- so the CHECKs are validated at once. See docs/modules/app-info.md.

-- +goose Up

ALTER TABLE app_info
    ADD COLUMN home_banner_style     text,
    ADD COLUMN home_banner_icon      text,
    ADD COLUMN home_banner_country   text,
    ADD COLUMN home_banner_title_en  text,
    ADD COLUMN home_banner_title_bn  text,
    ADD COLUMN home_banner_text_en   text,
    ADD COLUMN home_banner_text_bn   text,
    ADD COLUMN home_banner_url       text,
    ADD COLUMN home_banner_ends_at   timestamptz,

    ADD CONSTRAINT app_info_home_banner_style_valid CHECK (home_banner_style IS NULL OR home_banner_style IN ('offer', 'news')),
    ADD CONSTRAINT app_info_home_banner_icon_valid CHECK (home_banner_icon IS NULL OR home_banner_icon IN ('tag', 'moon', 'flag')),
    ADD CONSTRAINT app_info_home_banner_country_valid CHECK (home_banner_country IS NULL OR home_banner_country ~ '^[A-Z]{2}$'),
    ADD CONSTRAINT app_info_home_banner_flag_country CHECK (
        (home_banner_icon IS NOT DISTINCT FROM 'flag') = (home_banner_country IS NOT NULL)),
    ADD CONSTRAINT app_info_home_banner_title_en_valid CHECK (
        home_banner_title_en IS NULL OR (char_length(home_banner_title_en) BETWEEN 1 AND 30 AND home_banner_title_en !~ '[\x01-\x1f\x7f-\x9f\u2028\u2029]')),
    ADD CONSTRAINT app_info_home_banner_title_bn_valid CHECK (
        home_banner_title_bn IS NULL OR (char_length(home_banner_title_bn) BETWEEN 1 AND 30 AND home_banner_title_bn !~ '[\x01-\x1f\x7f-\x9f\u2028\u2029]')),
    ADD CONSTRAINT app_info_home_banner_text_en_valid CHECK (
        home_banner_text_en IS NULL OR (char_length(home_banner_text_en) BETWEEN 1 AND 60 AND home_banner_text_en !~ '[\x01-\x1f\x7f-\x9f\u2028\u2029]')),
    ADD CONSTRAINT app_info_home_banner_text_bn_valid CHECK (
        home_banner_text_bn IS NULL OR (char_length(home_banner_text_bn) BETWEEN 1 AND 60 AND home_banner_text_bn !~ '[\x01-\x1f\x7f-\x9f\u2028\u2029]')),
    ADD CONSTRAINT app_info_home_banner_url_valid CHECK (
        home_banner_url IS NULL OR (home_banner_url ~ '^https://[!-~]+$' AND octet_length(home_banner_url) <= 2048)),
    ADD CONSTRAINT app_info_home_banner_complete CHECK (
        CASE WHEN home_banner_style IS NULL
            THEN num_nonnulls(home_banner_icon, home_banner_country, home_banner_title_en, home_banner_title_bn,
                              home_banner_text_en, home_banner_text_bn, home_banner_url, home_banner_ends_at) = 0
            ELSE num_nonnulls(home_banner_title_en, home_banner_title_bn) > 0
        END);

COMMENT ON COLUMN app_info.home_banner_style IS 'Colour of the banner on the main (VPN) screen: offer (green) or news (blue). NULL: there is no banner.';
COMMENT ON COLUMN app_info.home_banner_icon IS 'Picture on the main screen''s banner: tag, moon, flag (of home_banner_country), or NULL for none.';
COMMENT ON COLUMN app_info.home_banner_country IS 'ISO 3166-1 alpha-2 country of the flag; set exactly when home_banner_icon is flag.';
COMMENT ON COLUMN app_info.home_banner_title_en IS 'Title of the main screen''s banner in English, at most 30 characters, or NULL. A banner has a title in at least one language.';
COMMENT ON COLUMN app_info.home_banner_title_bn IS 'Title of the main screen''s banner in Bengali, or NULL.';
COMMENT ON COLUMN app_info.home_banner_text_en IS 'Line under the title in English, at most 60 characters, or NULL.';
COMMENT ON COLUMN app_info.home_banner_text_bn IS 'Line under the title in Bengali, or NULL.';
COMMENT ON COLUMN app_info.home_banner_url IS 'What a tap on the main screen''s banner opens: an https:// URL, or NULL for nothing.';
COMMENT ON COLUMN app_info.home_banner_ends_at IS 'From when the main screen''s banner is no longer shown, or NULL for no end.';

-- +goose Down

ALTER TABLE app_info
    DROP COLUMN home_banner_style,
    DROP COLUMN home_banner_icon,
    DROP COLUMN home_banner_country,
    DROP COLUMN home_banner_title_en,
    DROP COLUMN home_banner_title_bn,
    DROP COLUMN home_banner_text_en,
    DROP COLUMN home_banner_text_bn,
    DROP COLUMN home_banner_url,
    DROP COLUMN home_banner_ends_at;
