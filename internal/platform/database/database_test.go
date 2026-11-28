package database_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/platform/config"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
	"github.com/rtlbd/routevpn-core/migrations"
)

func TestPoolConfigAppliesSettings(t *testing.T) {
	cfg := config.DatabaseConfig{
		URL:               config.Secret("postgres://u:pw@db.internal:6543/routevpn?sslmode=require"),
		MaxConns:          7,
		MinConns:          1,
		MaxConnLifetime:   time.Hour,
		MaxConnIdleTime:   time.Minute,
		HealthCheckPeriod: 10 * time.Second,
		ConnectTimeout:    3 * time.Second,
		StatementTimeout:  1500 * time.Millisecond,
	}
	pc, err := database.PoolConfig(cfg, "routevpn-api")
	if err != nil {
		t.Fatal(err)
	}
	if pc.MaxConns != 7 || pc.MinConns != 1 || pc.ConnConfig.Port != 6543 {
		t.Errorf("pool settings not applied: max=%d min=%d port=%d", pc.MaxConns, pc.MinConns, pc.ConnConfig.Port)
	}
	rp := pc.ConnConfig.RuntimeParams
	if rp["application_name"] != "routevpn-api" || rp["statement_timeout"] != "1500" || rp["timezone"] != "UTC" {
		t.Errorf("runtime params = %v", rp)
	}
}

func TestPoolConfigInvalidURLDoesNotLeakPassword(t *testing.T) {
	cfg := config.DatabaseConfig{URL: config.Secret("postgres://u:supersecret@db:notaport/x")}
	_, err := database.PoolConfig(cfg, "")
	if err == nil {
		t.Fatal("expected parse error")
	}
	if strings.Contains(err.Error(), "supersecret") {
		t.Fatalf("error leaked password: %v", err)
	}
}

// --- integration tests (require ROUTEVPN_TEST_DATABASE_URL) ---

func TestMigrationsUpDownUpAndSchemaChecker(t *testing.T) {
	dsn := dbtest.NewDatabase(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	m, err := database.NewMigratorFromURL(dsn, migrations.FS, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.Close() }()

	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	checker, err := database.NewSchemaChecker(pool, migrations.FS)
	if err != nil {
		t.Fatal(err)
	}
	if checker.Expected() < 2 {
		t.Fatalf("expected at least 2 embedded migrations, latest=%d", checker.Expected())
	}

	// Fresh database: schema is behind, readiness must fail.
	if err := checker.Check(ctx); err == nil {
		t.Fatal("schema check must fail before migrations run")
	}

	results, err := m.Up(ctx)
	if err != nil {
		t.Fatalf("up: %v", err)
	}
	if int64(len(results)) != checker.Expected() {
		t.Fatalf("applied %d migrations, want %d", len(results), checker.Expected())
	}
	if err := checker.Check(ctx); err != nil {
		t.Fatalf("schema check after up: %v", err)
	}
	cur, latest, err := m.Versions(ctx)
	if err != nil || cur != latest {
		t.Fatalf("versions cur=%d latest=%d err=%v", cur, latest, err)
	}

	// Idempotent: a second Up is a no-op.
	results, err = m.Up(ctx)
	if err != nil || len(results) != 0 {
		t.Fatalf("second up: results=%d err=%v", len(results), err)
	}

	// Every migration must be reversible.
	if _, err := m.DownTo(ctx, 0); err != nil {
		t.Fatalf("down to 0: %v", err)
	}
	var tables int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.tables
		WHERE table_schema = 'public' AND table_name <> 'goose_db_version'`).Scan(&tables); err != nil {
		t.Fatal(err)
	}
	if tables != 0 {
		t.Fatalf("down migrations left %d tables behind", tables)
	}

	// And re-applicable after rollback.
	if _, err := m.Up(ctx); err != nil {
		t.Fatalf("re-up: %v", err)
	}
	if err := checker.Check(ctx); err != nil {
		t.Fatalf("schema check after re-up: %v", err)
	}

	status, err := m.Status(ctx)
	if err != nil || int64(len(status)) != checker.Expected() {
		t.Fatalf("status: %d entries, err=%v", len(status), err)
	}
}

func TestConnectAndPing(t *testing.T) {
	dsn := dbtest.NewDatabase(t)
	cfg := config.Config{
		Database: config.DatabaseConfig{
			URL: config.Secret(dsn), MaxConns: 2, MaxConnLifetime: time.Hour,
			MaxConnIdleTime: time.Minute, HealthCheckPeriod: time.Minute,
			ConnectTimeout: 5 * time.Second, StatementTimeout: 5 * time.Second,
		},
		Startup: config.StartupConfig{DependencyTimeout: 10 * time.Second},
	}
	ctx := context.Background()
	pool, err := database.Connect(ctx, cfg, "routevpn-test", logger.Discard())
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := database.Ping(ctx, pool); err != nil {
		t.Fatal(err)
	}
	var appName, stmtTimeout string
	if err := pool.QueryRow(ctx, "SELECT current_setting('application_name'), current_setting('statement_timeout')").Scan(&appName, &stmtTimeout); err != nil {
		t.Fatal(err)
	}
	if appName != "routevpn-test" || stmtTimeout != "5s" {
		t.Fatalf("application_name=%q statement_timeout=%q", appName, stmtTimeout)
	}
}

func TestConnectFailsFastOnUnreachableServer(t *testing.T) {
	cfg := config.Config{
		Database: config.DatabaseConfig{
			URL: config.Secret("postgres://u:p@127.0.0.1:1/x?sslmode=disable&connect_timeout=1"), MaxConns: 1,
			MaxConnLifetime: time.Hour, MaxConnIdleTime: time.Minute, HealthCheckPeriod: time.Minute,
			ConnectTimeout: 500 * time.Millisecond,
		},
		Startup: config.StartupConfig{DependencyTimeout: time.Second},
	}
	_, err := database.Connect(context.Background(), cfg, "", logger.Discard())
	if err == nil {
		t.Fatal("expected connection failure")
	}
}

// TestIsUnavailable covers the errors a failover produces: the old primary
// is gone (connection refused) and the standby answers but is read-only
// (target_session_attrs=read-write rejects it), against errors on open
// connections and statement errors, which are not "unavailable".
func TestIsUnavailable(t *testing.T) {
	ctx := context.Background()
	_, refused := pgconn.Connect(ctx, "postgres://u@127.0.0.1:1/x?connect_timeout=2")
	if refused == nil || !database.IsUnavailable(fmt.Errorf("load principal: %w", refused)) {
		t.Fatalf("refused connection: %v", refused)
	}
	// A server that is not a standby, asked for one: the same ValidateConnect
	// rejection as a standby asked for read-write.
	u := dbtest.AdminURL(t)
	sep := "?"
	if strings.Contains(u, "?") {
		sep = "&"
	}
	_, wrongRole := pgconn.Connect(ctx, u+sep+"target_session_attrs=standby")
	if wrongRole == nil || !database.IsUnavailable(wrongRole) {
		t.Fatalf("wrong server role: %v", wrongRole)
	}
	if !database.IsUnavailable(&pgconn.PgError{Code: "57P03"}) {
		t.Error("cannot_connect_now")
	}
	for _, err := range []error{nil, errors.New("x"), io.ErrUnexpectedEOF, &pgconn.PgError{Code: "23505"}, &pgconn.PgError{Code: "25006"}} {
		if database.IsUnavailable(err) {
			t.Errorf("%v reported as unavailable", err)
		}
	}
}
