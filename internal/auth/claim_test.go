package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/notifications"
	"github.com/rtlbd/routevpn-core/internal/platform/mail"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// SEC-1 (ADR-0031, amendment of 2026-12-13): an account registered by someone
// else must not stay usable by that person after the owner of the address
// confirms it with an e-mail code. In these tests A is the person who
// registered the address and O the person who reads its mailbox.

// The code stands on a line of its own; a six-digit run inside a link token
// is not it.
var codeLine = regexp.MustCompile(`\n    ([0-9]{6})\n`)

func codeFrom(t *testing.T, m mail.Message) string {
	t.Helper()
	g := codeLine.FindStringSubmatch(m.Text)
	if g == nil {
		t.Fatalf("no code in %q", m.Text)
	}
	return g[1]
}

// mailTo returns the only message to addr whose subject contains subject.
func mailTo(t *testing.T, msgs []mail.Message, addr, subject string) mail.Message {
	t.Helper()
	var found []mail.Message
	for _, m := range msgs {
		if m.To == addr && strings.Contains(m.Subject, subject) {
			found = append(found, m)
		}
	}
	if len(found) != 1 {
		t.Fatalf("want one %q mail to %s, got %d in %+v", subject, addr, len(found), msgs)
	}
	return found[0]
}

func (e *env) account(email string) *users.User {
	e.t.Helper()
	u, err := users.GetByEmail(context.Background(), e.pool, email)
	if err != nil {
		e.t.Fatalf("account %s: %v", email, err)
	}
	return u
}

func (e *env) count(query string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.pool.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		e.t.Fatalf("%s: %v", query, err)
	}
	return n
}

func (e *env) liveSessions(id uuid.UUID) int {
	e.t.Helper()
	return e.count(`SELECT count(*) FROM user_sessions WHERE user_id = $1 AND revoked_at IS NULL`, id)
}

func (e *env) queued(kind string) int {
	e.t.Helper()
	return e.count(`SELECT count(*) FROM jobs WHERE kind = $1`, kind)
}

// pending registers email with goodPassword and returns the account and
// its verification e-mail (link and code); nobody has confirmed the address.
func (e *env) pending(email string) (uuid.UUID, mail.Message) {
	e.t.Helper()
	if err := e.svc.Register(ctxFrom(nextIP()), email, goodPassword); err != nil {
		e.t.Fatalf("register %s: %v", email, err)
	}
	m := mailTo(e.t, e.deliver(), email, "Confirm")
	return e.account(email).ID, m
}

// resentCode asks for a new verification e-mail, as anyone who knows the
// address can, and returns its code.
func (e *env) resentCode(email string) string {
	e.t.Helper()
	if err := e.svc.ResendCode(ctxFrom(nextIP()), email, CodePurposeVerifyEmail); err != nil {
		e.t.Fatalf("resend code: %v", err)
	}
	return codeFrom(e.t, mailTo(e.t, e.deliver(), email, "Confirm"))
}

// auditMeta returns the metadata of the latest audit event with this action
// about the account.
func (e *env) auditMeta(action string, id uuid.UUID) map[string]any {
	e.t.Helper()
	var raw []byte
	if err := e.pool.QueryRow(context.Background(), `SELECT metadata FROM audit_logs
		WHERE action = $1 AND target_id = $2 ORDER BY id DESC LIMIT 1`, action, id.String()).Scan(&raw); err != nil {
		e.t.Fatalf("audit event %s: %v", action, err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		e.t.Fatal(err)
	}
	return m
}

func (e *env) hash(password string) string {
	e.t.Helper()
	h, err := e.svc.hasher.Hash(context.Background(), password)
	if err != nil {
		e.t.Fatal(err)
	}
	return h
}

// forgetCodeFailures clears the address's count of requests to the code
// endpoints, as the end of its hour does. A test that sends more than ten
// requests for one address needs it between its parts.
func (e *env) forgetCodeFailures(email string) {
	_ = e.lim.Reset(context.Background(), ruleAccountCodeFailures, emailKey(email, email))
}

// codeRequests returns how many requests to the code endpoints are counted
// for the address in the current hour.
func (e *env) codeRequests(email string) int64 {
	return e.lim.count(ruleAccountCodeFailures, emailKey(email, email))
}

// signInFailures returns the address's count of sign-in attempts since the
// last successful one.
func (e *env) signInFailures(email string) int64 {
	return e.lim.count(ruleLoginFailures, emailKey(email, email))
}

// notices returns how many notifications with this template the account has.
func (e *env) notices(id uuid.UUID, tmpl notifications.Template) int {
	e.t.Helper()
	return e.count(`SELECT count(*) FROM notifications WHERE user_id = $1 AND template = $2`, id, string(tmpl))
}

func isInvalidPassword(err error) bool {
	var ve *users.ValidationError
	return errors.As(err, &ve) && len(ve.Fields) > 0 && ve.Fields[0].Field == "password"
}

// A registers O's address and signs in; O asks for a code and confirms
// without a password. The account is O's: A's password and sessions are
// gone, the event is audited and O is told the password was removed.
func TestCodeConfirmationClaimsTheAccount(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	const email = "owner@example.com"
	id, _ := e.pending(email)
	squat := e.login(email, goodPassword)

	code := e.resentCode(email)
	pair, err := e.svc.VerifyEmailCode(ctxFrom(nextIP()), email, code, nil)
	if err != nil || pair == nil {
		t.Fatalf("confirm with the code: tokens %v, err %v", pair != nil, err)
	}
	if p := e.principal(pair); p.UserID != id || p.Status != string(users.StatusActive) {
		t.Fatalf("the code did not sign in to the confirmed account: %+v", p)
	}
	if u := e.account(email); u.PasswordHash != users.NoPassword || !u.EmailVerified() || u.Status != users.StatusActive {
		t.Fatalf("after the claim: status %s, verified %v, password kept %v", u.Status, u.EmailVerified(), u.PasswordHash != users.NoPassword)
	}

	// A is out: the password, the access token and the refresh token.
	if _, err := e.svc.Login(ctxFrom(nextIP()), email, goodPassword); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("the registrant's password: %v", err)
	}
	if _, err := e.svc.Authenticate(ctx, squat.AccessToken); !errors.Is(err, ErrInvalidAccessToken) {
		t.Fatalf("the registrant's access token: %v", err)
	}
	if _, err := e.svc.Refresh(ctxFrom(nextIP()), squat.RefreshToken); !errors.Is(err, ErrInvalidRefreshToken) {
		t.Fatalf("the registrant's refresh token: %v", err)
	}
	var reason string
	if err := e.pool.QueryRow(ctx, `SELECT revoked_reason FROM user_sessions WHERE id = $1`, squat.SessionID).Scan(&reason); err != nil || reason != ReasonPasswordReset {
		t.Fatalf("revocation reason %q %v", reason, err)
	}
	if n := e.liveSessions(id); n != 1 {
		t.Fatalf("%d live sessions, want the one the code opened", n)
	}

	// Audited with real values: a key that contains "password" would have
	// been stored as "[REDACTED]". Nothing else is recorded: not the code,
	// not a password. The password was removed, not replaced by another.
	m := e.auditMeta("auth.email_verified", id)
	if len(m) != 5 || m["method"] != "code" || m["pw_set"] != false || m["had_pw"] != true || m["pw_replaced"] != false ||
		m["sessions_revoked"] != float64(1) {
		t.Fatalf("audit metadata: %v", m)
	}
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE metadata::text LIKE '%' || $1 || '%'`, goodPassword); n != 0 {
		t.Fatal("the password reached the audit log")
	}

	// O is told, by a job of its own kind that carries only the account, and
	// by that notice alone.
	var payload string
	if err := e.pool.QueryRow(ctx, `SELECT payload::text FROM jobs WHERE kind = $1 AND status = 'pending'`,
		KindSendPasswordRemovedNotice).Scan(&payload); err != nil || payload != `{"user_id": "`+id.String()+`"}` {
		t.Fatalf("notice job payload %q %v", payload, err)
	}
	if n := e.notices(id, notifications.PasswordChanged); n != 0 {
		t.Fatalf("%d notices of a changed password for a password that was removed", n)
	}
	notice := mailTo(t, e.deliver(), email, "password was removed")
	if !strings.Contains(notice.Text, "https://app.example.com/forgot-password") ||
		strings.Contains(notice.Text, code) || strings.Contains(notice.Text, goodPassword) || strings.Contains(notice.Text, "token=") {
		t.Fatalf("notice: %q", notice.Text)
	}
	if res, err := audit.Verify(ctx, e.pool); err != nil || !res.OK() {
		t.Fatalf("audit chain: %+v %v", res, err)
	}

	// Confirming is done once: another code is refused.
	if err := e.svc.ResendCode(ctxFrom(nextIP()), email, CodePurposeVerifyEmail); err != nil {
		t.Fatal(err)
	}
	if msgs := e.deliver(); len(msgs) != 0 {
		t.Fatalf("a verification mail for a confirmed address: %+v", msgs)
	}
}

// Racing registration: A registers first, O's registration gets the same
// answer, and O confirms with the code and O's password. The password is
// O's from then on, and the address is told that its password changed: the
// mailbox may also be read by the person whose password stopped working.
func TestCodeConfirmationSetsThePasswordSentWithIt(t *testing.T) {
	e := newEnv(t)
	const email = "raced@example.com"
	const ownersPassword = "the owner's own passphrase"
	id, m := e.pending(email)
	early := e.login(email, goodPassword)
	if err := e.svc.Register(ctxFrom(nextIP()), email, ownersPassword); err != nil {
		t.Fatalf("second registration: %v", err)
	}
	mailTo(t, e.deliver(), email, "tried to register")

	pw := ownersPassword
	pair, err := e.svc.VerifyEmailCode(ctxFrom(nextIP()), email, codeFrom(t, m), &pw)
	if err != nil || pair == nil {
		t.Fatalf("confirm with code and password: tokens %v, err %v", pair != nil, err)
	}
	e.principal(e.login(email, ownersPassword))
	if _, err := e.svc.Login(ctxFrom(nextIP()), email, goodPassword); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("the registrant's password: %v", err)
	}
	if _, err := e.svc.Authenticate(context.Background(), early.AccessToken); !errors.Is(err, ErrInvalidAccessToken) {
		t.Fatalf("the registrant's session: %v", err)
	}
	// pw_replaced is stored as a boolean: its key holds none of the fragments
	// that audit.Record blanks.
	meta := e.auditMeta("auth.email_verified", id)
	if len(meta) != 5 || meta["method"] != "code" || meta["pw_set"] != true || meta["had_pw"] != true || meta["pw_replaced"] != true ||
		meta["sessions_revoked"] != float64(1) {
		t.Fatalf("audit metadata: %v", meta)
	}
	// A password was replaced by a different one: the address gets the notice
	// that a reset sends, once, queued for delivery. It is not the notice of
	// a removed password.
	if n := e.notices(id, notifications.PasswordChanged); n != 1 {
		t.Fatalf("%d notices of a changed password, want 1", n)
	}
	if n := e.queued(notifications.KindSend); n != 1 {
		t.Fatalf("%d notification deliveries queued, want 1", n)
	}
	if n := e.queued(KindSendPasswordRemovedNotice); n != 0 {
		t.Fatalf("%d notices of a removed password queued", n)
	}
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE metadata::text LIKE '%' || $1 || '%' OR metadata::text LIKE '%' || $2 || '%'`,
		ownersPassword, goodPassword); n != 0 {
		t.Fatal("a password reached the audit log")
	}
}

