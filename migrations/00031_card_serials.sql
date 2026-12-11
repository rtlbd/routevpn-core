-- Migration 00031: card serials and sealed card numbers
--
-- ADR-0032 (amended). A reseller who lost the export of a batch could not
-- tell which printed card was which, nor print its unused cards again.
--
-- * cards.serial: the card's place in its batch, from 1, printed on the
--   card ("#00042") and shown in the card manager. Existing cards are
--   numbered in ID order. Cards made by the card manager have UUIDv7 IDs,
--   so for them that is the order they were created and exported in;
--   older rows from the vouchers table (UUIDv4, migration 00016) are
--   numbered in no particular order.
-- * cards.code_sealed: the number sealed with AES-256-GCM under a key
--   derived from the server secret (the card's ID is the additional data),
--   so the unused cards of a batch can be exported again. Cards made before
--   this migration have none: their numbers were never stored and cannot be
--   recovered.
--
-- See docs/modules/cards.md.

-- +goose Up

ALTER TABLE cards ADD COLUMN serial integer, ADD COLUMN code_sealed bytea;

UPDATE cards c SET serial = x.n
    FROM (SELECT id, row_number() OVER (PARTITION BY batch_id ORDER BY id) AS n FROM cards) x
    WHERE x.id = c.id;

ALTER TABLE cards
    ALTER COLUMN serial SET NOT NULL,
    ADD CONSTRAINT cards_serial_range CHECK (serial BETWEEN 1 AND 10000),
    -- 12-byte nonce, 12-digit number, 16-byte tag.
    ADD CONSTRAINT cards_code_sealed_length CHECK (code_sealed IS NULL OR length(code_sealed) = 40);

CREATE UNIQUE INDEX cards_batch_serial_uq ON cards (batch_id, serial);

-- +goose Down

DROP INDEX cards_batch_serial_uq;
ALTER TABLE cards
    DROP CONSTRAINT cards_code_sealed_length,
    DROP CONSTRAINT cards_serial_range,
    DROP COLUMN code_sealed,
    DROP COLUMN serial;
