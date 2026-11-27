package auth

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

func newIssuer(t *testing.T) (*TokenIssuer, ed25519.PrivateKey) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	iss, err := NewTokenIssuer(priv, nil, "routevpn-core", 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return iss, priv
}

func TestAccessTokenRoundTrip(t *testing.T) {
	iss, _ := newIssuer(t)
	uid, sid := uuid.New(), uuid.New()
	tok, exp, err := iss.Issue(uid, sid)
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Until(exp); d < 14*time.Minute || d > 15*time.Minute {
		t.Fatalf("expiry %s", d)
	}
	gotU, gotS, err := iss.Parse(tok)
	if err != nil || gotU != uid || gotS != sid {
		t.Fatalf("parse: %v %v %v", gotU, gotS, err)
	}
	// Header carries the key ID and the EdDSA algorithm.
	header, _ := base64.RawURLEncoding.DecodeString(strings.Split(tok, ".")[0])
	var h map[string]any
	_ = json.Unmarshal(header, &h)
	if h["alg"] != "EdDSA" || h["kid"] == "" {
		t.Fatalf("header = %v", h)
	}
}

func TestAccessTokenRejections(t *testing.T) {
	iss, priv := newIssuer(t)
	uid, sid := uuid.New(), uuid.New()
	good, _, _ := iss.Issue(uid, sid)

	sign := func(method jwt.SigningMethod, key any, mutate func(*accessClaims), header map[string]any) string {
		c := accessClaims{SessionID: sid.String(), RegisteredClaims: jwt.RegisteredClaims{
			Issuer: "routevpn-core", Subject: uid.String(), Audience: jwt.ClaimStrings{accessAudience},
			IssuedAt: jwt.NewNumericDate(time.Now()), ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Minute)),
		}}
		if mutate != nil {
			mutate(&c)
		}
		tok := jwt.NewWithClaims(method, c)
		tok.Header["kid"] = iss.kid
		for k, v := range header {
			tok.Header[k] = v
		}
		s, err := tok.SignedString(key)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	_, otherPriv, _ := ed25519.GenerateKey(rand.Reader)
	parts := strings.Split(good, ".")
	tamperedPayload := parts[0] + "." + base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"`+uuid.NewString()+`"}`)) + "." + parts[2]

	cases := map[string]string{
		"empty":                      "",
		"garbage":                    "not.a.jwt",
		"tampered payload":           tamperedPayload,
		"alg none":                   base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`)) + "." + parts[1] + ".",
		"HMAC with public key bytes": sign(jwt.SigningMethodHS256, []byte(priv.Public().(ed25519.PublicKey)), nil, nil),
		"wrong signing key":          sign(jwt.SigningMethodEdDSA, otherPriv, nil, nil),
		"unknown kid":                sign(jwt.SigningMethodEdDSA, priv, nil, map[string]any{"kid": "nope"}),
		"wrong issuer":               sign(jwt.SigningMethodEdDSA, priv, func(c *accessClaims) { c.Issuer = "evil" }, nil),
		"wrong audience":             sign(jwt.SigningMethodEdDSA, priv, func(c *accessClaims) { c.Audience = jwt.ClaimStrings{"other"} }, nil),
		"expired":                    sign(jwt.SigningMethodEdDSA, priv, func(c *accessClaims) { c.ExpiresAt = jwt.NewNumericDate(time.Now().Add(-time.Minute)) }, nil),
		"no expiry":                  sign(jwt.SigningMethodEdDSA, priv, func(c *accessClaims) { c.ExpiresAt = nil }, nil),
		"issued in the future":       sign(jwt.SigningMethodEdDSA, priv, func(c *accessClaims) { c.IssuedAt = jwt.NewNumericDate(time.Now().Add(time.Hour)) }, nil),
		"bad subject":                sign(jwt.SigningMethodEdDSA, priv, func(c *accessClaims) { c.Subject = "admin" }, nil),
		"bad session":                sign(jwt.SigningMethodEdDSA, priv, func(c *accessClaims) { c.SessionID = "" }, nil),
		"oversized":                  strings.Repeat("a", maxAccessTokenLength+1),
	}
	for name, tok := range cases {
		if _, _, err := iss.Parse(tok); !errors.Is(err, ErrInvalidAccessToken) {
			t.Errorf("%s: want ErrInvalidAccessToken, got %v", name, err)
		}
	}
}

func TestKeyRotation(t *testing.T) {
	oldIss, oldPriv := newIssuer(t)
	tok, _, _ := oldIss.Issue(uuid.New(), uuid.New())
	_, newPriv, _ := ed25519.GenerateKey(rand.Reader)
	rotated, err := NewTokenIssuer(newPriv, []ed25519.PublicKey{oldPriv.Public().(ed25519.PublicKey)}, "routevpn-core", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := rotated.Parse(tok); err != nil {
		t.Fatalf("token signed with the previous key must still verify: %v", err)
	}
	withoutOld, _ := NewTokenIssuer(newPriv, nil, "routevpn-core", time.Minute)
	if _, _, err := withoutOld.Parse(tok); err == nil {
		t.Fatal("token signed with a retired key must be rejected")
	}
}

func TestOpaqueTokens(t *testing.T) {
	a, ha, err := NewOpaqueToken()
	if err != nil {
		t.Fatal(err)
	}
	b, _, _ := NewOpaqueToken()
	if a == b || len(a) != 43 || len(ha) != 32 {
		t.Fatalf("tokens: %q %q", a, b)
	}
	h, err := HashOpaqueToken(a)
	if err != nil || !bytes.Equal(h, ha) {
		t.Fatalf("hash mismatch: %v", err)
	}
	for _, bad := range []string{"", "short", a + "x", strings.Repeat("!", 43), url.QueryEscape(a) + "%"} {
		if _, err := HashOpaqueToken(bad); !errors.Is(err, ErrMalformedToken) {
			t.Errorf("%q should be malformed", bad)
		}
	}
}
