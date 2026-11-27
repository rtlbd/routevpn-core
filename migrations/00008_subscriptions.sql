-- Migration 00008: subscriptions and their history
--
-- A subscription is an entitlement to VPN service for a period. Its status is
-- only ever derived from server-side records (never from client input). The
-- plan's limits are copied at activation. At most one current (active or
-- suspended) subscription exists per user. Every state change appends a row
-- to subscription_history (append-only) in the same transaction.
-- See docs/modules/subscriptions.md.

-- +goose Up

CREATE TABLE subscriptions (
    id                    uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id               uuid        NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    plan_id               uuid        NOT NULL REFERENCES plans (id) ON DELETE RESTRICT,
    status                text        NOT NULL,
    source                text        NOT NULL,
    -- Snapshot of the plan at activation.
    plan_code             text        NOT NULL,
    plan_name             text        NOT NULL,
    duration_days         integer     NOT NULL,
    device_limit          integer     NOT NULL,
    bandwidth_limit_bytes bigint,
    tier                  text        NOT NULL,
    allowed_regions       text[]      NOT NULL,
    starts_at             timestamptz NOT NULL,
    ends_at               timestamptz NOT NULL,
    cancel_at_period_end  boolean     NOT NULL DEFAULT false,
    suspended_at          timestamptz,
    suspend_reason        text,
    ended_at              timestamptz,
    end_reason            text,
    granted_by            uuid        REFERENCES users (id) ON DELETE SET NULL,
    created_at            timestamptz NOT NULL DEFAULT now(),
    updated_at            timestamptz NOT NULL DEFAULT now(),

    CONSTRAINT subscriptions_status_valid CHECK (status IN ('active', 'suspended', 'expired', 'cancelled')),
    -- Payments and vouchers (Phase 6) add their sources with their migrations.
    CONSTRAINT subscriptions_source_valid CHECK (source IN ('admin')),
    CONSTRAINT subscriptions_period_valid CHECK (ends_at > starts_at),
    CONSTRAINT subscriptions_device_limit_range CHECK (device_limit BETWEEN 1 AND 100),
    CONSTRAINT subscriptions_duration_range CHECK (duration_days BETWEEN 1 AND 3660),
    CONSTRAINT subscriptions_bandwidth_positive CHECK (bandwidth_limit_bytes IS NULL OR bandwidth_limit_bytes > 0),
    CONSTRAINT subscriptions_regions_valid CHECK (plan_regions_valid(allowed_regions)),
    CONSTRAINT subscriptions_suspended_consistency CHECK (
        (status = 'suspended') = (suspended_at IS NOT NULL)
        AND (suspended_at IS NULL) = (suspend_reason IS NULL)
    ),
    CONSTRAINT subscriptions_ended_consistency CHECK (
        (status IN ('expired', 'cancelled')) = (ended_at IS NOT NULL)
        AND (ended_at IS NULL) = (end_reason IS NULL)
    ),
    CONSTRAINT subscriptions_end_reason_valid CHECK (
        end_reason IS NULL OR end_reason IN ('expired', 'cancelled', 'cancelled_at_period_end', 'account_deleted')
    ),
    -- expired ends only by expiry; every other end reason means cancelled.
    CONSTRAINT subscriptions_end_reason_matches_status CHECK (
        (status <> 'expired' OR end_reason = 'expired')
        AND (status <> 'cancelled' OR end_reason IN ('cancelled', 'cancelled_at_period_end', 'account_deleted'))
    ),
    -- The snapshot obeys the same rules as the plan it was copied from.
    CONSTRAINT subscriptions_plan_code_format CHECK (plan_code ~ '^[a-z0-9][a-z0-9-]{1,49}$'),
    CONSTRAINT subscriptions_plan_name_length CHECK (length(plan_name) BETWEEN 1 AND 100),
    CONSTRAINT subscriptions_tier_format CHECK (tier ~ '^[a-z][a-z0-9_-]{0,31}$'),
    CONSTRAINT subscriptions_suspend_reason_length CHECK (suspend_reason IS NULL OR length(suspend_reason) BETWEEN 1 AND 500)
);

-- At most one current subscription per user.
CREATE UNIQUE INDEX subscriptions_one_current_per_user_uq ON subscriptions (user_id) WHERE status IN ('active', 'suspended');
CREATE INDEX subscriptions_user_idx ON subscriptions (user_id, created_at DESC, id DESC);
CREATE INDEX subscriptions_list_idx ON subscriptions (created_at DESC, id DESC);
CREATE INDEX subscriptions_due_idx ON subscriptions (ends_at) WHERE status IN ('active', 'suspended');
CREATE INDEX subscriptions_plan_idx ON subscriptions (plan_id);
CREATE INDEX subscriptions_granted_by_idx ON subscriptions (granted_by) WHERE granted_by IS NOT NULL;

CREATE TRIGGER subscriptions_set_updated_at
    BEFORE UPDATE ON subscriptions
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE subscription_history (
    id              bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    subscription_id uuid        NOT NULL REFERENCES subscriptions (id) ON DELETE RESTRICT,
    event           text        NOT NULL,
    from_status     text,
    to_status       text        NOT NULL,
    ends_at_before  timestamptz,
    ends_at_after   timestamptz NOT NULL,
    actor_type      text        NOT NULL,
    -- No foreign key, as in audit_logs: history records who acted and must
    -- not depend on the actor's account row.
    actor_id        uuid,
    reason          text,
    occurred_at     timestamptz NOT NULL DEFAULT now(),

    CONSTRAINT subscription_history_event_valid CHECK (event IN (
        'activated', 'extended', 'suspended', 'reactivated',
        'cancellation_scheduled', 'cancellation_withdrawn', 'cancelled', 'expired'
    )),
    CONSTRAINT subscription_history_status_valid CHECK (
        to_status IN ('active', 'suspended', 'expired', 'cancelled')
        AND (from_status IS NULL OR from_status IN ('active', 'suspended', 'expired', 'cancelled'))
    ),
    CONSTRAINT subscription_history_actor_valid CHECK (
        actor_type IN ('user', 'system') AND (actor_type = 'user') = (actor_id IS NOT NULL)
    ),
    CONSTRAINT subscription_history_reason_length CHECK (reason IS NULL OR length(reason) BETWEEN 1 AND 500)
);

CREATE INDEX subscription_history_subscription_idx ON subscription_history (subscription_id, id);

-- +goose StatementBegin
CREATE FUNCTION subscription_history_reject_change() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'subscription_history is append-only: % is not allowed', TG_OP
        USING ERRCODE = 'insufficient_privilege';
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER subscription_history_no_update_delete
    BEFORE UPDATE OR DELETE ON subscription_history
    FOR EACH ROW EXECUTE FUNCTION subscription_history_reject_change();

CREATE TRIGGER subscription_history_no_truncate
    BEFORE TRUNCATE ON subscription_history
    FOR EACH STATEMENT EXECUTE FUNCTION subscription_history_reject_change();

-- +goose Down
DROP TABLE IF EXISTS subscription_history;
DROP FUNCTION IF EXISTS subscription_history_reject_change();
DROP TABLE IF EXISTS subscriptions;
