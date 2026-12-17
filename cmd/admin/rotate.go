package main

// admin rotate-totp-key: re-encrypt everything stored under
// AUTH_TOTP_ENCRYPTION_KEY with a new key. Runbook:
// docs/operations/key-rotation.md.
//
// Data under the key (the complete list; keep it in sync with the runbook):
//
//   - user_totp.secret_ciphertext: AES-256-GCM, additional data
//     "routevpn.totp.v1:<user id>" (internal/auth.SecretBox).
//   - cards.code_hash: HMAC-SHA-256 under HKDF(key, "routevpn voucher card
//     numbers v1") (internal/cards.DeriveKey).
//   - cards.code_sealed: AES-256-GCM under HKDF(card key, "routevpn card
//     numbers sealed v1"), additional data the card ID.
//   - device_keys.private_key_sealed: AES-256-GCM under HKDF(key, "routevpn
//     device private keys v1"), additional data the key row's ID
//     (internal/devices.KeySealer, ADR-0034).
//   - vpn_managed_engines.private_key_sealed: AES-256-GCM under HKDF(key,
//     "routevpn engine private keys v1"), additional data the row's ID
//     (internal/engines, ADR-0035). The engine key export key pair is also
//     derived from the key; it is used per command and stores nothing.
//   - vpn_probe_peers.private_key_sealed: AES-256-GCM under HKDF(key,
//     "routevpn probe peer private keys v1"), additional data the row's ID
//     (internal/devices.NewProbeKeySealer, ADR-0039).
//   - backup_destinations.secret_sealed and backup_operations.secret_sealed:
//     AES-256-GCM under HKDF(key, "routevpn backup secrets v1"), additional
//     data the table and the row's ID (internal/backups.SecretBox, ADR-0042).
//
// Everything is verified, then rewritten, in one transaction that holds
// EXCLUSIVE locks on user_totp, cards, device_keys, vpn_managed_engines,
// vpn_probe_peers, backup_destinations and backup_operations:
// either every row is under the new key or none is. The API and the worker
// both hold the key, so both must be stopped.

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/auth"
	"github.com/rtlbd/routevpn-core/internal/backups"
	"github.com/rtlbd/routevpn-core/internal/cards"
	"github.com/rtlbd/routevpn-core/internal/devices"
	"github.com/rtlbd/routevpn-core/internal/engines"
	"github.com/rtlbd/routevpn-core/internal/platform/config"
)

const (
	totpKeyEnv = "AUTH_TOTP_ENCRYPTION_KEY"
	// apiServiceName is the application_name of the API's database
	// sessions (internal/app/api.ServiceName; a test keeps them equal).
	apiServiceName = "routevpn-api"
	// workerServiceName is the worker's (internal/app/worker.ServiceName);
	// the worker holds the key too (ADR-0035).
	workerServiceName = "routevpn-worker"
	// rotationLockTimeout bounds the wait for the table locks: a running
	// API holding them means it was not stopped.
	rotationLockTimeout = 10 * time.Second
	// maxKeyFileBytes bounds what is read from a key file.
	maxKeyFileBytes = 1024
)

type rotateOptions struct {
	newKeyFile string
	dryRun     bool
	// abandonUnsealedCards accepts that cards without a sealed number in
	// batches that are not removed stop being recognised.
	abandonUnsealedCards bool
}

func parseRotateArgs(args []string) (rotateOptions, error) {
	var o rotateOptions
	fs := flag.NewFlagSet("rotate-totp-key", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&o.newKeyFile, "new-key-file", "", "")
	fs.BoolVar(&o.dryRun, "dry-run", false, "")
	fs.BoolVar(&o.abandonUnsealedCards, "abandon-unsealed-cards", false, "")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || strings.TrimSpace(o.newKeyFile) == "" {
		return rotateOptions{}, errUsage
	}
	return o, nil
}

// decodeTOTPKey parses a key in the AUTH_TOTP_ENCRYPTION_KEY format. Errors
// never contain the input.
func decodeTOTPKey(raw []byte) ([]byte, error) {
	key, err := base64.StdEncoding.DecodeString(string(bytes.TrimSpace(raw)))
	if err != nil || len(key) != 32 {
		return nil, errors.New("must be 32 random bytes, base64-encoded (openssl rand -base64 32)")
	}
	return key, nil
}

