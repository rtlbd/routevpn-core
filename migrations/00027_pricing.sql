-- Migration 00027: reseller default prices and per-customer prices
--
-- Prices follow one rule: an account's override if it has one, else the
-- plan's default for its role (docs/modules/pricing.md).
--   customer  plan_prices (00007), overridden by customer_plan_prices (new);
--   reseller  plan_reseller_prices (new), overridden by reseller_plans
--             (00016, which before this offered plans to one reseller only).
-- A plan with a reseller price in a reseller's currency is offered to every
-- reseller; reseller_plans still offers a plan to one reseller at its own
-- price.

-- +goose Up

CREATE TABLE plan_reseller_prices (
    plan_id         uuid   NOT NULL REFERENCES plans (id) ON DELETE CASCADE,
    currency        text   NOT NULL,
    wholesale_minor bigint NOT NULL,
    -- Suggested retail price, for the reseller's margin reporting.
    retail_minor    bigint,
    PRIMARY KEY (plan_id, currency),

    CONSTRAINT plan_reseller_prices_currency_format CHECK (currency ~ '^[A-Z]{3}$'),
    CONSTRAINT plan_reseller_prices_wholesale_range CHECK (wholesale_minor BETWEEN 0 AND 1000000000000),
    CONSTRAINT plan_reseller_prices_retail_range CHECK (retail_minor IS NULL OR retail_minor BETWEEN wholesale_minor AND 1000000000000)
);

CREATE TABLE customer_plan_prices (
    user_id      uuid        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    plan_id      uuid        NOT NULL REFERENCES plans (id) ON DELETE CASCADE,
    currency     text        NOT NULL,
    amount_minor bigint      NOT NULL,
    updated_at   timestamptz NOT NULL DEFAULT now(),
    updated_by   uuid        REFERENCES users (id) ON DELETE SET NULL,
    PRIMARY KEY (user_id, plan_id, currency),

    CONSTRAINT customer_plan_prices_currency_format CHECK (currency ~ '^[A-Z]{3}$'),
    CONSTRAINT customer_plan_prices_amount_range CHECK (amount_minor BETWEEN 0 AND 1000000000000)
);

CREATE INDEX customer_plan_prices_plan_idx ON customer_plan_prices (plan_id);
CREATE INDEX customer_plan_prices_updated_by_idx ON customer_plan_prices (updated_by);

-- +goose Down

DROP TABLE customer_plan_prices;
DROP TABLE plan_reseller_prices;
