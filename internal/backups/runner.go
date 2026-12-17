package backups

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/audit"
)

// The backup runner's side (ADR-0042). The runner is a shell script on the
// database host; it cannot open what the API sealed. It runs `admin
// backup-runner ...` (cmd/admin), which holds AUTH_TOTP_ENCRYPTION_KEY,
// with a directory of the runner's tmpfs mounted: the decrypted values are
// written there as files, never to standard output or a log, and the
// runner removes them when the operation ends.

// rcloneProvider maps a provider to rclone's S3 provider option. Garage
// (our own RouteS3) and other S3 servers use "Other", whose addressing is
// path-style, as Garage needs.
func rcloneProvider(p string) string {
	if p == ProviderR2 {
		return "Cloudflare"
	}
	return "Other"
}

// writeSecretFile writes data to dir/name, readable by its owner only, and
// refuses to follow or replace anything that is there. name cannot leave
// dir (os.Root).
func writeSecretFile(dir, name string, data []byte) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }() // the file's own Close reports write errors
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close() // the write error is the one to report
		return err
	}
	return f.Close()
}

// ExportDestinations writes, for each destination (every enabled one when
// ids is empty), DIR/<id>.env with its settings in the variables of
// scripts/lib/offsite.sh (one NAME=value per line; every value matches the
// destination CHECKs, so none needs quoting) and DIR/<id>.secret with the
// secret access key. It returns the IDs written.
func ExportDestinations(ctx context.Context, pool *pgxpool.Pool, box *SecretBox, ids []uuid.UUID, dir string) ([]uuid.UUID, error) {
	q := `SELECT id, provider, endpoint, bucket, prefix, region, access_key_id, secret_sealed, version
		FROM backup_destinations WHERE enabled ORDER BY id`
	args := []any{}
	if len(ids) > 0 {
		q = `SELECT id, provider, endpoint, bucket, prefix, region, access_key_id, secret_sealed, version
			FROM backup_destinations WHERE id = ANY($1) ORDER BY id`
		args = append(args, ids)
	}
	rows, err := pool.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("backups: read destinations: %w", err)
	}
	type row struct {
		id                                                   uuid.UUID
		provider, endpoint, bucket, prefix, region, accessID string
		sealed                                               []byte
		version                                              int
	}
	all, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
		var d row
		err := r.Scan(&d.id, &d.provider, &d.endpoint, &d.bucket, &d.prefix, &d.region, &d.accessID, &d.sealed, &d.version)
		return d, err
	})
	if err != nil {
		return nil, err
	}
	if len(ids) > 0 && len(all) != len(ids) {
		return nil, ErrNotFound
	}
	out := make([]uuid.UUID, 0, len(all))
	for _, d := range all {
		secret, err := box.open(destinationSecrets, d.id, d.sealed)
		if err != nil {
			return nil, fmt.Errorf("destination %s: %w", d.id, err)
		}
		if !secretRe.Match(secret) {
			clear(secret)
			return nil, fmt.Errorf("destination %s: the stored secret has characters the runner does not accept", d.id)
		}
		env := fmt.Sprintf("OFFSITE_DESTINATION_ID=%s\nOFFSITE_DESTINATION_VERSION=%d\nOFFSITE_S3_PROVIDER=%s\n"+
			"OFFSITE_S3_ENDPOINT=%s\nOFFSITE_S3_BUCKET=%s\nOFFSITE_S3_PREFIX=%s\nOFFSITE_S3_REGION=%s\nOFFSITE_S3_ACCESS_KEY_ID=%s\n",
			d.id, d.version, rcloneProvider(d.provider), d.endpoint, d.bucket, d.prefix, d.region, d.accessID)
		err = writeSecretFile(dir, d.id.String()+".secret", secret)
		clear(secret)
		if err != nil {
			return nil, err
		}
		if err := writeSecretFile(dir, d.id.String()+".env", []byte(env)); err != nil {
			return nil, err
		}
		out = append(out, d.id)
	}
	return out, nil
}

// TakeOperationSecret writes the one-time secret of a running operation to
// DIR/identity and wipes it from the database in the same step: it can be
// taken once. It reports whether there was one.
func TakeOperationSecret(ctx context.Context, pool *pgxpool.Pool, box *SecretBox, opID uuid.UUID, dir string) (bool, error) {
	var sealed []byte
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		var status string
		err := tx.QueryRow(ctx, `SELECT status, secret_sealed FROM backup_operations WHERE id = $1 FOR UPDATE`, opID).
			Scan(&status, &sealed)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if status != StatusRunning {
			return fmt.Errorf("backups: operation %s is %s, not running", opID, status)
		}
		if sealed == nil {
			return nil
		}
		_, err = tx.Exec(ctx, `UPDATE backup_operations SET secret_sealed = NULL, updated_at = now() WHERE id = $1`, opID)
		return err
	})
	if err != nil || sealed == nil {
		return false, err
	}
	plain, err := box.open(operationSecrets, opID, sealed)
	if err != nil {
		return false, err
	}
	defer clear(plain)
	if !identityRe.Match(plain) {
		return false, errors.New("backups: the stored identity is not an age identity")
	}
	return true, writeSecretFile(dir, "identity", append(plain, '\n'))
}