// readKeyFile reads the new key. Only the path is ever reported.
func readKeyFile(path string) ([]byte, error) {
	f, err := os.Open(path) //nolint:gosec // G304: the operator names the key file
	if err != nil {
		return nil, fmt.Errorf("new key file: %w", err)
	}
	defer func() { _ = f.Close() }() // read-only: a close error loses nothing
	st, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("new key file: %w", err)
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("new key file %s: not a regular file", path)
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxKeyFileBytes+1))
	if err != nil {
		return nil, fmt.Errorf("new key file: %w", err)
	}
	defer clear(raw)
	if len(raw) > maxKeyFileBytes {
		return nil, fmt.Errorf("new key file %s: too large", path)
	}
	key, err := decodeTOTPKey(raw)
	if err != nil {
		return nil, fmt.Errorf("new key file %s: %w", path, err)
	}
	return key, nil
}

// loadCurrentTOTPKey reads the configured key the way the API does
// (internal/platform/config: AUTH_TOTP_ENCRYPTION_KEY or
// AUTH_TOTP_ENCRYPTION_KEY_FILE, exactly one). The admin configuration
// component does not load it, and only this command needs it.
func loadCurrentTOTPKey(src config.Source) ([]byte, error) {
	lookup := func(k string) (string, bool) {
		v, ok := src.Lookup(k)
		v = strings.TrimSpace(v)
		return v, ok && v != ""
	}
	val, hasVal := lookup(totpKeyEnv)
	path, hasFile := lookup(totpKeyEnv + "_FILE")
	var raw []byte
	switch {
	case hasVal && hasFile:
		return nil, fmt.Errorf("%s and %s_FILE are both set; set exactly one", totpKeyEnv, totpKeyEnv)
	case hasFile:
		b, err := src.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("%s_FILE: cannot read secret file: %w", totpKeyEnv, err)
		}
		raw = b
	case hasVal:
		raw = []byte(val)
	default:
		return nil, fmt.Errorf("%s (or %s_FILE) is required: it is the key the stored data is encrypted with now", totpKeyEnv, totpKeyEnv)
	}
	key, err := decodeTOTPKey(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", totpKeyEnv, err)
	}
	return key, nil
}

// rotationResult is what one run found (and did).
type rotationResult struct {
	totp    auth.TOTPRotation
	cards   cards.KeyRotation
	devices devices.KeyRotation
	engines devices.KeyRotation
	probes  devices.KeyRotation
	backups backups.KeyRotation
}

func (r rotationResult) pending() int {
	return r.totp.Current + r.cards.Current + r.devices.Current + r.engines.Current + r.probes.Current + r.backups.Current
}

func (r rotationResult) unreadable() int {
	return r.totp.Unreadable + r.cards.Unreadable + r.devices.Unreadable + r.engines.Unreadable + r.probes.Unreadable +
		r.backups.Unreadable
}

// auditEvent is recorded with an applied rotation. Metadata keys avoid
// words the audit log redacts ("totp", "secret", ...).
func (r rotationResult) auditEvent() audit.Event {
	return audit.Event{ActorType: audit.ActorSystem, Action: "auth.totp_key_rotated"}.
		With("via", "cli").
		With("authenticators_resealed", r.totp.Current).
		With("authenticators_already_rotated", r.totp.New).
		With("cards_rekeyed", r.cards.Current).
		With("cards_already_rotated", r.cards.New).
		With("cards_unsealed", r.cards.Unsealed).
		With("cards_unsealed_abandoned", r.cards.UnsealedLive).
		With("device_keys_resealed", r.devices.Current).
		With("device_keys_already_rotated", r.devices.New).
		With("engine_keys_resealed", r.engines.Current).
		With("engine_keys_already_rotated", r.engines.New).
		With("probe_keys_resealed", r.probes.Current).
		With("probe_keys_already_rotated", r.probes.New).
		With("backup_values_resealed", r.backups.Current).
		With("backup_values_already_rotated", r.backups.New)
}

func (r rotationResult) print(out io.Writer, header string) {
	t, c := r.totp, r.cards
	_, _ = fmt.Fprintf(out, "%s\n", header)
	_, _ = fmt.Fprintf(out, "  user_totp.secret_ciphertext       %d rows: %d under the configured key, %d already under the new key, %d unreadable\n",
		t.Rows, t.Current, t.New, t.Unreadable)
	_, _ = fmt.Fprintf(out, "  cards.code_hash, cards.code_sealed %d cards: %d under the configured key, %d already under the new key, %d unreadable, "+
		"%d without a sealed number (%d of them in batches that are not removed)\n",
		c.Cards, c.Current, c.New, c.Unreadable, c.Unsealed, c.UnsealedLive)
	d := r.devices
	_, _ = fmt.Fprintf(out, "  device_keys.private_key_sealed     %d rows: %d under the configured key, %d already under the new key, %d unreadable\n",
		d.Keys, d.Current, d.New, d.Unreadable)
	e := r.engines
	_, _ = fmt.Fprintf(out, "  vpn_managed_engines.private_key_sealed %d rows: %d under the configured key, %d already under the new key, %d unreadable\n",
		e.Keys, e.Current, e.New, e.Unreadable)
	pr := r.probes
	_, _ = fmt.Fprintf(out, "  vpn_probe_peers.private_key_sealed %d rows: %d under the configured key, %d already under the new key, %d unreadable\n",
		pr.Keys, pr.Current, pr.New, pr.Unreadable)
	b := r.backups
	_, _ = fmt.Fprintf(out, "  backup_destinations, backup_operations secret_sealed %d values: %d under the configured key, %d already under the new key, %d unreadable\n",
		b.Values, b.Current, b.New, b.Unreadable)
}

