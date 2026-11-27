-- Migration 00016: resellers (prepaid wallets) and vouchers
--
-- A reseller is a user with a reseller record. It buys plan terms for its
-- own customers, and voucher batches, at a wholesale price per plan; each
-- purchase debits the prepaid wallet, which never goes negative. Every
-- balance change is a row in reseller_transactions (append-only) carrying
-- the balance after it, so the balance is always reconcilable.
--
-- A voucher is a single-use prepaid code for one plan term. Only a SHA-256
-- hash of the code is stored; the plaintext is shown once, at generation.
-- See docs/modules/reseller.md and docs/modules/vouchers.md.

-- +goose Up

CREATE TABLE resellers (
    id             uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id        uuid        NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    name           text        NOT NULL,
    status         text        NOT NULL DEFAULT 'active',
    -- The wallet's currency; wholesale prices are in this currency.
    currency       text        NOT NULL,
    balance_minor  bigint      NOT NULL DEFAULT 0,
    suspended_at   timestamptz,
    suspend_reason text,
    created_by     uuid        REFERENCES users (id) ON DELETE SET NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),

    CONSTRAINT resellers_name_length CHECK (length(name) BETWEEN 1 AND 100),
    CONSTRAINT resellers_status_valid CHECK (status IN ('active', 'suspended')),
    CONSTRAINT resellers_currency_format CHECK (currency ~ '^[A-Z]{3}$'),
    -- Prepaid: the wallet never goes negative.
    CONSTRAINT resellers_balance_range CHECK (balance_minor BETWEEN 0 AND 1000000000000000),
    CONSTRAINT resellers_suspended_consistency CHECK (
        (status = 'suspended') = (suspended_at IS NOT NULL)
        AND (suspended_at IS NULL) = (suspend_reason IS NULL)
    ),
    CONSTRAINT resellers_suspend_reason_length CHECK (suspend_reason IS NULL OR length(suspend_reason) BETWEEN 1 AND 500)
);

CREATE UNIQUE INDEX resellers_user_uq ON resellers (user_id);
CREATE INDEX resellers_list_idx ON resellers (name, id);
CREATE INDEX resellers_created_by_idx ON resellers (created_by) WHERE created_by IS NOT NULL;

CREATE TRIGGER resellers_set_updated_at
    BEFORE UPDATE ON resellers
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- Plans a reseller may sell, at its wholesale price (in the wallet's
-- currency) and an optional suggested retail price.
CREATE TABLE reseller_plans (
    reseller_id     uuid        NOT NULL REFERENCES resellers (id) ON DELETE CASCADE,
    plan_id         uuid        NOT NULL REFERENCES plans (id) ON DELETE RESTRICT,
    wholesale_minor bigint      NOT NULL,
    retail_minor    bigint,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (reseller_id, plan_id),

    CONSTRAINT reseller_plans_wholesale_range CHECK (wholesale_minor BETWEEN 0 AND 1000000000000),
    CONSTRAINT reseller_plans_retail_range CHECK (retail_minor IS NULL OR retail_minor BETWEEN wholesale_minor AND 1000000000000)
);

CREATE INDEX reseller_plans_plan_idx ON reseller_plans (plan_id);

