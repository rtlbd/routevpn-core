// Package configtest builds complete, valid configuration environments for
// tests. Keys are generated per call; no key material is committed.
// Import only from _test.go files.
package configtest

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"testing"
)

// Ed25519PEM returns a fresh PKCS#8 PEM private key and its PKIX PEM public key.
func Ed25519PEM(t testing.TB) (privPEM, pubPEM string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	pubDER, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})),
		string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER}))
}

// TOTPKey returns a fresh base64-encoded 32-byte key.
func TOTPKey(t testing.TB) string {
	t.Helper()
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(b)
}

// APIEnv returns a minimal valid environment for the API component.
func APIEnv(t testing.TB, databaseURL string) map[string]string {
	t.Helper()
	priv, _ := Ed25519PEM(t)
	return map[string]string{
		"DATABASE_URL":             databaseURL,
		"AUTH_JWT_PRIVATE_KEY":     priv,
		"AUTH_TOTP_ENCRYPTION_KEY": TOTPKey(t),
		// Cheap hashing keeps tests fast; production uses the defaults.
		"AUTH_ARGON2_MEMORY_KIB": "19456",
		"AUTH_ARGON2_ITERATIONS": "1",
	}
}

// WorkerEnv returns a minimal valid environment for the worker component.
func WorkerEnv(t testing.TB, databaseURL string) map[string]string {
	t.Helper()
	return map[string]string{
		"DATABASE_URL":             databaseURL,
		"SMTP_HOST":                "127.0.0.1",
		"SMTP_PORT":                "2525",
		"SMTP_FROM":                "RouteVPN <no-reply@routevpn.test>",
		"SMTP_TLS_MODE":            "none",
		"AUTH_EMAIL_LINK_BASE_URL": "http://localhost:3000",
		"AUTH_TOTP_ENCRYPTION_KEY": TOTPKey(t),
	}
}