// The registrant is the owner and the client sends the password again: the
// password keeps working, and a session opened while pending ends like any
// other earlier session.
func TestRegistrantConfirmsWithTheSamePassword(t *testing.T) {
	e := newEnv(t)
	const email = "same@example.com"
	id, m := e.pending(email)
	before := e.account(email).PasswordHash
	early := e.login(email, goodPassword)

	pw := goodPassword
	pair, err := e.svc.VerifyEmailCode(ctxFrom(nextIP()), email, codeFrom(t, m), &pw)
	if err != nil || pair == nil {
		t.Fatalf("confirm: tokens %v, err %v", pair != nil, err)
	}
	e.login(email, goodPassword)
	if _, err := e.svc.Authenticate(context.Background(), early.AccessToken); !errors.Is(err, ErrInvalidAccessToken) {
		t.Fatalf("a session opened while pending: %v", err)
	}
	e.principal(pair)
	if after := e.account(email).PasswordHash; after == before || after == users.NoPassword {
		t.Fatal("the password was not stored again from the request")
	}
	// Nothing was taken away, so the address is told nothing.
	if n := e.queued(KindSendPasswordRemovedNotice); n != 0 {
		t.Fatalf("%d notices of a removed password queued for %s", n, id)
	}
	if n := e.notices(id, notifications.PasswordChanged); n != 0 {
		t.Fatalf("%d notices of a changed password for the same password", n)
	}
	if meta := e.auditMeta("auth.email_verified", id); meta["pw_set"] != true || meta["had_pw"] != true || meta["pw_replaced"] != false {
		t.Fatalf("audit metadata: %v", meta)
	}
}

