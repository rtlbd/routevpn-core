package cards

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

var (
	oldSecret   = bytes.Repeat([]byte{1}, 32)
	newSecret   = bytes.Repeat([]byte{2}, 32)
	otherSecret = bytes.Repeat([]byte{3}, 32)
)

// stored returns a card's hash and sealed number under secret.
func stored(t *testing.T, secret []byte, id uuid.UUID, number string) (hash, sealed []byte) {
	t.Helper()
	key, err := DeriveKey(secret)
	if err != nil {
		t.Fatal(err)
	}
	aead, err := newSealer(key)
	if err != nil {
		t.Fatal(err)
	}
	if sealed, err = sealNumber(aead, id, number); err != nil {
		t.Fatal(err)
	}
	return numberHash(key, number), sealed
}

func opens(t *testing.T, secret []byte, id uuid.UUID, hash, sealed []byte) (string, bool) {
	t.Helper()
	key, _ := DeriveKey(secret)
	aead, _ := newSealer(key)
	n, err := openNumber(aead, id, sealed)
	return n, err == nil && bytes.Equal(numberHash(key, n), hash)
}

func TestRekeyRoundTrip(t *testing.T) {
	r, err := NewRekeyer(oldSecret, newSecret)
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.New()
	number, _ := newNumber()
	hash, sealed := stored(t, oldSecret, id, number)

	h2, s2, rotated, err := r.Rekey(id, hash, sealed)
	if err != nil || !rotated {
		t.Fatalf("rekey: rotated %v, %v", rotated, err)
	}
	if got, ok := opens(t, newSecret, id, h2, s2); !ok || got != number {
		t.Fatal("re-keyed card does not open under the new secret")
	}
	if _, ok := opens(t, oldSecret, id, h2, s2); ok {
		t.Fatal("re-keyed card still opens under the old secret")
	}
	if bytes.Contains(s2, []byte(number)) || len(s2) != sealedLen {
		t.Fatal("sealed number is malformed or contains the number")
	}
	// The card binding survives rotation.
	if _, ok := opens(t, newSecret, uuid.New(), h2, s2); ok {
		t.Fatal("re-keyed number opens for another card")
	}
	// Already rotated: unchanged.
	h3, s3, rotated, err := r.Rekey(id, h2, s2)
	if err != nil || rotated || !bytes.Equal(h3, h2) || !bytes.Equal(s3, s2) {
		t.Fatalf("second rekey: rotated %v, %v", rotated, err)
	}
}

