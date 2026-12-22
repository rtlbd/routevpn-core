// Command admin is the operator CLI. It works directly against the database
// and is meant for bootstrap and maintenance tasks that cannot go through
// the API.
//
// Usage:
//
//	admin create-superadmin --email ADDRESS   create a verified superadmin; the
//	                                          password is read from stdin
//	admin audit-verify                        verify the audit log hash chain
//	admin rotate-totp-key --new-key-file PATH [--dry-run] [--abandon-unsealed-cards]
//	                                          re-encrypt the data under
//	                                          AUTH_TOTP_ENCRYPTION_KEY with a new
//	                                          key (see rotate.go; stop the API)
//	admin pki <command>                       create the Core <-> Agent PKI
//	                                          (no database needed; see pki.go)
//	admin backup-runner <command>             used by the backup runner
//	                                          (scripts/backup-runner.sh; see
//	                                          backuprunner.go)
//	admin fleet-ula                           print a new random unique local
//	                                          IPv6 /64 for VPN_FLEET_IPV6_CIDR
//	                                          (no database needed; fleet.go)
//
// The password must be piped (never passed as an argument, which would leave
// it in shell history and the process list):
//
//	printf '%s' "$PASSWORD" | admin create-superadmin --email ops@example.com
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/auth"
	"github.com/rtlbd/routevpn-core/internal/platform/buildinfo"
	"github.com/rtlbd/routevpn-core/internal/platform/config"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
	"github.com/rtlbd/routevpn-core/internal/users"
	"github.com/rtlbd/routevpn-core/migrations"
)

const serviceName = "routevpn-admin"

