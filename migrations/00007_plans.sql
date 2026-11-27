-- Migration 00007: plans
--
-- A plan defines what a subscription grants. Plans are never deleted once
-- referenced (subscriptions reference them with ON DELETE RESTRICT); they are
-- archived instead. Subscriptions snapshot the plan's limits at activation, so
-- editing a plan never changes existing contracts. Money is integer minor
-- units with an ISO 4217 code. See docs/modules/plans.md.

-- +goose Up

-- +goose StatementBegin
CREATE FUNCTION plan_regions_valid(regions text[]) RETURNS boolean
LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE AS $$
    -- At most 50 distinct, non-NULL region codes.
    SELECT cardinality(regions) <= 50
       AND array_position(regions, NULL) IS NULL
       AND count(DISTINCT r) = cardinality(regions)
       AND COALESCE(bool_and(r ~ '^[a-z]{2}(-[a-z0-9]{1,16})?$'), true)
    FROM unnest(regions) AS r
$$;
-- +goose StatementEnd

CREATE TABLE plans (
    id                    uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    code                  text        NOT NULL,
    name                  text        NOT NULL,
    description           text        NOT NULL DEFAULT '',
    status                text        NOT NULL DEFAULT 'active',
    public                boolean     NOT NULL DEFAULT true,
    duration_days         integer     NOT NULL,
    device_limit          integer     NOT NULL,
    -- NULL means unlimited; the limit applies per subscription term.
    bandwidth_limit_bytes bigint,
    tier                  text        NOT NULL DEFAULT 'standard',
    -- Empty means every region.
    allowed_regions       text[]      NOT NULL DEFAULT '{}',
    sort_order            integer     NOT NULL DEFAULT 0,
    archived_at           timestamptz,
    created_at            timestamptz NOT NULL DEFAULT now(),
    updated_at            timestamptz NOT NULL DEFAULT now(),

    CONSTRAINT plans_code_format CHECK (code ~ '^[a-z0-9][a-z0-9-]{1,49}$'),
    CONSTRAINT plans_name_length CHECK (length(name) BETWEEN 1 AND 100),
    CONSTRAINT plans_description_length CHECK (length(description) <= 1000),
    CONSTRAINT plans_status_valid CHECK (status IN ('active', 'archived')),
    CONSTRAINT plans_archived_consistency CHECK ((status = 'archived') = (archived_at IS NOT NULL)),
    CONSTRAINT plans_duration_range CHECK (duration_days BETWEEN 1 AND 3660),
    CONSTRAINT plans_device_limit_range CHECK (device_limit BETWEEN 1 AND 100),
    CONSTRAINT plans_bandwidth_positive CHECK (bandwidth_limit_bytes IS NULL OR bandwidth_limit_bytes > 0),
    CONSTRAINT plans_tier_format CHECK (tier ~ '^[a-z][a-z0-9_-]{0,31}$'),
    CONSTRAINT plans_regions_valid CHECK (plan_regions_valid(allowed_regions)),
    CONSTRAINT plans_sort_order_range CHECK (sort_order BETWEEN -1000 AND 1000)
);

CREATE UNIQUE INDEX plans_code_uq ON plans (code);
CREATE INDEX plans_catalogue_idx ON plans (sort_order, name, id) WHERE status = 'active' AND public;

CREATE TRIGGER plans_set_updated_at
    BEFORE UPDATE ON plans
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE plan_prices (
    plan_id      uuid   NOT NULL REFERENCES plans (id) ON DELETE CASCADE,
    currency     text   NOT NULL,
    amount_minor bigint NOT NULL,
    PRIMARY KEY (plan_id, currency),

    CONSTRAINT plan_prices_currency_format CHECK (currency ~ '^[A-Z]{3}$'),
    CONSTRAINT plan_prices_amount_range CHECK (amount_minor BETWEEN 0 AND 1000000000000)
);

-- +goose Down
DROP TABLE IF EXISTS plan_prices;
DROP TABLE IF EXISTS plans;
DROP FUNCTION IF EXISTS plan_regions_valid(text[]);
