package config

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"log/slog"
	"net/mail"
	"net/url"
	"strings"
	"time"
)

// AuthConfig configures authentication in the API process.
type AuthConfig struct {
	// SigningKey is the active Ed25519 key that signs access tokens.
	SigningKey Ed25519Key
	// PreviousPublicKeys still verify tokens signed before a key rotation.
	PreviousPublicKeys []ed25519.PublicKey
	Issuer             string
	AccessTokenTTL     time.Duration
	RefreshTokenTTL    time.Duration
	SessionMaxAge      time.Duration
	// TOTPEncryptionKey is the AES-256 key for TOTP secrets at rest.
	TOTPEncryptionKey SecretBytes
	TOTPIssuer        string
}

// Argon2Config holds Argon2id parameters (API and admin CLI).
type Argon2Config struct {
	MemoryKiB   uint32
	Iterations  uint32
	Parallelism uint8
	// Concurrency bounds simultaneous hash computations, capping memory use
	// at roughly Concurrency × MemoryKiB.
	Concurrency int
}

// EmailConfig configures outbound e-mail in the worker.
type EmailConfig struct {
	SMTPHost     string
	SMTPPort     int
	SMTPUsername string
	SMTPPassword Secret
	From         string
	TLSMode      string
	Timeout      time.Duration
	// LinkBaseURL is the client application URL that verification and
	// password-reset links point to (e.g. https://app.routevpn.example).
	LinkBaseURL string
}

// SecretBytes is binary secret material that never prints its value.
type SecretBytes []byte

// String implements fmt.Stringer.
func (s SecretBytes) String() string {
	if len(s) == 0 {
		return ""
	}
	return redacted
}

// GoString implements fmt.GoStringer.
func (s SecretBytes) GoString() string { return "config.SecretBytes(" + s.String() + ")" }

// MarshalText implements encoding.TextMarshaler.
func (s SecretBytes) MarshalText() ([]byte, error) { return []byte(s.String()), nil }

// LogValue implements slog.LogValuer.
func (s SecretBytes) LogValue() slog.Value { return slog.StringValue(s.String()) }

// Ed25519Key wraps a private key so it can never be printed.
type Ed25519Key struct {
	priv ed25519.PrivateKey
}

// NewEd25519Key wraps priv (used by tests and tools).
func NewEd25519Key(priv ed25519.PrivateKey) Ed25519Key { return Ed25519Key{priv: priv} }

// Private returns the raw private key.
func (k Ed25519Key) Private() ed25519.PrivateKey { return k.priv }

// IsSet reports whether a key is present.
func (k Ed25519Key) IsSet() bool { return len(k.priv) == ed25519.PrivateKeySize }

// String implements fmt.Stringer.
func (k Ed25519Key) String() string {
	if !k.IsSet() {
		return ""
	}
	return redacted
}

// GoString implements fmt.GoStringer.
func (k Ed25519Key) GoString() string { return "config.Ed25519Key(" + k.String() + ")" }

// MarshalText implements encoding.TextMarshaler.
func (k Ed25519Key) MarshalText() ([]byte, error) { return []byte(k.String()), nil }

// LogValue implements slog.LogValuer.
func (k Ed25519Key) LogValue() slog.Value { return slog.StringValue(k.String()) }

func loadAuth(l *loader, c *Config) {
	c.Auth = AuthConfig{
		Issuer:          l.str("AUTH_JWT_ISSUER", "routevpn-core"),
		AccessTokenTTL:  l.duration("AUTH_ACCESS_TOKEN_TTL", 15*time.Minute, time.Minute, time.Hour),
		RefreshTokenTTL: l.duration("AUTH_REFRESH_TOKEN_TTL", 30*24*time.Hour, time.Hour, 90*24*time.Hour),
		SessionMaxAge:   l.duration("AUTH_SESSION_MAX_AGE", 90*24*time.Hour, time.Hour, 365*24*time.Hour),
		TOTPIssuer:      l.str("AUTH_TOTP_ISSUER", "RouteVPN"),
	}
	if c.Auth.SessionMaxAge < c.Auth.RefreshTokenTTL {
		l.errorf("AUTH_SESSION_MAX_AGE must not be shorter than AUTH_REFRESH_TOKEN_TTL")
	}
	if len(c.Auth.Issuer) > 100 || strings.ContainsAny(c.Auth.TOTPIssuer, ":") {
		l.errorf("AUTH_JWT_ISSUER must be at most 100 characters and AUTH_TOTP_ISSUER must not contain ':'")
	}

	if pemKey := l.secret("AUTH_JWT_PRIVATE_KEY", true); pemKey.IsSet() {
		priv, err := parseEd25519Private(pemKey.Reveal())
		if err != nil {
			l.errorf("AUTH_JWT_PRIVATE_KEY: %v", err)
		} else {
			c.Auth.SigningKey = Ed25519Key{priv: priv}
		}
	}
	if pemPub := l.secret("AUTH_JWT_PREVIOUS_PUBLIC_KEYS", false); pemPub.IsSet() {
		pubs, err := parseEd25519Publics(pemPub.Reveal())
		if err != nil {
			l.errorf("AUTH_JWT_PREVIOUS_PUBLIC_KEYS: %v", err)
		} else {
			c.Auth.PreviousPublicKeys = pubs
		}
	}
	loadTOTPKey(l, c)
}

