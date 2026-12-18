package auth

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/rtlbd/routevpn-core/internal/platform/database"
)

// Passkey is a passkey as its owner sees it.
type Passkey struct {
	ID         uuid.UUID
	Name       string
	Synced     bool
	CreatedAt  time.Time
	LastUsedAt *time.Time
}

// passkeyRow is a stored passkey with what verification needs.
type passkeyRow struct {
	ID                uuid.UUID
	UserID            uuid.UUID
	CredentialID      []byte
	PublicKey         []byte
	SignCount         int64
	AAGUID            []byte
	Transports        []string
	BackupEligible    bool
	BackupState       bool
	AttestationFormat string
	Name              string
	CreatedAt         time.Time
	LastUsedAt        *time.Time
}

func (r *passkeyRow) view() Passkey {
	return Passkey{ID: r.ID, Name: r.Name, Synced: r.BackupState, CreatedAt: r.CreatedAt, LastUsedAt: r.LastUsedAt}
}

// passkeyColumns are the columns scanPasskey reads.
//
//nolint:gosec // column names, not a credential
const passkeyColumns = `id, user_id, credential_id, public_key, sign_count, aaguid, transports, backup_eligible, backup_state,
	COALESCE(attestation_format, ''), name, created_at, last_used_at`

func scanPasskey(row pgx.Row) (*passkeyRow, error) {
	var r passkeyRow
	err := row.Scan(&r.ID, &r.UserID, &r.CredentialID, &r.PublicKey, &r.SignCount, &r.AAGUID, &r.Transports, &r.BackupEligible,
		&r.BackupState, &r.AttestationFormat, &r.Name, &r.CreatedAt, &r.LastUsedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// listPasskeys returns an account's passkeys, oldest first.
func listPasskeys(ctx context.Context, db database.DBTX, userID uuid.UUID) ([]passkeyRow, error) {
	rows, err := db.Query(ctx, `SELECT `+passkeyColumns+` FROM user_passkeys WHERE user_id = $1 ORDER BY created_at, id`, userID)
	if err != nil {
		return nil, fmt.Errorf("auth: list passkeys: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (passkeyRow, error) {
		p, err := scanPasskey(r)
		if err != nil {
			return passkeyRow{}, err
		}
		return *p, nil
	})
	if err != nil {
		return nil, fmt.Errorf("auth: list passkeys: %w", err)
	}
	return out, nil
}

func countPasskeys(ctx context.Context, db database.DBTX, userID uuid.UUID) (int, error) {
	var n int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM user_passkeys WHERE user_id = $1`, userID).Scan(&n); err != nil {
		return 0, fmt.Errorf("auth: count passkeys: %w", err)
	}
	return n, nil
}

// passkeyByCredential finds a passkey by its credential ID, without locking.
func passkeyByCredential(ctx context.Context, db database.DBTX, credentialID []byte) (*passkeyRow, error) {
	r, err := scanPasskey(db.QueryRow(ctx, `SELECT `+passkeyColumns+` FROM user_passkeys WHERE credential_id = $1`, credentialID))
	if err != nil {
		return nil, fmt.Errorf("auth: find passkey: %w", err)
	}
	return r, nil
}

// lockPasskey locks a passkey for a sign-in. The caller holds the users row
// lock (the lock order of claim.go).
func lockPasskey(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*passkeyRow, error) {
	r, err := scanPasskey(tx.QueryRow(ctx, `SELECT `+passkeyColumns+` FROM user_passkeys WHERE id = $1 FOR UPDATE`, id))
	if err != nil {
		return nil, fmt.Errorf("auth: lock passkey: %w", err)
	}
	return r, nil
}

// insertPasskey stores a new passkey. A credential ID registered already,
// to any account, is ErrPasskeyExists.
func insertPasskey(ctx context.Context, tx pgx.Tx, r *passkeyRow) (*passkeyRow, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return nil, err
	}
	var format *string
	if r.AttestationFormat != "" {
		format = &r.AttestationFormat
	}
	out, err := scanPasskey(tx.QueryRow(ctx, `
		INSERT INTO user_passkeys (id, user_id, credential_id, public_key, sign_count, aaguid, transports,
		                           backup_eligible, backup_state, attestation_format, name)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		RETURNING `+passkeyColumns,
		id, r.UserID, r.CredentialID, r.PublicKey, r.SignCount, r.AAGUID, r.Transports, r.BackupEligible, r.BackupState, format, r.Name))
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "user_passkeys_credential_id_uq" {
			return nil, ErrPasskeyExists
		}
		return nil, fmt.Errorf("auth: insert passkey: %w", err)
	}
	return out, nil
}

// usePasskey records a sign-in: the new signature counter, the backup state
// the authenticator reported, and the time.
func usePasskey(ctx context.Context, tx pgx.Tx, id uuid.UUID, signCount int64, backupState bool) error {
	if _, err := tx.Exec(ctx, `UPDATE user_passkeys SET sign_count = $2, backup_state = backup_eligible AND $3,
		last_used_at = now() WHERE id = $1`, id, signCount, backupState); err != nil {
		return fmt.Errorf("auth: record passkey use: %w", err)
	}
	return nil
}

// renamePasskey renames one of userID's passkeys; another account's or an
// unknown one is ErrPasskeyNotFound.
func renamePasskey(ctx context.Context, tx pgx.Tx, userID, id uuid.UUID, name string) (*passkeyRow, error) {
	r, err := scanPasskey(tx.QueryRow(ctx, `UPDATE user_passkeys SET name = $3 WHERE id = $1 AND user_id = $2 RETURNING `+passkeyColumns,
		id, userID, name))
	if err != nil {
		return nil, fmt.Errorf("auth: rename passkey: %w", err)
	}
	if r == nil {
		return nil, ErrPasskeyNotFound
	}
	return r, nil
}

// deletePasskey deletes one of userID's passkeys and returns it; another
// account's or an unknown one is ErrPasskeyNotFound.
func deletePasskey(ctx context.Context, tx pgx.Tx, userID, id uuid.UUID) (*passkeyRow, error) {
	r, err := scanPasskey(tx.QueryRow(ctx, `DELETE FROM user_passkeys WHERE id = $1 AND user_id = $2 RETURNING `+passkeyColumns, id, userID))
	if err != nil {
		return nil, fmt.Errorf("auth: delete passkey: %w", err)
	}
	if r == nil {
		return nil, ErrPasskeyNotFound
	}
	return r, nil
}

// deletePasskeys deletes every passkey of an account and reports how many.
func deletePasskeys(ctx context.Context, db database.DBTX, userID uuid.UUID) (int64, error) {
	tag, err := db.Exec(ctx, `DELETE FROM user_passkeys WHERE user_id = $1`, userID)
	if err != nil {
		return 0, fmt.Errorf("auth: delete passkeys: %w", err)
	}
	return tag.RowsAffected(), nil
}