// A claim that puts another password in the place of the account's tells the
// address. Whether it is another password is decided in two steps: the
// password that came with the code is checked against the hash the account
// had when the code was checked, and the claim, under the row lock, accepts
// the result only while the account still has that very hash.
func TestClaimTellsTheAddressWhenAPasswordIsReplaced(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	check := func(name string, id uuid.UUID, hadPassword, replaced bool) {
		t.Helper()
		meta := e.auditMeta("auth.email_verified", id)
		if meta["pw_set"] != true || meta["had_pw"] != hadPassword || meta["pw_replaced"] != replaced {
			t.Fatalf("%s: audit metadata %v, want had_pw=%v pw_replaced=%v", name, meta, hadPassword, replaced)
		}
		want := 0
		if replaced {
			want = 1
		}
		if n := e.notices(id, notifications.PasswordChanged); n != want {
			t.Fatalf("%s: %d notices of a changed password, want %d", name, n, want)
		}
		if n := e.queued(KindSendPasswordRemovedNotice); n != 0 {
			t.Fatalf("%s: %d notices of a removed password queued", name, n)
		}
	}

	// The check matched and the account still has the hash that was checked:
	// the password is the same, and nobody needs to be told.
	const same = "still-same@example.com"
	id, _ := e.pending(same)
	checked := e.account(same).PasswordHash
	if _, err := e.svc.claimByCode(ctx, id, newPassword{hash: e.hash(goodPassword), sameAs: checked}); err != nil {
		t.Fatalf("%s: %v", same, err)
	}
	check(same, id, true, false)

	// The check matched, but the registrant changed the password before the
	// claim took the row lock. What was checked is not the account's
	// password any more, so the claim replaces one it knows nothing about.
	const between = "changed-between@example.com"
	id, _ = e.pending(between)
	checked = e.account(between).PasswordHash
	if err := users.SetPasswordHash(ctx, e.pool, id, e.hash("changed in between")); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.claimByCode(ctx, id, newPassword{hash: e.hash(goodPassword), sameAs: checked}); err != nil {
		t.Fatalf("%s: %v", between, err)
	}
	check(between, id, true, true)
	e.login(between, goodPassword)
	if _, err := e.svc.Login(ctxFrom(nextIP()), between, "changed in between"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("the password that the claim replaced: %v", err)
	}

	// The check did not match.
	const other = "another@example.com"
	id, _ = e.pending(other)
	if _, err := e.svc.claimByCode(ctx, id, newPassword{hash: e.hash("the owner's own passphrase")}); err != nil {
		t.Fatalf("%s: %v", other, err)
	}
	check(other, id, true, true)

	// A stored hash that cannot be checked is a different password too, not
	// an error: the claim replaces it.
	const broken = "unusable-hash@example.com"
	id, m := e.pending(broken)
	if _, err := e.pool.Exec(ctx, `UPDATE users SET password_hash = '$argon2id$unusable' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	pw := goodPassword
	if pair, err := e.svc.VerifyEmailCode(ctxFrom(nextIP()), broken, codeFrom(t, m), &pw); err != nil || pair == nil {
		t.Fatalf("%s: tokens %v, err %v", broken, pair != nil, err)
	}
	check(broken, id, true, true)
	e.login(broken, goodPassword)

	// An account that had no password gets its first one: nothing is
	// replaced. (An invited account; its invitation is still unanswered.)
	const invited = "first-password@example.com"
	u, err := e.svc.InviteUser(ctxFrom(nextIP()), staff(t, e, "inviter@example.com", admin.RoleAdmin), invited)
	if err != nil {
		t.Fatal(err)
	}
	mailTo(t, e.deliver(), invited, "invited")
	if pair, err := e.svc.VerifyEmailCode(ctxFrom(nextIP()), invited, e.resentCode(invited), &pw); err != nil || pair == nil {
		t.Fatalf("%s: tokens %v, err %v", invited, pair != nil, err)
	}
	check(invited, u.ID, false, false)
	e.login(invited, goodPassword)
}

// Codes that are wrong, used up, expired or for an unknown address, and
// passwords the policy rejects, change nothing.
func TestCodeConfirmationNegatives(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	const email = "kept@example.com"
	id, m := e.pending(email)
	code := codeFrom(t, m)
	sess := e.login(email, goodPassword)
	before := e.account(email)
	unchanged := func(when string) {
		t.Helper()
		u := e.account(email)
		if u.PasswordHash != before.PasswordHash || u.EmailVerified() || u.Status != users.StatusPendingVerification {
			t.Fatalf("%s: the account changed (status %s, verified %v)", when, u.Status, u.EmailVerified())
		}
		if _, err := e.svc.Authenticate(ctx, sess.AccessToken); err != nil {
			t.Fatalf("%s: the session ended: %v", when, err)
		}
		if n := e.count(`SELECT count(*) FROM audit_logs WHERE action = 'auth.email_verified' AND target_id = $1`, id.String()); n != 0 {
			t.Fatalf("%s: %d confirmations audited", when, n)
		}
	}

	// A password the policy rejects is refused before the code is looked at:
	// with the right code, and with a wrong one. It uses none of the code's
	// five attempts and the code stays valid.
	bad := []string{"", "short", strings.Repeat("a", 12), email, strings.Repeat("ab", 65), "has\x00a null byte"}
	for _, pw := range bad {
		if _, err := e.svc.VerifyEmailCode(ctxFrom(nextIP()), email, code, &pw); !isInvalidPassword(err) {
			t.Fatalf("password %q with the right code: %v", pw, err)
		}
	}
	limit := int(ruleAccountCodeFailures.Limit)
	for _, pw := range bad[:limit-len(bad)] {
		if _, err := e.svc.VerifyEmailCode(ctxFrom(nextIP()), email, otherCode(code), &pw); !isInvalidPassword(err) {
			t.Fatalf("password %q with a wrong code: %v", pw, err)
		}
	}
	if n := e.count(`SELECT attempts FROM account_email_codes WHERE user_id = $1 AND consumed_at IS NULL AND expires_at > now()`, id); n != 0 {
		t.Fatalf("a rejected password used %d attempts", n)
	}
	unchanged("after rejected passwords")
	// It does count towards the address's ten requests an hour, like every
	// request to the code endpoints: they are counted before anything is
	// checked. Ten rejected passwords use them up, and then the right code
	// with a good password is refused too, until the hour has passed.
	if n := e.codeRequests(email); n != int64(limit) {
		t.Fatalf("%d requests counted for the address after %d rejected passwords", n, limit)
	}
	good := goodPassword
	var limited *RateLimitError
	if _, err := e.svc.VerifyEmailCode(ctxFrom(nextIP()), email, code, &good); !errors.As(err, &limited) {
		t.Fatalf("the right code after ten rejected passwords: %v, want the rate limit", err)
	}
	unchanged("while the address is rate limited")
	e.forgetCodeFailures(email)

	// An unknown address: no account appears (this is not the sign-in code).
	if _, err := e.svc.VerifyEmailCode(ctxFrom(nextIP()), "nobody@example.com", code, &good); !errors.Is(err, ErrInvalidEmailCode) {
		t.Fatalf("unknown address: %v", err)
	}
	if _, err := users.GetByEmail(ctx, e.pool, "nobody@example.com"); !errors.Is(err, users.ErrNotFound) {
		t.Fatalf("an account was created: %v", err)
	}
	// A malformed code never reaches the account.
	for _, c := range []string{"", "12345", "1234567", "12ab56"} {
		if _, err := e.svc.VerifyEmailCode(ctxFrom(nextIP()), email, c, &good); !errors.Is(err, ErrInvalidEmailCode) {
			t.Fatalf("code %q: %v", c, err)
		}
	}
	e.forgetCodeFailures(email)

	// Wrong codes, with and without a password. The fifth ends the code, so
	// the right one is refused as well.
	for i := range accountCodeMaxAttempts {
		var pw *string
		if i%2 == 0 {
			pw = &good
		}
		if _, err := e.svc.VerifyEmailCode(ctxFrom(nextIP()), email, otherCode(code), pw); !errors.Is(err, ErrInvalidEmailCode) {
			t.Fatalf("wrong code %d: %v", i+1, err)
		}
		unchanged("after a wrong code")
	}
	if _, err := e.svc.VerifyEmailCode(ctxFrom(nextIP()), email, code, &good); !errors.Is(err, ErrInvalidEmailCode) {
		t.Fatalf("the right code after five wrong ones: %v", err)
	}
	unchanged("after the code was used up")
	e.forgetCodeFailures(email)

	// An expired code.
	expired := e.resentCode(email)
	if _, err := e.pool.Exec(ctx, `UPDATE account_email_codes SET created_at = now() - interval '11 minutes',
		expires_at = now() - interval '1 minute' WHERE user_id = $1 AND consumed_at IS NULL`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.VerifyEmailCode(ctxFrom(nextIP()), email, expired, &good); !errors.Is(err, ErrInvalidEmailCode) {
		t.Fatalf("expired code: %v", err)
	}
	unchanged("after an expired code")
	if n := e.queued(KindSendPasswordRemovedNotice); n != 0 {
		t.Fatalf("%d notices queued", n)
	}

	// The account could be confirmed all along: a new code still does.
	if pair, err := e.svc.VerifyEmailCode(ctxFrom(nextIP()), email, e.resentCode(email), &good); err != nil || pair == nil {
		t.Fatalf("a new code: tokens %v, err %v", pair != nil, err)
	}
}

// The link confirms the address and nothing else, and the code of the same
// e-mail stops working with it.
func TestLinkConfirmsAndEndsTheCode(t *testing.T) {
	e := newEnv(t)
	const email = "linked@example.com"
	id, m := e.pending(email)
	sess := e.login(email, goodPassword)
	if err := e.svc.VerifyEmail(ctxFrom(nextIP()), linkToken(t, m)); err != nil {
		t.Fatalf("link: %v", err)
	}
	if n := e.count(`SELECT count(*) FROM account_email_codes WHERE user_id = $1 AND consumed_at IS NULL`, id); n != 0 {
		t.Fatal("the code outlived the link")
	}
	for _, pw := range []*string{nil, new(string)} {
		if pw != nil {
			*pw = "a password for the code"
		}
		if _, err := e.svc.VerifyEmailCode(ctxFrom(nextIP()), email, codeFrom(t, m), pw); !errors.Is(err, ErrInvalidEmailCode) {
			t.Fatalf("the code after the link: %v", err)
		}
	}
	// The link signs nobody out and keeps the password.
	if p := e.principal(sess); p.Status != string(users.StatusActive) {
		t.Fatalf("status %s", p.Status)
	}
	e.login(email, goodPassword)
	if meta := e.auditMeta("auth.email_verified", id); len(meta) != 0 {
		t.Fatalf("the link's audit event changed: %v", meta)
	}
	if n := e.queued(KindSendPasswordRemovedNotice); n != 0 {
		t.Fatalf("%d notices queued", n)
	}
}

// The verification e-mail puts the code first and says whom the link is for.
// One e-mail serves the person who registered the address and the person who
// reads its mailbox, and resend-code sends the same one when the app asks
// for a new code. A reader who did not register the account must not be led
// to the link, which keeps the registrant's password.
//
// What the sentences say is tested elsewhere: the code ends the previous
// password (TestCodeConfirmationClaimsTheAccount), the link keeps it
// (TestLinkConfirmsAndEndsTheCode), a reset replaces it
// (TestPasswordResetFlow).
func TestVerificationEmailPutsTheCodeFirst(t *testing.T) {
	e := newEnv(t)
	const email = "reader@example.com"
	_, registered := e.pending(email)
	if err := e.svc.ResendCode(ctxFrom(nextIP()), email, CodePurposeVerifyEmail); err != nil {
		t.Fatal(err)
	}
	resent := mailTo(t, e.deliver(), email, "Confirm")
	for name, m := range map[string]mail.Message{"after registration": registered, "after resend-code": resent} {
		if m.Subject != "Confirm your RouteVPN e-mail address" {
			t.Fatalf("%s: subject %q", name, m.Subject)
		}
		// Each on a line of its own, the code before the link.
		code := strings.Index(m.Text, "\n\n    "+codeFrom(t, m)+"\n\n")
		link := strings.Index(m.Text, "\n\nhttps://app.example.com/verify-email?token="+linkToken(t, m)+"\n\n")
		if code < 0 || link < 0 || code > link {
			t.Fatalf("%s: code at %d, link at %d; want both, the code first: %q", name, code, link, m.Text)
		}
		// Whom the link is for and what it keeps, before the link is given;
		// what everybody else does instead, after it.
		const (
			forRegistrant = "If you registered this account yourself, for example on the website, you can open this link instead:"
			keeps         = "It keeps the password chosen by the person who registered the account."
			forOthers     = `If you did not register this account yourself, do not open the link. Use the code above, or "Forgot password":`
			instead       = "With either, a password that someone else chose stops working, and you can set your own."
		)
		at := func(sentence string) int {
			t.Helper()
			i := strings.Index(m.Text, sentence)
			if i < 0 {
				t.Fatalf("%s: the e-mail does not say %q: %q", name, sentence, m.Text)
			}
			return i
		}
		if order := []int{code, at(forRegistrant), link, at(keeps), at(forOthers), at(instead)}; !slices.IsSorted(order) {
			t.Fatalf("%s: the order of the e-mail changed (%v): %q", name, order, m.Text)
		}
		at("The code expires in 10 minutes and works once.")
		at("The link expires in 24 hours and can be used once.")
		// "Forgot password" is a page that asks for the address; the only
		// link that acts when it is opened is the verification link.
		at("\n\nhttps://app.example.com/forgot-password\n\n")
		if n := strings.Count(m.Text, "token="); n != 1 {
			t.Fatalf("%s: %d links with a token, want 1", name, n)
		}
		if !strings.HasSuffix(m.Text, "\n\nIf you do not want a RouteVPN account, ignore this message.\n") {
			t.Fatalf("%s: the last line is for a reader who wants no account: %q", name, m.Text)
		}
	}
}

// KNOWN RESIDUAL: this test records what happens today, not what should
// happen (threat model A20; "Pre-registration" in known limitations). Whoever
// closes the residual must flip the assertions marked TODAY. The follow-ups
// that would close it are named there: a link page that asks for the
// password before it confirms, a code-only e-mail for resend-code, and a
// staff action that removes a second factor.
//
// A registers O's address and holds a session. Without the mailbox, A sends
// ten requests for the address to a code endpoint, which uses up the
// address's hour for both code endpoints. O asks for a code in the app. The
// e-mail O asked for has the code first, but the code is refused with the
// rate limit, and so is a reset by code. O opens the link of that e-mail
// instead, against its advice. The address is confirmed with A's password
// and session in place, A enrols an authenticator, and O's later password
// reset does not remove it: O is asked for A's second factor.
func TestKnownResidualLinkAfterCodeLockoutKeepsTheRegistrant(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	const email = "pushed-to-the-link@example.com"
	id, _ := e.pending(email)
	squat := e.login(email, goodPassword)
	before := e.account(email)

	// A needs neither the mailbox nor a well-formed code: every request is
	// counted for the address before anything is checked.
	for i := range int(ruleAccountCodeFailures.Limit) {
		if _, err := e.svc.VerifyEmailCode(ctxFrom(nextIP()), email, "x", nil); !errors.Is(err, ErrInvalidEmailCode) {
			t.Fatalf("request %d of the registrant: %v", i+1, err)
		}
	}

	// O asks for a code and enters it.
	if err := e.svc.ResendCode(ctxFrom(nextIP()), email, CodePurposeVerifyEmail); err != nil {
		t.Fatal(err)
	}
	m := mailTo(t, e.deliver(), email, "Confirm")
	var limited *RateLimitError
	if _, err := e.svc.VerifyEmailCode(ctxFrom(nextIP()), email, codeFrom(t, m), nil); !errors.As(err, &limited) {
		t.Fatalf("the owner's right code after the registrant's ten requests: %v, want the rate limit", err)
	}
	// The reset code shares the counter.
	if err := e.svc.ResetPasswordCode(ctxFrom(nextIP()), email, "123456", "a brand new passphrase"); !errors.As(err, &limited) {
		t.Fatalf("a reset by code while the address is rate limited: %v, want the rate limit", err)
	}
	if u := e.account(email); u.EmailVerified() || u.PasswordHash != before.PasswordHash {
		t.Fatal("a refused code changed the account")
	}

	// O opens the link of the e-mail O asked for.
	if err := e.svc.VerifyEmail(ctxFrom(nextIP()), linkToken(t, m)); err != nil {
		t.Fatalf("the link: %v", err)
	}
	// TODAY: the link confirms and changes nothing else. A's password and
	// session are still good, and A can see, without the mailbox, that the
	// address was confirmed.
	u := e.account(email)
	if !u.EmailVerified() || u.Status != users.StatusActive || u.PasswordHash != before.PasswordHash {
		t.Fatalf("after the link: status %s, verified %v, password kept %v", u.Status, u.EmailVerified(), u.PasswordHash == before.PasswordHash)
	}
	registrant, err := e.svc.Authenticate(ctx, squat.AccessToken)
	if err != nil {
		t.Fatalf("the registrant's session after the link: %v", err)
	}
	e.login(email, goodPassword)
	if seen, err := e.svc.Identify(ctxFrom(nextIP()), email); err != nil || !seen.EmailVerified {
		t.Fatalf("identify after the link: %+v %v", seen, err)
	}

	// TODAY: A adds an authenticator to the confirmed account.
	actx := ctxFrom(nextIP())
	setup, err := e.svc.SetupMFA(actx, registrant)
	if err != nil {
		t.Fatalf("the registrant starts an authenticator: %v", err)
	}
	if _, err := e.svc.EnableMFA(actx, registrant, goodPassword, totpFor(t, setup, e.now())); err != nil {
		t.Fatalf("the registrant enables an authenticator: %v", err)
	}

	// O resets the password with the reset link. That ends A's password and
	// sessions.
	const ownersPassword = "the owner's new passphrase"
	if err := e.svc.ForgotPassword(ctxFrom(nextIP()), email); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.ResetPassword(ctxFrom(nextIP()), linkToken(t, mailTo(t, e.deliver(), email, "Reset your")), ownersPassword); err != nil {
		t.Fatalf("the owner's reset: %v", err)
	}
	if _, err := e.svc.Authenticate(ctx, squat.AccessToken); !errors.Is(err, ErrInvalidAccessToken) {
		t.Fatalf("the registrant's session after the reset: %v", err)
	}
	if _, err := e.svc.Login(ctxFrom(nextIP()), email, goodPassword); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("the registrant's password after the reset: %v", err)
	}
	// TODAY: a reset removes the second factor only of an account that nobody
	// had confirmed, and this one was confirmed by the link. O's sign-in
	// stops at A's authenticator.
	res, err := e.svc.Login(ctxFrom(nextIP()), email, ownersPassword)
	if err != nil || !res.MFARequired || res.Tokens != nil {
		t.Fatalf("the owner's sign-in after the reset: %+v %v", res, err)
	}
	if n := e.count(`SELECT count(*) FROM user_totp WHERE user_id = $1 AND enabled_at IS NOT NULL`, id); n != 1 {
		t.Fatalf("%d authenticators after the reset, want the registrant's", n)
	}
}

// KNOWN RESIDUAL, recorded like the one above (threat model A20): the link
// also confirms the address of an account that was suspended before anybody
// confirmed it. The account stays suspended; once staff reactivate it, it is
// active with the registrant's password. This was so before codes claimed
// accounts and is unchanged.
func TestKnownResidualLinkConfirmsSuspendedUnconfirmedAccount(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	const email = "suspended-unconfirmed@example.com"
	id, m := e.pending(email)
	if err := users.Suspend(ctx, e.pool, id, "abuse"); err != nil {
		t.Fatal(err)
	}
	// A code does not: a suspended account is not claimable.
	if _, err := e.svc.VerifyEmailCode(ctxFrom(nextIP()), email, codeFrom(t, m), nil); !errors.Is(err, ErrInvalidEmailCode) {
		t.Fatalf("the code for a suspended account: %v", err)
	}
	// TODAY: the link does.
	if err := e.svc.VerifyEmail(ctxFrom(nextIP()), linkToken(t, m)); err != nil {
		t.Fatalf("the link for a suspended account: %v", err)
	}
	if u := e.account(email); !u.EmailVerified() || u.Status != users.StatusSuspended {
		t.Fatalf("after the link: status %s, verified %v", u.Status, u.EmailVerified())
	}
	if _, err := e.svc.Login(ctxFrom(nextIP()), email, goodPassword); !errors.Is(err, ErrAccountSuspended) {
		t.Fatalf("sign-in to the suspended account: %v", err)
	}
	if err := users.Reactivate(ctx, e.pool, id); err != nil {
		t.Fatal(err)
	}
	if u := e.account(email); u.Status != users.StatusActive {
		t.Fatalf("after reactivation: status %s", u.Status)
	}
	e.login(email, goodPassword)
}

// A code for an account that is confirmed already is refused like a wrong
// one, and is used up, whether or not it is the right code.
func TestCodeRefusedForConfirmedAccount(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	const email = "confirmed@example.com"
	id, m := e.pending(email)
	code := codeFrom(t, m)
	sess := e.login(email, goodPassword)
	// Confirmed some other way while the code is still live (a release
	// before this one could leave such a code behind).
	if err := users.MarkEmailVerified(ctx, e.pool, id); err != nil {
		t.Fatal(err)
	}
	before := e.account(email)
	other := "another passphrase entirely"
	if _, err := e.svc.VerifyEmailCode(ctxFrom(nextIP()), email, code, &other); !errors.Is(err, ErrInvalidEmailCode) {
		t.Fatalf("the right code for a confirmed account: %v", err)
	}
	if n := e.count(`SELECT count(*) FROM account_email_codes WHERE user_id = $1 AND consumed_at IS NULL`, id); n != 0 {
		t.Fatal("the code is still live")
	}
	if _, err := e.svc.VerifyEmailCode(ctxFrom(nextIP()), email, code, nil); !errors.Is(err, ErrInvalidEmailCode) {
		t.Fatalf("the code again: %v", err)
	}
	after := e.account(email)
	if after.PasswordHash != before.PasswordHash {
		t.Fatal("the password of a confirmed account changed")
	}
	e.principal(sess)
	e.login(email, goodPassword)
	if _, err := e.svc.Login(ctxFrom(nextIP()), email, other); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("the password sent with the refused code: %v", err)
	}
	if meta := e.auditMeta("auth.email_code_failed", id); meta["reason"] != "already_verified" || meta["purpose"] != CodePurposeVerifyEmail {
		t.Fatalf("audit of the refusal: %v", meta)
	}
	if n := e.queued(KindSendPasswordRemovedNotice); n != 0 {
		t.Fatalf("%d notices queued", n)
	}
}

// The code is checked in one transaction and the account claimed in the
// next. An account that stopped being claimable in between (confirmed by the
// link, suspended, deleted) is refused like a wrong code, and its password
// and sessions stay as they were.
func TestClaimByCodeRechecksTheAccount(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	change := map[string]func(id uuid.UUID) error{
		"confirmed": func(id uuid.UUID) error { return users.MarkEmailVerified(ctx, e.pool, id) },
		"suspended": func(id uuid.UUID) error { return users.Suspend(ctx, e.pool, id, "abuse") },
		"deleted":   func(id uuid.UUID) error { return users.Anonymise(ctx, e.pool, id) },
	}
	for name, apply := range change {
		id, _ := e.pending(name + "@example.com")
		e.login(name+"@example.com", goodPassword)
		if err := apply(id); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		before, err := users.GetByID(ctx, e.pool, id)
		if err != nil {
			t.Fatal(err)
		}
		sessions := e.liveSessions(id)
		pair, err := e.svc.claimByCode(ctx, id, newPassword{hash: users.NoPassword})
		if !errors.Is(err, ErrInvalidEmailCode) || pair != nil {
			t.Fatalf("%s: claim of an account that is no longer claimable: signed in %v, %v", name, pair != nil, err)
		}
		after, err := users.GetByID(ctx, e.pool, id)
		if err != nil {
			t.Fatal(err)
		}
		if after.PasswordHash != before.PasswordHash || after.Status != before.Status {
			t.Fatalf("%s: the account changed: %s -> %s", name, before.Status, after.Status)
		}
		if n := e.liveSessions(id); n != sessions {
			t.Fatalf("%s: sessions %d -> %d", name, sessions, n)
		}
		if n := e.count(`SELECT count(*) FROM audit_logs WHERE action = 'auth.email_verified' AND target_id = $1`, id.String()); n != 0 {
			t.Fatalf("%s: %d confirmations audited", name, n)
		}
	}
	if pair, err := e.svc.claimByCode(ctx, uuid.New(), newPassword{hash: users.NoPassword}); !errors.Is(err, ErrInvalidEmailCode) || pair != nil {
		t.Fatalf("claim of an account that does not exist: signed in %v, %v", pair != nil, err)
	}
	if n := e.queued(KindSendPasswordRemovedNotice); n != 0 {
		t.Fatalf("%d notices queued", n)
	}

	// The same call claims an account that is still unconfirmed.
	id, _ := e.pending("still@example.com")
	e.login("still@example.com", goodPassword)
	pair, err := e.svc.claimByCode(ctx, id, newPassword{hash: users.NoPassword})
	if err != nil || pair == nil {
		t.Fatalf("claim of an unconfirmed account: signed in %v, %v", pair != nil, err)
	}
	u := e.account("still@example.com")
	if u.PasswordHash != users.NoPassword || u.Status != users.StatusActive || !u.EmailVerified() {
		t.Fatalf("after the claim: %s verified=%v", u.Status, u.EmailVerified())
	}
	if n := e.liveSessions(id); n != 1 {
		t.Fatalf("want the new session only, got %d", n)
	}
}

// A second factor (also a setup that was only started), its recovery codes
// and sign-ins waiting for it do not survive the claim.
func TestClaimRemovesSecondFactorAndChallenges(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	// The API refuses to enrol before the address is confirmed, so the rows
	// are written directly: the claim must not depend on that refusal.
	const email = "planted@example.com"
	id, m := e.pending(email)
	secret, err := NewTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := e.svc.box.Seal(id, secret)
	if err != nil {
		t.Fatal(err)
	}
	_, recovery, err := NewRecoveryCodes()
	if err != nil {
		t.Fatal(err)
	}
	_, challengeHash, err := NewOpaqueToken()
	if err != nil {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
		if err := e.svc.repo.upsertPendingTOTP(ctx, tx, id, sealed); err != nil {
			return err
		}
		if err := e.svc.repo.replaceRecoveryCodes(ctx, tx, id, recovery); err != nil {
			return err
		}
		return e.svc.repo.createChallenge(ctx, tx, id, challengeHash, challengeTTL, "planted", netip.Addr{})
	}); err != nil {
		t.Fatal(err)
	}
	if pair, err := e.svc.VerifyEmailCode(ctxFrom(nextIP()), email, codeFrom(t, m), nil); err != nil || pair == nil {
		t.Fatalf("confirm: tokens %v, err %v", pair != nil, err)
	}
	for _, table := range []string{"user_totp", "user_recovery_codes", "mfa_challenges"} {
		if n := e.count(`SELECT count(*) FROM `+table+` WHERE user_id = $1`, id); n != 0 {
			t.Errorf("%d rows left in %s", n, table)
		}
	}
	mailTo(t, e.deliver(), email, "password was removed")

	// An enabled second factor on an account nobody confirmed (enrolled
	// before enrolment required a confirmed address), with a sign-in that
	// passed the password and waits for the code.
	const legacy = "legacy@example.com"
	lid := e.activeUser(legacy)
	setup := e.enableMFA(legacy)
	waiting := e.challenge(legacy)
	if _, err := e.pool.Exec(ctx, `UPDATE users SET status = 'pending_verification', email_verified_at = NULL WHERE id = $1`, lid); err != nil {
		t.Fatal(err)
	}
	pair, err := e.svc.VerifyEmailCode(ctxFrom(nextIP()), legacy, e.resentCode(legacy), nil)
	if err != nil || pair == nil {
		t.Fatalf("confirm an account with a second factor: tokens %v, err %v", pair != nil, err)
	}
	if p := e.principal(pair); p.MFAEnabled {
		t.Fatal("the second factor survived the claim")
	}
	if _, err := e.svc.VerifyMFA(ctxFrom(nextIP()), waiting, totpFor(t, setup, e.now())); !errors.Is(err, ErrInvalidMFAToken) {
		t.Fatalf("a sign-in that was waiting for the second factor: %v", err)
	}
	if n := e.liveSessions(lid); n != 1 {
		t.Fatalf("%d live sessions, want the one the code opened", n)
	}
}

// A sign-in code confirms an address too: an account nobody had confirmed
// is claimed the same way, with no password.
func TestLoginCodeClaimsUnconfirmedAccount(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	const email = "codeclaim@example.com"
	id, m := e.pending(email)
	squat := e.login(email, goodPassword)

	if err := e.svc.RequestLoginCode(ctxFrom(nextIP()), email); err != nil {
		t.Fatal(err)
	}
	code := codeFrom(t, mailTo(t, e.deliver(), email, "sign-in code"))
	pair, err := e.svc.VerifyLoginCode(ctxFrom(nextIP()), email, code)
	if err != nil {
		t.Fatalf("sign-in code: %v", err)
	}
	if p := e.principal(pair); p.UserID != id || p.Status != string(users.StatusActive) {
		t.Fatalf("principal %+v", p)
	}
	if u := e.account(email); u.PasswordHash != users.NoPassword || !u.EmailVerified() {
		t.Fatal("the registrant's password survived a sign-in code")
	}
	if _, err := e.svc.Login(ctxFrom(nextIP()), email, goodPassword); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("the registrant's password: %v", err)
	}
	if _, err := e.svc.Authenticate(ctx, squat.AccessToken); !errors.Is(err, ErrInvalidAccessToken) {
		t.Fatalf("the registrant's session: %v", err)
	}
	if meta := e.auditMeta("auth.email_verified", id); meta["method"] != SignInMethodEmailCode || meta["pw_set"] != false ||
		meta["had_pw"] != true || meta["sessions_revoked"] != float64(1) {
		t.Fatalf("audit metadata: %v", meta)
	}
	mailTo(t, e.deliver(), email, "password was removed")
	// The link and the code of the verification e-mail are spent.
	if err := e.svc.VerifyEmail(ctxFrom(nextIP()), linkToken(t, m)); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("the verification link after the claim: %v", err)
	}
	if _, err := e.svc.VerifyEmailCode(ctxFrom(nextIP()), email, codeFrom(t, m), nil); !errors.Is(err, ErrInvalidEmailCode) {
		t.Fatalf("the verification code after the claim: %v", err)
	}

	// A confirmed account is only signed in: password and sessions stay.
	const known = "known@example.com"
	kid := e.activeUser(known)
	open := e.login(known, goodPassword)
	if err := e.svc.RequestLoginCode(ctxFrom(nextIP()), known); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.VerifyLoginCode(ctxFrom(nextIP()), known, codeFrom(t, mailTo(t, e.deliver(), known, "sign-in code"))); err != nil {
		t.Fatalf("sign-in code for a confirmed account: %v", err)
	}
	e.principal(open)
	e.login(known, goodPassword)
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE action = 'auth.email_verified' AND target_id = $1 AND metadata ? 'had_pw'`, kid.String()); n != 0 {
		t.Fatal("a confirmed account was claimed")
	}

	// A new address still gets an account, with nothing to remove.
	const fresh = "fresh@example.com"
	if err := e.svc.RequestLoginCode(ctxFrom(nextIP()), fresh); err != nil {
		t.Fatal(err)
	}
	created, err := e.svc.VerifyLoginCode(ctxFrom(nextIP()), fresh, codeFrom(t, mailTo(t, e.deliver(), fresh, "sign-in code")))
	if err != nil {
		t.Fatalf("sign-in code for a new address: %v", err)
	}
	fid := e.principal(created).UserID
	if meta := e.auditMeta("auth.email_verified", fid); meta["method"] != SignInMethodEmailCode || meta["pw_set"] != false ||
		meta["had_pw"] != false || meta["sessions_revoked"] != float64(0) {
		t.Fatalf("audit metadata of a new account: %v", meta)
	}
	if n := e.queued(KindSendPasswordRemovedNotice); n != 0 {
		t.Fatalf("%d notices queued, want none (the first one was sent)", n)
	}
}