// loadTOTPKey reads AUTH_TOTP_ENCRYPTION_KEY. The worker needs it too: it
// opens and seals the engine server keys the Core holds (ADR-0035).
func loadTOTPKey(l *loader, c *Config) {
	if raw := l.secret("AUTH_TOTP_ENCRYPTION_KEY", true); raw.IsSet() {
		key, err := base64.StdEncoding.DecodeString(raw.Reveal())
		if err != nil || len(key) != 32 {
			l.errorf("AUTH_TOTP_ENCRYPTION_KEY: must be 32 random bytes, base64-encoded (openssl rand -base64 32)")
		} else {
			c.Auth.TOTPEncryptionKey = SecretBytes(key)
		}
	}
}

func loadArgon2(l *loader, c *Config) {
	c.Argon2 = Argon2Config{
		MemoryKiB:   uint32(l.intRange("AUTH_ARGON2_MEMORY_KIB", 65536, 19456, 1048576)), //nolint:gosec // bounded by intRange
		Iterations:  uint32(l.intRange("AUTH_ARGON2_ITERATIONS", 3, 1, 10)),              //nolint:gosec // bounded by intRange
		Parallelism: uint8(l.intRange("AUTH_ARGON2_PARALLELISM", 2, 1, 16)),              //nolint:gosec // bounded by intRange
		Concurrency: l.intRange("AUTH_PASSWORD_HASH_CONCURRENCY", 4, 1, 64),
	}
}

func loadEmail(l *loader, c *Config) {
	c.Email = EmailConfig{
		SMTPHost:     l.str("SMTP_HOST", ""),
		SMTPPort:     l.intRange("SMTP_PORT", 587, 1, 65535),
		SMTPUsername: l.str("SMTP_USERNAME", ""),
		SMTPPassword: l.secret("SMTP_PASSWORD", false),
		From:         l.str("SMTP_FROM", ""),
		TLSMode:      strings.ToLower(l.str("SMTP_TLS_MODE", "starttls")),
		Timeout:      l.duration("SMTP_TIMEOUT", 30*time.Second, time.Second, 5*time.Minute),
		LinkBaseURL:  strings.TrimRight(l.str("AUTH_EMAIL_LINK_BASE_URL", ""), "/"),
	}
	e := c.Email
	if e.SMTPHost == "" {
		l.errorf("SMTP_HOST is required")
	}
	if a, err := mail.ParseAddress(e.From); err != nil || a.Address == "" {
		l.errorf("SMTP_FROM must be an e-mail address such as \"RouteVPN <no-reply@example.com>\"")
	}
	switch e.TLSMode {
	case "starttls", "tls":
	case "none":
		if c.Env.IsProduction() {
			l.errorf("SMTP_TLS_MODE=none is not allowed in production")
		}
	default:
		l.errorf("SMTP_TLS_MODE must be starttls, tls or none")
	}
	if e.SMTPPassword.IsSet() && e.SMTPUsername == "" {
		l.errorf("SMTP_PASSWORD is set but SMTP_USERNAME is empty")
	}
	u, err := url.Parse(e.LinkBaseURL)
	switch {
	case e.LinkBaseURL == "":
		l.errorf("AUTH_EMAIL_LINK_BASE_URL is required")
	case err != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil:
		l.errorf("AUTH_EMAIL_LINK_BASE_URL must be an absolute URL without query or fragment")
	case u.Scheme != "https" && (c.Env.IsProduction() || u.Scheme != "http"):
		l.errorf("AUTH_EMAIL_LINK_BASE_URL must use https (http only outside production)")
	}
}

func parseEd25519Private(s string) (ed25519.PrivateKey, error) {
	block, rest := pem.Decode([]byte(s))
	if block == nil || block.Type != "PRIVATE KEY" {
		return nil, fmt.Errorf("expected a PEM \"PRIVATE KEY\" block (openssl genpkey -algorithm ed25519)")
	}
	if strings.TrimSpace(string(rest)) != "" {
		return nil, fmt.Errorf("unexpected data after the private key")
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("invalid PKCS#8 key")
	}
	priv, ok := k.(ed25519.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("key is not Ed25519")
	}
	return priv, nil
}

func parseEd25519Publics(s string) ([]ed25519.PublicKey, error) {
	var out []ed25519.PublicKey
	rest := []byte(s)
	for {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		if block.Type != "PUBLIC KEY" {
			return nil, fmt.Errorf("expected PEM \"PUBLIC KEY\" blocks, found %q", block.Type)
		}
		k, err := x509.ParsePKIXPublicKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("invalid public key")
		}
		pub, ok := k.(ed25519.PublicKey)
		if !ok {
			return nil, fmt.Errorf("public key is not Ed25519")
		}
		out = append(out, pub)
	}
	if len(out) == 0 || strings.TrimSpace(string(rest)) != "" {
		return nil, fmt.Errorf("no valid PEM public keys found")
	}
	return out, nil
}
