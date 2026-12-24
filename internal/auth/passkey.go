package auth

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/protocol/webauthncose"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/notifications"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/ratelimit"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// Passkeys (ADR-0043): WebAuthn credentials that are discoverable (the
// authenticator keeps them and offers them without an e-mail address) and
// verify the user (fingerprint, face, screen lock or PIN). Every account
// kind can have up to MaxPasskeys of them.
//
// A sign-in with a passkey needs no password and no authenticator code: user
// verification makes it two factors on its own (something held, and
// something known or been). The session records the passkey
// (user_sessions.passkey_id), and such a session counts as two-factor
// authentication for the staff and reseller endpoints (RequireMFA). When the
// passkey is removed, its sessions stay signed in but stop counting.
//
// Each ceremony (sign-in, or adding a passkey) has two requests. The first
// returns the options for the browser and a ceremony ID; the server side
// (the challenge) waits in Valkey for 5 minutes and is taken once
// (CeremonyStore). Adding a passkey is bound to the account and the session
// that started it.
//
// The owner proves who they are before adding or removing a passkey
// (Reauth), so that a stolen session cannot bind the thief's passkey: the
// password (and an authenticator code when two-factor authentication is on,
// unless the session was itself started with a passkey), or for a card
// account the number of a card it redeemed.
//
// The passkeys of an account are deleted when they can no longer be trusted
// (removePasskeys): a password reset, a claim of the address, a card reset,
// the deletion of the account.

// Errors of the passkey operations.
var (
	// ErrPasskeyNotFound: no passkey with this ID belongs to the caller.
	ErrPasskeyNotFound = errors.New("auth: passkey not found")
	// ErrPasskeyExists: the credential is registered already, to any account.
	ErrPasskeyExists = errors.New("auth: this passkey is already registered")
	// ErrPasskeyLimit: the account has MaxPasskeys passkeys.
	ErrPasskeyLimit = errors.New("auth: the account has the most passkeys allowed")
	// ErrPasswordNotSet: an e-mail account without a password re-checks its
	// owner with the password; it sets one first.
	ErrPasswordNotSet = errors.New("auth: set a password first")
	// ErrPasskeyEmailNotVerified: an e-mail account confirms its address
	// before it manages passkeys.
	ErrPasskeyEmailNotVerified = errors.New("auth: verify the e-mail address before managing passkeys")
	// ErrInvalidCeremony: the ceremony of a new passkey is unknown, used,
	// expired, or another session's.
	ErrInvalidCeremony = errors.New("auth: the passkey ceremony is invalid or expired")
	// ErrInvalidPasskey: the authenticator's answer to a registration does
	// not verify.
	ErrInvalidPasskey = errors.New("auth: the passkey could not be verified")
	// ErrInvalidCardCode: a card account re-checked with a number that is
	// not one of its cards. It is an ErrInvalidCredentials.
	ErrInvalidCardCode = fmt.Errorf("%w: not a card of this account", ErrInvalidCredentials)
	// ErrPasskeySignIn: a sign-in with a passkey failed. Every reason gives
	// this one error (unknown or removed passkey, bad signature, expired
	// ceremony, cloned authenticator, deleted account).
	ErrPasskeySignIn = errors.New("auth: passkey sign-in failed")
)

// Passkey limits.
const (
	// MaxPasskeys is the most passkeys an account can have.
	MaxPasskeys = 10
	// MaxCredentialBytes bounds the serialised authenticator response.
	MaxCredentialBytes = 16 << 10
	// MaxPasskeyName is the longest passkey name, in characters.
	MaxPasskeyName = 64
	// ceremonyTTL is how long a ceremony waits for its second request.
	ceremonyTTL = 5 * time.Minute
)

// SignInMethodPasskey is the audited method of a passkey sign-in.
const SignInMethodPasskey = "passkey"

