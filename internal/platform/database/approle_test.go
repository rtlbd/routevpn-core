package database_test

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/platform/config"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
)

func TestEnsureAppLogin(t *testing.T) {
	pool, appURL := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, dbtest.AdminURL(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = admin.Close(ctx) }()

	// Refusals: invalid names, short passwords, the migrating role itself,
	// an existing privileged role, the group role.
	var self string
	if err := admin.QueryRow(ctx, `SELECT current_user`).Scan(&self); err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("p", database.MinAppPasswordLength)
	for _, tc := range []struct {
		user, password string
		unsafe         bool
	}{
		{"Bad-Name", long, false}, {"x; DROP TABLE users", long, false}, {strings.Repeat("a", 64), long, false},
		{database.AppGroupRole, long, false}, {"routevpn_t_short", "short", false},
		{"routevpn_t_ascii", strings.Repeat("ü", database.MinAppPasswordLength), false},
		{self, long, true},
	} {
		err := database.EnsureAppLogin(ctx, admin, tc.user, tc.password)
		if err == nil || (tc.unsafe && !errors.Is(err, database.ErrUnsafeAppRole)) {
			t.Errorf("EnsureAppLogin(%q): %v", tc.user, err)
		}
	}
	if _, err := admin.Exec(ctx, `DROP ROLE IF EXISTS routevpn_t_privileged`); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(ctx, `CREATE ROLE routevpn_t_privileged LOGIN CREATEDB`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.Exec(context.Background(), `DROP ROLE IF EXISTS routevpn_t_privileged`) })
	if err := database.EnsureAppLogin(ctx, admin, "routevpn_t_privileged", long); !errors.Is(err, database.ErrUnsafeAppRole) {
		t.Fatalf("privileged role accepted: %v", err)
	}
	// Roles that are privileged through membership, or that are clearly not
	// application roles, are not taken over either; CheckRole flags the
	// privileged ones when connected as them.
	for _, tc := range []struct{ role, setup string }{
		{"routevpn_t_files", `GRANT pg_read_server_files TO routevpn_t_files`},
		{"routevpn_t_program", `GRANT pg_execute_server_program TO routevpn_t_program`},
		{"routevpn_t_alldata", `GRANT pg_write_all_data TO routevpn_t_alldata`},
		{"routevpn_t_inherit", `GRANT routevpn_t_privileged TO routevpn_t_inherit`},
		{"routevpn_t_repl", `ALTER ROLE routevpn_t_repl REPLICATION`},
		{"routevpn_t_member", `GRANT pg_monitor TO routevpn_t_member`},
		{"routevpn_t_owner", `CREATE SCHEMA routevpn_t_owner_s AUTHORIZATION routevpn_t_owner`},
	} {
		if _, err := admin.Exec(ctx, `DROP SCHEMA IF EXISTS routevpn_t_owner_s`); err != nil {
			t.Fatal(err)
		}
		if _, err := admin.Exec(ctx, `DROP ROLE IF EXISTS `+tc.role); err != nil {
			t.Fatal(err)
		}
		if _, err := admin.Exec(ctx, `CREATE ROLE `+tc.role+` LOGIN PASSWORD 'routevpn-t-password-0123'`); err != nil {
			t.Fatal(err)
		}
		role := tc.role
		t.Cleanup(func() {
			_, _ = admin.Exec(context.Background(), `DROP SCHEMA IF EXISTS routevpn_t_owner_s`)
			_, _ = admin.Exec(context.Background(), `DROP ROLE IF EXISTS `+role)
		})
		if _, err := admin.Exec(ctx, tc.setup); err != nil {
			t.Fatalf("%s: %v", tc.setup, err)
		}
		if err := database.EnsureAppLogin(ctx, admin, tc.role, long); !errors.Is(err, database.ErrUnsafeAppRole) {
			t.Errorf("%s: taken over as the application role: %v", tc.role, err)
		}
		if tc.role == "routevpn_t_member" || tc.role == "routevpn_t_owner" {
			continue // not privileged as such, only not an application role
		}
		// The maintenance database: test databases admit only routevpn_app,
		// and so does the admin URL's database once a dev stack has migrated
		// it (00020 revokes CONNECT from PUBLIC). These roles are privileged
		// by global attributes, so any database shows it.
		u, _ := url.Parse(dbtest.AdminURL(t))
		u.Path = "/postgres"
		u.User = url.UserPassword(tc.role, "routevpn-t-password-0123")
		c, err := pgx.Connect(ctx, u.String())
		if err != nil {
			t.Fatalf("connect as %s: %v", tc.role, err)
		}
		rc, err := database.CheckRole(ctx, c)
		_ = c.Close(ctx)
		if err != nil || !rc.Privileged {
			t.Errorf("CheckRole(%s): %+v %v", tc.role, rc, err)
		}
	}

	// The test role (created by dbtest through EnsureAppLogin) is not
	// privileged; the admin connection is.
	rc, err := database.CheckRole(ctx, pool)
	if err != nil || rc.Privileged || rc.User != dbtest.AppUser {
		t.Fatalf("app role check: %+v %v", rc, err)
	}
	if rc, err := database.CheckRole(ctx, admin); err != nil || !rc.Privileged {
		t.Fatalf("admin role check: %+v %v", rc, err)
	}

	// Creating a new role and rotating its password: the old password stops
	// working, the new one works, and no plaintext is stored.
	const user = "routevpn_t_rotate"
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), `REVOKE `+database.AppGroupRole+` FROM `+user)
		_, _ = admin.Exec(context.Background(), `DROP ROLE IF EXISTS `+user)
	})
	connectAs := func(password string) error {
		u, _ := url.Parse(appURL)
		u.User = url.UserPassword(user, password)
		c, err := pgx.Connect(ctx, u.String())
		if err == nil {
			_ = c.Close(ctx)
		}
		return err
	}
	first, second := "first-password-0123456789", "second-password-0123456789"
	if err := database.EnsureAppLogin(ctx, admin, user, first); err != nil {
		t.Fatal(err)
	}
	if err := connectAs(first); err != nil {
		t.Fatalf("connect with the first password: %v", err)
	}
	if err := database.EnsureAppLogin(ctx, admin, user, second); err != nil {
		t.Fatal(err)
	}
	if err := connectAs(first); err == nil {
		t.Fatal("the old password still works")
	}
	if err := connectAs(second); err != nil {
		t.Fatalf("connect with the new password: %v", err)
	}
	var stored string
	if err := admin.QueryRow(ctx, `SELECT rolpassword FROM pg_authid WHERE rolname = $1`, user).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(stored, "SCRAM-SHA-256$4096:") || strings.Contains(stored, second) {
		t.Fatalf("stored password: %q", stored)
	}
	var member bool
	if err := admin.QueryRow(ctx, `SELECT pg_has_role($1, $2, 'MEMBER')`, user, database.AppGroupRole).Scan(&member); err != nil || !member {
		t.Fatalf("membership: %v %v", member, err)
	}
}

