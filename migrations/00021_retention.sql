-- Data retention (ADR-0023): indexes for the periodic prune, and a guarded
-- path for removing old usage-ledger rows.
--
-- The usage ledger is append-only. Its daily and per-term totals
-- (usage_daily, usage_terms) are kept forever; the per-sample detail is
-- pruned after a configurable window of at least 90 days. Only
-- prune_usage_ledger() may delete, and only rows older than 90 days: the
-- application role has no DELETE privilege on the table (migration 00020),
-- and the trigger rejects every other change, also by the owner.

-- +goose Up

CREATE INDEX usage_ledger_recorded_idx ON usage_ledger (recorded_at);
CREATE INDEX notifications_created_idx ON notifications (created_at) WHERE status <> 'pending';
CREATE INDEX payment_events_processed_idx ON payment_events (processed_at) WHERE processed_at IS NOT NULL;
CREATE INDEX vpn_sessions_ended_idx ON vpn_sessions (ended_at) WHERE ended_at IS NOT NULL;
CREATE INDEX vpn_peer_events_created_idx ON vpn_peer_events (created_at);

-- +goose StatementBegin
CREATE FUNCTION usage_ledger_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE'
       AND current_setting('routevpn.usage_ledger_prune', true) = 'on'
       AND OLD.recorded_at < now() - interval '90 days' THEN
        RETURN OLD;
    END IF;
    RAISE EXCEPTION '% is append-only: % is not allowed', TG_TABLE_NAME, TG_OP
        USING ERRCODE = 'insufficient_privilege';
END;
$$;
-- +goose StatementEnd

DROP TRIGGER usage_ledger_no_update_delete ON usage_ledger;
CREATE TRIGGER usage_ledger_no_update_delete
    BEFORE UPDATE OR DELETE ON usage_ledger
    FOR EACH ROW EXECUTE FUNCTION usage_ledger_guard();

-- Deletes at most max_rows ledger rows recorded before cutoff, oldest first,
-- and returns how many. Runs with the owner's rights; the cutoff must be at
-- least 90 days in the past.
--
-- SECURITY DEFINER hygiene: the table is schema-qualified and pg_temp is
-- listed last in search_path. Otherwise PostgreSQL searches the caller's
-- temporary schema first, and a caller's temporary "usage_ledger" with a
-- trigger would run the caller's code with the owner's rights.
-- +goose StatementBegin
CREATE FUNCTION prune_usage_ledger(cutoff timestamptz, max_rows integer) RETURNS bigint
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, public, pg_temp AS $$
DECLARE
    n bigint;
BEGIN
    IF cutoff IS NULL OR cutoff > now() - interval '90 days' THEN
        RAISE EXCEPTION 'usage ledger rows are kept for at least 90 days (cutoff %)', cutoff
            USING ERRCODE = 'invalid_parameter_value';
    END IF;
    IF max_rows IS NULL OR max_rows < 1 OR max_rows > 100000 THEN
        RAISE EXCEPTION 'max_rows must be 1-100000' USING ERRCODE = 'invalid_parameter_value';
    END IF;
    PERFORM set_config('routevpn.usage_ledger_prune', 'on', true);
    DELETE FROM public.usage_ledger WHERE id IN (
        SELECT id FROM public.usage_ledger WHERE recorded_at < cutoff ORDER BY recorded_at, id LIMIT max_rows);
    GET DIAGNOSTICS n = ROW_COUNT;
    PERFORM set_config('routevpn.usage_ledger_prune', 'off', true);
    RETURN n;
END;
$$;
-- +goose StatementEnd

REVOKE ALL ON FUNCTION prune_usage_ledger(timestamptz, integer) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION prune_usage_ledger(timestamptz, integer) TO routevpn_app;

-- +goose Down

DROP FUNCTION prune_usage_ledger(timestamptz, integer);
DROP TRIGGER usage_ledger_no_update_delete ON usage_ledger;
CREATE TRIGGER usage_ledger_no_update_delete
    BEFORE UPDATE OR DELETE ON usage_ledger
    FOR EACH ROW EXECUTE FUNCTION ledger_reject_change();
DROP FUNCTION usage_ledger_guard();
DROP INDEX vpn_peer_events_created_idx;
DROP INDEX vpn_sessions_ended_idx;
DROP INDEX payment_events_processed_idx;
DROP INDEX notifications_created_idx;
DROP INDEX usage_ledger_recorded_idx;
