-- Migration 00042: full control of scratch cards for administrators
--
-- ADR-0041 (amends ADR-0031 and ADR-0032).
--
-- * cards.suspended_at / suspended_by / suspend_reason: one card can be
--   suspended. A suspended card can be neither activated, redeemed nor used
--   to sign in. subscription_suspended is true when suspending the card also
--   suspended the subscription it started or renewed (so reactivating the
--   card lifts exactly that suspension, and no other).
-- * cards.revealed_at / revealed_by / reveal_count: the last time an
--   administrator with cards:reveal showed the card's full number, and how
--   often it was shown. Every reveal is also in the audit log, with its
--   reason.
-- * card_batches.self_approved: a staff batch made by a holder of
--   cards:approve_own (superadmin) is approved when it is made, by its
--   creator. card_batches_not_self_approved now allows that, and only
--   that: approved_by may equal created_by only with self_approved, which
--   only an approved staff batch can have
--   (card_batches_self_approval_consistency).
-- * Permissions cards:reveal (superadmin and admin) and cards:approve_own
--   (superadmin only).
--
-- New columns are nullable or have a default, so the previous release runs
-- against this schema unchanged: it never suspends a card nor self-approves
-- a batch, and it does not read the new columns (a card suspended by this
-- release would still be usable by the previous one; see Down).
-- See docs/modules/cards.md.

-- +goose Up

ALTER TABLE cards
    ADD COLUMN suspended_at           timestamptz,
    ADD COLUMN suspended_by           uuid,
    ADD COLUMN suspend_reason         text,
    ADD COLUMN subscription_suspended boolean NOT NULL DEFAULT false,
    ADD COLUMN revealed_at            timestamptz,
    ADD COLUMN revealed_by            uuid,
    ADD COLUMN reveal_count           integer NOT NULL DEFAULT 0;

-- Every existing row is NULL or default in the new columns and satisfies
-- the CHECKs, so they are added NOT VALID: cards can be a big table and is
-- not scanned under a lock. New and updated rows are checked all the same.
ALTER TABLE cards
    ADD CONSTRAINT cards_suspension_consistency CHECK (
        (suspended_at IS NULL) = (suspend_reason IS NULL)
        AND (suspended_at IS NOT NULL OR (suspended_by IS NULL AND NOT subscription_suspended))
    ) NOT VALID,
    ADD CONSTRAINT cards_suspend_reason_length CHECK (suspend_reason IS NULL OR length(suspend_reason) BETWEEN 1 AND 500) NOT VALID,
    ADD CONSTRAINT cards_reveal_consistency CHECK (
        reveal_count >= 0 AND (revealed_at IS NULL) = (reveal_count = 0) AND (revealed_at IS NOT NULL OR revealed_by IS NULL)
    ) NOT VALID;

COMMENT ON COLUMN cards.suspended_at IS 'When an administrator suspended this one card (ADR-0041); NULL when it is not suspended.';
COMMENT ON COLUMN cards.suspended_by IS 'The administrator who suspended the card (no foreign key, like the audit trail''s actors).';
COMMENT ON COLUMN cards.suspend_reason IS 'Why the card was suspended, 1-500 characters; set with suspended_at.';
COMMENT ON COLUMN cards.subscription_suspended IS 'True when suspending the card also suspended its subscription; reactivating the card reactivates it.';
COMMENT ON COLUMN cards.revealed_at IS 'When an administrator last showed the full number (cards:reveal); NULL if never.';
COMMENT ON COLUMN cards.revealed_by IS 'Who last showed the full number (no foreign key).';
COMMENT ON COLUMN cards.reveal_count IS 'How many times the full number was shown.';

ALTER TABLE card_batches ADD COLUMN self_approved boolean NOT NULL DEFAULT false;
COMMENT ON COLUMN card_batches.self_approved IS
    'True when a holder of cards:approve_own approved the staff batch they made, when it was made (ADR-0041).';

ALTER TABLE card_batches
    DROP CONSTRAINT card_batches_not_self_approved,
    ADD CONSTRAINT card_batches_not_self_approved CHECK (
        approved_by IS NULL OR approved_by IS DISTINCT FROM created_by OR self_approved
    ),
    ADD CONSTRAINT card_batches_self_approval_consistency CHECK (
        NOT self_approved OR (approved_at IS NOT NULL AND reseller_id IS NULL)
    );

INSERT INTO permissions (name, description) VALUES
    ('cards:reveal',      'Show the full number of any card, one at a time with a reason'),
    ('cards:approve_own', 'Make staff card batches that are approved when they are made');

INSERT INTO role_permissions (role_id, permission)
SELECT r.id, 'cards:reveal' FROM roles r WHERE r.name IN ('superadmin', 'admin');

INSERT INTO role_permissions (role_id, permission)
SELECT r.id, 'cards:approve_own' FROM roles r WHERE r.name = 'superadmin';

-- +goose Down

-- The earlier schema cannot keep one card out of use: refuse while a card
-- is suspended (reactivate it, or suspend or remove its batch, first).
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM cards WHERE suspended_at IS NOT NULL) THEN
        RAISE EXCEPTION 'migration 00042: % card(s) are suspended; reactivate them before rolling back',
            (SELECT count(*) FROM cards WHERE suspended_at IS NOT NULL);
    END IF;
END
$$;
-- +goose StatementEnd

DELETE FROM role_permissions WHERE permission IN ('cards:reveal', 'cards:approve_own');
DELETE FROM permissions WHERE name IN ('cards:reveal', 'cards:approve_own');

-- A self-approved batch keeps working; the earlier rule cannot name its
-- creator as the approver, so the approver is forgotten (the audit log
-- keeps it: admin.card_batch_created with self_approved).
ALTER TABLE card_batches
    DROP CONSTRAINT card_batches_self_approval_consistency,
    DROP CONSTRAINT card_batches_not_self_approved;

UPDATE card_batches SET approved_by = NULL WHERE self_approved;

ALTER TABLE card_batches
    ADD CONSTRAINT card_batches_not_self_approved CHECK (approved_by IS NULL OR approved_by IS DISTINCT FROM created_by),
    DROP COLUMN self_approved;

ALTER TABLE cards
    DROP CONSTRAINT cards_reveal_consistency,
    DROP CONSTRAINT cards_suspend_reason_length,
    DROP CONSTRAINT cards_suspension_consistency,
    DROP COLUMN reveal_count,
    DROP COLUMN revealed_by,
    DROP COLUMN revealed_at,
    DROP COLUMN subscription_suspended,
    DROP COLUMN suspend_reason,
    DROP COLUMN suspended_by,
    DROP COLUMN suspended_at;