// Rate limits (fail closed, like every rule of this package).
var (
	rulePasskeyOptionsIP = ratelimit.Rule{Name: "auth.passkey_options.ip", Limit: 20, Window: time.Minute}
	rulePasskeyVerifyIP  = ratelimit.Rule{Name: "auth.passkey_verify.ip", Limit: 10, Window: time.Minute}
	// rulePasskeyManageUser is shared by starting to add a passkey and
	// removing one: both check a secret.
	rulePasskeyManageUser = ratelimit.Rule{Name: "auth.passkey_manage.user", Limit: 10, Window: 15 * time.Minute}
)

// RelyingParty identifies the site passkeys belong to.
type RelyingParty struct {
	// ID is the host name passkeys are scoped to (WEBAUTHN_RP_ID).
	ID string
	// Name is shown by the authenticator (WEBAUTHN_RP_NAME).
	Name string
	// Origins are the origins the dashboard is served from
	// (WEBAUTHN_RP_ORIGINS); each one's host is ID or a subdomain of it.
	Origins []string
}

// CardVerifier checks a card account's card (implemented by
// *cards.Service).
type CardVerifier interface {
	// AccountCardMatches reports whether input is the number of a card the
	// account redeemed.
	AccountCardMatches(ctx context.Context, userID uuid.UUID, input string) (bool, error)
	// AccountCardHint returns the last four digits of the account's first
	// card, or "".
	AccountCardHint(ctx context.Context, userID uuid.UUID) (string, error)
}

// PasskeysConfig wires Passkeys.
type PasskeysConfig struct {
	Auth       *Service
	Ceremonies CeremonyStore
	// Cards re-checks card accounts; nil where there are none (then a card
	// account cannot add or remove a passkey).
	Cards        CardVerifier
	RelyingParty RelyingParty
}

// Passkeys implements the passkey operations. It shares the sessions,
// limits and metrics of Service.
type Passkeys struct {
	s     *Service
	store CeremonyStore
	cards CardVerifier
	wa    *webauthn.WebAuthn
}

// NewPasskeys validates c and returns the service.
func NewPasskeys(c PasskeysConfig) (*Passkeys, error) {
	if c.Auth == nil || c.Ceremonies == nil || c.RelyingParty.ID == "" || c.RelyingParty.Name == "" || len(c.RelyingParty.Origins) == 0 {
		return nil, errors.New("auth: incomplete passkey configuration")
	}
	timeout := webauthn.TimeoutConfig{Enforce: true, Timeout: ceremonyTTL, TimeoutUVD: ceremonyTTL}
	wa, err := webauthn.New(&webauthn.Config{
		RPID:          c.RelyingParty.ID,
		RPDisplayName: c.RelyingParty.Name,
		RPOrigins:     slices.Clone(c.RelyingParty.Origins),
		// Attestation is not requested: which authenticator model holds the
		// passkey does not matter here, and asking would only add a prompt.
		AttestationPreference: protocol.PreferNoAttestation,
		AuthenticatorSelection: protocol.AuthenticatorSelection{
			RequireResidentKey: protocol.ResidentKeyRequired(),
			ResidentKey:        protocol.ResidentKeyRequirementRequired,
			UserVerification:   protocol.VerificationRequired,
		},
		Timeouts: webauthn.TimeoutsConfig{Login: timeout, Registration: timeout},
		// Some password managers return extension outputs nobody asked for.
		// None is used except credProps, which is requested.
		ExtensionsUnsolicitedOutputPolicy: protocol.UnsolicitedOutputPolicyIgnore,
	})
	if err != nil {
		return nil, fmt.Errorf("auth: passkey configuration: %w", err)
	}
	return &Passkeys{s: c.Auth, store: c.Ceremonies, cards: c.Cards, wa: wa}, nil
}

// Ceremony is the first half of a WebAuthn ceremony: what the browser
// needs, and the ID to send back with the authenticator's answer.
type Ceremony struct {
	ID string
	// PublicKey is PublicKeyCredentialCreationOptions or
	// PublicKeyCredentialRequestOptions (the inner options object, not the
	// {"publicKey": …} wrapper), ready for JSON.
	PublicKey any
}

// Reauth is what the owner sends to add or remove a passkey: Password (and
// Code when asked) for an e-mail account, CardCode for a card account.
type Reauth struct {
	Password string
	Code     string
	CardCode string
}

