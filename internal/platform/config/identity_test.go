package config

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/routetechnologies/routevpn-core/internal/platform/config/configtest"
)

func TestAuthConfigLoads(t *testing.T) {
	priv, pub := configtest.Ed25519PEM(t)
	_, pub2 := configtest.Ed25519PEM(t)
	env := baseEnv()
	env["AUTH_JWT_PRIVATE_KEY"] = priv
	env["AUTH_JWT_PREVIOUS_PUBLIC_KEYS"] = pub + pub2
	c, err := Load(testSource(t, env, nil), ComponentAPI)
	if err != nil {
		t.Fatal(err)
	}
	if !c.Auth.SigningKey.IsSet() || len(c.Auth.PreviousPublicKeys) != 2 || len(c.Auth.TOTPEncryptionKey) != 32 {
		t.Fatalf("auth config not loaded: keys=%v prev=%d totp=%d", c.Auth.SigningKey.IsSet(), len(c.Auth.PreviousPublicKeys), len(c.Auth.TOTPEncryptionKey))
	}
	if c.Auth.AccessTokenTTL != 15*time.Minute || c.Auth.RefreshTokenTTL != 30*24*time.Hour || c.Auth.SessionMaxAge != 90*24*time.Hour {
		t.Fatalf("TTL defaults wrong: %+v", c.Auth)
	}
	if c.Argon2.MemoryKiB != 65536 || c.Argon2.Iterations != 3 || c.Argon2.Parallelism != 2 || c.Argon2.Concurrency != 4 {
		t.Fatalf("argon2 defaults wrong: %+v", c.Argon2)
	}
}

func TestAuthKeyFromFile(t *testing.T) {
	priv, _ := configtest.Ed25519PEM(t)
	env := baseEnv()
	env["AUTH_JWT_PRIVATE_KEY_FILE"] = "/run/secrets/jwt"
	src := testSource(t, env, map[string]string{"/run/secrets/jwt": priv})
	// testSource also injects AUTH_JWT_PRIVATE_KEY; remove it so only the file is set.
	lookup := src.Lookup
	src.Lookup = func(k string) (string, bool) {
		if k == "AUTH_JWT_PRIVATE_KEY" {
			return "", false
		}
		return lookup(k)
	}
	c, err := Load(src, ComponentAPI)
	if err != nil || !c.Auth.SigningKey.IsSet() {
		t.Fatalf("key from file: %v", err)
	}
}

func TestAuthConfigRejectsBadKeys(t *testing.T) {
	ecKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	ecDER, _ := x509.MarshalPKCS8PrivateKey(ecKey)
	ecPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: ecDER}))
	priv, _ := configtest.Ed25519PEM(t)
	cases := map[string]map[string]string{
		"missing private key":   {"AUTH_JWT_PRIVATE_KEY": ""},
		"not PEM":               {"AUTH_JWT_PRIVATE_KEY": "not a key"},
		"non-Ed25519 key":       {"AUTH_JWT_PRIVATE_KEY": ecPEM},
		"two keys concatenated": {"AUTH_JWT_PRIVATE_KEY": priv + priv},
		"previous key is private": {
			"AUTH_JWT_PREVIOUS_PUBLIC_KEYS": priv,
		},
		"short TOTP key":    {"AUTH_TOTP_ENCRYPTION_KEY": base64.StdEncoding.EncodeToString(make([]byte, 16))},
		"TOTP not base64":   {"AUTH_TOTP_ENCRYPTION_KEY": "%%%"},
		"session < refresh": {"AUTH_SESSION_MAX_AGE": "24h", "AUTH_REFRESH_TOKEN_TTL": "48h"},
		"argon2 memory low": {"AUTH_ARGON2_MEMORY_KIB": "1024"},
	}
	for name, extra := range cases {
		t.Run(name, func(t *testing.T) {
			env := baseEnv()
			for k, v := range extra {
				env[k] = v
			}
			_, err := Load(testSource(t, env, nil), ComponentAPI)
			if err == nil {
				t.Fatal("expected a configuration error")
			}
			if strings.Contains(err.Error(), "PRIVATE KEY-----\n") {
				t.Fatal("error message leaks key material")
			}
		})
	}
}