// An account that holds a permission is claimed as well, but a code never
// signs it in; and a sign-in code leaves it alone, as before.
func TestCodeConfirmationOfPrivilegedAccount(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	const email = "staff@example.com"
	id, m := e.pending(email)
	squat := e.login(email, goodPassword)
	if err := (admin.Repository{}).GrantRole(ctx, e.pool, id, admin.RoleSupport, nil); err != nil {
		t.Fatal(err)
	}

	// No sign-in code is sent to it, and none works.
	if err := e.svc.RequestLoginCode(ctxFrom(nextIP()), email); err != nil {
		t.Fatal(err)
	}
	if msgs := e.deliver(); len(msgs) != 0 {
		t.Fatalf("a sign-in code for an account with permissions: %+v", msgs)
	}
	e.principal(squat)

	const ownersPassword = "the owner's own passphrase"
	pw := ownersPassword
	pair, err := e.svc.VerifyEmailCode(ctxFrom(nextIP()), email, codeFrom(t, m), &pw)
	if err != nil || pair != nil {
		t.Fatalf("confirm: tokens %v, err %v; want neither", pair != nil, err)
	}
	if u := e.account(email); !u.EmailVerified() || u.Status != users.StatusActive {
		t.Fatal("not confirmed")
	}
	if _, err := e.svc.Authenticate(ctx, squat.AccessToken); !errors.Is(err, ErrInvalidAccessToken) {
		t.Fatalf("the registrant's session: %v", err)
	}
	if _, err := e.svc.Login(ctxFrom(nextIP()), email, goodPassword); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("the registrant's password: %v", err)
	}
	e.login(email, ownersPassword)

	// Without a password the account is confirmed and has none.
	const second = "staff2@example.com"
	sid, m2 := e.pending(second)
	if err := (admin.Repository{}).GrantRole(ctx, e.pool, sid, admin.RoleSupport, nil); err != nil {
		t.Fatal(err)
	}
	pair, err = e.svc.VerifyEmailCode(ctxFrom(nextIP()), second, codeFrom(t, m2), nil)
	if err != nil || pair != nil {
		t.Fatalf("confirm without a password: tokens %v, err %v", pair != nil, err)
	}
	if u := e.account(second); !u.EmailVerified() || u.PasswordHash != users.NoPassword {
		t.Fatal("not claimed")
	}
	if n := e.liveSessions(sid); n != 0 {
		t.Fatalf("%d live sessions", n)
	}
	mailTo(t, e.deliver(), second, "password was removed")
}