// Ceremony kinds.
const (
	ceremonyLogin    = "login"
	ceremonyRegister = "register"
)

// ceremonyRecord is what a ceremony keeps in the CeremonyStore.
type ceremonyRecord struct {
	Kind      string               `json:"kind"`
	UserID    uuid.UUID            `json:"user_id"`
	SessionID uuid.UUID            `json:"session_id"`
	Session   webauthn.SessionData `json:"session"`
}

// newCeremony stores rec under a new random ID and returns the ID.
func (k *Passkeys) newCeremony(ctx context.Context, rec ceremonyRecord) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	id := base64.RawURLEncoding.EncodeToString(b)
	raw, err := json.Marshal(rec)
	if err != nil {
		return "", err
	}
	if err := k.store.Put(ctx, id, raw, ceremonyTTL); err != nil {
		k.s.log.WarnContext(ctx, "could not store passkey ceremony", slog.String("error", err.Error()))
		return "", ErrUnavailable
	}
	return id, nil
}

// takeCeremony returns and ends the ceremony id, or nil when there is none.
func (k *Passkeys) takeCeremony(ctx context.Context, id string) (*ceremonyRecord, error) {
	if id == "" || len(id) > 128 {
		return nil, nil
	}
	raw, err := k.store.Take(ctx, id)
	if err != nil {
		k.s.log.WarnContext(ctx, "could not read passkey ceremony", slog.String("error", err.Error()))
		return nil, ErrUnavailable
	}
	if raw == nil {
		return nil, nil
	}
	var rec ceremonyRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return nil, fmt.Errorf("auth: decode passkey ceremony: %w", err)
	}
	return &rec, nil
}

// waUser is an account as the WebAuthn library sees it. The user handle is
// the account ID (16 bytes).
type waUser struct {
	id          uuid.UUID
	name        string
	displayName string
	creds       []webauthn.Credential
}

func (u *waUser) WebAuthnID() []byte {
	id := u.id
	return id[:]
}
func (u *waUser) WebAuthnName() string                       { return u.name }
func (u *waUser) WebAuthnDisplayName() string                { return u.displayName }
func (u *waUser) WebAuthnCredentials() []webauthn.Credential { return u.creds }

// accountName is how the authenticator names the account: the e-mail
// address, or "Card •••• 1234" for a card account.
func (k *Passkeys) accountName(ctx context.Context, u *users.User) (string, error) {
	if u.Kind != users.KindCard {
		return u.Email, nil
	}
	hint := ""
	if k.cards != nil {
		h, err := k.cards.AccountCardHint(ctx, u.ID)
		if err != nil {
			return "", err
		}
		hint = h
	}
	if hint == "" {
		return "Card", nil
	}
	return "Card •••• " + hint, nil
}

// credentialOf is a stored passkey as the WebAuthn library sees it.
func credentialOf(r *passkeyRow) webauthn.Credential {
	transports := make([]protocol.AuthenticatorTransport, len(r.Transports))
	for i, t := range r.Transports {
		transports[i] = protocol.AuthenticatorTransport(t)
	}
	return webauthn.Credential{
		ID:                r.CredentialID,
		PublicKey:         r.PublicKey,
		AttestationFormat: r.AttestationFormat,
		Transport:         transports,
		Flags: webauthn.CredentialFlags{UserPresent: true, UserVerified: true,
			BackupEligible: r.BackupEligible, BackupState: r.BackupState},
		Authenticator: webauthn.Authenticator{AAGUID: r.AAGUID, SignCount: counter32(r.SignCount)},
	}
}

// counter32 converts a stored signature counter (0 to 2^32-1, by the
// table's CHECK) back to the authenticator's type.
func counter32(v int64) uint32 {
	if v < 0 || v > math.MaxUint32 {
		return 0
	}
	return uint32(v)
}

// knownTransports are the transports stored (user_passkeys_transports_valid).
var knownTransports = []string{"usb", "nfc", "ble", "smart-card", "hybrid", "internal"}

