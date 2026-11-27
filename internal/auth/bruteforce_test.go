package auth

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/users"
)

// Phase 7 security review: the per-account limits must hold under
// concurrency and across many client addresses, and two-factor enrolment
// must not be possible without proof of the inbox and the password.

// enableMFA enrols a fresh authenticator for an active account and returns
// its setup.
func (e *env) enableMFA(email string) *MFASetup {
	e.t.Helper()
	p := e.principal(e.login(email, goodPassword))
	ctx := ctxFrom(nextIP())
	setup, err := e.svc.SetupMFA(ctx, p)
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.svc.EnableMFA(ctx, p, goodPassword, totpFor(e.t, setup, e.now())); err != nil {
		e.t.Fatal(err)
	}
	e.advance(30 * time.Second) // the enabling code's step is spent
	return setup
}

func (e *env) challenge(email string) string {
	e.t.Helper()
	res, err := e.svc.Login(ctxFrom(nextIP()), email, goodPassword)
	if err != nil || !res.MFARequired {
		e.t.Fatalf("login %s: %+v %v", email, res, err)
	}
	return res.MFAToken
}

func TestConcurrentLoginFailuresAreCapped(t *testing.T) {
	e := newEnv(t)
	e.activeUser("eve@example.com")
	const n = 40
	var wg sync.WaitGroup
	var mu sync.Mutex
	checked, limited := 0, 0
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		ip := nextIP() // a distinct client address per attempt
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := e.svc.Login(ctxFrom(ip), "eve@example.com", "wrong password here")
			var rl *RateLimitError
			mu.Lock()
			defer mu.Unlock()
			switch {
			case errors.Is(err, ErrInvalidCredentials):
				checked++
			case errors.As(err, &rl):
				limited++
			default:
				t.Errorf("unexpected: %v", err)
			}
		}()
	}
	close(start)
	wg.Wait()
	if checked != int(ruleLoginFailures.Limit) || limited != n-checked {
		t.Fatalf("passwords checked %d (limit %d), rate limited %d", checked, ruleLoginFailures.Limit, limited)
	}
}

func TestMFAGuessesAreCappedPerAccount(t *testing.T) {
	e := newEnv(t)
	e.activeUser("fay@example.com")
	setup := e.enableMFA("fay@example.com")

	spare := e.challenge("fay@example.com")
	// Wrong guesses over fresh challenges and fresh addresses all count
	// against the account.
	for guessed := 0; guessed < int(ruleMFAFailuresUser.Limit); {
		c := e.challenge("fay@example.com")
		for i := 0; i < maxChallengeAttempts && guessed < int(ruleMFAFailuresUser.Limit); i++ {
			if _, err := e.svc.VerifyMFA(ctxFrom(nextIP()), c, "000000"); !errors.Is(err, ErrInvalidMFACode) {
				t.Fatalf("guess %d: %v", guessed, err)
			}
			guessed++
		}
	}
	var rl *RateLimitError
	// Even the right code is refused now, on any challenge...
	if _, err := e.svc.VerifyMFA(ctxFrom(nextIP()), spare, totpFor(t, setup, e.now())); !errors.As(err, &rl) {
		t.Fatalf("verify after the limit: %v", err)
	}
	// ...and the right password gets no new challenge.
	if _, err := e.svc.Login(ctxFrom(nextIP()), "fay@example.com", goodPassword); !errors.As(err, &rl) {
		t.Fatalf("login after the limit: %v", err)
	}

	// A correct code within the limit resets the counter.
	e.activeUser("gus@example.com")
	gus := e.enableMFA("gus@example.com")
	c := e.challenge("gus@example.com")
	for i := 0; i < 3; i++ {
		_, _ = e.svc.VerifyMFA(ctxFrom(nextIP()), c, "000000")
	}
	if _, err := e.svc.VerifyMFA(ctxFrom(nextIP()), c, totpFor(t, gus, e.now())); err != nil {
		t.Fatal(err)
	}
	id, _ := users.GetByEmail(context.Background(), e.pool, "gus@example.com")
	e.lim.mu.Lock()
	left := e.lim.counts[ruleMFAFailuresUser.Name+"|user:"+id.ID.String()]
	e.lim.mu.Unlock()
	if left != 0 {
		t.Fatalf("counter after success: %d", left)
	}

	// An unknown or spent challenge is not counted against anyone.
	if _, err := e.svc.VerifyMFA(ctxFrom(nextIP()), c, "000000"); !errors.Is(err, ErrInvalidMFAToken) {
		t.Fatalf("spent challenge: %v", err)
	}
}

