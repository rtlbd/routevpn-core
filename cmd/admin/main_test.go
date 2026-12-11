package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/auth"
	"github.com/rtlbd/routevpn-core/internal/platform/config"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/users"
)

func TestUsage(t *testing.T) {
	var stderr bytes.Buffer
	if code := run(nil, strings.NewReader(""), &bytes.Buffer{}, &stderr); code != 2 || !strings.Contains(stderr.String(), "usage") {
		t.Fatalf("no args: %d", code)
	}
	for _, args := range [][]string{{"nope"}, {"create-superadmin"}, {"create-superadmin", "--mail", "a@example.com"}, {"audit-verify", "x"},
		{"rotate-totp-key"}, {"rotate-totp-key", "--new-key-file"}, {"rotate-totp-key", "--new-key-file", ""},
		{"rotate-totp-key", "--new-key-file", "k", "extra"}, {"rotate-totp-key", "--dry-run"}, {"rotate-totp-key", "--new-key", "k"}} {
		if err := execute(context.Background(), deps{}, args, strings.NewReader(""), &bytes.Buffer{}); !errors.Is(err, errUsage) {
			t.Errorf("%v: %v", args, err)
		}
	}
}

func TestReadPassword(t *testing.T) {
	for in, want := range map[string]string{"secret phrase\n": "secret phrase", "secret phrase\r\n": "secret phrase", "secret phrase": "secret phrase", " padded \n": " padded "} {
		got, err := readPassword(strings.NewReader(in))
		if err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	if _, err := readPassword(strings.NewReader("\n")); err == nil {
		t.Error("empty password accepted")
	}
}

func TestCreateSuperadminAndAuditVerify(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	hasher, err := auth.NewHasher(config.Argon2Config{MemoryKiB: 19456, Iterations: 1, Parallelism: 1, Concurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	args := []string{"create-superadmin", "--email", "Ops@Example.com"}
	if err := execute(ctx, deps{pool: pool, hasher: hasher}, args, strings.NewReader("operator passphrase 1\n"), &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "passphrase") {
		t.Fatal("password echoed")
	}
	u, err := users.GetByEmail(ctx, pool, "ops@example.com")
	if err != nil || u.Status != users.StatusActive || !u.EmailVerified() {
		t.Fatalf("superadmin: %+v %v", u, err)
	}
	if ok, _, _ := hasher.Verify(ctx, u.PasswordHash, "operator passphrase 1"); !ok {
		t.Fatal("password not stored correctly")
	}
	roles, _ := admin.Repository{}.UserRoles(ctx, pool, u.ID)
	if len(roles) != 1 || roles[0] != admin.RoleSuperadmin {
		t.Fatalf("roles %v", roles)
	}
	if err := execute(ctx, deps{pool: pool, hasher: hasher}, args, strings.NewReader("operator passphrase 2\n"), &out); !errors.Is(err, users.ErrEmailTaken) {
		t.Fatalf("duplicate: %v", err)
	}
	var ve *users.ValidationError
	if err := execute(ctx, deps{pool: pool, hasher: hasher}, []string{"create-superadmin", "--email", "x@example.com"}, strings.NewReader("short\n"), &out); !errors.As(err, &ve) {
		t.Fatalf("weak password: %v", err)
	}
	out.Reset()
	if err := execute(ctx, deps{pool: pool, hasher: hasher}, []string{"audit-verify"}, nil, &out); err != nil || !strings.Contains(out.String(), "1 entries verified") {
		t.Fatalf("audit-verify: %q %v", out.String(), err)
	}
}
