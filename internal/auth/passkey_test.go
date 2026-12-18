package auth

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/auth/passkeytest"
	"github.com/rtlbd/routevpn-core/internal/notifications"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/users"
)

const (
	testRPID   = "app.example.com"
	testOrigin = "https://app.example.com"
)

// memCeremonies is an in-memory CeremonyStore.
type memCeremonies struct {
	mu   sync.Mutex
	m    map[string][]byte
	ttl  time.Duration
	fail bool
}

func (m *memCeremonies) Put(_ context.Context, key string, value []byte, ttl time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail {
		return errors.New("store down")
	}
	m.m[key] = append([]byte(nil), value...)
	m.ttl = ttl
	return nil
}

func (m *memCeremonies) Take(_ context.Context, key string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail {
		return nil, errors.New("store down")
	}
	v, ok := m.m[key]
	if !ok {
		return nil, nil
	}
	delete(m.m, key)
	return v, nil
}

// fakeCards accepts one number per account.
type fakeCards map[uuid.UUID]string

func (f fakeCards) AccountCardMatches(_ context.Context, id uuid.UUID, input string) (bool, error) {
	return f[id] != "" && f[id] == input, nil
}

func (f fakeCards) AccountCardHint(_ context.Context, id uuid.UUID) (string, error) {
	if n := f[id]; len(n) >= 4 {
		return n[len(n)-4:], nil
	}
	return "", nil
}

type pkEnv struct {
	*env
	pk    *Passkeys
	store *memCeremonies
	cards fakeCards
}

func newPasskeyEnv(t *testing.T) *pkEnv {
	t.Helper()
	e := newEnv(t)
	store := &memCeremonies{m: map[string][]byte{}}
	cards := fakeCards{}
	pk, err := NewPasskeys(PasskeysConfig{Auth: e.svc, Ceremonies: store, Cards: cards,
		RelyingParty: RelyingParty{ID: testRPID, Name: "RouteVPN", Origins: []string{testOrigin}}})
	if err != nil {
		t.Fatal(err)
	}
	return &pkEnv{env: e, pk: pk, store: store, cards: cards}
}

