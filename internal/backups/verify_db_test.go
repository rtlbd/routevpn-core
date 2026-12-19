package backups

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/auth"
)

func TestVerify(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	req := VerifyRequest{Source: SourceLocal, Dump: "routevpn-20261216T034500Z", Password: "right password", Code: "123456", AgeIdentity: identity}

	// The permission is backups:restore, not backups:manage.
	manager := f.staff("manager", "admin", PermRead, PermManage)
	if _, err := f.m.StartVerify(ctx, manager, req); !errors.Is(err, ErrForbidden) {
		t.Fatalf("without backups:restore: %v", err)
	}
	if _, err := f.m.StartVerify(ctx, f.admin, req); !errors.Is(err, ErrRunnerOffline) {
		t.Fatalf("without a runner: %v", err)
	}
	f.runner(f.now, inventory)

	// Checked before the code is used.
	bad := req
	bad.AgeIdentity = ""
	if got := fieldsOf(func() error { _, err := f.m.StartVerify(ctx, f.admin, bad); return err }()); len(got) != 1 || got[0] != "age_identity" {
		t.Fatalf("encrypted dump without an identity: %v", got)
	}
	bad = req
	bad.Dump = "routevpn-20200101T000000Z"
	if got := fieldsOf(func() error { _, err := f.m.StartVerify(ctx, f.admin, bad); return err }()); len(got) != 1 || got[0] != "dump" {
		t.Fatalf("unknown dump: %v", got)
	}
	bad = VerifyRequest{Source: SourceDestination, DestinationID: ptr(uuid.New()), Dump: req.Dump, Password: req.Password, Code: req.Code, AgeIdentity: identity}
	if got := fieldsOf(func() error { _, err := f.m.StartVerify(ctx, f.admin, bad); return err }()); len(got) != 1 || got[0] != "destination_id" {
		t.Fatalf("missing destination: %v", got)
	}
	if f.step.calls != 0 {
		t.Fatalf("the step-up ran %d times for invalid requests", f.step.calls)
	}
	bad = req
	bad.Password = "wrong"
	if _, err := f.m.StartVerify(ctx, f.admin, bad); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Fatalf("wrong password: %v", err)
	}
	bad = req
	bad.Code = "000000"
	if _, err := f.m.StartVerify(ctx, f.admin, bad); !errors.Is(err, auth.ErrInvalidMFACode) {
		t.Fatalf("wrong code: %v", err)
	}
	if n := f.count(`SELECT count(*) FROM backup_operations`); n != 0 {
		t.Fatalf("operations after refusals: %d", n)
	}

	op, err := f.m.StartVerify(ctx, f.admin, req)
	if err != nil || op.Kind != KindVerifyLogical || op.Status != StatusQueued || op.Params.Dump != req.Dump ||
		op.Params.Source != SourceLocal || op.Params.PreBackup || op.Reason != nil {
		t.Fatalf("verify: %+v %v", op, err)
	}
	if _, err := f.m.StartVerify(ctx, f.admin, req); !errors.Is(err, ErrVerifyPending) {
		t.Fatalf("second test restore: %v", err)
	}
	if n := f.count(`SELECT count(*) FROM backup_operations WHERE kind = 'verify_logical' AND secret_sealed IS NOT NULL`); n != 1 {
		t.Fatal("the identity was not sealed")
	}
	if n := f.count(`SELECT count(*) FROM audit_logs WHERE action = 'backups.verify_requested' AND metadata->>'dump' = $1`, req.Dump); n != 1 {
		t.Fatalf("audit: %d", n)
	}
	if n := f.count(`SELECT count(*) FROM audit_logs WHERE metadata::text LIKE '%AGE-SECRET%'`); n != 0 {
		t.Fatal("the identity reached the audit log")
	}

	// Cancelled while queued, the identity goes with it.
	c, err := f.m.CancelOperation(ctx, f.admin, op.ID)
	if err != nil || c.Status != StatusCancelled {
		t.Fatalf("cancel: %+v %v", c, err)
	}
	if n := f.count(`SELECT count(*) FROM backup_operations WHERE id = $1 AND secret_sealed IS NULL`, op.ID); n != 1 {
		t.Fatal("a cancelled test restore kept its identity")
	}

	// An unencrypted dump needs no identity; the newest success is shown.
	plain := VerifyRequest{Source: SourceLocal, Dump: "routevpn-20261215T034500Z", Password: req.Password, Code: req.Code}
	op2, err := f.m.StartVerify(ctx, f.admin, plain)
	if err != nil {
		t.Fatal(err)
	}
	o, err := f.m.Overview(ctx, f.admin)
	if err != nil || o.LastVerified != nil {
		t.Fatalf("last verified before a success: %+v %v", o, err)
	}
	finished := f.now.Add(-time.Minute)
	if _, err := f.owner.Exec(ctx, `UPDATE backup_operations SET status = 'succeeded', started_at = $2, finished_at = $2,
		result = '{"dump":"routevpn-20261215T034500Z","audit_entries":12}' WHERE id = $1`, op2.ID, finished); err != nil {
		t.Fatal(err)
	}
	o, err = f.m.Overview(ctx, f.admin)
	if err != nil || o.LastVerified == nil || o.LastVerified.ID != op2.ID || !strings.Contains(string(o.LastVerified.Result), "audit_entries") {
		t.Fatalf("last verified: %+v %v", o.LastVerified, err)
	}
	st, err := Observe(ctx, f.pool)
	if err != nil || !st.Verified.Equal(finished) {
		t.Fatalf("verified gauge: %v %v", st.Verified, err)
	}

	// From a destination, an identity is required.
	d, err := f.m.CreateDestination(ctx, f.admin, r2Input())
	if err != nil {
		t.Fatal(err)
	}
	remote := VerifyRequest{Source: SourceDestination, DestinationID: &d.ID, Dump: "routevpn-20261101T034500Z",
		Password: req.Password, Code: req.Code, AgeIdentity: identity}
	op3, err := f.m.StartVerify(ctx, f.admin, remote)
	if err != nil || op3.Params.DestinationID == nil || *op3.Params.DestinationID != d.ID {
		t.Fatalf("from a destination: %+v %v", op3, err)
	}
}

func TestVerifyGaugeBeforeFirst(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	st, err := Observe(ctx, f.pool)
	if err != nil || !st.Verified.IsZero() {
		t.Fatalf("nothing yet: %v %v", st.Verified, err)
	}
	// Before the first test restore the clock starts at the first dump.
	first := time.Date(2026, 11, 1, 3, 45, 0, 0, time.UTC)
	for i, at := range []time.Time{first.Add(48 * time.Hour), first} {
		if _, err := f.owner.Exec(ctx, `INSERT INTO backup_runs (kind, label, started_at, finished_at, bytes)
			VALUES ('logical', $1, $2, $2, 1)`, "routevpn-"+string(rune('a'+i)), at); err != nil {
			t.Fatal(err)
		}
	}
	if st, err = Observe(ctx, f.pool); err != nil || !st.Verified.Equal(first) {
		t.Fatalf("first dump: %v %v", st.Verified, err)
	}
}
