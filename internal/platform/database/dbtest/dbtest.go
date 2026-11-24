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
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/routetechnologies/routevpn-core/internal/platform/database"
	"github.com/routetechnologies/routevpn-core/migrations"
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

// NewMigratedPool creates a fresh database, applies all migrations and
// returns a pool connected to it.
func NewMigratedPool(t testing.TB) (*pgxpool.Pool, string) {
	t.Helper()
	dsn := NewDatabase(t)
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
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("dbtest: pool: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool, dsn
}
