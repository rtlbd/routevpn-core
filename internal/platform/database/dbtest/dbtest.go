// Package dbtest provisions isolated, migrated PostgreSQL databases for
// integration tests. It is imported only from _test.go files.
//
// Integration tests run when ROUTEVPN_TEST_DATABASE_URL points at a
// PostgreSQL server where the user may CREATE DATABASE; otherwise they are
// skipped with an explicit message (never silently passed).
package dbtest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/migrations"
)

// EnvURL is the environment variable holding the admin connection URL.
const EnvURL = "ROUTEVPN_TEST_DATABASE_URL"

// AdminURL returns the configured admin URL or skips the test.
func AdminURL(t testing.TB) string {
	t.Helper()
	u := os.Getenv(EnvURL)
	if u == "" {
		t.Skipf("integration test skipped: %s is not set (run `make test-integration`)", EnvURL)
	}
	return u
}

// NewDatabase creates an empty database with a random name and returns its
// URL. The database is dropped when the test finishes.
func NewDatabase(t testing.TB) string {
	t.Helper()
	admin := AdminURL(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	conn, err := pgx.Connect(ctx, admin)
	if err != nil {
		t.Fatalf("dbtest: connect admin: %v", err)
	}
	defer func() { _ = conn.Close(context.Background()) }()

	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		t.Fatalf("dbtest: random: %v", err)
	}
	name := "routevpn_test_" + hex.EncodeToString(b)
	if _, err := conn.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()); err != nil {
		t.Fatalf("dbtest: create database: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		c, err := pgx.Connect(ctx, admin)
		if err != nil {
			t.Errorf("dbtest: cleanup connect: %v", err)
			return
		}
		defer func() { _ = c.Close(context.Background()) }()
		if _, err := c.Exec(ctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)"); err != nil {
			t.Errorf("dbtest: drop database %s: %v", name, err)
		}
	})

	u, err := url.Parse(admin)
	if err != nil {
		t.Fatalf("dbtest: parse admin URL: %v", err)
	}
	u.Path = "/" + name
	return u.String()
}

// AppUser and appPassword are the least-privileged login role tests connect
// as (a member of database.AppGroupRole). The role is cluster-wide and
// created on first use.
const (
	AppUser     = "routevpn_test_app"
	appPassword = "routevpn-test-app-password" //nolint:gosec // test-only role on the throwaway test cluster
)

var (
	appRoleMu    sync.Mutex
	appRoleReady = map[string]bool{}
)

// ensureAppRole creates the test login role once per admin URL. Several test
// processes (go test ./... runs packages in parallel) share one cluster, so
// they take turns (setupAppRole) and transient errors are retried.
func ensureAppRole(t testing.TB, admin string) {
	t.Helper()
	appRoleMu.Lock()
	defer appRoleMu.Unlock()
	if appRoleReady[admin] {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	var err error
	for attempt := 1; ; attempt++ {
		if err = setupAppRole(ctx, admin); err == nil {
			break
		}
		if attempt == 10 {
			t.Fatalf("dbtest: application role: %v", err)
		}
		time.Sleep(time.Duration(attempt) * 50 * time.Millisecond)
	}
	appRoleReady[admin] = true
}

// appRoleLock is the advisory lock key that serialises setupAppRole across
// processes ("routevpn" in ASCII).
const appRoleLock int64 = 0x726f75746576706e

// setupAppRole creates or updates the test login role while holding a
// session advisory lock on the admin database. The role is cluster-wide:
// concurrent ALTER ROLE on it fails with "tuple concurrently updated".
func setupAppRole(ctx context.Context, admin string) error {
	conn, err := pgx.Connect(ctx, admin)
	if err != nil {
		return fmt.Errorf("connect admin: %w", err)
	}
	// Closing the connection also releases the lock.
	defer func() { _ = conn.Close(context.Background()) }()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, appRoleLock); err != nil {
		return fmt.Errorf("lock: %w", err)
	}
	return database.EnsureAppLogin(ctx, conn, AppUser, appPassword)
}

// AppURL returns dsn with the credentials of the test application role.
func AppURL(t testing.TB, dsn string) string {
	t.Helper()
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("dbtest: parse URL: %v", err)
	}
	u.User = url.UserPassword(AppUser, appPassword)
	return u.String()
}

func migrate(t testing.TB, dsn string) {
	t.Helper()
	m, err := database.NewMigratorFromURL(dsn, migrations.FS, nil)
	if err != nil {
		t.Fatalf("dbtest: migrator: %v", err)
	}
	defer func() { _ = m.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if _, err := m.Up(ctx); err != nil {
		t.Fatalf("dbtest: migrate up: %v", err)
	}
}

func pool(t testing.TB, dsn string) *pgxpool.Pool {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("dbtest: pool: %v", err)
	}
	t.Cleanup(p.Close)
	return p
}

// NewMigratedPool creates a fresh database, applies all migrations as the
// owner and returns a pool and URL for the least-privileged application
// role, as the services connect in production (ADR-0022). Tests that must
// bypass the application's privileges (to tamper with append-only tables,
// for example) use NewMigratedOwnerPool.
func NewMigratedPool(t testing.TB) (*pgxpool.Pool, string) {
	t.Helper()
	dsn := NewDatabase(t)
	migrate(t, dsn)
	ensureAppRole(t, AdminURL(t))
	app := AppURL(t, dsn)
	return pool(t, app), app
}

// NewMigratedOwnerPool is NewMigratedPool connected as the owner (the admin
// URL's role).
func NewMigratedOwnerPool(t testing.TB) (*pgxpool.Pool, string) {
	t.Helper()
	dsn := NewDatabase(t)
	migrate(t, dsn)
	return pool(t, dsn), dsn
}

// OwnerPool returns a pool connected as the owner to the database of an
// application-role URL returned by NewMigratedPool, for test fixtures that
// need owner privileges.
func OwnerPool(t testing.TB, appURL string) *pgxpool.Pool {
	t.Helper()
	admin, err := url.Parse(AdminURL(t))
	if err != nil {
		t.Fatalf("dbtest: parse admin URL: %v", err)
	}
	u, err := url.Parse(appURL)
	if err != nil {
		t.Fatalf("dbtest: parse URL: %v", err)
	}
	u.User = admin.User
	return pool(t, u.String())
}