// An invited account has no password. Confirming its address with a code
// signs in, and the invitation link still sets the first password.
func TestCodeConfirmationOfInvitedAccount(t *testing.T) {
	e := newEnv(t)
	boss := staff(t, e, "boss@example.com", admin.RoleAdmin)
	const email = "invited@example.com"
	u, err := e.svc.InviteUser(ctxFrom(nextIP()), boss, email)
	if err != nil {
		t.Fatal(err)
	}
	invitation := mailTo(t, e.deliver(), email, "invited")

	pair, err := e.svc.VerifyEmailCode(ctxFrom(nextIP()), email, e.resentCode(email), nil)
	if err != nil || pair == nil {
		t.Fatalf("confirm an invited account: tokens %v, err %v", pair != nil, err)
	}
	if meta := e.auditMeta("auth.email_verified", u.ID); meta["pw_set"] != false || meta["had_pw"] != false {
		t.Fatalf("audit metadata: %v", meta)
	}
	if n := e.queued(KindSendPasswordRemovedNotice); n != 0 {
		t.Fatalf("%d notices queued for an account that had no password", n)
	}
	if err := e.svc.ResetPassword(ctxFrom(nextIP()), linkToken(t, invitation), "my chosen passphrase"); err != nil {
		t.Fatalf("the invitation link after the code: %v", err)
	}
	e.login(email, "my chosen passphrase")
	// Setting the password signs out everywhere, as it always did.
	if _, err := e.svc.Authenticate(context.Background(), pair.AccessToken); !errors.Is(err, ErrInvalidAccessToken) {
		t.Fatalf("the session the code opened: %v", err)
	}
}

