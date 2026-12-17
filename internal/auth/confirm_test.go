package auth

import (
	"errors"
	"testing"
	"time"
)

// ConfirmStaffAction is the step-up of a restore (ADR-0042): the password
// and a fresh authenticator code of an account with 2FA, never a recovery
// code, and a code only once.
func TestConfirmStaffAction(t *testing.T) {
	e := newEnv(t)
	e.activeUser("ops@example.com")
	pair := e.login("ops@example.com", goodPassword)
	p := e.principal(pair)
	ctx := ctxFrom(nextIP())

	if err := e.svc.ConfirmStaffAction(ctx, p, goodPassword, "123456"); !errors.Is(err, ErrMFANotEnabled) {
		t.Fatalf("without 2FA: %v", err)
	}
	setup, err := e.svc.SetupMFA(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	recovery, err := e.svc.EnableMFA(ctx, p, goodPassword, totpFor(t, setup, e.now()))
	if err != nil {
		t.Fatal(err)
	}
	p = e.principal(pair)
	e.advance(30 * time.Second)
	code := totpFor(t, setup, e.now())

	if err := e.svc.ConfirmStaffAction(ctx, p, "not the password", code); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("wrong password: %v", err)
	}
	if err := e.svc.ConfirmStaffAction(ctx, p, goodPassword, "000000"); !errors.Is(err, ErrInvalidMFACode) {
		t.Fatalf("wrong code: %v", err)
	}
	if err := e.svc.ConfirmStaffAction(ctx, p, goodPassword, recovery[0]); !errors.Is(err, ErrInvalidMFACode) {
		t.Fatalf("a recovery code must not confirm: %v", err)
	}
	if err := e.svc.ConfirmStaffAction(ctx, p, goodPassword, code); err != nil {
		t.Fatalf("confirm: %v", err)
	}
	if err := e.svc.ConfirmStaffAction(ctx, p, goodPassword, code); !errors.Is(err, ErrInvalidMFACode) {
		t.Fatalf("the same code twice: %v", err)
	}
	e.advance(30 * time.Second)
	if err := e.svc.ConfirmStaffAction(ctx, p, goodPassword, totpFor(t, setup, e.now())); err != nil {
		t.Fatalf("next step: %v", err)
	}

	// A signed-out session cannot confirm anything.
	if err := e.svc.Logout(ctx, p); err != nil {
		t.Fatal(err)
	}
	e.advance(30 * time.Second)
	if err := e.svc.ConfirmStaffAction(ctx, p, goodPassword, totpFor(t, setup, e.now())); err == nil {
		t.Fatal("confirmed for a session that was signed out")
	}
}
