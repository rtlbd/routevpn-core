// Package database owns the PostgreSQL connection pool, startup connection
// retry, readiness checks and the migration runner.
package database

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/routetechnologies/routevpn-core/internal/platform/config"
	"github.com/routetechnologies/routevpn-core/internal/platform/startup"
)

// DBTX is the subset of pgx shared by *pgxpool.Pool, *pgxpool.Conn and
// pgx.Tx. Repositories accept DBTX so that callers decide whether an
// operation runs inside a transaction.
type DBTX interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

var (
	_ DBTX = (*pgxpool.Pool)(nil)
	_ DBTX = (pgx.Tx)(nil)
)

// PoolConfig converts application configuration into a pgxpool config.
// applicationName is reported to PostgreSQL (visible in pg_stat_activity).
func PoolConfig(cfg config.DatabaseConfig, applicationName string) (*pgxpool.Config, error) {
	pc, err := pgxpool.ParseConfig(cfg.URL.Reveal())
	if err != nil {
		// pgx redacts the password in parse errors, but we still avoid
		// wrapping the raw value ourselves.
		return nil, fmt.Errorf("parse DATABASE_URL: %w", err)
	}
	pc.MaxConns = cfg.MaxConns
	pc.MinConns = cfg.MinConns
	pc.MaxConnLifetime = cfg.MaxConnLifetime
	pc.MaxConnLifetimeJitter = cfg.MaxConnLifetime / 10
	pc.MaxConnIdleTime = cfg.MaxConnIdleTime
	pc.HealthCheckPeriod = cfg.HealthCheckPeriod
	pc.ConnConfig.ConnectTimeout = cfg.ConnectTimeout
	if pc.ConnConfig.RuntimeParams == nil {
		pc.ConnConfig.RuntimeParams = map[string]string{}
	}
	if applicationName != "" {
		pc.ConnConfig.RuntimeParams["application_name"] = applicationName
	}
	if cfg.StatementTimeout > 0 {
		pc.ConnConfig.RuntimeParams["statement_timeout"] = strconv.FormatInt(cfg.StatementTimeout.Milliseconds(), 10)
	}
	// All timestamps are handled in UTC.
	pc.ConnConfig.RuntimeParams["timezone"] = "UTC"
	return pc, nil
}

// Connect creates a pool and waits until PostgreSQL answers a ping, retrying
// with capped exponential backoff until cfg.Startup.DependencyTimeout elapses
// or ctx is cancelled.
func Connect(ctx context.Context, cfg config.Config, applicationName string, log *slog.Logger) (*pgxpool.Pool, error) {
	pc, err := PoolConfig(cfg.Database, applicationName)
	if err != nil {
		return nil, err
	}
	pool, err := pgxpool.NewWithConfig(ctx, pc)
	if err != nil {
		return nil, fmt.Errorf("create database pool: %w", err)
	}
	err = startup.WaitFor(ctx, cfg.Startup.DependencyTimeout, log, "postgresql", func(ctx context.Context) error {
		return Ping(ctx, pool)
	})
	if err != nil {
		pool.Close()
		return nil, err
	}
	log.Info("connected to postgresql",
		slog.String("host", pc.ConnConfig.Host),
		slog.String("database", pc.ConnConfig.Database),
		slog.Int("max_conns", int(pc.MaxConns)))
	return pool, nil
}

// Ping checks connectivity by executing a trivial query (stronger than a
// protocol-level ping: it proves a connection can run statements).
func Ping(ctx context.Context, db DBTX) error {
	var one int
	if err := db.QueryRow(ctx, "SELECT 1").Scan(&one); err != nil {
		return fmt.Errorf("postgresql ping: %w", err)
	}
	return nil
}
