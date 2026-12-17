package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/backups"
)

// The backup runner's commands (ADR-0042; scripts/backup-runner.sh). The
// runner mounts a directory of its tmpfs at /xfer; the decrypted values go
// there as files and never to the output.
//
//	admin backup-runner secrets --dir DIR [--operation ID] [--destination ID ...]
//	    writes DIR/<id>.env and DIR/<id>.secret for each destination named,
//	    or every enabled one when none is, and DIR/identity with the
//	    operation's one-time age identity (wiped from the database), when
//	    it has one; prints the destination IDs written and "identity" when
//	    one was written
//	admin backup-runner restore-finished --dir DIR --status succeeded|failed
//	    records the restore saved in DIR/record.json (with DIR/error and
//	    DIR/log when present) in the restored database, audits it and
//	    e-mails the superadmins

// maxRunnerFile bounds what the command reads from the runner's files.
const maxRunnerFile = 1 << 20

func backupRunner(ctx context.Context, d deps, args []string, out io.Writer) error {
	if len(args) < 1 {
		return errUsage
	}
	sub, args := args[0], args[1:]
	var dir, status string
	var op *uuid.UUID
	var dests []uuid.UUID
	for len(args) > 0 {
		if len(args) < 2 {
			return errUsage
		}
		switch args[0] {
		case "--dir":
			dir = args[1]
		case "--status":
			status = args[1]
		case "--operation":
			id, err := uuid.Parse(args[1])
			if err != nil {
				return fmt.Errorf("--operation: %w", err)
			}
			op = &id
		case "--destination":
			id, err := uuid.Parse(args[1])
			if err != nil {
				return fmt.Errorf("--destination: %w", err)
			}
			dests = append(dests, id)
		default:
			return errUsage
		}
		args = args[2:]
	}
	if dir == "" {
		return errUsage
	}
	if root, err := os.OpenRoot(dir); err != nil {
		return fmt.Errorf("--dir %s is not a directory", dir)
	} else {
		_ = root.Close() // only opened to check it
	}
	switch sub {
	case "secrets":
		if status != "" {
			return errUsage
		}
		key, err := d.totpKey()
		if err != nil {
			return err
		}
		box, err := backups.NewSecretBox(key)
		clear(key)
		if err != nil {
			return err
		}
		written, err := backups.ExportDestinations(ctx, d.pool, box, dests, dir)
		if err != nil {
			return err
		}
		for _, id := range written {
			_, _ = fmt.Fprintln(out, id)
		}
		if op != nil {
			ok, err := backups.TakeOperationSecret(ctx, d.pool, box, *op, dir)
			if err != nil {
				return err
			}
			if ok {
				_, _ = fmt.Fprintln(out, "identity")
			}
		}
		return nil
	case "restore-finished":
		if op != nil || len(dests) > 0 || (status != backups.StatusSucceeded && status != backups.StatusFailed) {
			return errUsage
		}
		raw, err := readRunnerFile(dir, "record.json", true)
		if err != nil {
			return err
		}
		var rec backups.RestoreRecord
		if err := json.Unmarshal(raw, &rec); err != nil {
			return fmt.Errorf("record.json: %w", err)
		}
		errText, err := readRunnerFile(dir, "error", false)
		if err != nil {
			return err
		}
		logText, err := readRunnerFile(dir, "log", false)
		if err != nil {
			return err
		}
		if err := backups.RecordRestore(ctx, d.pool, rec, status, string(errText), string(logText), time.Now()); err != nil {
			return err
		}
		_, _ = fmt.Fprintf(out, "restore %s recorded as %s\n", rec.ID, status)
		return nil
	default:
		return errUsage
	}
}

// readRunnerFile reads DIR/name (at most maxRunnerFile bytes); a missing
// optional file reads as empty. name cannot leave dir (os.Root).
func readRunnerFile(dir, name string, required bool) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }() // read-only
	f, err := root.Open(name)
	if errors.Is(err, os.ErrNotExist) && !required {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }() // read-only
	return io.ReadAll(io.LimitReader(f, maxRunnerFile))
}