func TestRekeyRejectsUnreadable(t *testing.T) {
	r, err := NewRekeyer(oldSecret, newSecret)
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.New()
	number, _ := newNumber()
	hash, sealed := stored(t, oldSecret, id, number)
	fHash, fSealed := stored(t, otherSecret, id, number)
	_, movedSealed := stored(t, oldSecret, uuid.New(), number)
	other, _ := newNumber()
	otherHash, _ := stored(t, oldSecret, id, other)
	newHash, _ := stored(t, newSecret, id, number)
	tampered := bytes.Clone(sealed)
	tampered[20] ^= 1
	for name, c := range map[string][2][]byte{
		"wrong secret":               {fHash, fSealed},
		"moved from another card":    {hash, movedSealed},
		"hash of another number":     {otherHash, sealed},
		"new hash with old sealed":   {newHash, sealed},
		"tampered":                   {hash, tampered},
		"short":                      {hash, sealed[:10]},
		"old hash, sealed under new": {hash, func() []byte { _, s := stored(t, newSecret, id, number); return s }()},
	} {
		h, s, rotated, err := r.Rekey(id, c[0], c[1])
		if !errors.Is(err, ErrRekey) || h != nil || s != nil || rotated {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if strings.Contains(err.Error(), number) {
			t.Errorf("%s: number in the error", name)
		}
	}
	if _, err := NewRekeyer(make([]byte, 16), newSecret); err == nil {
		t.Error("short secret accepted")
	}
}

func TestRotateKeyDatabase(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	var planID, live, removed uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO plans (code, name, duration_days, device_limit) VALUES ('cards', 'Cards', 30, 1) RETURNING id`).
		Scan(&planID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO card_batches (name, plan_id, count, approved_at) VALUES ('Live', $1, 10000, now()) RETURNING id`,
		planID).Scan(&live); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO card_batches (name, plan_id, count, approved_at, removed_at, remove_reason)
		VALUES ('Gone', $1, 10, now(), now(), 'test') RETURNING id`, planID).Scan(&removed); err != nil {
		t.Fatal(err)
	}

	type card struct {
		id     uuid.UUID
		number string
	}
	var sealedCards []card
	insert := func(batch uuid.UUID, serial int, secret []byte) {
		t.Helper()
		id := uuid.New()
		number, _ := newNumber()
		var hash, sealed []byte
		if secret != nil {
			hash, sealed = stored(t, secret, id, number)
			sealedCards = append(sealedCards, card{id, number})
		} else {
			// Made before 00031: only a hash (under the old secret).
			hash, _ = stored(t, oldSecret, id, number)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO cards (id, batch_id, code_hash, code_hint, serial, code_sealed) VALUES ($1, $2, $3, $4, $5, $6)`,
			id, batch, hash, hint(number), serial, sealed); err != nil {
			t.Fatal(err)
		}
	}
	// More cards than one page.
	n := rotationPage + 5
	for i := 1; i <= n; i++ {
		secret := oldSecret
		if i == 2 {
			secret = newSecret // as if an earlier run had re-keyed it
		}
		insert(live, i, secret)
	}
	insert(live, n+1, nil)
	insert(removed, 1, nil)
	insert(removed, 2, oldSecret)

	r, err := NewRekeyer(oldSecret, newSecret)
	if err != nil {
		t.Fatal(err)
	}
	want := KeyRotation{Cards: n + 3, Current: n, New: 1, Unsealed: 2, UnsealedLive: 1}
	plan, err := PlanKeyRotation(ctx, pool, r)
	if err != nil || plan != want {
		t.Fatalf("plan %+v, %v; want %+v", plan, err, want)
	}
	wrong, _ := NewRekeyer(otherSecret, newSecret)
	if p, err := PlanKeyRotation(ctx, pool, wrong); err != nil || p.Unreadable != n || p.New != 1 {
		t.Fatalf("plan with a wrong secret %+v, %v", p, err)
	}

	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if err := LockForKeyRotation(ctx, tx); err != nil {
			return err
		}
		got, err := RotateKey(ctx, tx, r)
		if err == nil && got != want {
			t.Errorf("rotated %+v, want %+v", got, want)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for _, c := range sealedCards {
		var hash, sealed []byte
		if err := pool.QueryRow(ctx, `SELECT code_hash, code_sealed FROM cards WHERE id = $1`, c.id).Scan(&hash, &sealed); err != nil {
			t.Fatal(err)
		}
		if got, ok := opens(t, newSecret, c.id, hash, sealed); !ok || got != c.number {
			t.Fatalf("card %s does not open under the new secret", c.id)
		}
		if _, ok := opens(t, oldSecret, c.id, hash, sealed); ok {
			t.Fatalf("card %s still opens under the old secret", c.id)
		}
		// Looked up by number under the new card key, as activation does.
		key, _ := DeriveKey(newSecret)
		var found uuid.UUID
		if err := pool.QueryRow(ctx, `SELECT id FROM cards WHERE code_hash = $1`, numberHash(key, c.number)).Scan(&found); err != nil || found != c.id {
			t.Fatalf("lookup by number: %v %v", found, err)
		}
	}

	again, err := PlanKeyRotation(ctx, pool, r)
	if err != nil || again != (KeyRotation{Cards: n + 3, New: n + 1, Unsealed: 2, UnsealedLive: 1}) {
		t.Fatalf("plan after rotation %+v, %v", again, err)
	}

	// A card that cannot be re-keyed fails the rotation.
	if _, err := pool.Exec(ctx, `UPDATE cards SET code_sealed = (SELECT code_sealed FROM cards WHERE id = $2) WHERE id = $1`,
		sealedCards[0].id, sealedCards[1].id); err != nil {
		t.Fatal(err)
	}
	back, _ := NewRekeyer(newSecret, oldSecret)
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		_, err := RotateKey(ctx, tx, back)
		return err
	})
	if !errors.Is(err, ErrRekey) {
		t.Fatalf("rotation over a moved sealed number: %v", err)
	}
}
