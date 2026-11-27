package auth

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

// Audience of access tokens.
const accessAudience = "routevpn-api"

// ErrInvalidAccessToken covers every reason an access token is rejected;
// callers must not reveal which check failed.
var ErrInvalidAccessToken = errors.New("auth: invalid access token")

// TokenIssuer signs and verifies access tokens (JWT, EdDSA/Ed25519).
type TokenIssuer struct {
	priv   ed25519.PrivateKey
	kid    string
	keys   map[string]ed25519.PublicKey
	issuer string
	ttl    time.Duration
	now    func() time.Time
}

// KeyID derives a stable key identifier from a public key.
func KeyID(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return base64.RawURLEncoding.EncodeToString(sum[:12])
}

// NewTokenIssuer returns an issuer signing with priv. previous public keys
// remain valid for verification (key rotation).
func NewTokenIssuer(priv ed25519.PrivateKey, previous []ed25519.PublicKey, issuer string, ttl time.Duration) (*TokenIssuer, error) {
	if len(priv) != ed25519.PrivateKeySize || issuer == "" || ttl <= 0 {
		return nil, errors.New("auth: invalid token issuer configuration")
	}
	pub, ok := priv.Public().(ed25519.PublicKey)
	if !ok {
		return nil, errors.New("auth: invalid signing key")
	}
	t := &TokenIssuer{priv: priv, kid: KeyID(pub), keys: map[string]ed25519.PublicKey{}, issuer: issuer, ttl: ttl, now: time.Now}
	t.keys[t.kid] = pub
	for _, p := range previous {
		if len(p) != ed25519.PublicKeySize {
			return nil, errors.New("auth: invalid previous public key")
		}
		t.keys[KeyID(p)] = p
	}
	return t, nil
}

// TTL returns the access token lifetime.
func (t *TokenIssuer) TTL() time.Duration { return t.ttl }

// KeyID returns the key ID of the active signing key (safe to log).
func (t *TokenIssuer) KeyID() string { return t.kid }

type accessClaims struct {
	SessionID string `json:"sid"`
	jwt.RegisteredClaims
}

// Issue creates an access token for a user session.
func (t *TokenIssuer) Issue(userID, sessionID uuid.UUID) (string, time.Time, error) {
	now := t.now().UTC().Truncate(time.Second)
	exp := now.Add(t.ttl)
	claims := accessClaims{
		SessionID: sessionID.String(),
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    t.issuer,
			Subject:   userID.String(),
			Audience:  jwt.ClaimStrings{accessAudience},
			IssuedAt:  jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(exp),
			ID:        uuid.NewString(),
		},
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodEdDSA, claims)
	tok.Header["kid"] = t.kid
	s, err := tok.SignedString(t.priv)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("auth: sign access token: %w", err)
	}
	return s, exp, nil
}

// maxAccessTokenLength rejects absurd inputs before parsing.
const maxAccessTokenLength = 2048

// Parse verifies an access token and returns its user and session IDs.
func (t *TokenIssuer) Parse(raw string) (userID, sessionID uuid.UUID, err error) {
	if raw == "" || len(raw) > maxAccessTokenLength {
		return uuid.Nil, uuid.Nil, ErrInvalidAccessToken
	}
	var claims accessClaims
	_, err = jwt.ParseWithClaims(raw, &claims, func(tok *jwt.Token) (any, error) {
		kid, _ := tok.Header["kid"].(string)
		key, ok := t.keys[kid]
		if !ok {
			return nil, errors.New("unknown key id")
		}
		return key, nil
	},
		jwt.WithValidMethods([]string{jwt.SigningMethodEdDSA.Alg()}),
		jwt.WithIssuer(t.issuer),
		jwt.WithAudience(accessAudience),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
		jwt.WithLeeway(30*time.Second),
		jwt.WithTimeFunc(t.now),
	)
	if err != nil {
		return uuid.Nil, uuid.Nil, ErrInvalidAccessToken
	}
	if userID, err = uuid.Parse(claims.Subject); err != nil {
		return uuid.Nil, uuid.Nil, ErrInvalidAccessToken
	}
	if sessionID, err = uuid.Parse(claims.SessionID); err != nil {
		return uuid.Nil, uuid.Nil, ErrInvalidAccessToken
	}
	return userID, sessionID, nil
}

// Opaque tokens (refresh, e-mail verification, password reset, MFA
// challenge): 256 random bits, base64url without padding. Only their
// SHA-256 is stored.
const opaqueTokenBytes = 32

// ErrMalformedToken reports an opaque token that cannot be one of ours.
var ErrMalformedToken = errors.New("auth: malformed token")

// NewOpaqueToken returns a new token and its storage hash.
func NewOpaqueToken() (string, []byte, error) {
	b := make([]byte, opaqueTokenBytes)
	if _, err := rand.Read(b); err != nil {
		return "", nil, err
	}
	s := base64.RawURLEncoding.EncodeToString(b)
	h := sha256.Sum256([]byte(s))
	return s, h[:], nil
}

// HashOpaqueToken validates the shape of a presented token and returns the
// hash to look it up by.
func HashOpaqueToken(s string) ([]byte, error) {
	if len(s) != base64.RawURLEncoding.EncodedLen(opaqueTokenBytes) {
		return nil, ErrMalformedToken
	}
	if b, err := base64.RawURLEncoding.DecodeString(s); err != nil || len(b) != opaqueTokenBytes {
		return nil, ErrMalformedToken
	}
	h := sha256.Sum256([]byte(s))
	return h[:], nil
}