func TestConnectRefusesPrivilegedRoleInProduction(t *testing.T) {
	_, appURL := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	admin, _ := url.Parse(appURL)
	adminURL, _ := url.Parse(dbtest.AdminURL(t))
	admin.User = adminURL.User
	cfgFor := func(dsn string, env config.Environment, allow bool) config.Config {
		c := config.Config{Env: env}
		c.Database = config.DatabaseConfig{URL: config.Secret(dsn), MaxConns: 2, MaxConnLifetime: time.Hour, MaxConnIdleTime: time.Minute,
			HealthCheckPeriod: time.Minute, ConnectTimeout: 5 * time.Second, AllowPrivilegedRole: allow}
		c.Startup.DependencyTimeout = 5 * time.Second
		return c
	}
	for _, tc := range []struct {
		name  string
		dsn   string
		env   config.Environment
		allow bool
		ok    bool
	}{
		{"app role in production", appURL, config.EnvProduction, false, true},
		{"superuser in production", admin.String(), config.EnvProduction, false, false},
		{"superuser in production, allowed", admin.String(), config.EnvProduction, true, true},
		{"superuser in development (warns)", admin.String(), config.EnvDevelopment, false, true},
	} {
		pool, err := database.Connect(ctx, cfgFor(tc.dsn, tc.env, tc.allow), "test", logger.Discard())
		if pool != nil {
			pool.Close()
		}
		if tc.ok != (err == nil) || (!tc.ok && !errors.Is(err, database.ErrPrivilegedRole)) {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
}