const usage = `usage: admin <command>

commands:
  create-superadmin --email ADDRESS   create a verified superadmin account;
                                      the password is read from stdin
  audit-verify                        verify the audit log hash chain
  rotate-totp-key --new-key-file PATH [--dry-run] [--abandon-unsealed-cards]
                                      re-encrypt TOTP secrets and card numbers
                                      under AUTH_TOTP_ENCRYPTION_KEY with the key
                                      in PATH (stop the API first; see
                                      docs/operations/key-rotation.md)
  pki <command>                       create the Core <-> Agent PKI (run "admin pki"
                                      for its commands; needs no database)
  backup-runner secrets|restore-finished ...
                                      used by scripts/backup-runner.sh (ADR-0042)
  fleet-ula                           print a new random unique local IPv6 /64
                                      (RFC 4193) for VPN_FLEET_IPV6_CIDR; needs
                                      no database (ADR-0048)
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

var errUsage = errors.New("invalid usage")

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		_, _ = fmt.Fprint(stderr, usage)
		return 2
	}
	if args[0] == "pki" {
		// The root CA is created offline: no configuration or database.
		return runPKI(args[1:], stdout, stderr, time.Now())
	}
	if args[0] == "fleet-ula" {
		// Generated offline: no configuration or database.
		return runFleetULA(args[1:], defaultRandom(), stdout, stderr)
	}
	info := buildinfo.Get()
	cfg, err := config.Load(config.FromEnvironment(), config.ComponentAdmin)
	if err != nil {
		logger.New(stderr, logger.Options{Service: serviceName}).Error("configuration error", slog.String("error", err.Error()))
		return 2
	}
	log := logger.New(stderr, logger.Options{Level: cfg.Log.Level, Service: serviceName, Version: info.Version})

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	ctx = audit.WithLocation(ctx, cfg.Audit.RecordLocation)

	pool, err := database.Connect(ctx, cfg, serviceName, log)
	if err != nil {
		log.Error("database unavailable", slog.String("error", err.Error()))
		return 1
	}
	defer pool.Close()
	schema, err := database.NewSchemaChecker(pool, migrations.FS)
	if err != nil {
		log.Error("schema check failed", slog.String("error", err.Error()))
		return 1
	}
	if err := schema.Check(ctx); err != nil {
		log.Error("schema check failed", slog.String("error", err.Error()))
		return 1
	}
	hasher, err := auth.NewHasher(cfg.Argon2)
	if err != nil {
		log.Error("invalid password hashing configuration", slog.String("error", err.Error()))
		return 2
	}
	d := deps{pool: pool, hasher: hasher, totpKey: func() ([]byte, error) { return loadCurrentTOTPKey(config.FromEnvironment()) }}
	if err := execute(ctx, d, args, stdin, stdout); err != nil {
		if errors.Is(err, errUsage) {
			_, _ = fmt.Fprint(stderr, usage)
			return 2
		}
		log.Error("command failed", slog.String("command", args[0]), slog.String("error", err.Error()))
		return 1
	}
	return 0
}

// deps are what the database commands use.
type deps struct {
	pool   *pgxpool.Pool
	hasher *auth.Hasher
	// totpKey returns the configured AUTH_TOTP_ENCRYPTION_KEY; only
	// rotate-totp-key and backup-runner secrets call it.
	totpKey func() ([]byte, error)
}

func execute(ctx context.Context, d deps, args []string, stdin io.Reader, out io.Writer) error {
	pool := d.pool
	switch args[0] {
	case "create-superadmin":
		if len(args) != 3 || args[1] != "--email" {
			return errUsage
		}
		password, err := readPassword(stdin)
		if err != nil {
			return err
		}
		id, err := createSuperadmin(ctx, pool, d.hasher, args[2], password)
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(out, "created superadmin %s (%s); sign in and enable two-factor authentication before using the admin API\n", id, args[2])
		return nil
	case "audit-verify":
		if len(args) != 1 {
			return errUsage
		}
		res, err := audit.Verify(ctx, pool)
		if err != nil {
			return err
		}
		if !res.OK() {
			return fmt.Errorf("audit log chain broken at id %d after %d entries: %s", res.BrokenAt, res.Checked, res.Reason)
		}
		_, _ = fmt.Fprintf(out, "audit log intact: %d entries verified\n", res.Checked)
		return nil
	case "rotate-totp-key":
		o, err := parseRotateArgs(args[1:])
		if err != nil {
			return err
		}
		next, err := readKeyFile(o.newKeyFile)
		if err != nil {
			return err
		}
		defer clear(next)
		current, err := d.totpKey()
		if err != nil {
			return err
		}
		defer clear(current)
		return rotateTOTPKey(ctx, pool, current, next, o, out)
	case "backup-runner":
		return backupRunner(ctx, d, args[1:], out)
	default:
		return errUsage
	}
}

// readPassword reads one password from stdin. A terminal is refused because
// it would echo the password; pipe it instead.
func readPassword(stdin io.Reader) (string, error) {
	if f, ok := stdin.(*os.File); ok {
		if st, err := f.Stat(); err == nil && st.Mode()&os.ModeCharDevice != 0 {
			return "", errors.New("refusing to read the password from a terminal (it would be echoed); pipe it on stdin")
		}
	}
	r := bufio.NewReader(io.LimitReader(stdin, 4096))
	line, err := r.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("read password: %w", err)
	}
	pw := strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
	if pw == "" {
		return "", errors.New("no password on stdin")
	}
	return pw, nil
}

func createSuperadmin(ctx context.Context, pool *pgxpool.Pool, hasher *auth.Hasher, email, password string) (string, error) {
	norm, err := users.NormalizeEmail(email)
	if err != nil {
		return "", err
	}
	if err := auth.ValidatePassword(password, norm); err != nil {
		return "", err
	}
	hash, err := hasher.Hash(ctx, password)
	if err != nil {
		return "", err
	}
	var id string
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		u, err := users.Create(ctx, tx, norm, hash)
		if err != nil {
			return err
		}
		if err := users.MarkEmailVerified(ctx, tx, u.ID); err != nil {
			return err
		}
		if err := (admin.Repository{}).GrantRole(ctx, tx, u.ID, admin.RoleSuperadmin, nil); err != nil {
			return err
		}
		id = u.ID.String()
		return audit.Record(ctx, tx, audit.Event{ActorType: audit.ActorSystem, Action: "admin.superadmin_created"}.
			Target("user", id).With("via", "cli"))
	})
	return id, err
}
