package cards

import (
	"context"
	"crypto/cipher"
	"crypto/hmac"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/platform/database"
)

// Rotation of the server secret the card key is derived from
// (AUTH_TOTP_ENCRYPTION_KEY; operator command `admin rotate-totp-key`,
// docs/operations/key-rotation.md). Two columns depend on it:
//
//   - cards.code_hash: HMAC-SHA-256 of the number under the card key;
//   - cards.code_sealed: the number sealed with AES-256-GCM under a key
//     derived from the card key, the card's ID as additional data.
//
// The hash cannot be recomputed without the number, so a card is re-keyed
// by opening its sealed number. Cards made before migration 00031 have no
// sealed number: they cannot be re-keyed and, once the secret is replaced,
// their numbers are no longer recognised.

// ErrRekey reports a card whose stored number opens under neither key, or
// whose hash does not match its sealed number. It never carries a number.
var ErrRekey = errors.New("cards: a stored card number cannot be re-keyed (opens under neither key, or its hash does not match)")

// Rekeyer re-keys stored card numbers from one server secret to another.
type Rekeyer struct {
	fromKey, toKey []byte
	from, to       cipher.AEAD
}

// NewRekeyer returns a Rekeyer from the configured server secret to the
// new one (the raw secrets, as given to DeriveKey).
func NewRekeyer(fromSecret, toSecret []byte) (*Rekeyer, error) {
	r := &Rekeyer{}
	var err error
	if r.fromKey, err = DeriveKey(fromSecret); err != nil {
		return nil, err
	}
	if r.toKey, err = DeriveKey(toSecret); err != nil {
		return nil, err
	}
	if r.from, err = newSealer(r.fromKey); err != nil {
		return nil, err
	}
	if r.to, err = newSealer(r.toKey); err != nil {
		return nil, err
	}
	return r, nil
}

// Rekey returns the hash and sealed number of a card under the new secret.
// rotated is false when they already are under it (returned unchanged).
// A sealed number that opens under neither key, or whose stored hash does
// not match it, is ErrRekey.
func (r *Rekeyer) Rekey(cardID uuid.UUID, hash, sealed []byte) (newHash, newSealed []byte, rotated bool, err error) {
	number, openErr := openNumber(r.from, cardID, sealed)
	if openErr != nil {
		// Not under the configured secret: already re-keyed?
		number, openErr = openNumber(r.to, cardID, sealed)
		if openErr != nil || !hmac.Equal(numberHash(r.toKey, number), hash) {
			return nil, nil, false, ErrRekey
		}
		return hash, sealed, false, nil
	}
	if !hmac.Equal(numberHash(r.fromKey, number), hash) {
		return nil, nil, false, ErrRekey
	}
	out, err := sealNumber(r.to, cardID, number)
	if err != nil {
		return nil, nil, false, fmt.Errorf("cards: re-seal: %w", err)
	}
	return numberHash(r.toKey, number), out, true, nil
}

// KeyRotation counts cards by the secret their number is stored under.
type KeyRotation struct {
	Cards int
	// Current cards are under the configured secret (RotateKey re-keys them).
	Current int
	// New cards are already under the new secret.
	New int
	// Unreadable cards cannot be re-keyed (ErrRekey): rotation is refused.
	Unreadable int
	// Unsealed cards have no sealed number (made before migration 00031)
	// and keep their hash under the old secret.
	Unsealed int
	// UnsealedLive are the unsealed cards whose batch is not removed: after
	// rotation their numbers are no longer recognised (not activated,
	// rebound, redeemed or reset by number).
	UnsealedLive int
}

// LockForKeyRotation blocks every concurrent write to cards (and
// SELECT ... FOR UPDATE, which activation uses) until tx ends.
func LockForKeyRotation(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, `LOCK TABLE cards IN EXCLUSIVE MODE`); err != nil {
		return fmt.Errorf("cards: lock cards: %w", err)
	}
	return nil
}

