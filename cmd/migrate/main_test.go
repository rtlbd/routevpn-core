package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/platform/config"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
	"github.com/rtlbd/routevpn-core/migrations"
)

func TestProductionRollbackRequiresConfirm(t *testing.T) {
	for _, args := range [][]string{{"down"}, {"down-to", "0"}} {
		// The guard runs before the migrator is used, so a nil migrator is fine.
		err := execute(context.Background(), nil, args, false, config.EnvProduction, &bytes.Buffer{}, logger.Discard())
		if err == nil || !strings.Contains(err.Error(), "--confirm") {
			t.Errorf("%v: expected production guard error, got %v", args, err)
		}
	}
}

func TestUsageErrors(t *testing.T) {
	for _, args := range [][]string{{"sideways"}, {"up", "extra"}, {"down-to"}, {"down-to", "x"}, {"down-to", "-1"}} {
		err := execute(context.Background(), nil, args, false, config.EnvDevelopment, &bytes.Buffer{}, logger.Discard())
		if !errors.Is(err, errUsage) {
			t.Errorf("%v: want errUsage, got %v", args, err)
		}
	}
	var stderr bytes.Buffer
	if code := run(nil, &bytes.Buffer{}, &stderr); code != 2 || !strings.Contains(stderr.String(), "usage") {
		t.Errorf("no args: code=%d", code)
	}
}

func TestCommandsAgainstDatabase(t *testing.T) {
	dsn := dbtest.NewDatabase(t)
	m, err := database.NewMigratorFromURL(dsn, migrations.FS, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	log := logger.Discard()
	run := func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		if err := execute(ctx, m, args, false, config.EnvDevelopment, &out, log); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return out.String()
	}

	if out := run("version"); !strings.Contains(out, "current=0") || !strings.Contains(out, "pending=true") {
		t.Fatalf("version before up: %q", out)
	}
	run("up")
	if out := run("version"); !strings.Contains(out, "pending=false") {
		t.Fatalf("version after up: %q", out)
	}
	_, latest, err := m.Versions(ctx)
	if err != nil || latest < 2 {
		t.Fatalf("latest=%d err=%v", latest, err)
	}
	if out := run("status"); !strings.Contains(out, "00001_foundation.sql") || !strings.Contains(out, "00002_background_jobs.sql") {
		t.Fatalf("status: %q", out)
	}
	run("down")
	if out := run("version"); !strings.Contains(out, fmt.Sprintf("current=%d ", latest-1)) {
		t.Fatalf("after down: %q", out)
	}
	run("down-to", "0")
	if out := run("version"); !strings.Contains(out, "current=0") {
		t.Fatalf("after down-to 0: %q", out)
	}
	// Confirmed rollback is allowed in production.
	run("up")
	if err := execute(ctx, m, []string{"down"}, true, config.EnvProduction, &bytes.Buffer{}, log); err != nil {
		t.Fatalf("confirmed production rollback: %v", err)
	}
}

// `migrate up` with DATABASE_APP_USER provisions a least-privileged login
// role the services can connect as.
func TestUpProvisionsTheApplicationRole(t *testing.T) {
	dsn := dbtest.NewDatabase(t)
	const user, password = "routevpn_t_migrate", "migrate-test-password-0123"
	t.Cleanup(func() {
		ctx := context.Background()
		c, err := pgx.Connect(ctx, dbtest.AdminURL(t))
		if err == nil {
			_, _ = c.Exec(ctx, `DROP ROLE IF EXISTS `+user)
			_ = c.Close(ctx)
		}
	})
	t.Setenv("DATABASE_URL", dsn)
	t.Setenv("DATABASE_APP_USER", user)
	t.Setenv("DATABASE_APP_PASSWORD", password)
	t.Setenv("APP_ENV", "development")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"up"}, &stdout, &stderr); code != 0 {
		t.Fatalf("migrate up: %d %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "application role ready") {
		t.Fatalf("log: %s", stderr.String())
	}
	u, _ := url.Parse(dsn)
	u.User = url.UserPassword(user, password)
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, u.String())
	if err != nil {
		t.Fatalf("connect as the application role: %v", err)
	}
	defer func() { _ = conn.Close(ctx) }()
	if rc, err := database.CheckRole(ctx, conn); err != nil || rc.Privileged || rc.User != user {
		t.Fatalf("role: %+v %v", rc, err)
	}
	if _, err := conn.Exec(ctx, `SELECT count(*) FROM users`); err != nil {
		t.Fatalf("read as the application role: %v", err)
	}
	if _, err := conn.Exec(ctx, `CREATE TABLE intruder (id int)`); err == nil {
		t.Fatal("the application role can create tables")
	}
	// A second run (deploys run migrate every time) keeps it working.
	if code := run([]string{"up"}, &stdout, &stderr); code != 0 {
		t.Fatalf("second migrate up: %d %s", code, stderr.String())
	}
	// A table the application role cannot read (as when a migration runs as
	// another role) fails the run instead of failing the services later.
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(ctx, `CREATE TABLE stray (id int); REVOKE ALL ON stray FROM routevpn_app`); err != nil {
		t.Fatal(err)
	}
	stderr.Reset()
	if code := run([]string{"up"}, &stdout, &stderr); code == 0 || !strings.Contains(stderr.String(), "tables without grants for routevpn_app: stray") {
		t.Fatalf("missing grants: code %d %s", code, stderr.String())
	}
	if _, err := admin.Exec(ctx, `DROP TABLE stray`); err != nil {
		t.Fatal(err)
	}
	_ = admin.Close(ctx)
	// A password that is too short is a configuration error.
	t.Setenv("DATABASE_APP_PASSWORD", "short")
	if code := run([]string{"up"}, &stdout, &stderr); code != 2 {
		t.Fatalf("short password: code %d", code)
	}
}