func storedTransports(in []protocol.AuthenticatorTransport) []string {
	out := []string{}
	for _, t := range in {
		s := string(t)
		if slices.Contains(knownTransports, s) && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// NormalizePasskeyName trims a passkey name and checks it: 1 to
// MaxPasskeyName characters, no control characters.
func NormalizePasskeyName(name string) (string, error) {
	n := strings.TrimSpace(name)
	bad := fieldError("name", fmt.Sprintf("must be 1 to %d characters without control characters", MaxPasskeyName))
	if n == "" || !utf8.ValidString(n) || utf8.RuneCountInString(n) > MaxPasskeyName {
		return "", bad
	}
	if strings.IndexFunc(n, unicode.IsControl) >= 0 {
		return "", bad
	}
	return n, nil
}

func fieldError(field, reason string) error {
	return &users.ValidationError{Fields: []users.FieldError{{Field: field, Reason: reason}}}
}

// --- sign-in ---

// LoginOptions starts a sign-in with a passkey: a discoverable assertion,
// with user verification required, and no account named.
func (k *Passkeys) LoginOptions(ctx context.Context) (*Ceremony, error) {
	if err := k.s.hit(ctx, rulePasskeyOptionsIP, ipKey(ctx)); err != nil {
		k.s.observe("passkey_login", "rate_limited")
		return nil, err
	}
	assertion, session, err := k.wa.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return nil, fmt.Errorf("auth: begin passkey sign-in: %w", err)
	}
	id, err := k.newCeremony(ctx, ceremonyRecord{Kind: ceremonyLogin, Session: *session})
	if err != nil {
		return nil, err
	}
	return &Ceremony{ID: id, PublicKey: assertion.Response}, nil
}

// errUnknownPasskey is the lookup failure handed to the WebAuthn library.
var errUnknownPasskey = errors.New("auth: unknown passkey")

// Login completes a sign-in with a passkey: it verifies the assertion
// against the ceremony and the stored public key, refuses a signature
// counter that went backwards (a cloned authenticator), and starts a
// session that records the passkey. There is no second step: user
// verification was required. Every failure is ErrPasskeySignIn, except
// ErrAccountSuspended for a valid assertion of a suspended account.
func (k *Passkeys) Login(ctx context.Context, ceremonyID string, credential []byte) (*TokenPair, error) {
	s := k.s
	if err := s.hit(ctx, rulePasskeyVerifyIP, ipKey(ctx)); err != nil {
		s.observe("passkey_login", "rate_limited")
		return nil, err
	}
	rec, err := k.takeCeremony(ctx, ceremonyID)
	if err != nil {
		return nil, err
	}
	if rec == nil || rec.Kind != ceremonyLogin {
		return nil, k.loginFailed(ctx, nil, "ceremony")
	}
	if len(credential) > MaxCredentialBytes {
		return nil, k.loginFailed(ctx, nil, "malformed")
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(credential)
	if err != nil {
		return nil, k.loginFailed(ctx, nil, "malformed")
	}
	var (
		found     *passkeyRow
		lookupErr error
	)
	handler := func(rawID, _ []byte) (webauthn.User, error) {
		r, err := passkeyByCredential(ctx, s.pool, rawID)
		if err != nil {
			lookupErr = err
			return nil, err
		}
		if r == nil {
			return nil, errUnknownPasskey
		}
		found = r
		// The library compares the user handle with this ID: a passkey
		// answers only for the account it was registered to.
		return &waUser{id: r.UserID, creds: []webauthn.Credential{credentialOf(r)}}, nil
	}
	if _, _, err := k.wa.ValidatePasskeyLogin(handler, rec.Session, parsed); err != nil {
		if lookupErr != nil {
			return nil, lookupErr
		}
		reason := "invalid_assertion"
		if found == nil {
			reason = "unknown_passkey"
		}
		return nil, k.loginFailed(ctx, found, reason)
	}

	presented := int64(parsed.Response.AuthenticatorData.Counter)
	backedUp := parsed.Response.AuthenticatorData.Flags.HasBackupState()
	var (
		pair    *TokenPair
		outcome error
		reason  string
	)
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// The users row first, then the passkey (the lock order of
		// claim.go): a reset, a claim or a removal that commits first has
		// deleted the passkey, and this sign-in fails.
		u, err := users.GetByIDForUpdate(ctx, tx, found.UserID)
		if errors.Is(err, users.ErrNotFound) {
			outcome, reason = ErrPasskeySignIn, "account_gone"
			return nil
		}
		if err != nil {
			return err
		}
		pk, err := lockPasskey(ctx, tx, found.ID)
		if err != nil {
			return err
		}
		if pk == nil || pk.UserID != u.ID || !bytes.Equal(pk.PublicKey, found.PublicKey) {
			outcome, reason = ErrPasskeySignIn, "passkey_removed"
			return nil
		}
		// A counter that does not move past a non-zero value means two
		// copies of the private key are in use. Passkeys that keep no
		// counter (most synced ones) always report 0.
		if pk.SignCount > 0 && presented <= pk.SignCount {
			outcome, reason = ErrPasskeySignIn, "clone_suspected"
			return audit.Record(ctx, tx, audit.Event{ActorType: audit.ActorAnonymous, Action: "auth.passkey_clone_suspected"}.
				Target("user", u.ID.String()).With("passkey_id", pk.ID.String()).
				With("stored_count", pk.SignCount).With("presented_count", presented))
		}
		switch u.Status {
		case users.StatusActive, users.StatusPendingVerification:
		case users.StatusSuspended:
			outcome = ErrAccountSuspended
			return nil
		default:
			outcome, reason = ErrPasskeySignIn, "account_deleted"
			return nil
		}
		if err := usePasskey(ctx, tx, pk.ID, max(pk.SignCount, presented), backedUp); err != nil {
			return err
		}
		pair, err = s.startSessionWith(ctx, tx, u.ID, SignInMethodPasskey, &pk.ID)
		return err
	})
	if err != nil {
		return nil, err
	}
	switch {
	case errors.Is(outcome, ErrAccountSuspended):
		s.observe("passkey_login", "suspended")
		if err := s.recordStandalone(ctx, audit.Event{ActorType: audit.ActorAnonymous, Action: "auth.login_blocked"}.
			Target("user", found.UserID.String()).With("reason", "account_suspended").With("method", SignInMethodPasskey)); err != nil {
			s.log.ErrorContext(ctx, "audit of blocked passkey sign-in failed", slog.String("error", err.Error()))
		}
		return nil, ErrAccountSuspended
	case reason == "clone_suspected":
		// Audited in the transaction.
		s.observe("passkey_login", "clone_suspected")
		return nil, ErrPasskeySignIn
	case outcome != nil:
		return nil, k.loginFailed(ctx, found, reason)
	}
	if err := s.issueAccess(pair, found.UserID); err != nil {
		return nil, err
	}
	s.observe("passkey_login", "succeeded")
	return pair, nil
}

