package devices

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/platform/database"
)

// Rotation of the server secret the key sealing keys are derived from
// (AUTH_TOTP_ENCRYPTION_KEY; operator command `admin rotate-totp-key`,
// docs/operations/key-rotation.md). Three columns depend on it:
// device_keys.private_key_sealed (Core-generated keys, ADR-0034),
// vpn_managed_engines.private_key_sealed (engine server keys, ADR-0035) and
// vpn_probe_peers.private_key_sealed (connection-probe peers, ADR-0039),
// each under its own label.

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

// KeyTable is a table with an id column (the additional data) and a
// private_key_sealed column sealed by a KeySealer. Only these constants are
// valid: the name is put into SQL.
type KeyTable string

// Tables with sealed private keys.
const (
	// DeviceKeys holds Core-generated device keys (ADR-0034).
	DeviceKeys KeyTable = "device_keys"
	// EngineKeys holds engine server keys (ADR-0035).
	EngineKeys KeyTable = "vpn_managed_engines"
	// ProbeKeys holds the connection probe's peer keys (ADR-0039).
	ProbeKeys KeyTable = "vpn_probe_peers"
)

// probeKeyLabel is the HKDF label of the key that seals probe peers'
// private keys (migration 00039). Never change it: stored keys would no
// longer open.
const probeKeyLabel = "routevpn probe peer private keys v1"

// NewProbeKeySealer returns the sealer of ProbeKeys for the server secret
// (internal/nodeprobe uses it; so does the key rotation).
func NewProbeKeySealer(secret []byte) (*KeySealer, error) {
	return NewLabelledKeySealer(secret, probeKeyLabel)
}

func (t KeyTable) valid() error {
	if t != DeviceKeys && t != EngineKeys && t != ProbeKeys {
		return fmt.Errorf("devices: %q is not a sealed key table", string(t))
	}
	return nil
}

// LockForKeyRotation blocks every concurrent write to device_keys until tx
// ends.
func LockForKeyRotation(ctx context.Context, tx pgx.Tx) error {
	return LockTableForKeyRotation(ctx, tx, DeviceKeys)
}

// LockTableForKeyRotation blocks every concurrent write to table until tx
// ends.
func LockTableForKeyRotation(ctx context.Context, tx pgx.Tx, table KeyTable) error {
	if err := table.valid(); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `LOCK TABLE `+string(table)+` IN EXCLUSIVE MODE`); err != nil {
		return fmt.Errorf("devices: lock %s: %w", table, err)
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
func eachSealedKeyPage(ctx context.Context, db database.DBTX, table KeyTable, fn func([]storedKey) error) error {
	if err := table.valid(); err != nil {
		return err
	}
	after := uuid.Nil
	for {
		rows, err := db.Query(ctx, `SELECT id, private_key_sealed FROM `+string(table)+`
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
	return PlanTableKeyRotation(ctx, db, DeviceKeys, from, to)
}

// PlanTableKeyRotation is PlanKeyRotation for any sealed key table.
func PlanTableKeyRotation(ctx context.Context, db database.DBTX, table KeyTable, from, to *KeySealer) (KeyRotation, error) {
	var k KeyRotation
	err := eachSealedKeyPage(ctx, db, table, func(page []storedKey) error {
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
	return RotateTableKeys(ctx, tx, DeviceKeys, from, to)
}

// RotateTableKeys is RotateKeys for any sealed key table.
func RotateTableKeys(ctx context.Context, tx pgx.Tx, table KeyTable, from, to *KeySealer) (KeyRotation, error) {
	var k KeyRotation
	err := eachSealedKeyPage(ctx, tx, table, func(page []storedKey) error {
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
		tag, err := tx.Exec(ctx, `UPDATE `+string(table)+` k SET private_key_sealed = v.sealed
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
