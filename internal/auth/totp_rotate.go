package auth

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/platform/database"
)

// Rotation of AUTH_TOTP_ENCRYPTION_KEY (operator command
// `admin rotate-totp-key`, docs/operations/key-rotation.md). The key seals
// user_totp.secret_ciphertext (AES-256-GCM, the user ID as additional
// data). Rotation opens every row with the configured key and seals it again
// under the new one. A row that already opens under the new key (an earlier
// run that committed) is left alone, so running the command again is safe.

// KeyState says which key a stored ciphertext opens under.
type KeyState int

// Key states.
const (
	// KeyCurrent: the ciphertext opens under the configured key and is
	// sealed again under the new key.
	KeyCurrent KeyState = iota + 1
	// KeyNew: the ciphertext already opens under the new key.
	KeyNew
)

// ErrUnreadableCiphertext reports a stored ciphertext that opens under
// neither the configured nor the new key. It never carries key material or
// plaintext.
var ErrUnreadableCiphertext = errors.New("auth: stored ciphertext opens under neither the configured nor the new key")

// Reseal opens a TOTP secret sealed for userID with b (the configured key)
// and seals it again with to. If it does not open with b but opens with to,
// it is returned unchanged with KeyNew. Neither: ErrUnreadableCiphertext.
// The plaintext is cleared before Reseal returns.
func (b *SecretBox) Reseal(to *SecretBox, userID uuid.UUID, sealed []byte) ([]byte, KeyState, error) {
	if b == nil || to == nil {
		return nil, 0, errors.New("auth: reseal needs two secret boxes")
	}
	secret, err := b.Open(userID, sealed)
	if err != nil {
		probe, nerr := to.Open(userID, sealed)
		clear(probe)
		if nerr != nil {
			return nil, 0, ErrUnreadableCiphertext
		}
		return sealed, KeyNew, nil
	}
	defer clear(secret)
	out, err := to.Seal(userID, secret)
	if err != nil {
		return nil, 0, fmt.Errorf("auth: reseal: %w", err)
	}
	return out, KeyCurrent, nil
}

// TOTPRotation counts the rows of user_totp by the key they are sealed under.
type TOTPRotation struct {
	Rows int
	// Current rows open under the configured key (RotateTOTPKey re-seals them).
	Current int
	// New rows already open under the new key.
	New int
	// Unreadable rows open under neither key: rotation is refused.
	Unreadable int
}

// rotationPage bounds the rows read and written per statement.
const rotationPage = 1000

// LockTOTPForRotation blocks every concurrent write to user_totp (and
// SELECT ... FOR UPDATE) until tx ends; plain reads continue.
func LockTOTPForRotation(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, `LOCK TABLE user_totp IN EXCLUSIVE MODE`); err != nil {
		return fmt.Errorf("auth: lock user_totp: %w", err)
	}
	return nil
}

type sealedTOTP struct {
	userID uuid.UUID
	sealed []byte
}

// eachTOTPPage calls fn for every page of user_totp in user_id order.
func eachTOTPPage(ctx context.Context, db database.DBTX, fn func([]sealedTOTP) error) error {
	after := uuid.Nil
	for {
		rows, err := db.Query(ctx, `SELECT user_id, secret_ciphertext FROM user_totp
			WHERE user_id > $1 ORDER BY user_id LIMIT $2`, after, rotationPage)
		if err != nil {
			return fmt.Errorf("auth: read user_totp: %w", err)
		}
		page, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (sealedTOTP, error) {
			var s sealedTOTP
			err := r.Scan(&s.userID, &s.sealed)
			return s, err
		})
		if err != nil {
			return fmt.Errorf("auth: read user_totp: %w", err)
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
		after = page[len(page)-1].userID
	}
}

// PlanTOTPRotation opens every row of user_totp and counts it by key. It
// writes nothing. Lock the table first (LockTOTPForRotation) when the plan
// must still hold for RotateTOTPKey in the same transaction.
func PlanTOTPRotation(ctx context.Context, db database.DBTX, from, to *SecretBox) (TOTPRotation, error) {
	var r TOTPRotation
	err := eachTOTPPage(ctx, db, func(page []sealedTOTP) error {
		for _, row := range page {
			r.Rows++
			_, state, err := from.Reseal(to, row.userID, row.sealed)
			switch {
			case errors.Is(err, ErrUnreadableCiphertext):
				r.Unreadable++
			case err != nil:
				return err
			case state == KeyCurrent:
				r.Current++
			default:
				r.New++
			}
		}
		return nil
	})
	return r, err
}

// RotateTOTPKey re-seals every row of user_totp that opens under from with
// to, inside tx, and leaves rows already under to unchanged. It fails with
// ErrUnreadableCiphertext (after which tx must be rolled back) if a row opens
// under neither. Call LockTOTPForRotation first.
func RotateTOTPKey(ctx context.Context, tx pgx.Tx, from, to *SecretBox) (TOTPRotation, error) {
	var r TOTPRotation
	err := eachTOTPPage(ctx, tx, func(page []sealedTOTP) error {
		ids := make([]uuid.UUID, 0, len(page))
		sealed := make([][]byte, 0, len(page))
		for _, row := range page {
			r.Rows++
			out, state, err := from.Reseal(to, row.userID, row.sealed)
			if err != nil {
				r.Unreadable++
				return err
			}
			if state == KeyNew {
				r.New++
				continue
			}
			r.Current++
			ids = append(ids, row.userID)
			sealed = append(sealed, out)
		}
		if len(ids) == 0 {
			return nil
		}
		tag, err := tx.Exec(ctx, `UPDATE user_totp t SET secret_ciphertext = v.sealed
			FROM unnest($1::uuid[], $2::bytea[]) AS v(user_id, sealed) WHERE t.user_id = v.user_id`, ids, sealed)
		if err != nil {
			return fmt.Errorf("auth: re-seal user_totp: %w", err)
		}
		if tag.RowsAffected() != int64(len(ids)) {
			return fmt.Errorf("auth: re-seal user_totp: %d of %d rows updated", tag.RowsAffected(), len(ids))
		}
		return nil
	})
	return r, err
}
