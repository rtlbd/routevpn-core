package database

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
)

// Migrator applies the embedded SQL migrations. It holds a PostgreSQL
// session-level advisory lock while migrating so that concurrent migrators
// (for example two deploy jobs) serialise instead of racing.
type Migrator struct {
	provider *goose.Provider
	db       *sql.DB
	closeDB  bool
}

// NewMigrator builds a migrator over an existing *sql.DB.
func NewMigrator(db *sql.DB, migrations fs.FS, log *slog.Logger) (*Migrator, error) {
	locker, err := lock.NewPostgresSessionLocker()
	if err != nil {
		return nil, fmt.Errorf("create migration locker: %w", err)
	}
	opts := []goose.ProviderOption{
		goose.WithSessionLocker(locker),
		goose.WithDisableGlobalRegistry(true),
	}
	if log != nil {
		opts = append(opts, goose.WithSlog(log))
	}
	p, err := goose.NewProvider(goose.DialectPostgres, db, migrations, opts...)
	if err != nil {
		return nil, fmt.Errorf("create migration provider: %w", err)
	}
	return &Migrator{provider: p, db: db}, nil
}

// NewMigratorFromURL opens a dedicated database/sql handle for migrations.
// It deliberately does not apply the application statement_timeout, because
// DDL on large tables may legitimately run longer.
func NewMigratorFromURL(dsn string, migrations fs.FS, log *slog.Logger) (*Migrator, error) {
	pc, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("parse DATABASE_URL: %w", err)
	}
	pc.ConnConfig.RuntimeParams["application_name"] = "routevpn-migrate"
	db := stdlib.OpenDB(*pc.ConnConfig)
	m, err := NewMigrator(db, migrations, log)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	m.closeDB = true
	return m, nil
}

// Close releases resources owned by the migrator.
func (m *Migrator) Close() error {
	if m.closeDB {
		return m.db.Close()
	}
	return nil
}

// Up applies all pending migrations.
func (m *Migrator) Up(ctx context.Context) ([]*goose.MigrationResult, error) {
	return m.provider.Up(ctx)
}

// Down rolls back the most recently applied migration.
func (m *Migrator) Down(ctx context.Context) (*goose.MigrationResult, error) {
	return m.provider.Down(ctx)
}

// DownTo rolls back migrations until the given version is current.
func (m *Migrator) DownTo(ctx context.Context, version int64) ([]*goose.MigrationResult, error) {
	return m.provider.DownTo(ctx, version)
}

// Status reports every known migration and whether it is applied.
func (m *Migrator) Status(ctx context.Context) ([]*goose.MigrationStatus, error) {
	return m.provider.Status(ctx)
}

// Versions returns the current database version and the latest embedded one.
func (m *Migrator) Versions(ctx context.Context) (current, latest int64, err error) {
	current, err = m.provider.GetDBVersion(ctx)
	if err != nil {
		return 0, 0, fmt.Errorf("read schema version: %w", err)
	}
	return current, LatestVersion(m.provider), nil
}

// LatestVersion returns the highest migration version known to the provider.
func LatestVersion(p *goose.Provider) int64 {
	var latest int64
	for _, s := range p.ListSources() {
		latest = max(latest, s.Version)
	}
	return latest
}

// SchemaChecker verifies that the database schema is at least the version the
// binary was built against. A schema *ahead* of the binary is accepted so that
// old instances keep serving during a rolling deploy (migrations must follow
// the expand/contract policy in docs/database/migration-policy.md).
type SchemaChecker struct {
	provider *goose.Provider
	latest   int64
}

// NewSchemaChecker builds a checker that reads the version table through pool.
func NewSchemaChecker(pool *pgxpool.Pool, migrations fs.FS) (*SchemaChecker, error) {
	db := stdlib.OpenDBFromPool(pool)
	p, err := goose.NewProvider(goose.DialectPostgres, db, migrations, goose.WithDisableGlobalRegistry(true))
	if err != nil {
		return nil, fmt.Errorf("create schema checker: %w", err)
	}
	return &SchemaChecker{provider: p, latest: LatestVersion(p)}, nil
}

// Expected returns the schema version this binary requires.
func (c *SchemaChecker) Expected() int64 { return c.latest }

// Check returns an error if the schema is behind the expected version.
func (c *SchemaChecker) Check(ctx context.Context) error {
	v, err := c.provider.GetDBVersion(ctx)
	if err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	if v < c.latest {
		return fmt.Errorf("database schema version %d is behind required version %d; run migrations", v, c.latest)
	}
	return nil
}