// A card account has no mailbox: no code reaches it and nothing claims it.
func TestCardAccountIsNeverClaimed(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	card, err := users.CreateCard(ctx, e.pool)
	if err != nil {
		t.Fatal(err)
	}
	if claimable(card) {
		t.Fatal("a card account is claimable")
	}
	// Even an unconfirmed one (which the schema does not produce) is not.
	odd := *card
	odd.Status, odd.EmailVerifiedAt = users.StatusPendingVerification, nil
	if claimable(&odd) {
		t.Fatal("an account of kind card is claimable")
	}
	pw := goodPassword
	if _, err := e.svc.VerifyEmailCode(ctxFrom(nextIP()), card.Email, "123456", &pw); !errors.Is(err, ErrInvalidEmailCode) {
		t.Fatalf("verification code for a card account: %v", err)
	}
	if _, err := e.svc.VerifyLoginCode(ctxFrom(nextIP()), card.Email, "123456"); !errors.Is(err, ErrInvalidLoginCode) {
		t.Fatalf("sign-in code for a card account: %v", err)
	}
	// The worker sends it nothing either.
	if err := pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
		return enqueueEmail(ctx, tx, KindSendVerificationEmail, userPayload{UserID: card.ID}, "")
	}); err != nil {
		t.Fatal(err)
	}
	if msgs := e.deliver(); len(msgs) != 0 {
		t.Fatalf("mail to a card account: %+v", msgs)
	}
	after, err := users.GetByID(ctx, e.pool, card.ID)
	if err != nil || after.PasswordHash != card.PasswordHash || after.Status != card.Status || after.Kind != users.KindCard {
		t.Fatalf("the card account changed: %+v %v", after, err)
	}
	if n := e.count(`SELECT count(*) FROM account_email_codes WHERE user_id = $1`, card.ID); n != 0 {
		t.Fatal("a code was stored for a card account")
	}
}

// The worker makes the link and the code under the users row lock and makes
// none for an account that was confirmed, suspended or deleted in the
// meantime.
func TestSendVerificationSkipsAccountConfirmedMeanwhile(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	tokens := func(id uuid.UUID) int {
		return e.count(`SELECT (SELECT count(*) FROM email_verification_tokens WHERE user_id = $1 AND used_at IS NULL) +
			(SELECT count(*) FROM account_email_codes WHERE user_id = $1 AND consumed_at IS NULL)`, id)
	}

	// Confirmed by a sign-in code while the registration e-mail was queued.
	const email = "meanwhile@example.com"
	if err := e.svc.Register(ctxFrom(nextIP()), email, goodPassword); err != nil {
		t.Fatal(err)
	}
	id := e.account(email).ID
	if err := users.MarkEmailVerified(ctx, e.pool, id); err != nil {
		t.Fatal(err)
	}
	if msgs := e.deliver(); len(msgs) != 0 {
		t.Fatalf("verification mail for a confirmed account: %+v", msgs)
	}
	if n := tokens(id); n != 0 {
		t.Fatalf("%d live links or codes for a confirmed account", n)
	}

	// Claimed while a second e-mail was queued: the claim ended the first
	// link and code, and the queued job must not make new ones.
	const claimed = "claimed@example.com"
	cid, m := e.pending(claimed)
	if err := e.svc.ResendCode(ctxFrom(nextIP()), claimed, CodePurposeVerifyEmail); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.VerifyEmailCode(ctxFrom(nextIP()), claimed, codeFrom(t, m), nil); err != nil {
		t.Fatal(err)
	}
	msgs := e.deliver()
	mailTo(t, msgs, claimed, "password was removed")
	if len(msgs) != 1 {
		t.Fatalf("mail after the claim: %+v", msgs)
	}
	if n := tokens(cid); n != 0 {
		t.Fatalf("%d live links or codes after the claim", n)
	}

	// Suspended in the meantime.
	const suspended = "suspended@example.com"
	if err := e.svc.Register(ctxFrom(nextIP()), suspended, goodPassword); err != nil {
		t.Fatal(err)
	}
	sid := e.account(suspended).ID
	if err := users.Suspend(ctx, e.pool, sid, "test"); err != nil {
		t.Fatal(err)
	}
	if msgs := e.deliver(); len(msgs) != 0 || tokens(sid) != 0 {
		t.Fatalf("verification mail for a suspended account: %+v", msgs)
	}

	// An account that is still waiting gets its e-mail, as before.
	const waiting = "waiting@example.com"
	wid, wm := e.pending(waiting)
	if tokens(wid) != 2 || linkToken(t, wm) == "" || codeFrom(t, wm) == "" {
		t.Fatalf("a pending account must get a link and a code: %q", wm.Text)
	}
}

// Sign-in with a password is atomic with credential changes: a session, or a
// second-factor challenge, is created only while the account still has the
// hash the password was checked against.
func TestLoginRefusedWhenCredentialChanged(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	challenges := func(id uuid.UUID) int {
		return e.count(`SELECT count(*) FROM mfa_challenges WHERE user_id = $1`, id)
	}

	// A claim between the password check and the session.
	const email = "interleaved@example.com"
	id, m := e.pending(email)
	stale := e.account(email) // what the sign-in read before the claim
	if _, err := e.svc.VerifyEmailCode(ctxFrom(nextIP()), email, codeFrom(t, m), nil); err != nil {
		t.Fatal(err)
	}
	live := e.liveSessions(id)
	if _, err := e.svc.completeLogin(ctxFrom(nextIP()), id, stale.PasswordHash, ""); !errors.Is(err, errCredentialsChanged) {
		t.Fatalf("session from a password checked before the claim: %v", err)
	}
	if _, err := e.svc.passwordLogin(ctxFrom(nextIP()), email, emailKey(email, email), stale, goodPassword); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("sign-in that read the account before the claim: %v", err)
	}
	if n := e.liveSessions(id); n != live {
		t.Fatalf("live sessions %d, want %d: a session was started from the old password", n, live)
	}
	mailTo(t, e.deliver(), email, "password was removed")

	// A reset between the password check and the session.
	const reset = "reset@example.com"
	rid := e.activeUser(reset)
	stale = e.account(reset)
	if err := e.svc.ForgotPassword(ctxFrom(nextIP()), reset); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.ResetPassword(ctxFrom(nextIP()), linkToken(t, mailTo(t, e.deliver(), reset, "Reset")), "a brand new passphrase"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.completeLogin(ctxFrom(nextIP()), rid, stale.PasswordHash, ""); !errors.Is(err, errCredentialsChanged) {
		t.Fatalf("session from a password checked before the reset: %v", err)
	}
	// A stronger hash of the old password must not be written over the new
	// credential.
	if _, err := e.svc.completeLogin(ctxFrom(nextIP()), rid, stale.PasswordHash, e.hash(goodPassword)); !errors.Is(err, errCredentialsChanged) {
		t.Fatalf("rehash of a replaced password: %v", err)
	}
	if _, err := e.svc.passwordLogin(ctxFrom(nextIP()), reset, emailKey(reset, reset), stale, goodPassword); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("sign-in that read the account before the reset: %v", err)
	}
	if n := e.liveSessions(rid); n != 0 {
		t.Fatalf("%d sessions after a reset and refused sign-ins", n)
	}
	e.login(reset, "a brand new passphrase")
	if got := e.auditMeta("auth.login_failed", rid); got["reason"] != "wrong_password" {
		t.Fatalf("audit of the refused sign-in: %v", got)
	}

	// The same password hashed again by another sign-in (the parameters
	// changed) is not a new credential: the sign-in checks once more and
	// succeeds.
	const upgraded = "upgraded@example.com"
	uid := e.activeUser(upgraded)
	stale = e.account(upgraded)
	again := e.hash(goodPassword)
	res, err := e.svc.completeLogin(ctxFrom(nextIP()), uid, stale.PasswordHash, again)
	if err != nil || res.Tokens == nil {
		t.Fatalf("sign-in that upgrades the hash: %+v %v", res, err)
	}
	if e.account(upgraded).PasswordHash != again {
		t.Fatal("the upgraded hash was not stored")
	}
	res, err = e.svc.passwordLogin(ctxFrom(nextIP()), upgraded, emailKey(upgraded, upgraded), stale, goodPassword)
	if err != nil || res.Tokens == nil {
		t.Fatalf("sign-in that read the hash before another one upgraded it: %+v %v", res, err)
	}

	// Suspended between the password check and the session.
	const blocked = "blocked@example.com"
	bid := e.activeUser(blocked)
	stale = e.account(blocked)
	if err := users.Suspend(ctx, e.pool, bid, "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.completeLogin(ctxFrom(nextIP()), bid, stale.PasswordHash, ""); !errors.Is(err, ErrAccountSuspended) {
		t.Fatalf("session for an account suspended meanwhile: %v", err)
	}
	if n := e.liveSessions(bid); n != 0 {
		t.Fatalf("%d sessions for a suspended account", n)
	}

	// With a second factor the same holds for the challenge.
	const mfa = "mfa@example.com"
	mid := e.activeUser(mfa)
	e.enableMFA(mfa)
	stale = e.account(mfa)
	res, err = e.svc.completeLogin(ctxFrom(nextIP()), mid, stale.PasswordHash, "")
	if err != nil || !res.MFARequired || res.Tokens != nil || challenges(mid) != 1 {
		t.Fatalf("sign-in with a second factor: %+v %v", res, err)
	}
	if err := users.SetPasswordHash(ctx, e.pool, mid, e.hash("changed in the meantime")); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.completeLogin(ctxFrom(nextIP()), mid, stale.PasswordHash, ""); !errors.Is(err, errCredentialsChanged) {
		t.Fatalf("challenge from a password checked before the change: %v", err)
	}
	if n := challenges(mid); n != 1 {
		t.Fatalf("%d challenges, want 1: one was created from the old password", n)
	}
}