// loginFailed records a failed passkey sign-in and returns the one error
// every failure gives. pk is the passkey the assertion named, if it exists.
func (k *Passkeys) loginFailed(ctx context.Context, pk *passkeyRow, reason string) error {
	s := k.s
	s.observe("passkey_login", "failed")
	e := audit.Event{ActorType: audit.ActorAnonymous, Action: "auth.login_failed"}.
		With("method", SignInMethodPasskey).With("reason", reason)
	if pk != nil {
		e = e.Target("user", pk.UserID.String()).With("passkey_id", pk.ID.String())
	}
	if err := s.recordStandalone(ctx, e); err != nil {
		s.log.ErrorContext(ctx, "audit of failed passkey sign-in failed", slog.String("error", err.Error()))
	}
	return ErrPasskeySignIn
}

// --- the owner's passkeys ---

// Reauthenticate confirms who is asking before something as powerful as a
// password is made, a reseller's API key (ADR-0052), or the numbers
// customers send money to are changed (ADR-0054): the password, and an
// authenticator code when two-factor authentication is on and the session
// was not started with a passkey.
func (k *Passkeys) Reauthenticate(ctx context.Context, p *authctx.Principal, re Reauth) error {
	_, err := k.reauth(ctx, p, re, true)
	return err
}

// LockLiveSession locks the caller's users row in tx and returns
// ErrInvalidAccessToken when the session has ended since the request was
// authenticated (requireLiveSession). Code outside this package that writes
// a credential calls it first, after Reauthenticate.
func (k *Passkeys) LockLiveSession(ctx context.Context, tx pgx.Tx, p *authctx.Principal) error {
	if _, err := users.GetByIDForUpdate(ctx, tx, p.UserID); err != nil {
		return err
	}
	return k.s.requireLiveSession(ctx, tx, p)
}