func TestIdentitySecretsNeverPrint(t *testing.T) {
	env := baseEnv()
	env["SMTP_PASSWORD"] = "smtp-pass-value"
	env["SMTP_USERNAME"] = "mailer"
	c, err := Load(testSource(t, env, nil), ComponentAPI)
	if err != nil {
		t.Fatal(err)
	}
	w, err := Load(testSource(t, env, nil), ComponentWorker)
	if err != nil {
		t.Fatal(err)
	}
	rawKey := string(c.Auth.SigningKey.Private())
	totp := string(c.Auth.TOTPEncryptionKey)
	for _, out := range []string{
		fmt.Sprintf("%v", c), fmt.Sprintf("%+v", c), fmt.Sprintf("%#v", c),
		fmt.Sprintf("%+v", w), fmt.Sprintf("%#v", w),
	} {
		if strings.Contains(out, rawKey) || strings.Contains(out, totp) || strings.Contains(out, "smtp-pass-value") {
			t.Fatal("printing the configuration leaks secret material")
		}
		// The byte slices must not be rendered either.
		if strings.Contains(out, fmt.Sprint([]byte(c.Auth.SigningKey.Private()))) {
			t.Fatal("private key bytes printed")
		}
	}
	b, err := json.Marshal(c.Auth)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), base64.StdEncoding.EncodeToString(c.Auth.TOTPEncryptionKey)) {
		t.Fatal("JSON leaks TOTP key")
	}
}

func TestEmailConfig(t *testing.T) {
	c, err := Load(testSource(t, baseEnv(), nil), ComponentWorker)
	if err != nil {
		t.Fatal(err)
	}
	if c.Email.SMTPHost == "" || c.Email.LinkBaseURL != "http://localhost:3000" || c.Email.TLSMode != "none" {
		t.Fatalf("email config: %+v", c.Email)
	}
	cases := map[string]map[string]string{
		"missing host":          {"SMTP_HOST": ""},
		"bad from":              {"SMTP_FROM": "not-an-address"},
		"bad tls mode":          {"SMTP_TLS_MODE": "ssl"},
		"password without user": {"SMTP_PASSWORD": "x"},
		"missing link base":     {"AUTH_EMAIL_LINK_BASE_URL": ""},
		"link base with query":  {"AUTH_EMAIL_LINK_BASE_URL": "https://app.example?x=1"},
		"link base scheme":      {"AUTH_EMAIL_LINK_BASE_URL": "ftp://app.example"},
	}
	for name, extra := range cases {
		t.Run(name, func(t *testing.T) {
			env := baseEnv()
			for k, v := range extra {
				env[k] = v
			}
			if _, err := Load(testSource(t, env, nil), ComponentWorker); err == nil {
				t.Fatal("expected a configuration error")
			}
		})
	}
	// Production forbids plaintext SMTP and http links.
	for name, extra := range map[string]map[string]string{
		"plaintext smtp": {"SMTP_TLS_MODE": "none", "AUTH_EMAIL_LINK_BASE_URL": "https://app.example"},
		"http links":     {"SMTP_TLS_MODE": "starttls", "AUTH_EMAIL_LINK_BASE_URL": "http://app.example"},
	} {
		t.Run("production "+name, func(t *testing.T) {
			env := map[string]string{"APP_ENV": "production", "DATABASE_URL": "postgres://a:b@db/x?sslmode=require"}
			for k, v := range extra {
				env[k] = v
			}
			if _, err := Load(testSource(t, env, nil), ComponentWorker); err == nil {
				t.Fatal("expected a production configuration error")
			}
		})
	}
}

func TestAdminComponentNeedsOnlyDatabaseAndArgon2(t *testing.T) {
	c, err := Load(FromMap(map[string]string{"DATABASE_URL": testDBURL}, nil), ComponentAdmin)
	if err != nil {
		t.Fatalf("admin component must not require API or worker settings: %v", err)
	}
	if c.Argon2.MemoryKiB == 0 {
		t.Fatal("admin component must load Argon2 parameters")
	}
}