func optionsJSON(t *testing.T, c *Ceremony) []byte {
	t.Helper()
	b, err := json.Marshal(c.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// add registers a with the account of p (password re).
func (e *pkEnv) add(p *authctx.Principal, a *passkeytest.Authenticator, re Reauth, name string) (*Passkey, error) {
	e.t.Helper()
	c, err := e.pk.RegistrationOptions(ctxFrom(nextIP()), p, re)
	if err != nil {
		return nil, err
	}
	cred, err := a.Register(optionsJSON(e.t, c))
	if err != nil {
		e.t.Fatalf("authenticator: %v", err)
	}
	return e.pk.Register(ctxFrom(nextIP()), p, c.ID, name, cred)
}

// signIn signs in with a.
func (e *pkEnv) signIn(a *passkeytest.Authenticator) (*TokenPair, error) {
	e.t.Helper()
	ctx := ctxFrom(nextIP())
	c, err := e.pk.LoginOptions(ctx)
	if err != nil {
		e.t.Fatalf("login options: %v", err)
	}
	cred, err := a.Login(optionsJSON(e.t, c))
	if err != nil {
		e.t.Fatalf("authenticator: %v", err)
	}
	return e.pk.Login(ctx, c.ID, cred)
}

func (e *pkEnv) passkeys(id uuid.UUID) int {
	return e.count(`SELECT count(*) FROM user_passkeys WHERE user_id = $1`, id)
}

func TestPasskeyRegistrationAndSignIn(t *testing.T) {
	e := newPasskeyEnv(t)
	ctx := context.Background()
	const email = "pia@example.com"
	id := e.activeUser(email)
	p := e.principal(e.login(email, goodPassword))
	if p.PasskeySession || p.StrongSession() {
		t.Fatal("a password session is not a two-factor session")
	}

	// The registration options: the inner object, for this relying party,
	// a discoverable credential with user verification, no attestation.
	c, err := e.pk.RegistrationOptions(ctxFrom(nextIP()), p, Reauth{Password: goodPassword})
	if err != nil {
		t.Fatal(err)
	}
	if e.store.ttl != 5*time.Minute {
		t.Fatalf("ceremony TTL %v", e.store.ttl)
	}
	var opts struct {
		RP struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"rp"`
		User struct {
			ID          string `json:"id"`
			Name        string `json:"name"`
			DisplayName string `json:"displayName"`
		} `json:"user"`
		Challenge string `json:"challenge"`
		Params    []struct {
			Alg int `json:"alg"`
		} `json:"pubKeyCredParams"`
		Selection struct {
			ResidentKey      string `json:"residentKey"`
			UserVerification string `json:"userVerification"`
		} `json:"authenticatorSelection"`
		Attestation string `json:"attestation"`
		Extensions  struct {
			CredProps bool `json:"credProps"`
		} `json:"extensions"`
		PublicKey json.RawMessage `json:"publicKey"`
	}
	raw := optionsJSON(t, c)
	if err := json.Unmarshal(raw, &opts); err != nil {
		t.Fatal(err)
	}
	uid, _ := base64.RawURLEncoding.DecodeString(opts.User.ID)
	if opts.RP.ID != testRPID || opts.RP.Name != "RouteVPN" || !bytes.Equal(uid, id[:]) || opts.User.Name != email ||
		opts.User.DisplayName != email || opts.Selection.ResidentKey != "required" || opts.Selection.UserVerification != "required" ||
		opts.Attestation != "none" || !opts.Extensions.CredProps || opts.PublicKey != nil || len(opts.Params) != 3 ||
		opts.Params[0].Alg != -7 || opts.Params[1].Alg != -8 || opts.Params[2].Alg != -257 {
		t.Fatalf("creation options: %s", raw)
	}
	if _, err := base64.RawURLEncoding.DecodeString(opts.Challenge); err != nil || len(opts.Challenge) < 43 {
		t.Fatalf("challenge %q", opts.Challenge)
	}

	a := passkeytest.New(testOrigin)
	cred, err := a.Register(raw)
	if err != nil {
		t.Fatal(err)
	}
	added, err := e.pk.Register(ctxFrom(nextIP()), p, c.ID, "  My phone  ", cred)
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	if added.Name != "My phone" || added.Synced || added.LastUsedAt != nil {
		t.Fatalf("added: %+v", added)
	}
	if m := e.auditMeta("auth.passkey_added", id); m["passkey_id"] != added.ID.String() || m["synced"] != false {
		t.Fatalf("audit: %v", m)
	}
	if n := e.notices(id, notifications.PasskeyAdded); n != 1 {
		t.Fatalf("%d passkey_added notices", n)
	}
	// The ceremony is used once.
	if _, err := e.pk.Register(ctxFrom(nextIP()), p, c.ID, "again", cred); !errors.Is(err, ErrInvalidCeremony) {
		t.Fatalf("ceremony reuse: %v", err)
	}
	// The same authenticator is excluded the next time.
	c2, err := e.pk.RegistrationOptions(ctxFrom(nextIP()), p, Reauth{Password: goodPassword})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Register(optionsJSON(t, c2)); !errors.Is(err, passkeytest.ErrExcluded) {
		t.Fatalf("exclusion: %v", err)
	}

	// The sign-in options name no account.
	lc, err := e.pk.LoginOptions(ctxFrom(nextIP()))
	if err != nil {
		t.Fatal(err)
	}
	var req map[string]any
	if err := json.Unmarshal(optionsJSON(t, lc), &req); err != nil {
		t.Fatal(err)
	}
	if req["rpId"] != testRPID || req["userVerification"] != "required" || req["allowCredentials"] != nil || req["challenge"] == "" {
		t.Fatalf("request options: %v", req)
	}

	pair, err := e.signIn(a)
	if err != nil {
		t.Fatalf("passkey sign-in: %v", err)
	}
	pp := e.principal(pair)
	if pp.UserID != id || !pp.PasskeySession || pp.MFAEnabled || !pp.StrongSession() {
		t.Fatalf("passkey principal: %+v", pp)
	}
	var (
		count    int64
		lastUsed *time.Time
		sessPK   *uuid.UUID
	)
	if err := e.pool.QueryRow(ctx, `SELECT sign_count, last_used_at FROM user_passkeys WHERE id = $1`, added.ID).Scan(&count, &lastUsed); err != nil {
		t.Fatal(err)
	}
	if count != 1 || lastUsed == nil {
		t.Fatalf("after sign-in: count %d, last used %v", count, lastUsed)
	}
	if err := e.pool.QueryRow(ctx, `SELECT passkey_id FROM user_sessions WHERE id = $1`, pair.SessionID).Scan(&sessPK); err != nil || sessPK == nil || *sessPK != added.ID {
		t.Fatalf("session passkey %v %v", sessPK, err)
	}
	var method string
	if err := e.pool.QueryRow(ctx, `SELECT metadata->>'method' FROM audit_logs WHERE action = 'auth.login_succeeded'
		AND actor_id = $1 ORDER BY id DESC LIMIT 1`, id).Scan(&method); err != nil || method != "passkey" {
		t.Fatalf("login audit method %q %v", method, err)
	}
	// Again: the counter moves on.
	if _, err := e.signIn(a); err != nil {
		t.Fatalf("second sign-in: %v", err)
	}
	if list, err := e.pk.ListPasskeys(ctx, pp); err != nil || len(list) != 1 || list[0].LastUsedAt == nil {
		t.Fatalf("list: %+v %v", list, err)
	}

	// Nothing secret reached the audit log.
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE metadata::text LIKE '%' || $1 || '%'`,
		base64.RawURLEncoding.EncodeToString(a.CredentialID())); n != 0 {
		t.Fatal("the credential ID reached the audit log")
	}
	if res, err := audit.Verify(ctx, e.pool); err != nil || !res.OK() {
		t.Fatalf("audit chain: %+v %v", res, err)
	}
}

func TestPasskeySignInFailures(t *testing.T) {
	e := newPasskeyEnv(t)
	ctx := context.Background()
	id := e.activeUser("quinn@example.com")
	p := e.principal(e.login("quinn@example.com", goodPassword))
	a := passkeytest.New(testOrigin)
	if _, err := e.add(p, a, Reauth{Password: goodPassword}, "key"); err != nil {
		t.Fatal(err)
	}

	// An unknown or used ceremony.
	lc, _ := e.pk.LoginOptions(ctxFrom(nextIP()))
	cred, _ := a.Login(optionsJSON(t, lc))
	if _, err := e.pk.Login(ctxFrom(nextIP()), "no-such-ceremony", cred); !errors.Is(err, ErrPasskeySignIn) {
		t.Fatalf("unknown ceremony: %v", err)
	}
	if _, err := e.pk.Login(ctxFrom(nextIP()), lc.ID, cred); err != nil {
		t.Fatalf("sign-in: %v", err)
	}
	if _, err := e.pk.Login(ctxFrom(nextIP()), lc.ID, cred); !errors.Is(err, ErrPasskeySignIn) {
		t.Fatalf("used ceremony: %v", err)
	}
	// A registration ceremony is not a sign-in ceremony.
	rc, _ := e.pk.RegistrationOptions(ctxFrom(nextIP()), p, Reauth{Password: goodPassword})
	lc, _ = e.pk.LoginOptions(ctxFrom(nextIP()))
	cred, _ = a.Login(optionsJSON(t, lc))
	if _, err := e.pk.Login(ctxFrom(nextIP()), rc.ID, cred); !errors.Is(err, ErrPasskeySignIn) {
		t.Fatalf("registration ceremony: %v", err)
	}
	// Garbage and oversize credentials.
	lc, _ = e.pk.LoginOptions(ctxFrom(nextIP()))
	if _, err := e.pk.Login(ctxFrom(nextIP()), lc.ID, []byte(`{"id":"x"}`)); !errors.Is(err, ErrPasskeySignIn) {
		t.Fatalf("garbage: %v", err)
	}
	lc, _ = e.pk.LoginOptions(ctxFrom(nextIP()))
	if _, err := e.pk.Login(ctxFrom(nextIP()), lc.ID, bytes.Repeat([]byte(" "), MaxCredentialBytes+1)); !errors.Is(err, ErrPasskeySignIn) {
		t.Fatalf("oversize: %v", err)
	}
	// Another origin, an unregistered authenticator, no user verification,
	// another account's user handle.
	for name, mutate := range map[string]func(*passkeytest.Authenticator){
		"origin":  func(x *passkeytest.Authenticator) { x.Origin = "https://evil.example.net" },
		"no UV":   func(x *passkeytest.Authenticator) { x.NoUV = true },
		"handle":  func(x *passkeytest.Authenticator) { h := uuid.New(); x.SetUserHandle(h[:]) },
		"rp hash": func(x *passkeytest.Authenticator) { x.RPID = "example.com" },
	} {
		b := *a
		mutate(&b)
		if _, err := e.signIn(&b); !errors.Is(err, ErrPasskeySignIn) {
			t.Fatalf("%s: %v", name, err)
		}
		a.Counter = b.Counter
	}
	stranger := passkeytest.New(testOrigin)
	stranger.SetUserHandle(id[:])
	if _, err := e.signIn(stranger); !errors.Is(err, ErrPasskeySignIn) {
		t.Fatalf("unregistered passkey: %v", err)
	}
	if n := e.count(`SELECT count(*) FROM audit_logs WHERE action = 'auth.login_failed' AND metadata->>'method' = 'passkey'`); n < 8 {
		t.Fatalf("%d failed passkey sign-ins audited", n)
	}

	// A suspended account learns it only with a valid assertion.
	if err := users.Suspend(ctx, e.pool, id, "abuse"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.signIn(a); !errors.Is(err, ErrAccountSuspended) {
		t.Fatalf("suspended: %v", err)
	}
	if _, err := e.signIn(stranger); !errors.Is(err, ErrPasskeySignIn) {
		t.Fatalf("suspended, unknown passkey: %v", err)
	}
}

func TestPasskeyCloneDetection(t *testing.T) {
	e := newPasskeyEnv(t)
	ctx := context.Background()
	id := e.activeUser("rui@example.com")
	p := e.principal(e.login("rui@example.com", goodPassword))
	a := passkeytest.New(testOrigin)
	pk, err := e.add(p, a, Reauth{Password: goodPassword}, "key")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.signIn(a); err != nil { // counter 1
		t.Fatal(err)
	}
	if _, err := e.signIn(a); err != nil { // counter 2
		t.Fatal(err)
	}
	// A copy of the key with an older counter.
	clone := *a
	clone.Counter = 0 // presents 1
	if _, err := e.signIn(&clone); !errors.Is(err, ErrPasskeySignIn) {
		t.Fatalf("clone: %v", err)
	}
	m := e.auditMeta("auth.passkey_clone_suspected", id)
	if m["passkey_id"] != pk.ID.String() || m["stored_count"] != float64(2) || m["presented_count"] != float64(1) {
		t.Fatalf("clone audit: %v", m)
	}
	// The same counter again is refused too.
	same := *a
	same.Step = 0 // presents 2
	if _, err := e.signIn(&same); !errors.Is(err, ErrPasskeySignIn) {
		t.Fatalf("equal counter: %v", err)
	}
	var count int64
	_ = e.pool.QueryRow(ctx, `SELECT sign_count FROM user_passkeys WHERE id = $1`, pk.ID).Scan(&count)
	if count != 2 {
		t.Fatalf("stored counter %d", count)
	}
	// The real authenticator goes on.
	if _, err := e.signIn(a); err != nil {
		t.Fatalf("after the clone: %v", err)
	}

	// A synced passkey without a counter (always 0) signs in every time.
	e.activeUser("sync@example.com")
	ps := e.principal(e.login("sync@example.com", goodPassword))
	s := passkeytest.New(testOrigin)
	s.Step, s.Synced = 0, true
	added, err := e.add(ps, s, Reauth{Password: goodPassword}, "synced")
	if err != nil || !added.Synced {
		t.Fatalf("synced: %+v %v", added, err)
	}
	for i := 0; i < 3; i++ {
		if _, err := e.signIn(s); err != nil {
			t.Fatalf("synced sign-in %d: %v", i, err)
		}
	}
}

func TestPasskeyReauth(t *testing.T) {
	e := newPasskeyEnv(t)
	ctx := context.Background()
	const email = "sam@example.com"
	e.activeUser(email)
	p := e.principal(e.login(email, goodPassword))
	opts := func(p *authctx.Principal, re Reauth) error {
		_, err := e.pk.RegistrationOptions(ctxFrom(nextIP()), p, re)
		return err
	}
	if err := opts(p, Reauth{Password: "wrong password here"}); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("wrong password: %v", err)
	}
	if err := opts(p, Reauth{}); !isInvalidPassword(err) {
		t.Fatalf("no password: %v", err)
	}
	var ve *users.ValidationError
	if err := opts(p, Reauth{Password: goodPassword, CardCode: "1234"}); !errors.As(err, &ve) || ve.Fields[0].Field != "card_code" {
		t.Fatalf("card code for an e-mail account: %v", err)
	}

	// Two-factor authentication on: the code too, unless the session was
	// started with a passkey.
	setup := e.enableMFA(email)
	pair := e.challenge(email)
	tp, err := e.svc.VerifyMFA(ctxFrom(nextIP()), pair, totpFor(t, setup, e.now()))
	if err != nil {
		t.Fatal(err)
	}
	e.advance(30 * time.Second)
	p = e.principal(tp)
	if err := opts(p, Reauth{Password: goodPassword}); !errors.As(err, &ve) || ve.Fields[0].Field != "code" {
		t.Fatalf("no code: %v", err)
	}
	if err := opts(p, Reauth{Password: goodPassword, Code: "000000"}); !errors.Is(err, ErrInvalidMFACode) {
		t.Fatalf("wrong code: %v", err)
	}
	a := passkeytest.New(testOrigin)
	if _, err := e.add(p, a, Reauth{Password: goodPassword, Code: totpFor(t, setup, e.now())}, "key"); err != nil {
		t.Fatalf("with the code: %v", err)
	}
	e.advance(30 * time.Second)
	pkPair, err := e.signIn(a)
	if err != nil {
		t.Fatal(err)
	}
	pp := e.principal(pkPair)
	if !pp.PasskeySession || !pp.MFAEnabled {
		t.Fatalf("passkey session of a 2FA account: %+v", pp)
	}
	if _, err := e.add(pp, passkeytest.New(testOrigin), Reauth{Password: goodPassword}, "second"); err != nil {
		t.Fatalf("passkey session without a code: %v", err)
	}
	if err := opts(pp, Reauth{Password: "wrong password here"}); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("passkey session, wrong password: %v", err)
	}
	// Removing needs no code, but the password.
	list, _ := e.pk.ListPasskeys(ctx, p)
	if err := e.pk.RemovePasskey(ctxFrom(nextIP()), p, list[1].ID, Reauth{Password: "wrong password here"}); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("remove, wrong password: %v", err)
	}
	if err := e.pk.RemovePasskey(ctxFrom(nextIP()), p, list[1].ID, Reauth{Password: goodPassword}); err != nil {
		t.Fatalf("remove: %v", err)
	}

	// The checks share a limit per account, which fails closed.
	var rl *RateLimitError
	err = nil
	for i := 0; i < 20 && !errors.As(err, &rl); i++ {
		err = opts(p, Reauth{Password: "wrong password here"})
	}
	if !errors.As(err, &rl) {
		t.Fatalf("no limit: %v", err)
	}
	if err := e.pk.RemovePasskey(ctxFrom(nextIP()), p, list[0].ID, Reauth{Password: goodPassword}); !errors.As(err, &rl) {
		t.Fatalf("remove shares the limit: %v", err)
	}
	// No password, an unverified address.
	const nopw = "nopw@example.com"
	nid := e.activeUser(nopw)
	np := e.principal(e.login(nopw, goodPassword))
	if _, err := e.pool.Exec(ctx, `UPDATE users SET password_hash = $2 WHERE id = $1`, nid, users.NoPassword); err != nil {
		t.Fatal(err)
	}
	if err := opts(np, Reauth{}); !errors.Is(err, ErrPasswordNotSet) {
		t.Fatalf("no password: %v", err)
	}
	e.pending("unverified@example.com")
	up := e.principal(e.login("unverified@example.com", goodPassword))
	if err := opts(up, Reauth{Password: goodPassword}); !errors.Is(err, ErrPasskeyEmailNotVerified) {
		t.Fatalf("unverified: %v", err)
	}
}