// rotationPage bounds the rows read and written per statement.
const rotationPage = 1000

type storedCard struct {
	id      uuid.UUID
	hash    []byte
	sealed  []byte
	removed bool
}

// eachCardPage calls fn for every page of cards in ID order.
func eachCardPage(ctx context.Context, db database.DBTX, fn func([]storedCard) error) error {
	after := uuid.Nil
	for {
		rows, err := db.Query(ctx, `SELECT c.id, c.code_hash, c.code_sealed, b.removed_at IS NOT NULL
			FROM cards c JOIN card_batches b ON b.id = c.batch_id
			WHERE c.id > $1 ORDER BY c.id LIMIT $2`, after, rotationPage)
		if err != nil {
			return fmt.Errorf("cards: read cards: %w", err)
		}
		page, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (storedCard, error) {
			var c storedCard
			err := row.Scan(&c.id, &c.hash, &c.sealed, &c.removed)
			return c, err
		})
		if err != nil {
			return fmt.Errorf("cards: read cards: %w", err)
		}
		if len(page) == 0 {
			return nil
		}
		if err := fn(page); err != nil {
			return err
		}
		if len(page) < rotationPage {
			return nil
		}
		after = page[len(page)-1].id
	}
}

// count classifies one card; it returns the re-keyed values when rotated.
func (r *Rekeyer) count(k *KeyRotation, c storedCard) (hash, sealed []byte, rotated bool, err error) {
	k.Cards++
	if c.sealed == nil {
		k.Unsealed++
		if !c.removed {
			k.UnsealedLive++
		}
		return nil, nil, false, nil
	}
	hash, sealed, rotated, err = r.Rekey(c.id, c.hash, c.sealed)
	switch {
	case err != nil:
		k.Unreadable++
	case rotated:
		k.Current++
	default:
		k.New++
	}
	return hash, sealed, rotated, err
}

// PlanKeyRotation classifies every card. It writes nothing. Lock the table
// first (LockForKeyRotation) when the plan must still hold for RotateKey in
// the same transaction.
func PlanKeyRotation(ctx context.Context, db database.DBTX, r *Rekeyer) (KeyRotation, error) {
	var k KeyRotation
	err := eachCardPage(ctx, db, func(page []storedCard) error {
		for _, c := range page {
			if _, _, _, err := r.count(&k, c); err != nil && !errors.Is(err, ErrRekey) {
				return err
			}
		}
		return nil
	})
	return k, err
}

// RotateKey re-keys every card under the configured secret, inside tx.
// Cards already under the new secret and unsealed cards are left unchanged.
// It fails with ErrRekey (after which tx must be rolled back) if a card
// cannot be re-keyed. Call LockForKeyRotation first.
func RotateKey(ctx context.Context, tx pgx.Tx, r *Rekeyer) (KeyRotation, error) {
	var k KeyRotation
	err := eachCardPage(ctx, tx, func(page []storedCard) error {
		ids := make([]uuid.UUID, 0, len(page))
		hashes := make([][]byte, 0, len(page))
		sealed := make([][]byte, 0, len(page))
		for _, c := range page {
			h, s, rotated, err := r.count(&k, c)
			if err != nil {
				return err
			}
			if rotated {
				ids, hashes, sealed = append(ids, c.id), append(hashes, h), append(sealed, s)
			}
		}
		if len(ids) == 0 {
			return nil
		}
		tag, err := tx.Exec(ctx, `UPDATE cards c SET code_hash = v.hash, code_sealed = v.sealed
			FROM unnest($1::uuid[], $2::bytea[], $3::bytea[]) AS v(id, hash, sealed) WHERE c.id = v.id`, ids, hashes, sealed)
		if err != nil {
			return fmt.Errorf("cards: re-key cards: %w", err)
		}
		if tag.RowsAffected() != int64(len(ids)) {
			return fmt.Errorf("cards: re-key cards: %d of %d rows updated", tag.RowsAffected(), len(ids))
		}
		return nil
	})
	return k, err
}