// reauth re-checks the caller before a passkey is added (withCode: also an
// authenticator code when two-factor authentication is on and the session
// was not started with a passkey) or removed. It returns the account.
func (k *Passkeys) reauth(ctx context.Context, p *authctx.Principal, re Reauth, withCode bool) (*users.User, error) {
	s := k.s
	if err := s.hit(ctx, rulePasskeyManageUser, "user:"+p.UserID.String()); err != nil {
		return nil, err
	}
	u, err := users.GetByID(ctx, s.pool, p.UserID)
	if err != nil {
		return nil, err
	}
	if u.Kind == users.KindCard {
		if re.Password != "" || re.Code != "" {
			return nil, fieldError("card_code", "a card account sends card_code alone")
		}
		if strings.TrimSpace(re.CardCode) == "" {
			return nil, fieldError("card_code", "is required")
		}
		if k.cards == nil {
			return nil, ErrInvalidCardCode
		}
		ok, err := k.cards.AccountCardMatches(ctx, u.ID, re.CardCode)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, ErrInvalidCardCode
		}
		return u, nil
	}
	if re.CardCode != "" {
		return nil, fieldError("card_code", "only a card account confirms with a card number; send the password")
	}
	if !u.EmailVerified() {
		return nil, ErrPasskeyEmailNotVerified
	}
	if u.PasswordHash == users.NoPassword {
		return nil, ErrPasswordNotSet
	}
	if re.Password == "" {
		return nil, fieldError("password", "is required")
	}
	if err := s.checkPassword(ctx, p, re.Password); err != nil {
		return nil, err
	}
	if !withCode || p.PasskeySession {
		return u, nil
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// The users row first (the lock order of claim.go).
		if _, err := users.GetByIDForUpdate(ctx, tx, p.UserID); err != nil {
			return err
		}
		if err := s.requireLiveSession(ctx, tx, p); err != nil {
			return err
		}
		t, err := s.repo.lockTOTP(ctx, tx, p.UserID)
		if err != nil {
			return err
		}
		if t == nil || !t.Enabled {
			return nil
		}
		if strings.TrimSpace(re.Code) == "" {
			return fieldError("code", "is required when two-factor authentication is on")
		}
		_, ok, err := s.checkSecondFactor(ctx, tx, p.UserID, t, re.Code)
		if err != nil {
			return err
		}
		if !ok {
			return ErrInvalidMFACode
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return u, nil
}

// RegistrationOptions starts adding a passkey to the caller's account,
// after re-checking the caller (Reauth). The ceremony is bound to the
// account and to the caller's session.
func (k *Passkeys) RegistrationOptions(ctx context.Context, p *authctx.Principal, re Reauth) (*Ceremony, error) {
	u, err := k.reauth(ctx, p, re, true)
	if err != nil {
		k.s.observe("passkey_register", "refused")
		return nil, err
	}
	existing, err := listPasskeys(ctx, k.s.pool, u.ID)
	if err != nil {
		return nil, err
	}
	if len(existing) >= MaxPasskeys {
		return nil, ErrPasskeyLimit
	}
	name, err := k.accountName(ctx, u)
	if err != nil {
		return nil, err
	}
	exclude := make([]protocol.CredentialDescriptor, len(existing))
	for i := range existing {
		c := credentialOf(&existing[i])
		exclude[i] = c.Descriptor()
	}
	creation, session, err := k.wa.BeginRegistration(&waUser{id: u.ID, name: name, displayName: name},
		webauthn.WithExclusions(exclude),
		webauthn.WithConveyancePreference(protocol.PreferNoAttestation),
		webauthn.WithCredentialParameters([]protocol.CredentialParameter{
			{Type: protocol.PublicKeyCredentialType, Algorithm: webauthncose.AlgES256},
			{Type: protocol.PublicKeyCredentialType, Algorithm: webauthncose.AlgEdDSA},
			{Type: protocol.PublicKeyCredentialType, Algorithm: webauthncose.AlgRS256},
		}),
		webauthn.WithExtensions(webauthn.WithExtensionCredProps()),
	)
	if err != nil {
		return nil, fmt.Errorf("auth: begin passkey registration: %w", err)
	}
	id, err := k.newCeremony(ctx, ceremonyRecord{Kind: ceremonyRegister, UserID: u.ID, SessionID: p.SessionID, Session: *session})
	if err != nil {
		return nil, err
	}
	return &Ceremony{ID: id, PublicKey: creation.Response}, nil
}

// Register completes adding a passkey: the ceremony must be the caller's,
// from the same session, and the authenticator's answer must verify (user
// verification, a discoverable credential). An e-mail account is told by
// e-mail.
func (k *Passkeys) Register(ctx context.Context, p *authctx.Principal, ceremonyID, name string, credential []byte) (*Passkey, error) {
	s := k.s
	name, err := NormalizePasskeyName(name)
	if err != nil {
		return nil, err
	}
	rec, err := k.takeCeremony(ctx, ceremonyID)
	if err != nil {
		return nil, err
	}
	if rec == nil || rec.Kind != ceremonyRegister || rec.UserID != p.UserID || rec.SessionID != p.SessionID {
		s.observe("passkey_register", "invalid_ceremony")
		return nil, ErrInvalidCeremony
	}
	if len(credential) > MaxCredentialBytes {
		return nil, ErrInvalidPasskey
	}
	parsed, err := protocol.ParseCredentialCreationResponseBytes(credential)
	if err != nil {
		s.observe("passkey_register", "invalid_credential")
		return nil, ErrInvalidPasskey
	}
	cred, err := k.wa.CreateCredential(&waUser{id: p.UserID}, rec.Session, parsed)
	if err != nil {
		s.observe("passkey_register", "invalid_credential")
		return nil, ErrInvalidPasskey
	}
	// A credential the authenticator does not keep could not sign in
	// without an e-mail address. credProps is optional for the browser;
	// when it says so, the passkey is refused.
	if (cred.Extensions.RK != nil && !*cred.Extensions.RK) || !cred.Flags.UserVerified ||
		len(cred.ID) < 16 || len(cred.ID) > 1023 || len(cred.PublicKey) < 32 || len(cred.PublicKey) > 2048 {
		s.observe("passkey_register", "invalid_credential")
		return nil, ErrInvalidPasskey
	}
	row := &passkeyRow{UserID: p.UserID, CredentialID: cred.ID, PublicKey: cred.PublicKey,
		SignCount: int64(cred.Authenticator.SignCount), Transports: storedTransports(cred.Transport),
		BackupEligible: cred.Flags.BackupEligible, BackupState: cred.Flags.BackupEligible && cred.Flags.BackupState,
		Name: name}
	if len(cred.Authenticator.AAGUID) == 16 {
		row.AAGUID = cred.Authenticator.AAGUID
	}
	if f := strings.ToLower(cred.AttestationFormat); attestationFormat(f) {
		row.AttestationFormat = f
	}
	var out *passkeyRow
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		u, err := users.GetByIDForUpdate(ctx, tx, p.UserID)
		if err != nil {
			return err
		}
		if err := s.requireLiveSession(ctx, tx, p); err != nil {
			return err
		}
		if u.Kind != users.KindCard && !u.EmailVerified() {
			return ErrPasskeyEmailNotVerified
		}
		n, err := countPasskeys(ctx, tx, u.ID)
		if err != nil {
			return err
		}
		if n >= MaxPasskeys {
			return ErrPasskeyLimit
		}
		if out, err = insertPasskey(ctx, tx, row); err != nil {
			return err
		}
		if u.Kind != users.KindCard {
			if _, err := notifications.Notify(ctx, tx, u.ID, notifications.PasskeyAdded, "added:"+out.ID.String(), map[string]string{
				"occurred_at": time.Now().UTC().Format(time.RFC3339), "name": out.Name,
			}); err != nil {
				return err
			}
		}
		return audit.Record(ctx, tx, audit.User(p.UserID, "auth.passkey_added").Target("user", p.UserID.String()).
			With("passkey_id", out.ID.String()).With("synced", out.BackupState))
	})
	if err != nil {
		s.observe("passkey_register", "refused")
		return nil, err
	}
	s.observe("passkey_register", "succeeded")
	v := out.view()
	return &v, nil
}