func TestPasskeyReauthFailsClosed(t *testing.T) {
	e := newPasskeyEnv(t)
	e.activeUser("tara@example.com")
	p := e.principal(e.login("tara@example.com", goodPassword))
	e.lim.setFail(true)
	if _, err := e.pk.RegistrationOptions(ctxFrom(nextIP()), p, Reauth{Password: goodPassword}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("options with the limiter down: %v", err)
	}
	if _, err := e.pk.LoginOptions(ctxFrom(nextIP())); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("login options with the limiter down: %v", err)
	}
	e.lim.setFail(false)
	e.store.fail = true
	if _, err := e.pk.LoginOptions(ctxFrom(nextIP())); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("login options with the store down: %v", err)
	}
	if _, err := e.pk.Login(ctxFrom(nextIP()), "x", []byte(`{}`)); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("login with the store down: %v", err)
	}
}

func TestPasskeyCardAccountReauth(t *testing.T) {
	e := newPasskeyEnv(t)
	ctx := context.Background()
	id := e.activeUser("card-holder@example.com")
	p := e.principal(e.login("card-holder@example.com", goodPassword))
	// Made a card account in place: the re-check is what is under test.
	if _, err := e.pool.Exec(ctx, `UPDATE users SET kind = 'card', email = $1::text || '@card.invalid', password_hash = '!' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	e.cards[id] = "123456789012"
	opts := func(re Reauth) (*Ceremony, error) { return e.pk.RegistrationOptions(ctxFrom(nextIP()), p, re) }
	if _, err := opts(Reauth{CardCode: "999999999999"}); !errors.Is(err, ErrInvalidCredentials) || !errors.Is(err, ErrInvalidCardCode) {
		t.Fatalf("wrong card: %v", err)
	}
	var ve *users.ValidationError
	if _, err := opts(Reauth{Password: goodPassword}); !errors.As(err, &ve) || ve.Fields[0].Field != "card_code" {
		t.Fatalf("password for a card account: %v", err)
	}
	if _, err := opts(Reauth{}); !errors.As(err, &ve) || ve.Fields[0].Field != "card_code" {
		t.Fatalf("nothing: %v", err)
	}
	c, err := opts(Reauth{CardCode: "123456789012"})
	if err != nil {
		t.Fatal(err)
	}
	var o struct {
		User struct {
			Name string `json:"name"`
		} `json:"user"`
	}
	_ = json.Unmarshal(optionsJSON(t, c), &o)
	if o.User.Name != "Card •••• 9012" {
		t.Fatalf("card account name %q", o.User.Name)
	}
	cred, _ := passkeytest.New(testOrigin).Register(optionsJSON(t, c))
	pk, err := e.pk.Register(ctxFrom(nextIP()), p, c.ID, "phone", cred)
	if err != nil {
		t.Fatal(err)
	}
	if n := e.notices(id, notifications.PasskeyAdded); n != 0 {
		t.Fatalf("a card account got %d e-mail notices", n)
	}
	if err := e.pk.RemovePasskey(ctxFrom(nextIP()), p, pk.ID, Reauth{CardCode: "123456789012"}); err != nil {
		t.Fatal(err)
	}
	if n := e.notices(id, notifications.PasskeyRemoved); n != 0 {
		t.Fatalf("a card account got %d e-mail notices", n)
	}
}

func TestPasskeyCeremonyBinding(t *testing.T) {
	e := newPasskeyEnv(t)
	e.activeUser("uma@example.com")
	e.activeUser("vic@example.com")
	p1 := e.principal(e.login("uma@example.com", goodPassword))
	p2 := e.principal(e.login("uma@example.com", goodPassword))
	other := e.principal(e.login("vic@example.com", goodPassword))
	for name, who := range map[string]*authctx.Principal{"another session": p2, "another account": other} {
		c, err := e.pk.RegistrationOptions(ctxFrom(nextIP()), p1, Reauth{Password: goodPassword})
		if err != nil {
			t.Fatal(err)
		}
		cred, _ := passkeytest.New(testOrigin).Register(optionsJSON(t, c))
		if _, err := e.pk.Register(ctxFrom(nextIP()), who, c.ID, "key", cred); !errors.Is(err, ErrInvalidCeremony) {
			t.Fatalf("%s: %v", name, err)
		}
		// Taken: not usable by the right session either.
		if _, err := e.pk.Register(ctxFrom(nextIP()), p1, c.ID, "key", cred); !errors.Is(err, ErrInvalidCeremony) {
			t.Fatalf("%s, then the owner: %v", name, err)
		}
	}
	// A sign-in ceremony cannot register.
	lc, _ := e.pk.LoginOptions(ctxFrom(nextIP()))
	if _, err := e.pk.Register(ctxFrom(nextIP()), p1, lc.ID, "key", []byte(`{}`)); !errors.Is(err, ErrInvalidCeremony) {
		t.Fatalf("sign-in ceremony: %v", err)
	}
	// A revoked session cannot finish.
	c, _ := e.pk.RegistrationOptions(ctxFrom(nextIP()), p1, Reauth{Password: goodPassword})
	cred, _ := passkeytest.New(testOrigin).Register(optionsJSON(t, c))
	if err := e.svc.RevokeOwnSession(context.Background(), p1, p1.SessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pk.Register(ctxFrom(nextIP()), p1, c.ID, "key", cred); err == nil {
		t.Fatal("a revoked session added a passkey")
	}
}

func TestPasskeyRegistrationRefusals(t *testing.T) {
	e := newPasskeyEnv(t)
	id := e.activeUser("wes@example.com")
	p := e.principal(e.login("wes@example.com", goodPassword))
	for name, a := range map[string]*passkeytest.Authenticator{
		"no UV":        {Origin: testOrigin},
		"not resident": {Origin: testOrigin},
		"origin":       {Origin: "https://evil.example.net"},
		"rp":           {Origin: testOrigin},
	} {
		x := passkeytest.New(a.Origin)
		switch name {
		case "no UV":
			x.NoUV = true
		case "not resident":
			x.NotResident = true
		case "rp":
			x.RPID = "evil.example.net"
		}
		if _, err := e.add(p, x, Reauth{Password: goodPassword}, "key"); !errors.Is(err, ErrInvalidPasskey) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	c, _ := e.pk.RegistrationOptions(ctxFrom(nextIP()), p, Reauth{Password: goodPassword})
	if _, err := e.pk.Register(ctxFrom(nextIP()), p, c.ID, "key", []byte(`{"id":"garbage"}`)); !errors.Is(err, ErrInvalidPasskey) {
		t.Fatalf("garbage: %v", err)
	}
	// Bad names are refused before the ceremony is taken.
	var ve *users.ValidationError
	for _, n := range []string{"", "   ", strings.Repeat("x", 65), "tab\there"} {
		if _, err := e.pk.Register(ctxFrom(nextIP()), p, "c", n, nil); !errors.As(err, &ve) || ve.Fields[0].Field != "name" {
			t.Fatalf("name %q: %v", n, err)
		}
	}
	if n := e.passkeys(id); n != 0 {
		t.Fatalf("%d passkeys stored", n)
	}

	// A credential registered to another account is a conflict.
	a := passkeytest.New(testOrigin)
	if _, err := e.add(p, a, Reauth{Password: goodPassword}, "key"); err != nil {
		t.Fatal(err)
	}
	e.activeUser("xia@example.com")
	q := e.principal(e.login("xia@example.com", goodPassword))
	if _, err := e.add(q, a, Reauth{Password: goodPassword}, "key"); !errors.Is(err, ErrPasskeyExists) {
		t.Fatalf("taken credential: %v", err)
	}

	// At most MaxPasskeys.
	for i := e.passkeys(id); i < MaxPasskeys; i++ {
		e.plant(id, "planted")
	}
	if _, err := e.pk.RegistrationOptions(ctxFrom(nextIP()), p, Reauth{Password: goodPassword}); !errors.Is(err, ErrPasskeyLimit) {
		t.Fatalf("limit at options: %v", err)
	}
}

// plant stores a passkey directly (with a random credential).
func (e *pkEnv) plant(id uuid.UUID, name string) uuid.UUID {
	e.t.Helper()
	cid := make([]byte, 32)
	_, _ = rand.Read(cid)
	pub := make([]byte, 77)
	_, _ = rand.Read(pub)
	var out *passkeyRow
	err := pgx.BeginFunc(context.Background(), e.pool, func(tx pgx.Tx) error {
		var err error
		out, err = insertPasskey(context.Background(), tx, &passkeyRow{UserID: id, CredentialID: cid, PublicKey: pub, Transports: []string{}, Name: name})
		return err
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return out.ID
}

func TestPasskeyRenameAndRemove(t *testing.T) {
	e := newPasskeyEnv(t)
	ctx := context.Background()
	const email = "yara@example.com"
	id := e.activeUser(email)
	e.activeUser("zed@example.com")
	p := e.principal(e.login(email, goodPassword))
	other := e.principal(e.login("zed@example.com", goodPassword))
	a := passkeytest.New(testOrigin)
	pk, err := e.add(p, a, Reauth{Password: goodPassword}, "key")
	if err != nil {
		t.Fatal(err)
	}
	if r, err := e.pk.RenamePasskey(ctx, p, pk.ID, "Laptop"); err != nil || r.Name != "Laptop" {
		t.Fatalf("rename: %+v %v", r, err)
	}
	if e.auditMeta("auth.passkey_renamed", id)["passkey_id"] != pk.ID.String() {
		t.Fatal("rename not audited")
	}
	// Another account's passkey does not exist for the caller.
	if _, err := e.pk.RenamePasskey(ctx, other, pk.ID, "mine"); !errors.Is(err, ErrPasskeyNotFound) {
		t.Fatalf("rename another's: %v", err)
	}
	if err := e.pk.RemovePasskey(ctxFrom(nextIP()), other, pk.ID, Reauth{Password: goodPassword}); !errors.Is(err, ErrPasskeyNotFound) {
		t.Fatalf("remove another's: %v", err)
	}
	if list, _ := e.pk.ListPasskeys(ctx, other); len(list) != 0 {
		t.Fatalf("another's list: %+v", list)
	}

	pair, err := e.signIn(a)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.pk.RemovePasskey(ctxFrom(nextIP()), p, pk.ID, Reauth{Password: goodPassword}); err != nil {
		t.Fatal(err)
	}
	if e.auditMeta("auth.passkey_removed", id)["passkey_id"] != pk.ID.String() || e.notices(id, notifications.PasskeyRemoved) != 1 {
		t.Fatal("removal not audited or not told")
	}
	// The session it started stays signed in, but no longer counts.
	if pp := e.principal(pair); pp.PasskeySession || pp.StrongSession() {
		t.Fatalf("session of a removed passkey: %+v", pp)
	}
	if _, err := e.signIn(a); !errors.Is(err, ErrPasskeySignIn) {
		t.Fatalf("removed passkey: %v", err)
	}
	if err := e.pk.RemovePasskey(ctxFrom(nextIP()), p, pk.ID, Reauth{Password: goodPassword}); !errors.Is(err, ErrPasskeyNotFound) {
		t.Fatalf("removed twice: %v", err)
	}
}

func TestPasskeysRemovedByPasswordResetAndClaim(t *testing.T) {
	e := newPasskeyEnv(t)
	const email = "abe@example.com"
	id := e.activeUser(email)
	p := e.principal(e.login(email, goodPassword))
	a := passkeytest.New(testOrigin)
	if _, err := e.add(p, a, Reauth{Password: goodPassword}, "key"); err != nil {
		t.Fatal(err)
	}
	e.plant(id, "second")
	if err := e.svc.ForgotPassword(ctxFrom(nextIP()), email); err != nil {
		t.Fatal(err)
	}
	var tok string
	for _, m := range e.deliver() {
		if strings.Contains(m.Text, "reset-password?token=") {
			tok = linkToken(t, m)
		}
	}
	if err := e.svc.ResetPassword(ctxFrom(nextIP()), tok, "a brand new passphrase"); err != nil {
		t.Fatal(err)
	}
	if n := e.passkeys(id); n != 0 {
		t.Fatalf("%d passkeys after a password reset", n)
	}
	if m := e.auditMeta("auth.passkeys_removed", id); m["reason"] != "password_reset" || m["count"] != float64(2) {
		t.Fatalf("audit: %v", m)
	}
	if _, err := e.signIn(a); !errors.Is(err, ErrPasskeySignIn) {
		t.Fatalf("passkey after reset: %v", err)
	}

	// A claim of an unconfirmed address (the passkey planted: the API
	// refuses to add one before the address is confirmed).
	const claimed = "claimed@example.com"
	cid, m := e.pending(claimed)
	e.plant(cid, "squatter's")
	if pair, err := e.svc.VerifyEmailCode(ctxFrom(nextIP()), claimed, codeFrom(t, m), nil); err != nil || pair == nil {
		t.Fatalf("claim: %v", err)
	}
	if n := e.passkeys(cid); n != 0 {
		t.Fatalf("%d passkeys after a claim", n)
	}
	if m := e.auditMeta("auth.passkeys_removed", cid); m["reason"] != "email_claimed" || m["count"] != float64(1) {
		t.Fatalf("claim audit: %v", m)
	}
	if res, err := audit.Verify(context.Background(), e.pool); err != nil || !res.OK() {
		t.Fatalf("audit chain: %+v %v", res, err)
	}
}

func TestPasskeysRemovedWithAccount(t *testing.T) {
	e := newPasskeyEnv(t)
	const email = "bea@example.com"
	id := e.activeUser(email)
	p := e.principal(e.login(email, goodPassword))
	a := passkeytest.New(testOrigin)
	if _, err := e.add(p, a, Reauth{Password: goodPassword}, "key"); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.DeleteOwnAccount(ctxFrom(nextIP()), p, goodPassword, ""); err != nil {
		t.Fatal(err)
	}
	if n := e.passkeys(id); n != 0 {
		t.Fatalf("%d passkeys after deletion", n)
	}
	if m := e.auditMeta("auth.passkeys_removed", id); m["reason"] != "account_deleted" || m["count"] != float64(1) {
		t.Fatalf("audit: %v", m)
	}
	if _, err := e.signIn(a); !errors.Is(err, ErrPasskeySignIn) {
		t.Fatalf("passkey of a deleted account: %v", err)
	}
}

func TestNormalizePasskeyName(t *testing.T) {
	for in, want := range map[string]string{" a ": "a", "পাসকী": "পাসকী", strings.Repeat("ক", 64): strings.Repeat("ক", 64)} {
		if got, err := NormalizePasskeyName(in); err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	for _, in := range []string{"", " ", strings.Repeat("ক", 65), "a\nb", "a\x00", "\xff"} {
		if _, err := NormalizePasskeyName(in); err == nil {
			t.Errorf("%q accepted", in)
		}
	}
}
