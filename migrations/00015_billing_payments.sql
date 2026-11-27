-- Migration 00015: billing (invoices, transaction ledger) and payments
--
-- An invoice is what a customer owes for one purchase (a plan term). A
-- payment is one attempt to pay an invoice through a provider (or a payment
-- an administrator recorded). transactions is the append-only money ledger:
-- payments and refunds are rows, corrections are new rows, nothing is ever
-- updated or deleted. Money is integer minor units with an ISO 4217 code.
-- A payment is marked succeeded only from a verified provider webhook
-- confirmed by a server-side lookup, or by an administrator; never from
-- client input. See docs/modules/billing.md and docs/modules/payments.md.

-- +goose Up

-- Subscriptions can now come from payments, vouchers and resellers.
ALTER TABLE subscriptions DROP CONSTRAINT subscriptions_source_valid,
    ADD CONSTRAINT subscriptions_source_valid CHECK (source IN ('admin', 'payment', 'voucher', 'reseller'));

CREATE TABLE invoices (
    id           uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    -- Human-readable sequential number, shown on receipts.
    number       bigint      GENERATED ALWAYS AS IDENTITY,
    user_id      uuid        NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    status       text        NOT NULL DEFAULT 'open',
    currency     text        NOT NULL,
    total_minor  bigint      NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    paid_at      timestamptz,
    voided_at    timestamptz,
    refunded_at  timestamptz,

    CONSTRAINT invoices_status_valid CHECK (status IN ('open', 'paid', 'void', 'refunded')),
    CONSTRAINT invoices_currency_format CHECK (currency ~ '^[A-Z]{3}$'),
    CONSTRAINT invoices_total_range CHECK (total_minor BETWEEN 0 AND 1000000000000),
    CONSTRAINT invoices_paid_consistency CHECK ((status IN ('paid', 'refunded')) = (paid_at IS NOT NULL)),
    CONSTRAINT invoices_void_consistency CHECK ((status = 'void') = (voided_at IS NOT NULL)),
    CONSTRAINT invoices_refunded_consistency CHECK ((status = 'refunded') = (refunded_at IS NOT NULL))
);

CREATE UNIQUE INDEX invoices_number_uq ON invoices (number);
CREATE INDEX invoices_user_idx ON invoices (user_id, id DESC);
CREATE INDEX invoices_list_idx ON invoices (id DESC);
CREATE INDEX invoices_open_idx ON invoices (created_at) WHERE status = 'open';