func TestConcurrentMFAGuessesAreCapped(t *testing.T) {
	e := newEnv(t)
	e.activeUser("hal@example.com")
	e.enableMFA("hal@example.com")
	const challenges = 6 // 30 guesses offered, 10 allowed
	var tokens []string
	for i := 0; i < challenges; i++ {
		tokens = append(tokens, e.challenge("hal@example.com"))
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	checked := 0
	start := make(chan struct{})
	for _, c := range tokens {
		for i := 0; i < maxChallengeAttempts; i++ {
			ip := nextIP()
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				_, err := e.svc.VerifyMFA(ctxFrom(ip), c, "000000")
				if errors.Is(err, ErrInvalidMFACode) {
					mu.Lock()
					checked++
					mu.Unlock()
				}
			}()
		}
	}
	close(start)
	wg.Wait()
	if checked != int(ruleMFAFailuresUser.Limit) {
		t.Fatalf("codes checked %d, limit %d", checked, ruleMFAFailuresUser.Limit)
	}
}

func TestMFAEnrolmentNeedsVerifiedEmailAndPassword(t *testing.T) {
	e := newEnv(t)
	ctx := ctxFrom(nextIP())

	// A pending account (nobody has proved the inbox) cannot enrol.
	if err := e.svc.Register(ctx, "ivy@example.com", goodPassword); err != nil {
		t.Fatal(err)
	}
	e.deliver()
	pending := e.principal(e.login("ivy@example.com", goodPassword))
	if _, err := e.svc.SetupMFA(ctx, pending); !errors.Is(err, ErrEmailNotVerified) {
		t.Fatalf("setup while pending: %v", err)
	}
	if _, err := e.svc.EnableMFA(ctx, pending, goodPassword, "123456"); !errors.Is(err, ErrEmailNotVerified) {
		t.Fatalf("enable while pending: %v", err)
	}

	// A session alone is not enough: the password is required.
	e.activeUser("jay@example.com")
	p := e.principal(e.login("jay@example.com", goodPassword))
	setup, err := e.svc.SetupMFA(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.EnableMFA(ctx, p, "not the password", totpFor(t, setup, e.now())); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("enable without the password: %v", err)
	}
	if st, _ := e.svc.GetMFAStatus(ctx, p); st.Enabled {
		t.Fatal("enabled without the password")
	}
	if _, err := e.svc.EnableMFA(ctx, p, goodPassword, totpFor(t, setup, e.now())); err != nil {
		t.Fatal(err)
	}
}

func TestPasswordResetDropsSecondFactorOfUnverifiedAccount(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	reset := func(email string) {
		t.Helper()
		if err := e.svc.ForgotPassword(ctxFrom(nextIP()), email); err != nil {
			t.Fatal(err)
		}
		msgs := e.deliver()
		if len(msgs) != 1 {
			t.Fatalf("reset mail: %d", len(msgs))
		}
		if err := e.svc.ResetPassword(ctxFrom(nextIP()), linkToken(t, msgs[0]), goodPassword+"!"); err != nil {
			t.Fatal(err)
		}
	}
	mfaOf := func(id uuid.UUID) bool {
		ok, err := e.svc.mfaEnabled(ctx, e.pool, id)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}

	// An account whose address was never verified but has a second factor
	// (enrolled before enrolment required a verified address): the inbox
	// owner's reset removes it.
	squat := e.activeUser("kim@example.com")
	e.enableMFA("kim@example.com")
	if _, err := e.pool.Exec(ctx, `UPDATE users SET status = 'pending_verification', email_verified_at = NULL WHERE id = $1`, squat); err != nil {
		t.Fatal(err)
	}
	reset("kim@example.com")
	if mfaOf(squat) {
		t.Fatal("second factor of an unverified account kept after reset")
	}
	if res, err := e.svc.Login(ctxFrom(nextIP()), "kim@example.com", goodPassword+"!"); err != nil || res.MFARequired {
		t.Fatalf("login after reset: %+v %v", res, err)
	}
	var unverified bool
	_ = e.pool.QueryRow(ctx, `SELECT (metadata->>'was_unverified')::boolean FROM audit_logs
		WHERE action = 'auth.password_reset_completed' AND target_id = $1`, squat.String()).Scan(&unverified)
	if !unverified {
		t.Fatal("reset audit does not record the unverified account")
	}

	// A verified account keeps its second factor: a reset is not a way
	// around it.
	owner := e.activeUser("lou@example.com")
	e.enableMFA("lou@example.com")
	reset("lou@example.com")
	if !mfaOf(owner) {
		t.Fatal("second factor of a verified account removed by reset")
	}
}
