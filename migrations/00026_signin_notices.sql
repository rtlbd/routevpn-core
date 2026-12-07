-- Migration 00026: notices for new sign-ins and refresh-token reuse
--
-- Two security notices (internal/notifications), recorded by the auth
-- service in the transaction of the event:
--   new_sign_in           a session started from a device or network the
--                         account has not used in the last 90 days;
--   refresh_token_reused  a rotated refresh token was presented again, so
--                         the session was revoked as possibly stolen.
-- See docs/modules/auth.md#security-notices.

-- +goose Up

ALTER TABLE notifications
    DROP CONSTRAINT notifications_template_valid,
    ADD CONSTRAINT notifications_template_valid CHECK (template IN (
        'subscription_expiring', 'payment_receipt', 'payment_refunded', 'voucher_redeemed',
        'bandwidth_limit_reached', 'password_changed', 'mfa_enabled', 'mfa_disabled',
        'new_sign_in', 'refresh_token_reused'
    ));

-- +goose Down

DELETE FROM notifications WHERE template IN ('new_sign_in', 'refresh_token_reused');
ALTER TABLE notifications
    DROP CONSTRAINT notifications_template_valid,
    ADD CONSTRAINT notifications_template_valid CHECK (template IN (
        'subscription_expiring', 'payment_receipt', 'payment_refunded', 'voucher_redeemed',
        'bandwidth_limit_reached', 'password_changed', 'mfa_enabled', 'mfa_disabled'
    ));