const nextSteps = `next steps:
  1. Replace the AUTH_TOTP_ENCRYPTION_KEY secret with the new key file
     (compose: secrets/totp_encryption_key) on every API and worker host.
  2. Start the API and the worker (every instance) and check that staff
     can sign in with their authenticator.
  3. Keep the old key, offline, for as long as backups taken before this
     rotation are kept: restoring one needs the old key.
  4. Destroy the new key file you passed to this command once it is installed.
`

// rotateTOTPKey runs the command. current is the configured key, next the
// new one.
func rotateTOTPKey(ctx context.Context, pool *pgxpool.Pool, current, next []byte, o rotateOptions, out io.Writer) error {
	from, err := auth.NewSecretBox(current)
	if err != nil {
		return err
	}
	to, err := auth.NewSecretBox(next)
	if err != nil {
		return err
	}
	rekey, err := cards.NewRekeyer(current, next)
	if err != nil {
		return err
	}
	keysFrom, err := devices.NewKeySealer(current)
	if err != nil {
		return err
	}
	keysTo, err := devices.NewKeySealer(next)
	if err != nil {
		return err
	}
	enginesFrom, err := engines.SealerFor(current)
	if err != nil {
		return err
	}
	enginesTo, err := engines.SealerFor(next)
	if err != nil {
		return err
	}
	probesFrom, err := devices.NewProbeKeySealer(current)
	if err != nil {
		return err
	}
	probesTo, err := devices.NewProbeKeySealer(next)
	if err != nil {
		return err
	}
	backupsFrom, err := backups.NewSecretBox(current)
	if err != nil {
		return err
	}
	backupsTo, err := backups.NewSecretBox(next)
	if err != nil {
		return err
	}
	same := subtle.ConstantTimeCompare(current, next) == 1

	if o.dryRun || same {
		// Read-only, from one snapshot, without locks: the services may run.
		var r rotationResult
		err := pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
			var err error
			if r.totp, err = auth.PlanTOTPRotation(ctx, tx, from, to); err != nil {
				return err
			}
			if r.cards, err = cards.PlanKeyRotation(ctx, tx, rekey); err != nil {
				return err
			}
			if r.devices, err = devices.PlanKeyRotation(ctx, tx, keysFrom, keysTo); err != nil {
				return err
			}
			if r.engines, err = devices.PlanTableKeyRotation(ctx, tx, devices.EngineKeys, enginesFrom, enginesTo); err != nil {
				return err
			}
			if r.probes, err = devices.PlanTableKeyRotation(ctx, tx, devices.ProbeKeys, probesFrom, probesTo); err != nil {
				return err
			}
			r.backups, err = backups.PlanKeyRotation(ctx, tx, backupsFrom, backupsTo)
			return err
		})
		if err != nil {
			return err
		}
		if same {
			// Every row opens under the "configured" key, which is the new one.
			r.print(out, "the new key is the configured key: nothing to rotate; verification of the stored data:")
			if n := r.unreadable(); n > 0 {
				return fmt.Errorf("%d stored values do not open under the configured key", n)
			}
			_, _ = fmt.Fprintln(out, "all stored values open under the configured key")
			return nil
		}
		r.print(out, "dry run (nothing written):")
		return refusal(r, o)
	}

	for _, svc := range []string{apiServiceName, workerServiceName} {
		if n, err := serviceSessions(ctx, pool, svc); err != nil {
			return err
		} else if n > 0 {
			return fmt.Errorf("%d database sessions of %s are open: stop every API and worker instance first; nothing was written", n, svc)
		}
	}

	var r rotationResult
	rewritten := false
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, fmt.Sprintf("SET LOCAL lock_timeout = %d", rotationLockTimeout.Milliseconds())); err != nil {
			return fmt.Errorf("set lock timeout: %w", err)
		}
		// Lock order: user_totp, cards, device_keys, vpn_managed_engines,
		// vpn_probe_peers, backup_destinations, backup_operations.
		if err := auth.LockTOTPForRotation(ctx, tx); err != nil {
			return lockError(err)
		}
		if err := cards.LockForKeyRotation(ctx, tx); err != nil {
			return lockError(err)
		}
		if err := devices.LockForKeyRotation(ctx, tx); err != nil {
			return lockError(err)
		}
		if err := devices.LockTableForKeyRotation(ctx, tx, devices.EngineKeys); err != nil {
			return lockError(err)
		}
		if err := devices.LockTableForKeyRotation(ctx, tx, devices.ProbeKeys); err != nil {
			return lockError(err)
		}
		if err := backups.LockForKeyRotation(ctx, tx); err != nil {
			return lockError(err)
		}
		// Verify everything before writing anything.
		var err error
		if r.totp, err = auth.PlanTOTPRotation(ctx, tx, from, to); err != nil {
			return err
		}
		if r.cards, err = cards.PlanKeyRotation(ctx, tx, rekey); err != nil {
			return err
		}
		if r.devices, err = devices.PlanKeyRotation(ctx, tx, keysFrom, keysTo); err != nil {
			return err
		}
		if r.engines, err = devices.PlanTableKeyRotation(ctx, tx, devices.EngineKeys, enginesFrom, enginesTo); err != nil {
			return err
		}
		if r.probes, err = devices.PlanTableKeyRotation(ctx, tx, devices.ProbeKeys, probesFrom, probesTo); err != nil {
			return err
		}
		if r.backups, err = backups.PlanKeyRotation(ctx, tx, backupsFrom, backupsTo); err != nil {
			return err
		}
		if err := refusal(r, o); err != nil {
			return err
		}
		if r.pending() == 0 {
			return nil // already rotated: nothing to write, nothing to audit
		}
		if r.totp, err = auth.RotateTOTPKey(ctx, tx, from, to); err != nil {
			return err
		}
		if r.cards, err = cards.RotateKey(ctx, tx, rekey); err != nil {
			return err
		}
		if r.devices, err = devices.RotateKeys(ctx, tx, keysFrom, keysTo); err != nil {
			return err
		}
		if r.engines, err = devices.RotateTableKeys(ctx, tx, devices.EngineKeys, enginesFrom, enginesTo); err != nil {
			return err
		}
		if r.probes, err = devices.RotateTableKeys(ctx, tx, devices.ProbeKeys, probesFrom, probesTo); err != nil {
			return err
		}
		if r.backups, err = backups.RotateKey(ctx, tx, backupsFrom, backupsTo); err != nil {
			return err
		}
		rewritten = true
		return audit.Record(ctx, tx, r.auditEvent())
	})
	if err != nil {
		r.print(out, "rotation aborted; nothing was written. Found:")
		return err
	}
	if !rewritten {
		r.print(out, "already rotated: every stored value opens under the new key; nothing was written.")
		_, _ = fmt.Fprint(out, nextSteps)
		return nil
	}
	r.print(out, "rotated and committed (audited as auth.totp_key_rotated); the values under the configured key were re-encrypted:")
	_, _ = fmt.Fprint(out, nextSteps)
	return nil
}

