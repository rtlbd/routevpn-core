-- Migration 00018: notifications
--
-- One row per message to a user. A notification is created in the same
-- transaction as the event it reports (deduplicated per user, template and
-- dedup key, so a reminder is never sent twice) and delivered later by a
-- notifications.send job; delivery failures never fail the event. data
-- holds the template parameters, never secrets. See
-- docs/modules/notifications.md.

-- +goose Up

CREATE TABLE notifications (
    id         uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id    uuid        NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    template   text        NOT NULL,
    channel    text        NOT NULL DEFAULT 'email',
    dedup_key  text        NOT NULL,
    data       jsonb       NOT NULL DEFAULT '{}',
    status     text        NOT NULL DEFAULT 'pending',
    attempts   integer     NOT NULL DEFAULT 0,
    last_error text,
    created_at timestamptz NOT NULL DEFAULT now(),
    sent_at    timestamptz,
    read_at    timestamptz,

    CONSTRAINT notifications_template_valid CHECK (template IN (
        'subscription_expiring', 'payment_receipt', 'payment_refunded', 'voucher_redeemed',
        'bandwidth_limit_reached', 'password_changed', 'mfa_enabled', 'mfa_disabled'
    )),
    CONSTRAINT notifications_channel_valid CHECK (channel IN ('email', 'push')),
    CONSTRAINT notifications_dedup_key_length CHECK (length(dedup_key) BETWEEN 1 AND 200),
    CONSTRAINT notifications_data_object CHECK (jsonb_typeof(data) = 'object' AND octet_length(data::text) <= 4096),
    -- skipped: nothing to deliver (account deleted or suspended, no address).
    CONSTRAINT notifications_status_valid CHECK (status IN ('pending', 'sent', 'failed', 'skipped')),
    CONSTRAINT notifications_sent_consistency CHECK ((status = 'sent') = (sent_at IS NOT NULL)),
    CONSTRAINT notifications_attempts_range CHECK (attempts >= 0),
    CONSTRAINT notifications_error_length CHECK (last_error IS NULL OR length(last_error) BETWEEN 1 AND 500)
);

CREATE UNIQUE INDEX notifications_dedup_uq ON notifications (user_id, template, dedup_key);
CREATE INDEX notifications_user_idx ON notifications (user_id, id DESC);
CREATE INDEX notifications_unread_idx ON notifications (user_id) WHERE read_at IS NULL;

-- +goose Down
DROP TABLE notifications;
