package users_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/users"
)

func TestValidDisplayName(t *testing.T) {
	if got, err := users.ValidDisplayName("  Rahim Uddin ", "name"); err != nil || got != "Rahim Uddin" {
		t.Fatalf("valid: %q %v", got, err)
	}
	if got, err := users.ValidDisplayName(strings.Repeat("ক", 100), "name"); err != nil || got == "" {
		t.Fatalf("100 Bangla letters: %v", err)
	}
	for _, bad := range []string{"", "   ", strings.Repeat("x", 101), "bad\x07bell", "line\nbreak"} {
		var ve *users.ValidationError
		if _, err := users.ValidDisplayName(bad, "name"); !errors.As(err, &ve) || ve.Fields[0].Field != "name" {
			t.Fatalf("%q: %v", bad, err)
		}
	}
}

func TestCreateActive(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	if _, err := users.CreateActive(ctx, pool, users.NewAccount{Email: "nopw@example.com", PasswordHash: users.NoPassword}); err == nil {
		t.Fatal("an active account without a password")
	}
	u, err := users.CreateActive(ctx, pool, users.NewAccount{Email: "made@example.com", PasswordHash: testHash, DisplayName: "Made"})
	if err != nil {
		t.Fatal(err)
	}
	if u.Status != users.StatusActive || !u.EmailVerified() || u.PasswordHash != testHash || u.Kind != users.KindEmail ||
		u.Profile.DisplayName == nil || *u.Profile.DisplayName != "Made" || u.Profile.Locale != "en" {
		t.Fatalf("created: %+v", u)
	}
	if _, err := users.CreateActive(ctx, pool, users.NewAccount{Email: "made@example.com", PasswordHash: testHash}); !errors.Is(err, users.ErrEmailTaken) {
		t.Fatalf("duplicate: %v", err)
	}
	// Confirming the address again changes nothing.
	if err := users.MarkEmailVerified(ctx, pool, u.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := users.GetByID(ctx, pool, u.ID); got.Status != users.StatusActive || !got.EmailVerifiedAt.Equal(*u.EmailVerifiedAt) {
		t.Fatalf("verified again: %+v", got)
	}
	// Plain Create still makes a pending, unconfirmed account.
	if p, err := users.Create(ctx, pool, "pending@example.com", testHash); err != nil || p.Status != users.StatusPendingVerification || p.EmailVerified() {
		t.Fatalf("pending: %+v %v", p, err)
	}
	plain, err := users.CreateActive(ctx, pool, users.NewAccount{Email: "plain@example.com", PasswordHash: testHash})
	if err != nil || plain.Profile.DisplayName != nil {
		t.Fatalf("without a name: %+v %v", plain, err)
	}
}