// RestoreRecord is a restore operation as the runner saved it (row_to_json
// of the row, with the requester's e-mail) before the database was
// replaced.
type RestoreRecord struct {
	ID               uuid.UUID       `json:"id"`
	Kind             string          `json:"kind"`
	Params           json.RawMessage `json:"params"`
	Reason           *string         `json:"reason"`
	RequestedBy      *uuid.UUID      `json:"requested_by"`
	RequestedByEmail *string         `json:"requested_by_email"`
	CreatedAt        time.Time       `json:"created_at"`
	StartedAt        *time.Time      `json:"started_at"`
}

// tail keeps the end of s within n bytes, on a rune boundary.
func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[len(s)-n:]
	for len(s) > 0 && !utf8.RuneStart(s[0]) {
		s = s[1:]
	}
	return s
}

// RecordRestore writes a finished restore into the database the restore
// produced, which knows nothing of it (an older state, or a database
// restored from elsewhere), audits it and e-mails every superadmin and the
// requester. status is succeeded or failed.
func RecordRestore(ctx context.Context, pool *pgxpool.Pool, rec RestoreRecord, status, errMsg, logTail string, now time.Time) error {
	if rec.Kind != KindRestoreLogical && rec.Kind != KindRestorePITR {
		return fmt.Errorf("backups: %q is not a restore", rec.Kind)
	}
	if status != StatusSucceeded && status != StatusFailed {
		return fmt.Errorf("backups: status %q", status)
	}
	if rec.ID == uuid.Nil || rec.Reason == nil || rec.CreatedAt.IsZero() {
		return errors.New("backups: incomplete restore record")
	}
	var params map[string]any
	if err := json.Unmarshal(rec.Params, &params); err != nil {
		return fmt.Errorf("backups: restore parameters: %w", err)
	}
	started := now
	if rec.StartedAt != nil {
		started = *rec.StartedAt
	}
	var errText *string
	if status == StatusFailed {
		e := strings.TrimSpace(errMsg)
		if e == "" {
			e = "the restore failed; see the log"
		}
		e = tail(e, 2000)
		errText = &e
	}
	logTail = tail(logTail, 20000)
	var logPtr *string
	if logTail != "" {
		logPtr = &logTail
	}
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		// Another restore may be "running" in the restored database (one
		// that was running when its backup was taken): it never ends there.
		if _, err := tx.Exec(ctx, `UPDATE backup_operations SET status = 'failed', secret_sealed = NULL, finished_at = now(),
			updated_at = now(), error = 'interrupted: the database was restored to a point while this operation ran'
			WHERE status IN ('queued', 'running') AND id <> $1`, rec.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO backup_operations (id, kind, params, status, step, log_tail, error, reason,
				requested_by, created_at, started_at, finished_at, updated_at)
			VALUES ($1, $2, $3, $4, 'done', $5, $6, $7, $8, $9, $10, now(), now())
			ON CONFLICT (id) DO UPDATE SET status = EXCLUDED.status, step = EXCLUDED.step, log_tail = EXCLUDED.log_tail,
				error = EXCLUDED.error, secret_sealed = NULL, started_at = EXCLUDED.started_at,
				finished_at = EXCLUDED.finished_at, updated_at = EXCLUDED.updated_at`,
			rec.ID, rec.Kind, rec.Params, status, logPtr, errText, rec.Reason, rec.RequestedBy, rec.CreatedAt, started); err != nil {
			return fmt.Errorf("backups: record the restore: %w", err)
		}
		e := audit.Event{ActorType: audit.ActorSystem, Action: "backups.restore_finished"}.
			Target("backup_operation", rec.ID.String()).With("kind", rec.Kind).With("status", status).With("via", "backup_runner")
		if rec.RequestedBy != nil {
			e = e.With("requested_by", rec.RequestedBy.String())
		}
		if err := audit.Record(ctx, tx, e); err != nil {
			return err
		}
		requester, email := uuid.Nil, "an administrator"
		if rec.RequestedBy != nil {
			requester = *rec.RequestedBy
		}
		if rec.RequestedByEmail != nil && *rec.RequestedByEmail != "" {
			email = *rec.RequestedByEmail
		}
		return NotifyRestore(ctx, tx, rec.ID, rec.Kind, status, requester, email, now)
	})
}
