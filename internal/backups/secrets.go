package backups

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/platform/database"
)

// Secret custody (ADR-0042). The secret access key of a destination and the
// one-time age identity of a restore are sealed with AES-256-GCM under a
// key derived from AUTH_TOTP_ENCRYPTION_KEY with HKDF-SHA-256 under its own
// label, so it is independent of every other use of that secret. The
// additional data names the table and the row, so a sealed value copied to
// another row or table does not open. `admin rotate-totp-key` re-seals them.

// secretLabel is the HKDF label. Never change it: stored secrets would no
// longer open.
const secretLabel = "routevpn backup secrets v1"

// maxSecretLen bounds a sealed value's plaintext (the columns' CHECKs).
const maxSecretLen = 256

// ErrSealedSecret reports a sealed value that cannot be opened. It never
// carries secret material.
var ErrSealedSecret = errors.New("backups: a stored secret could not be opened")

// SecretBox seals and opens the stored secrets.
type SecretBox struct {
	aead cipher.AEAD
}

// NewSecretBox derives the sealing key from the server secret (at least 32
// bytes).
func NewSecretBox(serverSecret []byte) (*SecretBox, error) {
	if len(serverSecret) < 32 {
		return nil, errors.New("backups: the sealing secret must be at least 32 bytes")
	}
	k, err := hkdf.Key(sha256.New, serverSecret, nil, secretLabel, 32)
	if err != nil {
		return nil, err
	}
	defer clear(k)
	block, err := aes.NewCipher(k)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &SecretBox{aead: aead}, nil
}

// sealTable names what a sealed value belongs to (the additional data).
type sealTable string

const (
	destinationSecrets sealTable = "backup_destinations"
	operationSecrets   sealTable = "backup_operations"
)

func additional(t sealTable, id uuid.UUID) []byte {
	return append([]byte(string(t)+"/"), id[:]...)
}

func (b *SecretBox) seal(t sealTable, id uuid.UUID, plain []byte) ([]byte, error) {
	if len(plain) == 0 || len(plain) > maxSecretLen {
		return nil, errors.New("backups: a secret must be 1 to 256 bytes")
	}
	nonce := make([]byte, b.aead.NonceSize(), b.aead.NonceSize()+len(plain)+b.aead.Overhead())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	// The nonce is random (read above), not a fixed IV.
	return b.aead.Seal(nonce, nonce, plain, additional(t, id)), nil //nolint:gosec // G407: false positive, the nonce is random
}

func (b *SecretBox) open(t sealTable, id uuid.UUID, sealed []byte) ([]byte, error) {
	n := b.aead.NonceSize()
	if len(sealed) < n+b.aead.Overhead()+1 {
		return nil, ErrSealedSecret
	}
	out, err := b.aead.Open(nil, sealed[:n], sealed[n:], additional(t, id))
	if err != nil {
		return nil, ErrSealedSecret
	}
	return out, nil
}

// KeyRotation counts the sealed values of one rotation (admin
// rotate-totp-key).
type KeyRotation struct {
	Values int
	// Current values are under the configured secret.
	Current int
	// New values are already under the new secret.
	New int
	// Unreadable values open under neither: rotation is refused.
	Unreadable int
}

type sealedRow struct {
	table  sealTable
	id     uuid.UUID
	sealed []byte
}

// sealedRows reads every sealed value: a handful of destinations and at
// most one waiting restore, so no paging.
func sealedRows(ctx context.Context, db database.DBTX) ([]sealedRow, error) {
	rows, err := db.Query(ctx, `
		SELECT 'backup_destinations', id, secret_sealed FROM backup_destinations
		UNION ALL
		SELECT 'backup_operations', id, secret_sealed FROM backup_operations WHERE secret_sealed IS NOT NULL
		ORDER BY 1, 2`)
	if err != nil {
		return nil, fmt.Errorf("backups: read sealed secrets: %w", err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (sealedRow, error) {
		var s sealedRow
		var t string
		err := r.Scan(&t, &s.id, &s.sealed)
		s.table = sealTable(t)
		return s, err
	})
}

// rekey returns the value re-sealed under to, or nil when it is already
// under to.
func rekey(k *KeyRotation, from, to *SecretBox, r sealedRow) ([]byte, error) {
	k.Values++
	plain, err := from.open(r.table, r.id, r.sealed)
	if err != nil {
		if _, err2 := to.open(r.table, r.id, r.sealed); err2 == nil {
			k.New++
			return nil, nil
		}
		k.Unreadable++
		return nil, ErrSealedSecret
	}
	defer clear(plain)
	k.Current++
	return to.seal(r.table, r.id, plain)
}

// PlanKeyRotation counts what RotateKey would do, without writing.
func PlanKeyRotation(ctx context.Context, db database.DBTX, from, to *SecretBox) (KeyRotation, error) {
	var k KeyRotation
	all, err := sealedRows(ctx, db)
	if err != nil {
		return k, err
	}
	for _, r := range all {
		if _, err := rekey(&k, from, to, r); err != nil && !errors.Is(err, ErrSealedSecret) {
			return k, err
		}
	}
	return k, nil
}

// LockForKeyRotation locks the tables with sealed values against writes
// until tx ends.
func LockForKeyRotation(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, `LOCK TABLE backup_destinations, backup_operations IN EXCLUSIVE MODE`); err != nil {
		return fmt.Errorf("backups: lock sealed secrets: %w", err)
	}
	return nil
}

// RotateKey re-seals every value under the configured secret with the new
// one, inside tx. It fails with ErrSealedSecret (after which tx must be
// rolled back) if a value opens under neither.
func RotateKey(ctx context.Context, tx pgx.Tx, from, to *SecretBox) (KeyRotation, error) {
	var k KeyRotation
	all, err := sealedRows(ctx, tx)
	if err != nil {
		return k, err
	}
	for _, r := range all {
		out, err := rekey(&k, from, to, r)
		if err != nil {
			return k, err
		}
		if out == nil {
			continue
		}
		q := `UPDATE backup_destinations SET secret_sealed = $2 WHERE id = $1`
		if r.table == operationSecrets {
			q = `UPDATE backup_operations SET secret_sealed = $2 WHERE id = $1`
		}
		if _, err := tx.Exec(ctx, q, r.id, out); err != nil {
			return k, fmt.Errorf("backups: re-seal secret: %w", err)
		}
	}
	return k, nil
}
