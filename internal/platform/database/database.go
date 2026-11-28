// Package database owns the PostgreSQL connection pool, startup connection
// retry, readiness checks and the migration runner.
package database

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/platform/config"
	"github.com/rtlbd/routevpn-core/internal/platform/startup"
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
	if err := checkLeastPrivilege(ctx, pool, cfg, log); err != nil {
		pool.Close()
		return nil, err
	}
	return pool, nil
}

// ErrPrivilegedRole refuses to run a service as a privileged role in
// production.
var ErrPrivilegedRole = errors.New("database: the service is connected as a superuser or schema owner; " +
	"connect as the least-privileged application role (DATABASE_APP_USER, docs/operations/configuration.md) " +
	"or set DATABASE_ALLOW_PRIVILEGED_ROLE=true")

// checkLeastPrivilege refuses (in production) or warns about a privileged
// connection role (ADR-0022).
func checkLeastPrivilege(ctx context.Context, db DBTX, cfg config.Config, log *slog.Logger) error {
	rc, err := CheckRole(ctx, db)
	if err != nil {
		return fmt.Errorf("database: check the connection role: %w", err)
	}
	if !rc.Privileged {
		return nil
	}
	if cfg.Env.IsProduction() && !cfg.Database.AllowPrivilegedRole {
		return ErrPrivilegedRole
	}
	log.Warn("connected to postgresql as a privileged role; the application role is recommended",
		slog.String("role", rc.User))
	return nil
}

// IsUnavailable reports whether err means that no usable PostgreSQL server
// could be reached: the connection could not be established (refused,
// unknown host, or only a read-only standby answered during a failover), or
// the server refused new connections (57P03, starting up or shutting down).
// No statement ran, so the request may simply be retried. Errors on a
// connection that was already open are not included: a write's outcome is
// unknown then.
func IsUnavailable(err error) bool {
	var ce *pgconn.ConnectError
	if errors.As(err, &ce) {
		return true
	}
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "57P03"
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
