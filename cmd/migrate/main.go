// Command migrate applies and inspects RouteVPN database migrations. It is a
// separate one-shot binary so that schema changes run once per deploy, before
// API and worker instances start, and with credentials that may be stronger
// than the application's (see docs/database/migration-policy.md).
//
// Usage:
//
//	migrate up                      apply all pending migrations
//	migrate status                  list migrations and their state
//	migrate version                 print current and latest schema versions
//	migrate down [--confirm]        roll back the most recent migration
//	migrate down-to N [--confirm]   roll back to version N
//
// With DATABASE_APP_USER and DATABASE_APP_PASSWORD set, `up` also creates or
// updates that login role as a member of routevpn_app, the least-privileged
// role the services connect as (ADR-0022).
//
// Rollbacks are refused when APP_ENV=production unless --confirm is given,
// because down migrations can destroy data.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/platform/buildinfo"
	"github.com/rtlbd/routevpn-core/internal/platform/config"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
	"github.com/rtlbd/routevpn-core/internal/platform/startup"
	"github.com/rtlbd/routevpn-core/migrations"
)

const usage = `usage: migrate <command>

commands:
  up                      apply all pending migrations
  status                  list migrations and their state
  version                 print current and latest schema versions
  down [--confirm]        roll back the most recent migration
  down-to N [--confirm]   roll back to version N
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		_, _ = fmt.Fprint(stderr, usage)
		return 2
	}
	confirm := slices.Contains(args, "--confirm")
	args = slices.DeleteFunc(slices.Clone(args), func(a string) bool { return a == "--confirm" })

	info := buildinfo.Get()
	cfg, err := config.Load(config.FromEnvironment(), config.ComponentMigrate)
	if err != nil {
		logger.New(stderr, logger.Options{Service: "routevpn-migrate"}).Error("configuration error", slog.String("error", err.Error()))
		return 2
	}
	log := logger.New(stderr, logger.Options{Level: cfg.Log.Level, Service: "routevpn-migrate", Version: info.Version})

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	m, err := database.NewMigratorFromURL(cfg.Database.URL.Reveal(), migrations.FS, log)
	if err != nil {
		log.Error("cannot initialise migrator", slog.String("error", err.Error()))
		return 1
	}
	defer func() { _ = m.Close() }()

	// The database may still be starting (e.g. first compose up).
	if err := startup.WaitFor(ctx, cfg.Startup.DependencyTimeout, log, "postgresql", func(ctx context.Context) error {
		_, _, err := m.Versions(ctx)
		return err
	}); err != nil {
		log.Error("database unavailable", slog.String("error", err.Error()))
		return 1
	}

	if err := execute(ctx, m, args, confirm, cfg.Env, stdout, log); err == nil && args[0] == "up" && cfg.Database.AppUser != "" {
		if err := provisionAppRole(ctx, cfg, log); err != nil {
			log.Error("cannot provision the application role", slog.String("role", cfg.Database.AppUser), slog.String("error", err.Error()))
			return 1
		}
	} else if err != nil {
		log.Error("migration command failed", slog.String("command", args[0]), slog.String("error", err.Error()))
		if errors.Is(err, errUsage) {
			_, _ = fmt.Fprint(stderr, usage)
			return 2
		}
		return 1
	}
	return 0
}

var errUsage = errors.New("invalid usage")

// provisionAppRole creates or updates the least-privileged login role the
// services connect as (ADR-0022). It needs CREATEROLE.
func provisionAppRole(ctx context.Context, cfg config.Config, log *slog.Logger) error {
	conn, err := pgx.Connect(ctx, cfg.Database.URL.Reveal())
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(context.Background()) }()
	if err := database.EnsureAppLogin(ctx, conn, cfg.Database.AppUser, cfg.Database.AppPassword.Reveal()); err != nil {
		return err
	}
	missing, err := database.TablesWithoutAppAccess(ctx, conn)
	if err != nil {
		return err
	}
	if len(missing) > 0 {
		return fmt.Errorf("tables without grants for %s: %s (run migrations as the role that owns the schema, or grant them as in migration 00020)",
			database.AppGroupRole, strings.Join(missing, ", "))
	}
	log.Info("application role ready", slog.String("role", cfg.Database.AppUser), slog.String("group", database.AppGroupRole))
	return nil
}

func execute(ctx context.Context, m *database.Migrator, args []string, confirm bool, env config.Environment, out io.Writer, log *slog.Logger) error {
	guardDown := func() error {
		if env.IsProduction() && !confirm {
			return errors.New("refusing to roll back in production without --confirm (down migrations may destroy data; take a backup first)")
		}
		return nil
	}
	switch args[0] {
	case "up":
		if len(args) != 1 {
			return errUsage
		}
		start := time.Now()
		results, err := m.Up(ctx)
		for _, r := range results {
			log.Info("applied migration", slog.String("source", r.Source.Path), slog.Duration("duration", r.Duration))
		}
		if err != nil {
			return err
		}
		cur, latest, err := m.Versions(ctx)
		if err != nil {
			return err
		}
		log.Info("migrations complete", slog.Int("applied", len(results)), slog.Int64("version", cur),
			slog.Int64("latest", latest), slog.Duration("duration", time.Since(start)))
		return nil
	case "status":
		if len(args) != 1 {
			return errUsage
		}
		st, err := m.Status(ctx)
		if err != nil {
			return err
		}
		for _, s := range st {
			applied := "-"
			if !s.AppliedAt.IsZero() {
				applied = s.AppliedAt.UTC().Format(time.RFC3339)
			}
			_, _ = fmt.Fprintf(out, "%-8d %-10s %-25s %s\n", s.Source.Version, s.State, applied, s.Source.Path)
		}
		return nil
	case "version":
		if len(args) != 1 {
			return errUsage
		}
		cur, latest, err := m.Versions(ctx)
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(out, "current=%d latest=%d pending=%t\n", cur, latest, cur < latest)
		return nil
	case "down":
		if len(args) != 1 {
			return errUsage
		}
		if err := guardDown(); err != nil {
			return err
		}
		r, err := m.Down(ctx)
		if err != nil {
			return err
		}
		log.Warn("rolled back migration", slog.String("source", r.Source.Path))
		return nil
	case "down-to":
		if len(args) != 2 {
			return errUsage
		}
		v, err := strconv.ParseInt(args[1], 10, 64)
		if err != nil || v < 0 {
			return errUsage
		}
		if err := guardDown(); err != nil {
			return err
		}
		results, err := m.DownTo(ctx, v)
		for _, r := range results {
			log.Warn("rolled back migration", slog.String("source", r.Source.Path))
		}
		return err
	default:
		return errUsage
	}
}