CREATE TRIGGER reseller_plans_set_updated_at
    BEFORE UPDATE ON reseller_plans
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- A customer belongs to at most one reseller. Resellers only ever get
-- accounts they invited (never existing ones).
CREATE TABLE reseller_customers (
    user_id     uuid        PRIMARY KEY REFERENCES users (id) ON DELETE RESTRICT,
    reseller_id uuid        NOT NULL REFERENCES resellers (id) ON DELETE RESTRICT,
    created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX reseller_customers_reseller_idx ON reseller_customers (reseller_id, created_at DESC, user_id);

CREATE TABLE voucher_batches (
    id          uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    plan_id     uuid        NOT NULL REFERENCES plans (id) ON DELETE RESTRICT,
    -- The reseller that bought the batch, or NULL for an administrator's.
    reseller_id uuid        REFERENCES resellers (id) ON DELETE RESTRICT,
    count       integer     NOT NULL,
    expires_at  timestamptz NOT NULL,
    note        text,
    created_by  uuid        REFERENCES users (id) ON DELETE SET NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    revoked_at  timestamptz,

    CONSTRAINT voucher_batches_count_range CHECK (count BETWEEN 1 AND 1000),
    CONSTRAINT voucher_batches_expiry_valid CHECK (expires_at > created_at),
    CONSTRAINT voucher_batches_note_length CHECK (note IS NULL OR length(note) BETWEEN 1 AND 500)
);

CREATE INDEX voucher_batches_list_idx ON voucher_batches (id DESC);
CREATE INDEX voucher_batches_reseller_idx ON voucher_batches (reseller_id, id DESC) WHERE reseller_id IS NOT NULL;
CREATE INDEX voucher_batches_plan_idx ON voucher_batches (plan_id);
CREATE INDEX voucher_batches_created_by_idx ON voucher_batches (created_by) WHERE created_by IS NOT NULL;

CREATE TABLE vouchers (
    id              uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    batch_id        uuid        NOT NULL REFERENCES voucher_batches (id) ON DELETE RESTRICT,
    -- SHA-256 of the normalised code (128 random bits: no slow hash needed).
    code_hash       bytea       NOT NULL,
    -- The last four characters, to recognise a code in support conversations.
    code_hint       text        NOT NULL,
    status          text        NOT NULL DEFAULT 'available',
    redeemed_at     timestamptz,
    redeemed_by     uuid        REFERENCES users (id) ON DELETE RESTRICT,
    subscription_id uuid        REFERENCES subscriptions (id) ON DELETE RESTRICT,
    revoked_at      timestamptz,

    CONSTRAINT vouchers_hash_length CHECK (octet_length(code_hash) = 32),
    CONSTRAINT vouchers_hint_format CHECK (code_hint ~ '^[0-9A-Z]{4}$'),
    CONSTRAINT vouchers_status_valid CHECK (status IN ('available', 'redeemed', 'revoked')),
    CONSTRAINT vouchers_redeemed_consistency CHECK (
        (status = 'redeemed') = (redeemed_at IS NOT NULL)
        AND (redeemed_at IS NULL) = (redeemed_by IS NULL)
        AND (redeemed_at IS NULL) = (subscription_id IS NULL)
    ),
    CONSTRAINT vouchers_revoked_consistency CHECK ((status = 'revoked') = (revoked_at IS NOT NULL))
);

CREATE UNIQUE INDEX vouchers_code_hash_uq ON vouchers (code_hash);
CREATE INDEX vouchers_batch_idx ON vouchers (batch_id, status);
CREATE INDEX vouchers_redeemed_by_idx ON vouchers (redeemed_by) WHERE redeemed_by IS NOT NULL;
CREATE INDEX vouchers_subscription_idx ON vouchers (subscription_id) WHERE subscription_id IS NOT NULL;

-- The wallet ledger. Credits are positive, debits negative; balance_after
-- is the wallet balance right after the row. Append-only.
CREATE TABLE reseller_transactions (
    id                   bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    reseller_id          uuid        NOT NULL REFERENCES resellers (id) ON DELETE RESTRICT,
    kind                 text        NOT NULL,
    amount_minor         bigint      NOT NULL,
    balance_after        bigint      NOT NULL,
    currency             text        NOT NULL,
    -- What was bought (debits).
    plan_id              uuid        REFERENCES plans (id) ON DELETE RESTRICT,
    quantity             integer,
    unit_wholesale_minor bigint,
    -- Suggested retail value of the purchase and the reseller's margin at
    -- that price (informational: resellers set their own prices).
    retail_minor         bigint,
    margin_minor         bigint,
    subscription_id      uuid        REFERENCES subscriptions (id) ON DELETE RESTRICT,
    customer_id          uuid        REFERENCES users (id) ON DELETE RESTRICT,
    voucher_batch_id     uuid        REFERENCES voucher_batches (id) ON DELETE RESTRICT,
    description          text        NOT NULL,
    -- No foreign key, as in audit_logs.
    actor_id             uuid,
    created_at           timestamptz NOT NULL DEFAULT now(),

    CONSTRAINT reseller_transactions_kind_valid CHECK (kind IN ('credit', 'adjustment', 'subscription', 'voucher_batch')),
    CONSTRAINT reseller_transactions_sign CHECK (
        (kind = 'credit' AND amount_minor > 0)
        OR (kind = 'adjustment' AND amount_minor <> 0)
        OR (kind IN ('subscription', 'voucher_batch') AND amount_minor <= 0)
    ),
    CONSTRAINT reseller_transactions_balance_range CHECK (balance_after BETWEEN 0 AND 1000000000000000),
    CONSTRAINT reseller_transactions_currency_format CHECK (currency ~ '^[A-Z]{3}$'),
    CONSTRAINT reseller_transactions_purchase_consistency CHECK (
        (kind IN ('subscription', 'voucher_batch')) = (plan_id IS NOT NULL AND quantity IS NOT NULL AND unit_wholesale_minor IS NOT NULL)
        AND (kind <> 'subscription' OR (subscription_id IS NOT NULL AND customer_id IS NOT NULL))
        AND (kind <> 'voucher_batch' OR voucher_batch_id IS NOT NULL)
        AND (kind IN ('subscription', 'voucher_batch') OR (subscription_id IS NULL AND customer_id IS NULL AND voucher_batch_id IS NULL))
    ),
    CONSTRAINT reseller_transactions_quantity_range CHECK (quantity IS NULL OR quantity BETWEEN 1 AND 1000),
    CONSTRAINT reseller_transactions_amount_matches CHECK (
        quantity IS NULL OR amount_minor = -(unit_wholesale_minor * quantity)
    ),
    CONSTRAINT reseller_transactions_description_length CHECK (length(description) BETWEEN 1 AND 500)
);

CREATE INDEX reseller_transactions_reseller_idx ON reseller_transactions (reseller_id, id DESC);
CREATE INDEX reseller_transactions_plan_idx ON reseller_transactions (plan_id) WHERE plan_id IS NOT NULL;
CREATE INDEX reseller_transactions_subscription_idx ON reseller_transactions (subscription_id) WHERE subscription_id IS NOT NULL;
CREATE INDEX reseller_transactions_customer_idx ON reseller_transactions (customer_id) WHERE customer_id IS NOT NULL;
CREATE INDEX reseller_transactions_batch_idx ON reseller_transactions (voucher_batch_id) WHERE voucher_batch_id IS NOT NULL;

CREATE TRIGGER reseller_transactions_no_update_delete
    BEFORE UPDATE OR DELETE ON reseller_transactions
    FOR EACH ROW EXECUTE FUNCTION ledger_reject_change();
CREATE TRIGGER reseller_transactions_no_truncate
    BEFORE TRUNCATE ON reseller_transactions
    FOR EACH STATEMENT EXECUTE FUNCTION ledger_reject_change();

-- +goose Down
DROP TABLE reseller_transactions;
DROP TABLE vouchers;
DROP TABLE voucher_batches;
DROP TABLE reseller_customers;
DROP TABLE reseller_plans;
DROP TABLE resellers;