// attestationFormat reports whether f fits user_passkeys_attestation_format_valid.
func attestationFormat(f string) bool {
	if f == "" || len(f) > 32 {
		return false
	}
	for _, r := range f {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return false
		}
	}
	return true
}

// ListPasskeys returns the caller's passkeys, oldest first.
func (k *Passkeys) ListPasskeys(ctx context.Context, p *authctx.Principal) ([]Passkey, error) {
	rows, err := listPasskeys(ctx, k.s.pool, p.UserID)
	if err != nil {
		return nil, err
	}
	out := make([]Passkey, len(rows))
	for i := range rows {
		out[i] = rows[i].view()
	}
	return out, nil
}

// RenamePasskey renames one of the caller's passkeys; any other ID is
// ErrPasskeyNotFound.
func (k *Passkeys) RenamePasskey(ctx context.Context, p *authctx.Principal, id uuid.UUID, name string) (*Passkey, error) {
	name, err := NormalizePasskeyName(name)
	if err != nil {
		return nil, err
	}
	var out *passkeyRow
	err = pgx.BeginFunc(ctx, k.s.pool, func(tx pgx.Tx) error {
		var err error
		if out, err = renamePasskey(ctx, tx, p.UserID, id, name); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.User(p.UserID, "auth.passkey_renamed").Target("user", p.UserID.String()).
			With("passkey_id", id.String()))
	})
	if err != nil {
		return nil, err
	}
	v := out.view()
	return &v, nil
}

