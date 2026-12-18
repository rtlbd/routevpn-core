package cards_test

import (
	"context"
	"crypto/rand"
	"testing"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
)

// plantPasskey stores a passkey for the account directly.
func (f *fixture) plantPasskey(userID uuid.UUID) {
	f.t.Helper()
	cid := make([]byte, 32)
	pub := make([]byte, 77)
	_, _ = rand.Read(cid)
	_, _ = rand.Read(pub)
	if _, err := f.pool.Exec(context.Background(), `INSERT INTO user_passkeys (user_id, credential_id, public_key, name)
		VALUES ($1, $2, $3, 'phone')`, userID, cid, pub); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) passkeys(userID uuid.UUID) int {
	f.t.Helper()
	var n int
	if err := f.pool.QueryRow(context.Background(), `SELECT count(*) FROM user_passkeys WHERE user_id = $1`, userID).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

// A card reset removes the account's passkeys with its sessions: the
// person who lost the phone may have lost the passkey with it (ADR-0043).
func TestResetRemovesPasskeys(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	_, numbers := f.batch(1)
	first, err := f.svc.Activate(f.ctx(), numbers[0], device(t))
	if err != nil {
		t.Fatal(err)
	}
	f.plantPasskey(first.UserID)
	f.plantPasskey(first.UserID)
	if _, err := f.svc.AdminResetByID(ctx, f.boss, first.CardID, "lost phone"); err != nil {
		t.Fatal(err)
	}
	if n := f.passkeys(first.UserID); n != 0 {
		t.Fatalf("%d passkeys after the reset", n)
	}
	var (
		actor  uuid.UUID
		reason string
		count  int
	)
	if err := f.pool.QueryRow(ctx, `SELECT actor_id, metadata->>'reason', (metadata->>'count')::int FROM audit_logs
		WHERE action = 'auth.passkeys_removed' AND target_id = $1`, first.UserID.String()).Scan(&actor, &reason, &count); err != nil {
		t.Fatal(err)
	}
	if actor != f.boss.UserID || reason != "card_reset" || count != 2 {
		t.Fatalf("audit: actor %s reason %q count %d", actor, reason, count)
	}
	// Without passkeys nothing is recorded.
	if _, err := f.svc.Activate(f.ctx(), numbers[0], device(t)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AdminResetByID(ctx, f.boss, first.CardID, "lost again"); err != nil {
		t.Fatal(err)
	}
	var n int
	_ = f.pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action = 'auth.passkeys_removed'`).Scan(&n)
	if n != 1 {
		t.Fatalf("%d passkeys_removed events", n)
	}
}

// AccountCardMatches re-checks a card account before it manages its
// passkeys: only a number of a card that account redeemed matches.
func TestAccountCardMatches(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	_, numbers := f.batch(4)
	a, err := f.svc.Activate(f.ctx(), numbers[0], device(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Redeem(f.ctx(), &authctx.Principal{UserID: a.UserID}, numbers[1]); err != nil {
		t.Fatal(err)
	}
	b, err := f.svc.Activate(f.ctx(), numbers[2], device(t))
	if err != nil {
		t.Fatal(err)
	}
	email := f.emailUser()
	if _, err := f.svc.Redeem(f.ctx(), &authctx.Principal{UserID: email}, numbers[3]); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		user  uuid.UUID
		input string
		want  bool
	}{
		{a.UserID, numbers[0], true},
		{a.UserID, " " + numbers[0] + "\n", true}, // as ParseNumber reads it
		{a.UserID, numbers[1], true},              // a card it renewed with
		{a.UserID, numbers[2], false},
		{b.UserID, numbers[0], false},
		{email, numbers[3], false}, // an e-mail account confirms with its password
		{a.UserID, "", false},
		{a.UserID, "not a number", false},
		{uuid.New(), numbers[0], false},
	} {
		got, err := f.svc.AccountCardMatches(ctx, tc.user, tc.input)
		if err != nil || got != tc.want {
			t.Errorf("AccountCardMatches(%q) = %v, %v; want %v", tc.input, got, err, tc.want)
		}
	}
}
