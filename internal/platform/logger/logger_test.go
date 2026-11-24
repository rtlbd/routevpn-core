package logger

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/routetechnologies/routevpn-core/internal/platform/reqctx"
)

func decode(t *testing.T, buf *bytes.Buffer) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(buf.Bytes(), &m); err != nil {
		t.Fatalf("log line is not JSON: %v: %s", err, buf.String())
	}
	return m
}

func TestJSONOutputWithServiceAndContextIDs(t *testing.T) {
	var buf bytes.Buffer
	l := New(&buf, Options{Service: "routevpn-api", Version: "v1"})
	ctx := reqctx.WithRequestID(context.Background(), "req-1")
	ctx = reqctx.WithCorrelationID(ctx, "corr-1")
	l.InfoContext(ctx, "hello", slog.Int("n", 3))

	m := decode(t, &buf)
	for k, want := range map[string]any{
		"msg": "hello", "level": "INFO", "service": "routevpn-api", "version": "v1",
		"request_id": "req-1", "correlation_id": "corr-1", "n": float64(3),
	} {
		if m[k] != want {
			t.Errorf("%s = %v, want %v", k, m[k], want)
		}
	}
}

func TestSensitiveKeysAreRedacted(t *testing.T) {
	var buf bytes.Buffer
	l := New(&buf, Options{})
	l.Info("login",
		slog.String("password", "p1"),
		slog.String("Refresh-Token", "p2"),
		slog.String("authorization", "Bearer p3"),
		slog.Group("node", slog.String("api_key", "p4"), slog.String("name", "nl-1")),
		slog.String("private_key", "p5"),
		slog.String("DATABASE_URL", "postgres://u:p6@h/db"),
		slog.String("email", "user@example.com"),
	)
	out := buf.String()
	for _, leaked := range []string{"p1", "p2", "p3", "p4", "p5", "p6"} {
		if strings.Contains(out, `"`+leaked) || strings.Contains(out, leaked+`"`) || strings.Contains(out, ":"+leaked+"@") {
			t.Errorf("value %q leaked: %s", leaked, out)
		}
	}
	m := decode(t, &buf)
	if m["password"] != RedactedValue {
		t.Errorf("password = %v", m["password"])
	}
	node, _ := m["node"].(map[string]any)
	if node["api_key"] != RedactedValue || node["name"] != "nl-1" {
		t.Errorf("group redaction wrong: %v", node)
	}
	if m["email"] != "user@example.com" {
		t.Errorf("non-sensitive key must not be redacted")
	}
}

func TestLevelFiltering(t *testing.T) {
	var buf bytes.Buffer
	l := New(&buf, Options{Level: slog.LevelWarn})
	l.Info("dropped")
	if buf.Len() != 0 {
		t.Fatalf("info should be filtered at warn level: %s", buf.String())
	}
	l.Warn("kept")
	if !strings.Contains(buf.String(), "kept") {
		t.Fatal("warn should be logged")
	}
}

func TestWithAttrsKeepsContextEnrichment(t *testing.T) {
	var buf bytes.Buffer
	l := New(&buf, Options{}).With("component", "x").WithGroup("g")
	l.InfoContext(reqctx.WithRequestID(context.Background(), "r-9"), "m", "k", "v")
	if !strings.Contains(buf.String(), `"r-9"`) {
		t.Fatalf("request_id missing after With/WithGroup: %s", buf.String())
	}
}

func TestIsSensitiveKey(t *testing.T) {
	for _, k := range []string{"password", "X-Api-Key", "access_token", "Cookie", "client_secret", "wg_private_key"} {
		if !IsSensitiveKey(k) {
			t.Errorf("%q should be sensitive", k)
		}
	}
	for _, k := range []string{"email", "user_id", "node", "public_key", "status"} {
		if IsSensitiveKey(k) {
			t.Errorf("%q should not be sensitive", k)
		}
	}
}