// The count of failed sign-ins for an address is cleared by a sign-in that
// succeeded and by no other. A sign-in that read the account before a claim,
// or before a suspension, has the right password for what it read and is
// refused all the same; it must not clear the count either.
func TestSignInFailureCountIsClearedOnlyBySuccess(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	wrong := func(email string, times int) {
		t.Helper()
		for i := range times {
			if _, err := e.svc.Login(ctxFrom(nextIP()), email, "not the password at all"); !errors.Is(err, ErrInvalidCredentials) {
				t.Fatalf("wrong password %d for %s: %v", i+1, email, err)
			}
		}
	}
	// staleSignIn is Login from the point at which it has read the account:
	// it counts the attempt and checks the password against what it read.
	staleSignIn := func(email string, read *users.User, password string) error {
		t.Helper()
		key := emailKey(email, email)
		if err := e.svc.hit(ctxFrom(nextIP()), ruleLoginFailures, key); err != nil {
			t.Fatalf("the attempt itself was limited: %v", err)
		}
		_, err := e.svc.passwordLogin(ctxFrom(nextIP()), email, key, read, password)
		return err
	}

	// Claimed between the read and the session.
	const email = "counted@example.com"
	const ownersPassword = "the owner's own passphrase"
	_, m := e.pending(email)
	wrong(email, 3)
	read := e.account(email)
	pw := ownersPassword
	if pair, err := e.svc.VerifyEmailCode(ctxFrom(nextIP()), email, codeFrom(t, m), &pw); err != nil || pair == nil {
		t.Fatalf("claim: tokens %v, err %v", pair != nil, err)
	}
	if err := staleSignIn(email, read, goodPassword); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("sign-in with the registrant's password after the claim: %v", err)
	}
	if n := e.signInFailures(email); n != 4 {
		t.Fatalf("%d failed sign-ins counted after a refused one, want 4 (three wrong passwords and the refused sign-in)", n)
	}
	// The owner's sign-in succeeds and clears the count.
	e.login(email, ownersPassword)
	if n := e.signInFailures(email); n != 0 {
		t.Fatalf("%d failed sign-ins counted after a successful one", n)
	}

	// Suspended between the read and the session.
	const blocked = "counted-blocked@example.com"
	bid := e.activeUser(blocked)
	wrong(blocked, 2)
	read = e.account(blocked)
	if err := users.Suspend(ctx, e.pool, bid, "test"); err != nil {
		t.Fatal(err)
	}
	if err := staleSignIn(blocked, read, goodPassword); !errors.Is(err, ErrAccountSuspended) {
		t.Fatalf("sign-in to an account suspended meanwhile: %v", err)
	}
	if n := e.signInFailures(blocked); n != 3 {
		t.Fatalf("%d failed sign-ins counted for the suspended account, want 3", n)
	}

	// The right password of an account with a second factor is a success of
	// the password step: the challenge is issued and the count cleared.
	const mfa = "counted-mfa@example.com"
	e.activeUser(mfa)
	e.enableMFA(mfa)
	wrong(mfa, 2)
	res, err := e.svc.Login(ctxFrom(nextIP()), mfa, goodPassword)
	if err != nil || !res.MFARequired {
		t.Fatalf("sign-in with a second factor: %+v %v", res, err)
	}
	if n := e.signInFailures(mfa); n != 0 {
		t.Fatalf("%d failed sign-ins counted after the right password", n)
	}
}

// A password change needs the hash the current password was checked
// against and a live session, both under the row lock.
func TestChangePasswordRefusedWhenCredentialChanged(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	// A is signed in to an unconfirmed account and sends a password change;
	// O claims the account before the change is stored.
	const email = "takeback@example.com"
	const ownersPassword = "the owner's own passphrase"
	id, m := e.pending(email)
	a := e.principal(e.login(email, goodPassword))
	verified := e.account(email).PasswordHash
	pw := ownersPassword
	owner, err := e.svc.VerifyEmailCode(ctxFrom(nextIP()), email, codeFrom(t, m), &pw)
	if err != nil || owner == nil {
		t.Fatalf("claim: %+v %v", owner, err)
	}
	claimed := e.account(email).PasswordHash
	if err := e.svc.applyPasswordChange(ctx, a, verified, e.hash("the registrant is back")); !errors.Is(err, ErrInvalidAccessToken) {
		t.Fatalf("a change that was checked before the claim: %v", err)
	}
	if e.account(email).PasswordHash != claimed {
		t.Fatal("the registrant replaced the owner's password")
	}
	e.principal(owner)
	e.login(email, ownersPassword)
	if _, err := e.svc.Login(ctxFrom(nextIP()), email, "the registrant is back"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("the registrant's new password: %v", err)
	}
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE action = 'auth.password_changed' AND target_id = $1`, id.String()); n != 0 {
		t.Fatal("a refused change was audited as done")
	}

	// The same after a reset: the session is gone and so is the hash.
	const reset = "resetchange@example.com"
	e.activeUser(reset)
	p := e.principal(e.login(reset, goodPassword))
	verified = e.account(reset).PasswordHash
	if err := e.svc.ForgotPassword(ctxFrom(nextIP()), reset); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.ResetPassword(ctxFrom(nextIP()), linkToken(t, mailTo(t, e.deliver(), reset, "Reset")), "a brand new passphrase"); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.applyPasswordChange(ctx, p, verified, e.hash("stale change")); !errors.Is(err, ErrInvalidAccessToken) {
		t.Fatalf("a change that was checked before the reset: %v", err)
	}
	e.login(reset, "a brand new passphrase")

	// A live session is not enough: the hash must be the one that was
	// checked (two changes of the same session, both checked first).
	const twice = "twice@example.com"
	tid := e.activeUser(twice)
	p = e.principal(e.login(twice, goodPassword))
	verified = e.account(twice).PasswordHash
	if err := e.svc.applyPasswordChange(ctx, p, verified, e.hash("the first new passphrase")); err != nil {
		t.Fatalf("change: %v", err)
	}
	if err := e.svc.applyPasswordChange(ctx, p, verified, e.hash("the second new passphrase")); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("a second change checked against the replaced hash: %v", err)
	}
	e.login(twice, "the first new passphrase")
	if _, err := e.svc.Login(ctxFrom(nextIP()), twice, "the second new passphrase"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("the refused password: %v", err)
	}
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE action = 'auth.password_changed' AND target_id = $1`, tid.String()); n != 1 {
		t.Fatalf("%d changes audited, want 1", n)
	}
}