// RemovePasskey deletes one of the caller's passkeys after re-checking the
// caller (Reauth, no authenticator code). Sessions it started stay signed
// in but stop counting as two-factor authentication. An e-mail account is
// told by e-mail. Any other ID is ErrPasskeyNotFound.
func (k *Passkeys) RemovePasskey(ctx context.Context, p *authctx.Principal, id uuid.UUID, re Reauth) error {
	s := k.s
	if _, err := k.reauth(ctx, p, re, false); err != nil {
		s.observe("passkey_remove", "refused")
		return err
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		u, err := users.GetByIDForUpdate(ctx, tx, p.UserID)
		if err != nil {
			return err
		}
		if err := s.requireLiveSession(ctx, tx, p); err != nil {
			return err
		}
		gone, err := deletePasskey(ctx, tx, p.UserID, id)
		if err != nil {
			return err
		}
		if u.Kind != users.KindCard {
			if _, err := notifications.Notify(ctx, tx, u.ID, notifications.PasskeyRemoved, "removed:"+gone.ID.String(), map[string]string{
				"occurred_at": time.Now().UTC().Format(time.RFC3339), "name": gone.Name,
			}); err != nil {
				return err
			}
		}
		return audit.Record(ctx, tx, audit.User(p.UserID, "auth.passkey_removed").Target("user", p.UserID.String()).
			With("passkey_id", gone.ID.String()))
	})
	if err != nil {
		s.observe("passkey_remove", "refused")
		return err
	}
	s.observe("passkey_remove", "succeeded")
	return nil
}

// removePasskeys deletes every passkey of userID in tx and, when there were
// any, records event (auth.passkeys_removed) with reason and count. Called
// where the passkeys can no longer be trusted. The caller holds the users
// row lock.
func (s *Service) removePasskeys(ctx context.Context, tx pgx.Tx, userID uuid.UUID, event audit.Event, reason string) (int64, error) {
	n, err := deletePasskeys(ctx, tx, userID)
	if err != nil || n == 0 {
		return n, err
	}
	return n, audit.Record(ctx, tx, event.Target("user", userID.String()).With("reason", reason).With("count", n))
}
