-- Migration 00078: changing the plan of a current subscription
--
-- ADR-0056. A customer moves to a dearer plan at once and pays the
-- difference for the days left; to a cheaper one when the term ends,
-- through automatic renewal (00077).
--
-- * subscription_history accepts plan_changed. The subscription keeps its
--   row; its snapshot is replaced by the new plan's.
-- * subscriptions.terms_from, terms_base and terms_first_bytes: a plan
--   change starts a new traffic term. Full terms of the new plan end with
--   the subscription; they are numbered terms_base, terms_base + 1, ... from
--   terms_from. The days before terms_from are term terms_base - 1, with
--   terms_first_bytes of data (NULL: unlimited): what was left, and the
--   difference between the plans for those days. NULL and 0 (every
--   subscription until its first change): from starts_at, as before.
-- * wallet_auto_renewals.next_*: the plan the next renewal buys instead of
--   the current one, with the price and the term the customer agreed to.
--   All NULL: none. The agreement to the current plan stays beside it, so
--   that taking the change back restores what was there. The trigger is
--   for the previous release, which does not know these columns: when it
--   turns automatic renewal off, the change goes too.
--
-- Expand only: the previous release runs against this schema. It renews the
-- current plan or nothing, never the next one, and counts the traffic terms
-- of a changed subscription from its start. It neither shows nor takes back
-- a change that waits beside an automatic renewal that is off. See docs/modules/wallet.md.

-- +goose Up

ALTER TABLE subscription_history
    DROP CONSTRAINT subscription_history_event_valid,
    ADD CONSTRAINT subscription_history_event_valid CHECK (event IN (
        'activated', 'extended', 'suspended', 'reactivated',
        'cancellation_scheduled', 'cancellation_withdrawn', 'cancelled', 'expired',
        'plan_changed'
    )) NOT VALID;

ALTER TABLE subscriptions
    ADD COLUMN terms_from timestamptz,
    ADD COLUMN terms_base integer NOT NULL DEFAULT 0,
    ADD COLUMN terms_first_bytes bigint;
ALTER TABLE subscriptions
    ADD CONSTRAINT subscriptions_terms_consistency CHECK (
        terms_base >= 0 AND (terms_from IS NULL) = (terms_base = 0)
        AND (terms_first_bytes IS NULL OR (terms_base > 0 AND terms_first_bytes > 0))
    ) NOT VALID;

COMMENT ON COLUMN subscriptions.terms_from IS 'Since a plan change: full traffic terms count from here, and end with the subscription. NULL: from starts_at (ADR-0056).';
COMMENT ON COLUMN subscriptions.terms_base IS 'The number of the traffic term that started at terms_from; 0 without a plan change.';
COMMENT ON COLUMN subscriptions.terms_first_bytes IS 'The data of the term before terms_from, number terms_base - 1; NULL: unlimited.';

ALTER TABLE wallet_auto_renewals
    ADD COLUMN next_plan_id uuid,
    ADD COLUMN next_minor   bigint,
    ADD COLUMN next_days    integer;
ALTER TABLE wallet_auto_renewals
    ADD CONSTRAINT wallet_auto_renewals_next_plan_fk FOREIGN KEY (next_plan_id) REFERENCES plans (id) ON DELETE RESTRICT,
    ADD CONSTRAINT wallet_auto_renewals_next_consistency CHECK (
        (next_plan_id IS NULL AND next_minor IS NULL AND next_days IS NULL)
        OR (next_plan_id IS NOT NULL
            AND next_minor IS NOT NULL AND next_minor BETWEEN 1 AND 1000000000000
            AND next_days IS NOT NULL AND next_days >= 1)
    );

CREATE INDEX wallet_auto_renewals_next_plan_idx ON wallet_auto_renewals (next_plan_id) WHERE next_plan_id IS NOT NULL;

COMMENT ON COLUMN wallet_auto_renewals.next_plan_id IS 'The plan the next renewal changes to; it renews although enabled is false. NULL: the current plan (ADR-0056).';
COMMENT ON COLUMN wallet_auto_renewals.next_minor IS 'The highest price of one term of next_plan_id the customer agreed to.';
COMMENT ON COLUMN wallet_auto_renewals.next_days IS 'The length of the term of next_plan_id they agreed to.';

GRANT UPDATE (next_plan_id, next_minor, next_days) ON wallet_auto_renewals TO routevpn_app;

-- +goose StatementBegin
CREATE FUNCTION wallet_auto_renewals_off_drops_next() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.next_plan_id := NULL;
    NEW.next_minor := NULL;
    NEW.next_days := NULL;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER wallet_auto_renewals_off_drops_next BEFORE UPDATE ON wallet_auto_renewals
    FOR EACH ROW WHEN (OLD.enabled AND NOT NEW.enabled AND NEW.subscription_id = OLD.subscription_id
                       AND NEW.next_plan_id = OLD.next_plan_id)
    EXECUTE FUNCTION wallet_auto_renewals_off_drops_next();

-- +goose Down

DROP TRIGGER wallet_auto_renewals_off_drops_next ON wallet_auto_renewals;
DROP FUNCTION wallet_auto_renewals_off_drops_next();

ALTER TABLE wallet_auto_renewals
    DROP COLUMN next_plan_id,
    DROP COLUMN next_minor,
    DROP COLUMN next_days;

ALTER TABLE subscriptions
    DROP COLUMN terms_from,
    DROP COLUMN terms_base,
    DROP COLUMN terms_first_bytes;

-- The history is append-only (trigger), so plan_changed rows stay: the
-- narrower check is NOT VALID and holds for new rows only.
ALTER TABLE subscription_history
    DROP CONSTRAINT subscription_history_event_valid,
    ADD CONSTRAINT subscription_history_event_valid CHECK (event IN (
        'activated', 'extended', 'suspended', 'reactivated',
        'cancellation_scheduled', 'cancellation_withdrawn', 'cancelled', 'expired'
    )) NOT VALID;