// A sign-in that passed the old password and waits for its second factor
// cannot be completed after the password was changed or reset.
func TestPasswordChangeAndResetEndSecondFactorChallenges(t *testing.T) {
	e := newEnv(t)
	ctx := ctxFrom(nextIP())

	const email = "changer@example.com"
	e.activeUser(email)
	p := e.principal(e.login(email, goodPassword))
	setup, err := e.svc.SetupMFA(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.EnableMFA(ctx, p, goodPassword, totpFor(t, setup, e.now())); err != nil {
		t.Fatal(err)
	}
	e.advance(30 * time.Second) // the enabling code's step is spent
	waiting := e.challenge(email)
	if err := e.svc.ChangePassword(ctx, p, goodPassword, "a different passphrase"); err != nil {
		t.Fatalf("change: %v", err)
	}
	if _, err := e.svc.VerifyMFA(ctxFrom(nextIP()), waiting, totpFor(t, setup, e.now())); !errors.Is(err, ErrInvalidMFAToken) {
		t.Fatalf("challenge from before the change: %v", err)
	}
	// A challenge from the new password works.
	res, err := e.svc.Login(ctxFrom(nextIP()), email, "a different passphrase")
	if err != nil || !res.MFARequired {
		t.Fatalf("sign-in after the change: %+v %v", res, err)
	}
	if _, err := e.svc.VerifyMFA(ctxFrom(nextIP()), res.MFAToken, totpFor(t, setup, e.now())); err != nil {
		t.Fatalf("second factor after the change: %v", err)
	}

	const reset = "resetter@example.com"
	e.activeUser(reset)
	rsetup := e.enableMFA(reset)
	waiting = e.challenge(reset)
	if err := e.svc.ForgotPassword(ctxFrom(nextIP()), reset); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.ResetPassword(ctxFrom(nextIP()), linkToken(t, mailTo(t, e.deliver(), reset, "Reset")), "a brand new passphrase"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.VerifyMFA(ctxFrom(nextIP()), waiting, totpFor(t, rsetup, e.now())); !errors.Is(err, ErrInvalidMFAToken) {
		t.Fatalf("challenge from before the reset: %v", err)
	}
}

// A request that was authenticated just before its session ended (a claim
// or a reset by someone else) must not delete the account.
func TestDeleteOwnAccountNeedsALiveSession(t *testing.T) {
	e := newEnv(t)
	const email = "keepme@example.com"
	id := e.activeUser(email)
	p := e.principal(e.login(email, goodPassword))
	if _, err := e.svc.Repo().RevokeAllSessions(context.Background(), e.pool, id, ReasonAdminRevoked); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.DeleteOwnAccount(ctxFrom(nextIP()), p, goodPassword, ""); !errors.Is(err, ErrInvalidAccessToken) {
		t.Fatalf("delete with an ended session: %v", err)
	}
	if u := e.account(email); u.Status != users.StatusActive {
		t.Fatalf("the account was deleted: %s", u.Status)
	}
}

// The same for the second factor: a request whose session ended while it
// was running (a claim or a reset by someone else revokes the sessions)
// neither adds an authenticator to the account nor removes one.
func TestSecondFactorManagementNeedsALiveSession(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	const email = "factor@example.com"
	id := e.activeUser(email)
	endSessions := func() {
		t.Helper()
		if _, err := e.svc.Repo().RevokeAllSessions(ctx, e.pool, id, ReasonAdminRevoked); err != nil {
			t.Fatal(err)
		}
	}
	rows := func(where string) int {
		t.Helper()
		return e.count(`SELECT count(*) FROM user_totp WHERE user_id = $1 AND `+where, id)
	}

	// Setup.
	stale := e.principal(e.login(email, goodPassword))
	endSessions()
	if _, err := e.svc.SetupMFA(ctxFrom(nextIP()), stale); !errors.Is(err, ErrInvalidAccessToken) {
		t.Fatalf("setup with an ended session: %v", err)
	}
	if n := rows("true"); n != 0 {
		t.Fatalf("%d authenticator rows after a refused setup", n)
	}

	// Enable: the setup is the caller's own, the session ends before the
	// code is confirmed.
	stale = e.principal(e.login(email, goodPassword))
	setup, err := e.svc.SetupMFA(ctxFrom(nextIP()), stale)
	if err != nil {
		t.Fatal(err)
	}
	endSessions()
	if _, err := e.svc.EnableMFA(ctxFrom(nextIP()), stale, goodPassword, totpFor(t, setup, e.now())); !errors.Is(err, ErrInvalidAccessToken) {
		t.Fatalf("enable with an ended session: %v", err)
	}
	if n := rows("enabled_at IS NOT NULL"); n != 0 {
		t.Fatal("the second factor was enabled")
	}

	// Disable and new recovery codes, on an account that uses a second
	// factor.
	live := e.principal(e.login(email, goodPassword))
	if setup, err = e.svc.SetupMFA(ctxFrom(nextIP()), live); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.EnableMFA(ctxFrom(nextIP()), live, goodPassword, totpFor(t, setup, e.now())); err != nil {
		t.Fatal(err)
	}
	endSessions()
	e.advance(30 * time.Second)
	if err := e.svc.DisableMFA(ctxFrom(nextIP()), live, goodPassword, totpFor(t, setup, e.now())); !errors.Is(err, ErrInvalidAccessToken) {
		t.Fatalf("disable with an ended session: %v", err)
	}
	if _, err := e.svc.RegenerateRecoveryCodes(ctxFrom(nextIP()), live, totpFor(t, setup, e.now())); !errors.Is(err, ErrInvalidAccessToken) {
		t.Fatalf("new recovery codes with an ended session: %v", err)
	}
	if n := rows("enabled_at IS NOT NULL"); n != 1 {
		t.Fatal("the second factor was removed")
	}
	if n := e.count(`SELECT count(*) FROM user_recovery_codes WHERE user_id = $1 AND used_at IS NULL`, id); n != 10 {
		t.Fatalf("%d unused recovery codes, want the 10 from enabling", n)
	}
	// The code was not used up by the refused calls: it still completes a
	// sign-in.
	res, err := e.svc.Login(ctxFrom(nextIP()), email, goodPassword)
	if err != nil || !res.MFARequired {
		t.Fatalf("sign-in: %v", err)
	}
	if _, err := e.svc.VerifyMFA(ctxFrom(nextIP()), res.MFAToken, totpFor(t, setup, e.now())); err != nil {
		t.Fatalf("second factor after the refused calls: %v", err)
	}
}

// Password sign-ins run while the address is claimed. Whatever the
// interleaving, the only live session afterwards is the claim's: a sign-in
// either came first and was revoked by the claim, or saw the changed
// credential and was refused. No transaction waits for another in a circle.
func TestClaimDuringConcurrentSignIns(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	const email = "busy@example.com"
	id, m := e.pending(email)
	code := codeFrom(t, m)

	const workers, rounds = 6, 4
	var (
		wg       sync.WaitGroup
		signedIn atomic.Int64
	)
	start := make(chan struct{})
	unexpected := make(chan error, workers*rounds)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for range rounds {
				_, err := e.svc.Login(ctxFrom(nextIP()), email, goodPassword)
				var limited *RateLimitError
				switch {
				case err == nil:
					signedIn.Add(1)
				case errors.Is(err, ErrInvalidCredentials), errors.As(err, &limited):
					// Refused after the claim; the fifth refusal in a row
					// reaches the limit on failed sign-ins.
				default:
					unexpected <- err
				}
			}
		}()
	}
	close(start)
	pair, err := e.svc.VerifyEmailCode(ctxFrom(nextIP()), email, code, nil)
	wg.Wait()
	close(unexpected)
	if err != nil || pair == nil {
		t.Fatalf("claim during sign-ins: tokens %v, err %v", pair != nil, err)
	}
	for err := range unexpected {
		t.Errorf("sign-in during the claim: %v", err)
	}
	rows, err := e.pool.Query(ctx, `SELECT id FROM user_sessions WHERE user_id = $1 AND revoked_at IS NULL`, id)
	if err != nil {
		t.Fatal(err)
	}
	live, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		t.Fatal(err)
	}
	if len(live) != 1 || live[0] != pair.SessionID {
		t.Fatalf("live sessions after the claim: %d (%d sign-ins succeeded before it); want the claim's only", len(live), signedIn.Load())
	}
	if u := e.account(email); u.PasswordHash != users.NoPassword || !u.EmailVerified() {
		t.Fatal("the account was not claimed")
	}
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE action = 'auth.email_verified' AND target_id = $1`, id.String()); n != 1 {
		t.Fatalf("%d confirmations audited, want 1", n)
	}
}

// adrQuery returns the query that ADR-0031 (amendment of 2026-12-13) gives
// operators to find accounts that a code confirmed before codes claimed
// accounts. It is read from the document, so the two cannot drift apart.
func adrQuery(t *testing.T) string {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	adr := filepath.Join(filepath.Dir(file), "..", "..", "docs", "architecture", "architecture-decisions",
		"0031-scratch-cards-and-email-sign-in-codes.md")
	b, err := os.ReadFile(adr)
	if err != nil {
		t.Fatal(err)
	}
	_, after, found := strings.Cut(string(b), "### Accounts confirmed by a code before this change")
	if !found {
		t.Fatal("the section is missing from ADR-0031")
	}
	_, after, found = strings.Cut(after, "```sql\n")
	query, _, closed := strings.Cut(after, "```")
	if !found || !closed {
		t.Fatal("the query is missing from ADR-0031")
	}
	return strings.TrimSuffix(strings.TrimSpace(query), ";")
}

// The ADR's query finds exactly the accounts that are still exposed: those a
// code confirmed, as the releases before this change did (the address marked
// verified, the method audited, password and sessions left alone), that had
// a password and have not reset it since.
func TestADRQueryFindsAccountsConfirmedBeforeClaims(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	confirmedBefore := func(id uuid.UUID, method string) {
		t.Helper()
		err := pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
			if err := users.MarkEmailVerified(ctx, tx, id); err != nil {
				return err
			}
			return audit.Record(ctx, tx, audit.User(id, "auth.email_verified").Target("user", id.String()).With("method", method))
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	// Still exposed: registered with a password, confirmed by a code.
	byCode, _ := e.pending("by-code@example.com")
	confirmedBefore(byCode, "code")
	bySignInCode, _ := e.pending("by-sign-in-code@example.com")
	confirmedBefore(bySignInCode, SignInMethodEmailCode)

	// Not exposed: the account never had a password.
	fresh, err := users.Create(ctx, e.pool, "fresh@example.com", users.NoPassword)
	if err != nil {
		t.Fatal(err)
	}
	confirmedBefore(fresh.ID, SignInMethodEmailCode)
	// The password was reset afterwards.
	reset, _ := e.pending("reset-since@example.com")
	confirmedBefore(reset, "code")
	if err := e.svc.ForgotPassword(ctxFrom(nextIP()), "reset-since@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.ResetPassword(ctxFrom(nextIP()), linkToken(t, mailTo(t, e.deliver(), "reset-since@example.com", "Reset")), "a brand new passphrase"); err != nil {
		t.Fatal(err)
	}
	// The account was deleted.
	gone, _ := e.pending("gone@example.com")
	confirmedBefore(gone, "code")
	if err := users.Anonymise(ctx, e.pool, gone); err != nil {
		t.Fatal(err)
	}
	// Confirmed by the link, which never signed anyone in.
	_, lm := e.pending("by-link@example.com")
	if err := e.svc.VerifyEmail(ctxFrom(nextIP()), linkToken(t, lm)); err != nil {
		t.Fatal(err)
	}
	// Claimed, as a code does now, with a password and without one.
	_, cm := e.pending("claimed@example.com")
	pw := "the owner's own passphrase"
	if _, err := e.svc.VerifyEmailCode(ctxFrom(nextIP()), "claimed@example.com", codeFrom(t, cm), &pw); err != nil {
		t.Fatal(err)
	}
	_, nm := e.pending("claimed-no-password@example.com")
	if _, err := e.svc.VerifyEmailCode(ctxFrom(nextIP()), "claimed-no-password@example.com", codeFrom(t, nm), nil); err != nil {
		t.Fatal(err)
	}

	rows, err := e.pool.Query(ctx, adrQuery(t))
	if err != nil {
		t.Fatalf("the query of ADR-0031 does not run: %v", err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var (
			id     uuid.UUID
			email  string
			at     time.Time
			method string
		)
		if err := rows.Scan(&id, &email, &at, &method); err != nil {
			t.Fatal(err)
		}
		got = append(got, email+" "+method)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	want := []string{"by-code@example.com code", "by-sign-in-code@example.com email_code"}
	if !slices.Equal(got, want) {
		t.Fatalf("the query of ADR-0031 found %q, want %q", got, want)
	}
}
