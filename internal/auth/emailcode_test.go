package auth

import (
	"context"
	"errors"
	"regexp"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/platform/mail"
	"github.com/rtlbd/routevpn-core/internal/users"
)

var codeInMail = regexp.MustCompile(`\b(\d{6})\b`)

func mailedCode(t *testing.T, msgs []mail.Message, to string) string {
	t.Helper()
	if len(msgs) != 1 || msgs[0].To != to {
		t.Fatalf("want one mail to %s, got %+v", to, msgs)
	}
	got := codeInMail.FindStringSubmatch(msgs[0].Text)
	if got == nil {
		t.Fatalf("no code in %q", msgs[0].Text)
	}
	return got[1]
}

func otherCode(code string) string {
	b := []byte(code)
	b[0] = '0' + (b[0]-'0'+1)%10
	return string(b)
}

func TestLoginCodeCreatesAndSignsIn(t *testing.T) {
	e := newEnv(t)
	ctx := ctxFrom(nextIP())
	if err := e.svc.RequestLoginCode(ctx, " New@Example.com "); err != nil {
		t.Fatal(err)
	}
	// The job carries the address only; the code is made when it is sent.
	var payload string
	_ = e.pool.QueryRow(ctx, `SELECT payload::text FROM jobs WHERE kind = $1`, KindSendLoginCode).Scan(&payload)
	if payload != `{"email": "new@example.com"}` {
		t.Fatalf("payload = %s", payload)
	}
	code := mailedCode(t, e.deliver(), "new@example.com")

	pair, err := e.svc.VerifyLoginCode(ctx, "new@example.com", code)
	if err != nil {
		t.Fatal(err)
	}
	p := e.principal(pair)
	u, err := users.GetByID(ctx, e.pool, p.UserID)
	if err != nil || u.Status != users.StatusActive || !u.EmailVerified() || u.Kind != users.KindEmail || u.PasswordHash != users.NoPassword {
		t.Fatalf("new account %+v %v", u, err)
	}
	roles, _ := admin.Repository{}.UserRoles(ctx, e.pool, u.ID)
	if len(roles) != 1 || roles[0] != admin.RoleCustomer {
		t.Fatalf("roles %v", roles)
	}
	// Single use.
	if _, err := e.svc.VerifyLoginCode(ctx, "new@example.com", code); !errors.Is(err, ErrInvalidLoginCode) {
		t.Fatalf("reused code: %v", err)
	}
	// The next sign-in reaches the same account.
	if err := e.svc.RequestLoginCode(ctxFrom(nextIP()), "new@example.com"); err != nil {
		t.Fatal(err)
	}
	again, err := e.svc.VerifyLoginCode(ctx, "new@example.com", mailedCode(t, e.deliver(), "new@example.com"))
	if err != nil || e.principal(again).UserID != u.ID {
		t.Fatalf("second sign-in: %v", err)
	}
	var method string
	if err := e.pool.QueryRow(ctx, `SELECT metadata->>'method' FROM audit_logs WHERE action = 'auth.login_succeeded'
		AND actor_id = $1 ORDER BY id LIMIT 1`, u.ID).Scan(&method); err != nil || method != SignInMethodEmailCode {
		t.Fatalf("sign-in audit: method %q, %v", method, err)
	}
}

func TestLoginCodeExistingPasswordAccount(t *testing.T) {
	e := newEnv(t)
	id := e.activeUser("pat@example.com")
	ctx := ctxFrom(nextIP())
	if err := e.svc.RequestLoginCode(ctx, "pat@example.com"); err != nil {
		t.Fatal(err)
	}
	pair, err := e.svc.VerifyLoginCode(ctx, "pat@example.com", mailedCode(t, e.deliver(), "pat@example.com"))
	if err != nil || e.principal(pair).UserID != id {
		t.Fatalf("code sign-in to a password account: %v", err)
	}
	// The password still works.
	e.login("pat@example.com", goodPassword)
}