// refusal reports why the rotation must not be written, or nil.
func refusal(r rotationResult, o rotateOptions) error {
	if n := r.unreadable(); n > 0 {
		return fmt.Errorf("refusing to rotate: %d user_totp rows, %d cards, %d device keys, %d engine keys, %d probe peer keys and %d backup secrets open "+
			"under neither the configured nor the new key (is AUTH_TOTP_ENCRYPTION_KEY the key the data was written with?)",
			r.totp.Unreadable, r.cards.Unreadable, r.devices.Unreadable, r.engines.Unreadable, r.probes.Unreadable, r.backups.Unreadable)
	}
	if r.cards.UnsealedLive > 0 && !o.abandonUnsealedCards {
		return fmt.Errorf("refusing to rotate: %d cards in batches that are not removed have no sealed number (made before "+
			"migration 00031) and would no longer be recognised; remove or replace their batches, or pass --abandon-unsealed-cards",
			r.cards.UnsealedLive)
	}
	return nil
}

// serviceSessions counts a service's open database sessions.
func serviceSessions(ctx context.Context, pool *pgxpool.Pool, service string) (int, error) {
	var n int
	err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity
		WHERE datname = current_database() AND application_name = $1 AND pid <> pg_backend_pid()`, service).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("check for running %s instances: %w", service, err)
	}
	return n, nil
}

func lockError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "55P03" { // lock_not_available
		return fmt.Errorf("could not lock user_totp, cards, device_keys, vpn_managed_engines, vpn_probe_peers, backup_destinations and backup_operations within %s: stop every API and worker instance and retry: %w",
			rotationLockTimeout, err)
	}
	return err
}
