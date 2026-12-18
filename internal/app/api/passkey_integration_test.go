package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/auth/passkeytest"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// The development defaults of WEBAUTHN_RP_ID and WEBAUTHN_RP_ORIGINS.
const devOrigin = "http://localhost:8080"

// publicKeyJSON returns the `public_key` of a PasskeyCeremony response.
func publicKeyJSON(t *testing.T, r response) []byte {
	t.Helper()
	pk, ok := r.data()["public_key"].(map[string]any)
	if !ok || r.data()["ceremony_id"] == "" {
		t.Fatalf("not a ceremony: %s", r.raw)
	}
	b, err := json.Marshal(pk)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// addPasskey adds a's passkey to the account of access, confirming with re.
func (s *stack) addPasskey(access string, re map[string]string, a *passkeytest.Authenticator, name string) response {
	s.t.Helper()
	r := s.do("POST", "/api/v1/profile/passkeys/options", access, re)
	s.expect(r, 200, "")
	cred, err := a.Register(publicKeyJSON(s.t, r))
	if err != nil {
		s.t.Fatal(err)
	}
	return s.do("POST", "/api/v1/profile/passkeys", access, map[string]any{
		"ceremony_id": r.data()["ceremony_id"], "name": name, "credential": json.RawMessage(cred)})
}

// passkeySignIn signs in with a and returns the response.
func (s *stack) passkeySignIn(a *passkeytest.Authenticator, headers map[string]string) response {
	s.t.Helper()
	r := s.do("POST", "/api/v1/auth/passkey/options", "", map[string]any{})
	s.expect(r, 200, "")
	cred, err := a.Login(publicKeyJSON(s.t, r))
	if err != nil {
		s.t.Fatal(err)
	}
	return s.doH("POST", "/api/v1/auth/passkey/verify", "", map[string]any{
		"ceremony_id": r.data()["ceremony_id"], "credential": json.RawMessage(cred)}, headers)
}

// notices counts the account's notifications with this template.
func (s *stack) notices(email, template string) int {
	s.t.Helper()
	var n int
	if err := s.pool.QueryRow(context.Background(), `SELECT count(*) FROM notifications n JOIN users u ON u.id = n.user_id
		WHERE u.email = $1 AND n.template = $2`, email, template).Scan(&n); err != nil {
		s.t.Fatal(err)
	}
	return n
}

func (s *stack) passkeyCount(userID string) int {
	s.t.Helper()
	var n int
	if err := s.pool.QueryRow(context.Background(), `SELECT count(*) FROM user_passkeys WHERE user_id = $1`, userID).Scan(&n); err != nil {
		s.t.Fatal(err)
	}
	return n
}

func TestPasskeysOverHTTP(t *testing.T) {
	s := newStack(t)
	email, access, _ := s.signUp("pk")
	_, otherAccess, _ := s.signUp("pkother")

	// Unauthenticated.
	s.expect(s.do("GET", "/api/v1/profile/passkeys", "", nil), 401, "unauthenticated")
	s.expect(s.do("POST", "/api/v1/profile/passkeys/options", "", map[string]string{"password": pw}), 401, "unauthenticated")
	s.expect(s.do("POST", "/api/v1/profile/passkeys", "", map[string]any{"ceremony_id": "x", "name": "x", "credential": map[string]any{}}), 401, "unauthenticated")
	s.expect(s.do("PATCH", "/api/v1/profile/passkeys/"+uuid.NewString(), "", map[string]string{"name": "x"}), 401, "unauthenticated")
	s.expect(s.do("POST", "/api/v1/profile/passkeys/"+uuid.NewString()+"/remove", "", map[string]string{"password": pw}), 401, "unauthenticated")

	prof := s.do("GET", "/api/v1/profile", access, nil)
	if v, ok := prof.data()["passkey_session"]; !ok || v != false {
		t.Fatalf("profile of a password session: %s", prof.raw)
	}
	r := s.do("GET", "/api/v1/profile/passkeys", access, nil)
	s.expect(r, 200, "")
	if list, ok := r.body["data"].([]any); !ok || len(list) != 0 {
		t.Fatalf("empty list: %s", r.raw)
	}

	// Re-check: no secret, a wrong one, unknown fields, an oversize one.
	s.expect(s.do("POST", "/api/v1/profile/passkeys/options", access, map[string]string{}), 422, "validation_failed")
	s.expect(s.do("POST", "/api/v1/profile/passkeys/options", access, map[string]string{"password": "wrong passphrase!!"}), 401, "invalid_credentials")
	s.expect(s.do("POST", "/api/v1/profile/passkeys/options", access, map[string]string{"password": pw, "extra": "x"}), 422, "validation_failed")
	s.expect(s.do("POST", "/api/v1/profile/passkeys/options", access, map[string]string{"password": pw, "card_code": "123456789012"}), 422, "validation_failed")
	s.expect(s.do("POST", "/api/v1/profile/passkeys/options", access, map[string]string{"password": strings.Repeat("x", 1025)}), 422, "validation_failed")

	// The options: the inner object, for the configured relying party.
	r = s.do("POST", "/api/v1/profile/passkeys/options", access, map[string]string{"password": pw})
	s.expect(r, 200, "")
	opts := r.data()["public_key"].(map[string]any)
	if opts["rp"].(map[string]any)["id"] != "localhost" || opts["user"].(map[string]any)["name"] != email ||
		opts["attestation"] != "none" || opts["publicKey"] != nil {
		t.Fatalf("creation options: %s", r.raw)
	}
	a := passkeytest.New(devOrigin)
	cred, err := a.Register(publicKeyJSON(t, r))
	if err != nil {
		t.Fatal(err)
	}
	ceremony := r.data()["ceremony_id"]
	// Strict outer object; the credential must be an object.
	s.expect(s.do("POST", "/api/v1/profile/passkeys", access, map[string]any{"ceremony_id": ceremony, "name": "Phone",
		"credential": json.RawMessage(cred), "extra": 1}), 422, "validation_failed")
	s.expect(s.do("POST", "/api/v1/profile/passkeys", access, map[string]any{"ceremony_id": ceremony, "name": "Phone",
		"credential": "a string"}), 422, "validation_failed")
	s.expect(s.do("POST", "/api/v1/profile/passkeys", access, map[string]any{"ceremony_id": ceremony, "name": "Phone",
		"credential": map[string]string{"pad": strings.Repeat("x", 17<<10)}}), 422, "validation_failed")
	// Another account cannot finish this ceremony (and it is spent).
	s.expect(s.do("POST", "/api/v1/profile/passkeys", otherAccess, map[string]any{"ceremony_id": ceremony, "name": "Phone",
		"credential": json.RawMessage(cred)}), 400, "invalid_token")
	s.expect(s.do("POST", "/api/v1/profile/passkeys", access, map[string]any{"ceremony_id": ceremony, "name": "Phone",
		"credential": json.RawMessage(cred)}), 400, "invalid_token")
	// A response that does not verify.
	r = s.do("POST", "/api/v1/profile/passkeys/options", access, map[string]string{"password": pw})
	s.expect(r, 200, "")
	bad := s.do("POST", "/api/v1/profile/passkeys", access, map[string]any{"ceremony_id": r.data()["ceremony_id"], "name": "Phone",
		"credential": map[string]any{"id": "AAAA", "type": "public-key", "response": map[string]any{}}})
	s.expect(bad, 422, "validation_failed")
	if !strings.Contains(bad.raw, `"field":"credential"`) {
		t.Fatalf("field of the refusal: %s", bad.raw)
	}

	// Added, with an Idempotency-Key that replays the answer.
	r = s.do("POST", "/api/v1/profile/passkeys/options", access, map[string]string{"password": pw})
	s.expect(r, 200, "")
	cred, err = a.Register(publicKeyJSON(t, r))
	if err != nil {
		t.Fatal(err)
	}
	body := map[string]any{"ceremony_id": r.data()["ceremony_id"], "name": "My phone", "credential": json.RawMessage(cred)}
	idem := map[string]string{"Idempotency-Key": "pk-" + uuid.NewString()}
	added := s.doH("POST", "/api/v1/profile/passkeys", access, body, idem)
	s.expect(added, 201, "")
	d := added.data()
	if d["name"] != "My phone" || d["synced"] != false || d["last_used_at"] != nil || d["created_at"] == nil || len(d) != 5 {
		t.Fatalf("added: %s", added.raw)
	}
	pkID := d["id"].(string)
	if again := s.doH("POST", "/api/v1/profile/passkeys", access, body, idem); again.code != 201 || again.data()["id"] != pkID {
		t.Fatalf("idempotent replay: %d %s", again.code, again.raw)
	}
	// The account is told (the notifications module sends the e-mail).
	if n := s.notices(email, "passkey_added"); n != 1 {
		t.Fatalf("%d passkey_added notices", n)
	}

	// Sign-in: options take {} or no body, nothing else.
	s.expect(s.do("POST", "/api/v1/auth/passkey/options", "", nil), 200, "")
	s.expect(s.do("POST", "/api/v1/auth/passkey/options", "", map[string]any{"email": email}), 422, "validation_failed")
	r = s.do("POST", "/api/v1/auth/passkey/options", "", map[string]any{})
	s.expect(r, 200, "")
	if ro := r.data()["public_key"].(map[string]any); ro["rpId"] != "localhost" || ro["userVerification"] != "required" {
		t.Fatalf("request options: %s", r.raw)
	}
	s.expect(s.do("POST", "/api/v1/auth/passkey/verify", "", map[string]any{"ceremony_id": "nope", "credential": map[string]any{}}), 401, "invalid_credentials")
	s.expect(s.do("POST", "/api/v1/auth/passkey/verify", "", map[string]any{"ceremony_id": "nope", "credential": []int{1}}), 422, "validation_failed")
	s.expect(s.do("POST", "/api/v1/auth/passkey/verify", "", map[string]any{"ceremony_id": "nope"}), 422, "validation_failed")
	stranger := passkeytest.New(devOrigin)
	stranger.SetUserHandle(a.UserHandle())
	s.expect(s.passkeySignIn(stranger, nil), 401, "invalid_credentials")

	// The web transport: the refresh token in the cookie only.
	web := s.passkeySignIn(a, map[string]string{"X-Token-Transport": "cookie"})
	s.expect(web, 200, "")
	if web.data()["refresh_token"] != "" || web.data()["access_token"] == "" {
		t.Fatalf("web passkey sign-in: %s", web.raw)
	}
	var cookie *http.Cookie
	for _, c := range (&http.Response{Header: web.header}).Cookies() {
		if c.Name == "routevpn_refresh" {
			cookie = c
		}
	}
	if cookie == nil || !cookie.HttpOnly || len(cookie.Value) != 43 {
		t.Fatalf("refresh cookie: %+v", cookie)
	}
	pkAccess := web.data()["access_token"].(string)
	if p := s.do("GET", "/api/v1/profile", pkAccess, nil); p.data()["passkey_session"] != true || p.data()["mfa_enabled"] != false {
		t.Fatalf("profile of a passkey session: %s", p.raw)
	}
	// The app transport.
	app := s.passkeySignIn(a, nil)
	s.expect(app, 200, "")
	if app.data()["refresh_token"] == "" {
		t.Fatalf("app passkey sign-in: %s", app.raw)
	}
	list := s.do("GET", "/api/v1/profile/passkeys", access, nil)
	if items := list.body["data"].([]any); len(items) != 1 || items[0].(map[string]any)["last_used_at"] == nil {
		t.Fatalf("list after sign-in: %s", list.raw)
	}

	// Another account's passkey does not exist for the caller.
	s.expect(s.do("PATCH", "/api/v1/profile/passkeys/"+pkID, otherAccess, map[string]string{"name": "mine"}), 404, "not_found")
	s.expect(s.do("POST", "/api/v1/profile/passkeys/"+pkID+"/remove", otherAccess, map[string]string{"password": pw}), 404, "not_found")
	s.expect(s.do("PATCH", "/api/v1/profile/passkeys/not-a-uuid", access, map[string]string{"name": "x"}), 400, "")
	s.expect(s.do("PATCH", "/api/v1/profile/passkeys/"+pkID, access, map[string]string{"name": ""}), 422, "validation_failed")
	r = s.do("PATCH", "/api/v1/profile/passkeys/"+pkID, access, map[string]string{"name": "Laptop"})
	s.expect(r, 200, "")
	if r.data()["name"] != "Laptop" {
		t.Fatalf("rename: %s", r.raw)
	}

	// Removal: the password (a wrong one is 401), then 204; the passkey
	// session stays signed in but stops counting.
	s.expect(s.do("POST", "/api/v1/profile/passkeys/"+pkID+"/remove", access, map[string]string{"password": "wrong passphrase!!"}), 401, "invalid_credentials")
	s.expect(s.do("POST", "/api/v1/profile/passkeys/"+pkID+"/remove", access, map[string]string{"password": pw}), 204, "")
	if p := s.do("GET", "/api/v1/profile", pkAccess, nil); p.code != 200 || p.data()["passkey_session"] != false {
		t.Fatalf("profile after the removal: %s", p.raw)
	}
	if n := s.notices(email, "passkey_removed"); n != 1 {
		t.Fatalf("%d passkey_removed notices", n)
	}
	s.expect(s.passkeySignIn(a, nil), 401, "invalid_credentials")

	// Deleting the account deletes its passkeys.
	b := passkeytest.New(devOrigin)
	s.expect(s.addPasskey(otherAccess, map[string]string{"password": pw}, b, "key"), 201, "")
	otherID := s.do("GET", "/api/v1/profile", otherAccess, nil).data()["id"].(string)
	s.expect(s.do("POST", "/api/v1/profile/delete", otherAccess, map[string]string{"password": pw}), 204, "")
	if n := s.passkeyCount(otherID); n != 0 {
		t.Fatalf("%d passkeys after deleting the account", n)
	}
	s.expect(s.passkeySignIn(b, nil), 401, "invalid_credentials")
}

// A session started with a passkey counts as two-factor authentication for
// the staff endpoints; a password session of the same account does not.
func TestPasskeySessionPassesRequireMFA(t *testing.T) {
	s := newStack(t)
	ctx := context.Background()
	email, access, _ := s.signUp("pkstaff")
	u, err := users.GetByEmail(ctx, s.pool, email)
	if err != nil {
		t.Fatal(err)
	}
	if err := (admin.Repository{}).GrantRole(ctx, s.pool, u.ID, admin.RoleSuperadmin, nil); err != nil {
		t.Fatal(err)
	}
	s.expect(s.do("GET", "/api/v1/admin/users", access, nil), 403, "mfa_enrollment_required")

	a := passkeytest.New(devOrigin)
	added := s.addPasskey(access, map[string]string{"password": pw}, a, "Key")
	s.expect(added, 201, "")
	// Still a password session.
	s.expect(s.do("GET", "/api/v1/admin/users", access, nil), 403, "mfa_enrollment_required")

	r := s.passkeySignIn(a, nil)
	s.expect(r, 200, "")
	pkAccess := r.data()["access_token"].(string)
	s.expect(s.do("GET", "/api/v1/admin/users", pkAccess, nil), 200, "")
	s.expect(s.do("GET", "/api/v1/admin/roles", pkAccess, nil), 200, "")

	// Removed: the session no longer passes.
	s.expect(s.do("POST", "/api/v1/profile/passkeys/"+added.data()["id"].(string)+"/remove", pkAccess, map[string]string{"password": pw}), 204, "")
	s.expect(s.do("GET", "/api/v1/admin/users", pkAccess, nil), 403, "mfa_enrollment_required")
}

// An account with an authenticator app adds a passkey with its code too; a
// passkey session adds another without one.
func TestPasskeyWithTwoFactorAccount(t *testing.T) {
	s := newStack(t)
	_, access, _ := s.signUp("pk2fa")
	r := s.do("POST", "/api/v1/profile/2fa/setup", access, nil)
	s.expect(r, 200, "")
	secret := r.data()["secret"].(string)
	now := time.Now()
	s.expect(s.do("POST", "/api/v1/profile/2fa/enable", access, map[string]string{"password": pw, "code": totpNow(t, secret, now)}), 200, "")

	s.expect(s.do("POST", "/api/v1/profile/passkeys/options", access, map[string]string{"password": pw}), 422, "validation_failed")
	s.expect(s.do("POST", "/api/v1/profile/passkeys/options", access, map[string]string{"password": pw, "code": "000000"}), 401, "invalid_mfa_code")
	// The enabling code's step is spent; the next step is within the
	// accepted drift.
	r = s.do("POST", "/api/v1/profile/passkeys/options", access, map[string]string{"password": pw, "code": totpNow(t, secret, now.Add(30*time.Second))})
	s.expect(r, 200, "")
	a := passkeytest.New(devOrigin)
	cred, err := a.Register(publicKeyJSON(t, r))
	if err != nil {
		t.Fatal(err)
	}
	s.expect(s.do("POST", "/api/v1/profile/passkeys", access, map[string]any{"ceremony_id": r.data()["ceremony_id"], "name": "Key",
		"credential": json.RawMessage(cred)}), 201, "")
	in := s.passkeySignIn(a, nil)
	s.expect(in, 200, "")
	if in.data()["mfa_required"] != nil {
		t.Fatalf("a passkey sign-in asked for a code: %s", in.raw)
	}
	pkAccess := in.data()["access_token"].(string)
	if p := s.do("GET", "/api/v1/profile", pkAccess, nil); p.data()["passkey_session"] != true || p.data()["mfa_enabled"] != true {
		t.Fatalf("profile: %s", p.raw)
	}
	s.expect(s.addPasskey(pkAccess, map[string]string{"password": pw}, passkeytest.New(devOrigin), "Second"), 201, "")
}

// A card account confirms with the number of a card it redeemed; a card
// reset deletes its passkeys.
func TestCardAccountPasskeys(t *testing.T) {
	s := newStack(t)
	numbers := s.cardNumbers(2)
	in := s.signInWithCard(numbers[0], nil)
	s.expect(in, 201, "")
	access := accessOf(in)
	id := s.do("GET", "/api/v1/profile", access, nil).data()["id"].(string)

	s.expect(s.do("POST", "/api/v1/profile/passkeys/options", access, map[string]string{"password": pw}), 422, "validation_failed")
	s.expect(s.do("POST", "/api/v1/profile/passkeys/options", access, map[string]string{"card_code": numbers[1]}), 401, "invalid_credentials")
	r := s.do("POST", "/api/v1/profile/passkeys/options", access, map[string]string{"card_code": numbers[0]})
	s.expect(r, 200, "")
	if name := r.data()["public_key"].(map[string]any)["user"].(map[string]any)["name"]; name != "Card •••• "+numbers[0][8:] {
		t.Fatalf("account name %v", name)
	}
	a := passkeytest.New(devOrigin)
	cred, err := a.Register(publicKeyJSON(t, r))
	if err != nil {
		t.Fatal(err)
	}
	s.expect(s.do("POST", "/api/v1/profile/passkeys", access, map[string]any{"ceremony_id": r.data()["ceremony_id"], "name": "Phone",
		"credential": json.RawMessage(cred)}), 201, "")
	signed := s.passkeySignIn(a, nil)
	s.expect(signed, 200, "")
	if p := s.do("GET", "/api/v1/profile", signed.data()["access_token"].(string), nil); p.data()["kind"] != "card" || p.data()["passkey_session"] != true {
		t.Fatalf("card passkey profile: %s", p.raw)
	}

	boss, _ := s.staffWithMFA("pkreset", admin.RoleSuperadmin)
	s.expect(s.do("POST", "/api/v1/admin/cards/reset", boss, map[string]string{"code": numbers[0], "reason": "lost phone"}), 200, "")
	if n := s.passkeyCount(id); n != 0 {
		t.Fatalf("%d passkeys after the card reset", n)
	}
	s.expect(s.passkeySignIn(a, nil), 401, "invalid_credentials")
}