func TestLoginCodeAttemptsAndReplacement(t *testing.T) {
	e := newEnv(t)
	ctx := ctxFrom(nextIP())
	_ = e.svc.RequestLoginCode(ctx, "guess@example.com")
	first := mailedCode(t, e.deliver(), "guess@example.com")
	_ = e.svc.RequestLoginCode(ctx, "guess@example.com")
	second := mailedCode(t, e.deliver(), "guess@example.com")
	if first != second {
		// A new code replaces the previous one.
		if _, err := e.svc.VerifyLoginCode(ctx, "guess@example.com", first); !errors.Is(err, ErrInvalidLoginCode) {
			t.Fatalf("replaced code: %v", err)
		}
	}
	// Five wrong guesses use the code up, so the right one no longer works.
	for range loginCodeMaxAttempts {
		if _, err := e.svc.VerifyLoginCode(ctx, "guess@example.com", otherCode(second)); !errors.Is(err, ErrInvalidLoginCode) {
			t.Fatalf("wrong code: %v", err)
		}
	}
	if _, err := e.svc.VerifyLoginCode(ctx, "guess@example.com", second); err == nil {
		t.Fatal("the code still worked after 5 wrong attempts")
	}
	if _, err := users.GetByEmail(ctx, e.pool, "guess@example.com"); !errors.Is(err, users.ErrNotFound) {
		t.Fatalf("an account was created without a correct code: %v", err)
	}
}

func TestLoginCodeExpires(t *testing.T) {
	e := newEnv(t)
	ctx := ctxFrom(nextIP())
	_ = e.svc.RequestLoginCode(ctx, "late@example.com")
	code := mailedCode(t, e.deliver(), "late@example.com")
	if _, err := e.pool.Exec(ctx, `UPDATE email_login_codes SET created_at = now() - interval '20 minutes',
		expires_at = now() - interval '1 second' WHERE email = 'late@example.com'`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.VerifyLoginCode(ctx, "late@example.com", code); !errors.Is(err, ErrInvalidLoginCode) {
		t.Fatalf("expired code: %v", err)
	}
}

func TestNoLoginCodeForStaff(t *testing.T) {
	e := newEnv(t)
	staff(t, e, "boss@example.com", admin.RoleSuperadmin)
	e.deliver()
	ctx := ctxFrom(nextIP())
	// Same answer as for anyone else, but no code is sent.
	if err := e.svc.RequestLoginCode(ctx, "boss@example.com"); err != nil {
		t.Fatal(err)
	}
	if msgs := e.deliver(); len(msgs) != 0 {
		t.Fatalf("a code was sent to a staff account: %+v", msgs)
	}
	var n int
	_ = e.pool.QueryRow(ctx, `SELECT count(*) FROM email_login_codes WHERE email = 'boss@example.com'`).Scan(&n)
	if n != 0 {
		t.Fatal("a code was stored for a staff account")
	}
}

func TestLoginCodeInputChecks(t *testing.T) {
	e := newEnv(t)
	ctx := ctxFrom(nextIP())
	var ve *users.ValidationError
	for _, bad := range []string{"not-an-address", "card-x@card.invalid"} {
		if err := e.svc.RequestLoginCode(ctx, bad); !errors.As(err, &ve) {
			t.Errorf("RequestLoginCode(%q) = %v, want a validation error", bad, err)
		}
	}
	for _, code := range []string{"", "12345", "1234567", "abcdef"} {
		if _, err := e.svc.VerifyLoginCode(ctx, "x@example.com", code); !errors.Is(err, ErrInvalidLoginCode) {
			t.Errorf("VerifyLoginCode(%q) = %v", code, err)
		}
	}
	// Requests per address are limited.
	var limited bool
	for range 6 {
		if err := e.svc.RequestLoginCode(ctxFrom(nextIP()), "many@example.com"); err != nil {
			var rl *RateLimitError
			if !errors.As(err, &rl) {
				t.Fatal(err)
			}
			limited = true
		}
	}
	if !limited {
		t.Fatal("6 code requests for one address in an hour were not limited")
	}
}

// Two first sign-ins for the same new address can both find no account;
// the second one's insert then fails. The failure must not abort the
// transaction that used up its code: it is answered "ask for a new code"
// and the code stays used.
func TestLoginCodeAccountCreatedConcurrently(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	const email = "race@example.com"
	if _, err := users.Create(ctx, e.pool, email, users.NoPassword); err != nil {
		t.Fatal(err)
	}
	err := pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
		if _, err := createInSavepoint(ctx, tx, email); !errors.Is(err, users.ErrEmailTaken) {
			t.Fatalf("second create: %v, want ErrEmailTaken", err)
		}
		// The transaction is still usable after the unique violation
		// (without the savepoint: "current transaction is aborted").
		var n int
		return tx.QueryRow(ctx, `SELECT count(*) FROM users WHERE email = $1`, email).Scan(&n)
	})
	if err != nil {
		t.Fatalf("transaction after a concurrent create: %v", err)
	}
	var count int
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM users WHERE email = $1`, email).Scan(&count); err != nil || count != 1 {
		t.Fatalf("accounts for %s: %d %v", email, count, err)
	}
}
