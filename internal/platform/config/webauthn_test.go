package config

import (
	"slices"
	"strings"
	"testing"
)

func TestWebAuthnDefaultsOutsideProduction(t *testing.T) {
	for _, env := range []string{"development", "test", "staging"} {
		t.Run(env, func(t *testing.T) {
			e := baseEnv()
			e["APP_ENV"] = env
			c, err := Load(testSource(t, e, nil), ComponentAPI)
			if err != nil {
				t.Fatal(err)
			}
			w := c.WebAuthn
			if w.RPID != "localhost" || w.RPName != "RouteVPN" ||
				!slices.Equal(w.RPOrigins, []string{"http://localhost:8080", "http://localhost:5173"}) {
				t.Fatalf("WebAuthn = %+v", w)
			}
		})
	}
}

func TestWebAuthnNotLoadedForWorker(t *testing.T) {
	c, err := Load(testSource(t, baseEnv(), nil), ComponentWorker)
	if err != nil {
		t.Fatal(err)
	}
	if c.WebAuthn.RPID != "" {
		t.Fatalf("worker loaded WebAuthn: %+v", c.WebAuthn)
	}
}

func TestWebAuthnProduction(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		wantErr string
	}{
		{name: "required", env: map[string]string{}, wantErr: "WEBAUTHN_RP_ID is required in production"},
		{name: "origins required", env: map[string]string{"WEBAUTHN_RP_ID": "app.example.com"},
			wantErr: "WEBAUTHN_RP_ORIGINS is required in production"},
		{name: "valid", env: map[string]string{"WEBAUTHN_RP_ID": "app.example.com", "WEBAUTHN_RP_ORIGINS": "https://app.example.com"}},
		{name: "subdomain origin and port", env: map[string]string{"WEBAUTHN_RP_ID": "example.com",
			"WEBAUTHN_RP_ORIGINS": "https://app.example.com, https://example.com:8443/"}},
		{name: "upper-case ID is folded", env: map[string]string{"WEBAUTHN_RP_ID": "App.Example.com", "WEBAUTHN_RP_ORIGINS": "https://app.example.com"}},
		{name: "http origin", env: map[string]string{"WEBAUTHN_RP_ID": "app.example.com", "WEBAUTHN_RP_ORIGINS": "http://app.example.com"},
			wantErr: "must use https in production"},
		{name: "foreign origin", env: map[string]string{"WEBAUTHN_RP_ID": "app.example.com", "WEBAUTHN_RP_ORIGINS": "https://evil.example.net"},
			wantErr: "must be WEBAUTHN_RP_ID"},
		{name: "suffix that is not a subdomain", env: map[string]string{"WEBAUTHN_RP_ID": "example.com", "WEBAUTHN_RP_ORIGINS": "https://badexample.com"},
			wantErr: "must be WEBAUTHN_RP_ID"},
		{name: "parent of the ID", env: map[string]string{"WEBAUTHN_RP_ID": "app.example.com", "WEBAUTHN_RP_ORIGINS": "https://example.com"},
			wantErr: "must be WEBAUTHN_RP_ID"},
		{name: "origin with a path", env: map[string]string{"WEBAUTHN_RP_ID": "app.example.com", "WEBAUTHN_RP_ORIGINS": "https://app.example.com/login"},
			wantErr: "not a bare origin"},
		{name: "ID with a scheme", env: map[string]string{"WEBAUTHN_RP_ID": "https://app.example.com", "WEBAUTHN_RP_ORIGINS": "https://app.example.com"},
			wantErr: "WEBAUTHN_RP_ID: must be a host name"},
		{name: "ID with a port", env: map[string]string{"WEBAUTHN_RP_ID": "app.example.com:443", "WEBAUTHN_RP_ORIGINS": "https://app.example.com"},
			wantErr: "WEBAUTHN_RP_ID: must be a host name"},
		{name: "IP address", env: map[string]string{"WEBAUTHN_RP_ID": "192.0.2.1", "WEBAUTHN_RP_ORIGINS": "https://192.0.2.1"},
			wantErr: "WEBAUTHN_RP_ID: must be a host name"},
		{name: "name on two lines", env: map[string]string{"WEBAUTHN_RP_ID": "app.example.com", "WEBAUTHN_RP_ORIGINS": "https://app.example.com",
			"WEBAUTHN_RP_NAME": "Route\nVPN"}, wantErr: "WEBAUTHN_RP_NAME"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.env["APP_ENV"] = "production"
			tt.env["DATABASE_URL"] = "postgres://a:b@db/x?sslmode=verify-full"
			tt.env["VALKEY_PASSWORD"] = "x"
			c, err := Load(testSource(t, tt.env, nil), ComponentAPI)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if strings.ToLower(c.WebAuthn.RPID) != c.WebAuthn.RPID {
					t.Fatalf("RPID not folded: %q", c.WebAuthn.RPID)
				}
				for _, o := range c.WebAuthn.RPOrigins {
					if strings.HasSuffix(o, "/") {
						t.Fatalf("origin kept its slash: %q", o)
					}
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("want error containing %q, got %v", tt.wantErr, err)
			}
		})
	}
}

func TestWebAuthnDevelopmentOriginsStillChecked(t *testing.T) {
	e := baseEnv()
	e["APP_ENV"] = "development"
	e["WEBAUTHN_RP_ID"] = "localhost"
	e["WEBAUTHN_RP_ORIGINS"] = "http://localhost:8080,http://127.0.0.1:8080"
	_, err := Load(testSource(t, e, nil), ComponentAPI)
	if err == nil || !strings.Contains(err.Error(), "127.0.0.1:8080") {
		t.Fatalf("want an error about the foreign origin, got %v", err)
	}
}
