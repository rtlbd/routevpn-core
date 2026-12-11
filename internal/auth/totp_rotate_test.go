package auth

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
)

func rotationBoxes(t *testing.T) (oldBox, newBox, otherBox *SecretBox) {
	t.Helper()
	var err error
	for i, b := range []**SecretBox{&oldBox, &newBox, &otherBox} {
		if *b, err = NewSecretBox(bytes.Repeat([]byte{byte(i + 1)}, 32)); err != nil {
			t.Fatal(err)
		}
	}
	return oldBox, newBox, otherBox
}

func TestResealRoundTrip(t *testing.T) {
	oldBox, newBox, _ := rotationBoxes(t)
	user := uuid.New()
	secret := []byte("totp-plaintext-20by!")
	sealed, err := oldBox.Seal(user, secret)
	if err != nil {
		t.Fatal(err)
	}

	out, state, err := oldBox.Reseal(newBox, user, sealed)
	if err != nil || state != KeyCurrent {
		t.Fatalf("reseal: state %v, %v", state, err)
	}
	if bytes.Equal(out, sealed) || bytes.Contains(out, secret) {
		t.Fatal("resealed ciphertext is unchanged or contains the plaintext")
	}
	if got, err := newBox.Open(user, out); err != nil || !bytes.Equal(got, secret) {
		t.Fatalf("open under the new key: %q, %v", got, err)
	}
	if _, err := oldBox.Open(user, out); err == nil {
		t.Fatal("a resealed secret still opens under the old key")
	}
	// The user binding survives rotation.
	if _, err := newBox.Open(uuid.New(), out); err == nil {
		t.Fatal("a resealed secret opens for another user")
	}

	// Already rotated: returned unchanged.
	again, state, err := oldBox.Reseal(newBox, user, out)
	if err != nil || state != KeyNew || !bytes.Equal(again, out) {
		t.Fatalf("second reseal: state %v, changed %v, %v", state, !bytes.Equal(again, out), err)
	}
}

func TestResealRejectsUnreadable(t *testing.T) {
	oldBox, newBox, otherBox := rotationBoxes(t)
	user := uuid.New()
	secret := []byte("totp-plaintext-20by!")
	foreign, _ := otherBox.Seal(user, secret)
	moved, _ := oldBox.Seal(uuid.New(), secret)
	tampered, _ := oldBox.Seal(user, secret)
	tampered[len(tampered)-1] ^= 1
	for name, sealed := range map[string][]byte{
		"wrong key":      foreign,
		"other user":     moved,
		"tampered":       tampered,
		"too short":      []byte("short"),
		"empty":          nil,
		"plaintext only": secret,
	} {
		out, _, err := oldBox.Reseal(newBox, user, sealed)
		if !errors.Is(err, ErrUnreadableCiphertext) || out != nil {
			t.Errorf("%s: %v (output %d bytes)", name, err, len(out))
			continue
		}
		if strings.Contains(err.Error(), string(secret)) {
			t.Errorf("%s: plaintext in the error", name)
		}
	}
	if _, _, err := oldBox.Reseal(nil, user, foreign); err == nil {
		t.Error("reseal without a target box")
	}
}

func TestRotateTOTPKeyDatabase(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	oldBox, newBox, otherBox := rotationBoxes(t)

	// More rows than one page, so paging is exercised.
	n := rotationPage + 7
	rows, err := pool.Query(ctx, `INSERT INTO users (email, password_hash)
		SELECT gen_random_uuid()::text || '@example.com', '!' FROM generate_series(1, $1) RETURNING id`, n)
	if err != nil {
		t.Fatal(err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil || len(ids) != n {
		t.Fatalf("%d users, %v", len(ids), err)
	}
	secrets := map[uuid.UUID][]byte{}
	sealed := make([][]byte, n)
	for i, id := range ids {
		secret, _ := NewTOTPSecret()
		box := oldBox
		if i == 3 {
			box = newBox // as if an earlier run had re-sealed it
		}
		if sealed[i], err = box.Seal(id, secret); err != nil {
			t.Fatal(err)
		}
		secrets[id] = secret
	}
	if _, err := pool.Exec(ctx, `INSERT INTO user_totp (user_id, secret_ciphertext) SELECT * FROM unnest($1::uuid[], $2::bytea[])`,
		ids, sealed); err != nil {
		t.Fatal(err)
	}

	plan, err := PlanTOTPRotation(ctx, pool, oldBox, newBox)
	if err != nil || plan != (TOTPRotation{Rows: n, Current: n - 1, New: 1}) {
		t.Fatalf("plan %+v, %v", plan, err)
	}
	// A wrong configured key: everything unreadable except the row already
	// under the new key.
	if p, err := PlanTOTPRotation(ctx, pool, otherBox, newBox); err != nil || p.Unreadable != n-1 || p.New != 1 {
		t.Fatalf("plan with a wrong key %+v, %v", p, err)
	}

	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if err := LockTOTPForRotation(ctx, tx); err != nil {
			return err
		}
		r, err := RotateTOTPKey(ctx, tx, oldBox, newBox)
		if err == nil && r != plan {
			t.Errorf("rotated %+v, planned %+v", r, plan)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	rows, err = pool.Query(ctx, `SELECT user_id, secret_ciphertext FROM user_totp`)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (sealedTOTP, error) {
		var s sealedTOTP
		err := r.Scan(&s.userID, &s.sealed)
		return s, err
	})
	if err != nil || len(stored) != n {
		t.Fatalf("%d rows, %v", len(stored), err)
	}
	for _, s := range stored {
		if got, err := newBox.Open(s.userID, s.sealed); err != nil || !bytes.Equal(got, secrets[s.userID]) {
			t.Fatalf("user %s under the new key: %v", s.userID, err)
		}
		if _, err := oldBox.Open(s.userID, s.sealed); err == nil {
			t.Fatalf("user %s still opens under the old key", s.userID)
		}
	}

	// Running again changes nothing.
	if p, err := PlanTOTPRotation(ctx, pool, oldBox, newBox); err != nil || p != (TOTPRotation{Rows: n, New: n}) {
		t.Fatalf("plan after rotation %+v, %v", p, err)
	}

	// An unreadable row makes the rotation fail; the caller rolls back.
	var victim uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT user_id FROM user_totp ORDER BY user_id LIMIT 1`).Scan(&victim); err != nil {
		t.Fatal(err)
	}
	foreign, _ := otherBox.Seal(victim, secrets[victim])
	if _, err := pool.Exec(ctx, `UPDATE user_totp SET secret_ciphertext = $2 WHERE user_id = $1`, victim, foreign); err != nil {
		t.Fatal(err)
	}
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		_, err := RotateTOTPKey(ctx, tx, newBox, oldBox)
		return err
	})
	if !errors.Is(err, ErrUnreadableCiphertext) {
		t.Fatalf("rotation over an unreadable row: %v", err)
	}
}
