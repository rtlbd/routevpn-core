package devices

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/platform/database"
)

// Rotation of the server secret the device key sealing key is derived from
// (AUTH_TOTP_ENCRYPTION_KEY; operator command `admin rotate-totp-key`,
// docs/operations/key-rotation.md). One column depends on it:
// device_keys.private_key_sealed (Core-generated keys, ADR-0034).

// KeyRotation counts stored private keys by the secret they are sealed
// under.
type KeyRotation struct {
	Keys int
	// Current keys are under the configured secret (RotateKeys re-seals them).
	Current int
	// New keys are already under the new secret.
	New int
	// Unreadable keys open under neither secret: rotation is refused.
	Unreadable int
}

// LockForKeyRotation blocks every concurrent write to device_keys until tx
// ends.
func LockForKeyRotation(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, `LOCK TABLE device_keys IN EXCLUSIVE MODE`); err != nil {
		return fmt.Errorf("devices: lock device_keys: %w", err)
	}
	return nil
}

// rotationPage bounds the rows read and written per statement.
const rotationPage = 1000

type storedKey struct {
	id     uuid.UUID
	sealed []byte
}

// eachSealedKeyPage calls fn for every page of stored private keys in ID
// order.
func eachSealedKeyPage(ctx context.Context, db database.DBTX, fn func([]storedKey) error) error {
	after := uuid.Nil
	for {
		rows, err := db.Query(ctx, `SELECT id, private_key_sealed FROM device_keys
			WHERE private_key_sealed IS NOT NULL AND id > $1 ORDER BY id LIMIT $2`, after, rotationPage)
		if err != nil {
			return fmt.Errorf("devices: read stored keys: %w", err)
		}
		page, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (storedKey, error) {
			var k storedKey
			err := row.Scan(&k.id, &k.sealed)
			return k, err
		})
		if err != nil {
			return fmt.Errorf("devices: read stored keys: %w", err)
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

func countKey(k *KeyRotation, from, to *KeySealer, key storedKey) ([]byte, bool, error) {
	k.Keys++
	out, rotated, err := from.Rekey(to, key.id, key.sealed)
	switch {
	case err != nil:
		k.Unreadable++
	case rotated:
		k.Current++
	default:
		k.New++
	}
	return out, rotated, err
}

// PlanKeyRotation classifies every stored private key. It writes nothing.
// Lock the table first (LockForKeyRotation) when the plan must still hold
// for RotateKeys in the same transaction.
func PlanKeyRotation(ctx context.Context, db database.DBTX, from, to *KeySealer) (KeyRotation, error) {
	var k KeyRotation
	err := eachSealedKeyPage(ctx, db, func(page []storedKey) error {
		for _, key := range page {
			if _, _, err := countKey(&k, from, to, key); err != nil && !errors.Is(err, ErrSealedKey) {
				return err
			}
		}
		return nil
	})
	return k, err
}

// RotateKeys re-seals every stored private key under the configured secret
// with the new one, inside tx. Keys already under the new secret are left
// unchanged. It fails with ErrSealedKey (after which tx must be rolled
// back) if a key opens under neither. Call LockForKeyRotation first.
func RotateKeys(ctx context.Context, tx pgx.Tx, from, to *KeySealer) (KeyRotation, error) {
	var k KeyRotation
	err := eachSealedKeyPage(ctx, tx, func(page []storedKey) error {
		ids := make([]uuid.UUID, 0, len(page))
		sealed := make([][]byte, 0, len(page))
		for _, key := range page {
			out, rotated, err := countKey(&k, from, to, key)
			if err != nil {
				return err
			}
			if rotated {
				ids = append(ids, key.id)
				sealed = append(sealed, out)
			}
		}
		if len(ids) == 0 {
			return nil
		}
		tag, err := tx.Exec(ctx, `UPDATE device_keys k SET private_key_sealed = v.sealed
			FROM unnest($1::uuid[], $2::bytea[]) AS v(id, sealed) WHERE k.id = v.id`, ids, sealed)
		if err != nil {
			return fmt.Errorf("devices: re-seal keys: %w", err)
		}
		if int(tag.RowsAffected()) != len(ids) {
			return fmt.Errorf("devices: re-seal keys: %d of %d rows updated", tag.RowsAffected(), len(ids))
		}
		return nil
	})
	return k, err
}