CREATE TRIGGER invoices_set_updated_at
    BEFORE UPDATE ON invoices
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- Line items are fixed when the invoice is created (append-only).
CREATE TABLE invoice_lines (
    id            bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    invoice_id    uuid        NOT NULL REFERENCES invoices (id) ON DELETE RESTRICT,
    kind          text        NOT NULL,
    plan_id       uuid        REFERENCES plans (id) ON DELETE RESTRICT,
    description   text        NOT NULL,
    quantity      integer     NOT NULL,
    unit_minor    bigint      NOT NULL,
    amount_minor  bigint      NOT NULL,
    -- For plan lines: the term length bought (the plan's duration then).
    duration_days integer,

    CONSTRAINT invoice_lines_kind_valid CHECK (kind IN ('plan')),
    CONSTRAINT invoice_lines_plan_consistency CHECK (kind <> 'plan' OR (plan_id IS NOT NULL AND duration_days BETWEEN 1 AND 3660)),
    CONSTRAINT invoice_lines_description_length CHECK (length(description) BETWEEN 1 AND 200),
    CONSTRAINT invoice_lines_quantity_range CHECK (quantity BETWEEN 1 AND 1000),
    CONSTRAINT invoice_lines_unit_range CHECK (unit_minor BETWEEN 0 AND 1000000000000),
    CONSTRAINT invoice_lines_amount_matches CHECK (amount_minor = unit_minor * quantity)
);

CREATE INDEX invoice_lines_invoice_idx ON invoice_lines (invoice_id, id);
CREATE INDEX invoice_lines_plan_idx ON invoice_lines (plan_id) WHERE plan_id IS NOT NULL;

CREATE TABLE payments (
    id             uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    invoice_id     uuid        NOT NULL REFERENCES invoices (id) ON DELETE RESTRICT,
    user_id        uuid        NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    -- Provider name as registered in the Core, or 'manual' (recorded by an
    -- administrator).
    provider       text        NOT NULL,
    -- The provider's identifier of the payment (checkout session, charge);
    -- for manual payments the administrator's reference (bank transfer ID).
    provider_ref   text,
    amount_minor   bigint      NOT NULL,
    currency       text        NOT NULL,
    status         text        NOT NULL DEFAULT 'pending',
    -- Where the customer completes the payment (provider checkout page).
    checkout_url   text,
    failure_reason text,
    review_reason  text,
    -- What the provider (or the administrator) confirmed was received; set
    -- when the payment succeeds or is held for review.
    received_minor    bigint,
    received_currency text,
    refunded_minor bigint      NOT NULL DEFAULT 0,
    recorded_by    uuid        REFERENCES users (id) ON DELETE SET NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    succeeded_at   timestamptz,
    failed_at      timestamptz,

    CONSTRAINT payments_provider_format CHECK (provider ~ '^[a-z][a-z0-9_]{1,31}$'),
    CONSTRAINT payments_provider_ref_length CHECK (provider_ref IS NULL OR length(provider_ref) BETWEEN 1 AND 200),
    CONSTRAINT payments_amount_range CHECK (amount_minor BETWEEN 0 AND 1000000000000),
    CONSTRAINT payments_currency_format CHECK (currency ~ '^[A-Z]{3}$'),
    -- review: the provider reports money received but it was not applied
    -- automatically (amount mismatch, invoice no longer open, fulfilment
    -- refused); an administrator approves it, or returns the money
    -- (returned: refunded in full without ever being applied).
    CONSTRAINT payments_status_valid CHECK (status IN ('pending', 'succeeded', 'failed', 'review', 'refunded', 'returned')),
    CONSTRAINT payments_checkout_url_length CHECK (checkout_url IS NULL OR length(checkout_url) BETWEEN 1 AND 2000),
    CONSTRAINT payments_failure_consistency CHECK ((status = 'failed') = (failed_at IS NOT NULL) AND (failed_at IS NULL) = (failure_reason IS NULL)),
    CONSTRAINT payments_failure_length CHECK (failure_reason IS NULL OR length(failure_reason) BETWEEN 1 AND 500),
    -- A returned payment keeps the reason it was held.
    CONSTRAINT payments_review_consistency CHECK ((status IN ('review', 'returned')) = (review_reason IS NOT NULL)),
    CONSTRAINT payments_review_length CHECK (review_reason IS NULL OR length(review_reason) BETWEEN 1 AND 500),
    CONSTRAINT payments_succeeded_consistency CHECK ((status IN ('succeeded', 'refunded')) = (succeeded_at IS NOT NULL)),
    CONSTRAINT payments_received_consistency CHECK (
        (received_minor IS NULL) = (received_currency IS NULL)
        AND (status NOT IN ('succeeded', 'refunded', 'review', 'returned') OR received_minor IS NOT NULL)
    ),
    CONSTRAINT payments_received_range CHECK (received_minor IS NULL OR received_minor BETWEEN 0 AND 1000000000000),
    CONSTRAINT payments_received_currency_format CHECK (received_currency IS NULL OR received_currency ~ '^[A-Z]{3}$'),
    -- Refunds return at most what was received.
    CONSTRAINT payments_refund_range CHECK (refunded_minor >= 0 AND refunded_minor <= COALESCE(received_minor, 0)),
    -- Refunds only on succeeded payments; fully refunded means 'refunded'.
    -- A returned payment gave back everything received.
    CONSTRAINT payments_refunded_consistency CHECK (
        (status NOT IN ('refunded', 'returned') OR refunded_minor = received_minor)
        AND (status IN ('succeeded', 'refunded', 'returned') OR refunded_minor = 0)
    )
);

-- A provider reference identifies one payment.
CREATE UNIQUE INDEX payments_provider_ref_uq ON payments (provider, provider_ref) WHERE provider_ref IS NOT NULL;
-- An invoice is settled by at most one payment (a second success goes to review).
CREATE UNIQUE INDEX payments_one_success_per_invoice_uq ON payments (invoice_id) WHERE status IN ('succeeded', 'refunded');
CREATE INDEX payments_invoice_idx ON payments (invoice_id);
CREATE INDEX payments_user_idx ON payments (user_id, id DESC);
CREATE INDEX payments_list_idx ON payments (id DESC);
CREATE INDEX payments_review_idx ON payments (id) WHERE status = 'review';
CREATE INDEX payments_pending_idx ON payments (created_at) WHERE status = 'pending';
CREATE INDEX payments_recorded_by_idx ON payments (recorded_by) WHERE recorded_by IS NOT NULL;

CREATE TRIGGER payments_set_updated_at
    BEFORE UPDATE ON payments
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- Verified provider webhook events, deduplicated by the provider's event ID.
-- Only normalised fields are kept, never the raw payload.
CREATE TABLE payment_events (
    id                bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    provider          text        NOT NULL,
    provider_event_id text        NOT NULL,
    type              text        NOT NULL,
    provider_ref      text        NOT NULL,
    payment_id        uuid        REFERENCES payments (id) ON DELETE RESTRICT,
    received_at       timestamptz NOT NULL DEFAULT now(),
    processed_at      timestamptz,
    outcome           text,

    CONSTRAINT payment_events_provider_format CHECK (provider ~ '^[a-z][a-z0-9_]{1,31}$'),
    CONSTRAINT payment_events_event_id_length CHECK (length(provider_event_id) BETWEEN 1 AND 200),
    CONSTRAINT payment_events_type_valid CHECK (type IN ('payment.succeeded', 'payment.failed')),
    CONSTRAINT payment_events_ref_length CHECK (length(provider_ref) BETWEEN 1 AND 200),
    CONSTRAINT payment_events_outcome_valid CHECK (outcome IS NULL OR outcome IN (
        'succeeded', 'failed', 'review', 'already_processed', 'unknown_payment', 'still_pending', 'ignored'
    )),
    CONSTRAINT payment_events_processed_consistency CHECK ((processed_at IS NULL) = (outcome IS NULL))
);

CREATE UNIQUE INDEX payment_events_dedup_uq ON payment_events (provider, provider_event_id);
CREATE INDEX payment_events_payment_idx ON payment_events (payment_id) WHERE payment_id IS NOT NULL;

-- The money ledger. Positive amounts are money received from the customer,
-- negative amounts money returned. Append-only.
CREATE TABLE transactions (
    id           bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id      uuid        NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    invoice_id   uuid        NOT NULL REFERENCES invoices (id) ON DELETE RESTRICT,
    payment_id   uuid        NOT NULL REFERENCES payments (id) ON DELETE RESTRICT,
    kind         text        NOT NULL,
    amount_minor bigint      NOT NULL,
    currency     text        NOT NULL,
    description  text        NOT NULL,
    -- No foreign key, as in audit_logs: the ledger must not depend on the
    -- actor's account row.
    actor_id     uuid,
    created_at   timestamptz NOT NULL DEFAULT now(),

    CONSTRAINT transactions_kind_valid CHECK (kind IN ('payment', 'refund')),
    CONSTRAINT transactions_sign CHECK ((kind = 'payment' AND amount_minor >= 0) OR (kind = 'refund' AND amount_minor < 0)),
    CONSTRAINT transactions_amount_range CHECK (amount_minor BETWEEN -1000000000000 AND 1000000000000),
    CONSTRAINT transactions_currency_format CHECK (currency ~ '^[A-Z]{3}$'),
    CONSTRAINT transactions_description_length CHECK (length(description) BETWEEN 1 AND 200)
);

CREATE INDEX transactions_user_idx ON transactions (user_id, id DESC);
CREATE INDEX transactions_invoice_idx ON transactions (invoice_id);
CREATE INDEX transactions_payment_idx ON transactions (payment_id);
-- A payment is recorded in the ledger once.
CREATE UNIQUE INDEX transactions_one_payment_uq ON transactions (payment_id) WHERE kind = 'payment';

-- +goose StatementBegin
CREATE FUNCTION ledger_reject_change() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION '% is append-only: % is not allowed', TG_TABLE_NAME, TG_OP
        USING ERRCODE = 'insufficient_privilege';
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER transactions_no_update_delete
    BEFORE UPDATE OR DELETE ON transactions
    FOR EACH ROW EXECUTE FUNCTION ledger_reject_change();
CREATE TRIGGER transactions_no_truncate
    BEFORE TRUNCATE ON transactions
    FOR EACH STATEMENT EXECUTE FUNCTION ledger_reject_change();
CREATE TRIGGER invoice_lines_no_update_delete
    BEFORE UPDATE OR DELETE ON invoice_lines
    FOR EACH ROW EXECUTE FUNCTION ledger_reject_change();
CREATE TRIGGER invoice_lines_no_truncate
    BEFORE TRUNCATE ON invoice_lines
    FOR EACH STATEMENT EXECUTE FUNCTION ledger_reject_change();

-- +goose Down
DROP TABLE transactions;
DROP TABLE payment_events;
DROP TABLE payments;
DROP TABLE invoice_lines;
DROP TABLE invoices;
DROP FUNCTION ledger_reject_change();
ALTER TABLE subscriptions DROP CONSTRAINT subscriptions_source_valid,
    ADD CONSTRAINT subscriptions_source_valid CHECK (source IN ('admin'));
