-- Migration 00001: foundation
--
-- Shared database objects used by later migrations. See
-- docs/database/schema-reference.md#00001_foundation.

-- +goose Up

-- set_updated_at keeps updated_at columns accurate regardless of which code
-- path performs the UPDATE. Attach it with:
--   CREATE TRIGGER <table>_set_updated_at BEFORE UPDATE ON <table>
--     FOR EACH ROW EXECUTE FUNCTION set_updated_at();
-- +goose StatementBegin
CREATE FUNCTION set_updated_at() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    NEW.updated_at := now();
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

COMMENT ON FUNCTION set_updated_at() IS 'Trigger function: sets NEW.updated_at to now() on UPDATE.';

-- +goose Down
DROP FUNCTION IF EXISTS set_updated_at();
