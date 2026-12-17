package backups

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/auth"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// stepUp is a StepUp that accepts one password and code.
type stepUp struct{ calls int }

func (s *stepUp) ConfirmStaffAction(_ context.Context, _ *authctx.Principal, password, code string) error {
	s.calls++
	if password != "right password" {
		return auth.ErrInvalidCredentials
	}
	if code != "123456" {
		return auth.ErrInvalidMFACode
	}
	return nil
}

type fixture struct {
	t     *testing.T
	pool  *pgxpool.Pool
	owner *pgxpool.Pool
	box   *SecretBox
	step  *stepUp
	m     *Manager
	admin *authctx.Principal
	now   time.Time
}

var serverSecret = []byte("0123456789abcdef0123456789abcdef")

func newFixture(t *testing.T) *fixture {
	pool, dsn := dbtest.NewMigratedPool(t)
	box, err := NewSecretBox(serverSecret)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, pool: pool, owner: dbtest.OwnerPool(t, dsn), box: box, step: &stepUp{},
		now: time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)}
	f.m = NewManager(pool, box, f.step, logger.Discard())
	f.m.now = func() time.Time { return f.now }
	f.admin = f.staff("admin", "admin", PermRead, PermManage, PermRestore)
	return f
}

// staff returns a principal of a new active account with role and perms.
func (f *fixture) staff(name, role string, perms ...authctx.Permission) *authctx.Principal {
	f.t.Helper()
	ctx := context.Background()
	email := name + "-" + uuid.NewString()[:8] + "@example.com"
	var id uuid.UUID
	if err := f.pool.QueryRow(ctx, `INSERT INTO users (email, password_hash, status, email_verified_at) VALUES ($1, '!', 'active', now()) RETURNING id`,
		email).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	if role != "" {
		if _, err := f.pool.Exec(ctx, `INSERT INTO user_roles (user_id, role_id) SELECT $1, id FROM roles WHERE name = $2`, id, role); err != nil {
			f.t.Fatal(err)
		}
	}
	return &authctx.Principal{UserID: id, Email: email, Status: "active", MFAEnabled: true, Permissions: perms}
}

// runner writes the runner's state as the owner (the runner's role).
func (f *fixture) runner(heartbeat time.Time, inventory string) {
	f.t.Helper()
	if _, err := f.owner.Exec(context.Background(), `INSERT INTO backup_runner_state (heartbeat_at, hostname, runner_version, inventory)
		VALUES ($1, 'db-1', 'test', $2) ON CONFLICT (id) DO UPDATE SET heartbeat_at = $1, inventory = $2`,
		heartbeat, inventory); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) count(q string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.pool.QueryRow(context.Background(), q, args...).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func ptr[T any](v T) *T { return &v }

func r2Input() DestinationInput {
	return DestinationInput{Name: "R2", Provider: ProviderR2, Endpoint: "https://acc.r2.cloudflarestorage.com/",
		Bucket: "routevpn-backups", AccessKeyID: "AKIDR2", SecretAccessKey: ptr("r2-secret-0123456789"), Enabled: true}
}

func fieldsOf(err error) []string {
	var ve *users.ValidationError
	if !errors.As(err, &ve) {
		return nil
	}
	out := []string{}
	for _, f := range ve.Fields {
		out = append(out, f.Field)
	}
	return out
}

func TestPermissions(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	nobody := f.staff("nobody", "")
	reader := f.staff("reader", "", PermRead)
	id := uuid.New()
	for name, err := range map[string]error{
		"overview":      func() error { _, err := f.m.Overview(ctx, nobody); return err }(),
		"list":          func() error { _, err := f.m.ListOperations(ctx, nobody, uuid.Nil, 10); return err }(),
		"get":           func() error { _, err := f.m.GetOperation(ctx, nobody, id); return err }(),
		"create dest":   func() error { _, err := f.m.CreateDestination(ctx, reader, r2Input()); return err }(),
		"update dest":   func() error { _, err := f.m.UpdateDestination(ctx, reader, id, 1, r2Input()); return err }(),
		"delete dest":   func() error { return f.m.DeleteDestination(ctx, reader, id) }(),
		"settings":      func() error { _, err := f.m.SaveSettings(ctx, reader, 1, Settings{}); return err }(),
		"start":         func() error { _, err := f.m.StartOperation(ctx, reader, KindBackupLogical, nil); return err }(),
		"restore":       func() error { _, err := f.m.StartRestore(ctx, reader, RestoreRequest{}); return err }(),
		"cancel nobody": func() error { _, err := f.m.CancelOperation(ctx, reader, id); return err }(),
	} {
		if !errors.Is(err, ErrForbidden) {
			t.Errorf("%s: %v, want ErrForbidden", name, err)
		}
	}
	if f.step.calls != 0 {
		t.Fatal("the step-up ran for a caller without backups:restore")
	}
	if _, err := f.m.Overview(ctx, reader); err != nil {
		t.Fatalf("overview with backups:read: %v", err)
	}
}

func TestDestinations(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	d, err := f.m.CreateDestination(ctx, f.admin, r2Input())
	if err != nil {
		t.Fatal(err)
	}
	if d.Endpoint != "https://acc.r2.cloudflarestorage.com" || d.Region != "auto" || d.Prefix != "routevpn" || d.Version != 1 || !d.Enabled {
		t.Fatalf("created: %+v", d)
	}
	var stored []byte
	if err := f.pool.QueryRow(ctx, `SELECT secret_sealed FROM backup_destinations WHERE id = $1`, d.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(stored), "r2-secret") {
		t.Fatal("the secret is stored in clear")
	}
	if _, err := f.m.CreateDestination(ctx, f.admin, r2Input()); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("duplicate name: %v", err)
	}
	garage := DestinationInput{Name: "RouteS3", Provider: ProviderGarage, Endpoint: "http://s3.example.net:3900",
		Bucket: "backups", Prefix: "/core/prod/", AccessKeyID: "GK31c2", SecretAccessKey: ptr("garage-secret-abcdef"), Enabled: true}
	g, err := f.m.CreateDestination(ctx, f.admin, garage)
	if err != nil || g.Region != "garage" || g.Prefix != "core/prod" {
		t.Fatalf("garage: %+v %v", g, err)
	}

	// Validation.
	bad := DestinationInput{Name: "", Provider: "ftp", Endpoint: "http://x/y", Bucket: "B", Prefix: "a/../b", Region: "EU",
		AccessKeyID: "a b", SecretAccessKey: ptr("sh'ort")}
	_, err = f.m.CreateDestination(ctx, f.admin, bad)
	if got := strings.Join(fieldsOf(err), ","); got != "name,provider,endpoint,bucket,prefix,region,access_key_id,secret_access_key" {
		t.Fatalf("validation: %q (%v)", got, err)
	}
	noSecret := r2Input()
	noSecret.Name, noSecret.SecretAccessKey = "Other", nil
	if got := fieldsOf(func() error { _, err := f.m.CreateDestination(ctx, f.admin, noSecret); return err }()); len(got) != 1 || got[0] != "secret_access_key" {
		t.Fatalf("creating without a secret: %v", got)
	}
	r2http := r2Input()
	r2http.Name, r2http.Endpoint = "R2 plain", "http://acc.r2.cloudflarestorage.com"
	if got := fieldsOf(func() error { _, err := f.m.CreateDestination(ctx, f.admin, r2http); return err }()); len(got) != 1 || got[0] != "endpoint" {
		t.Fatalf("R2 over http: %v", got)
	}

	// Update: base version, keep or replace the secret.
	in := r2Input()
	in.SecretAccessKey, in.Enabled = nil, false
	if _, err := f.m.UpdateDestination(ctx, f.admin, d.ID, 7, in); !errors.Is(err, ErrStale) {
		t.Fatalf("stale update: %v", err)
	}
	u, err := f.m.UpdateDestination(ctx, f.admin, d.ID, 1, in)
	if err != nil || u.Version != 2 || u.Enabled {
		t.Fatalf("update: %+v %v", u, err)
	}
	if _, err := f.m.UpdateDestination(ctx, f.admin, uuid.New(), 1, in); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update of a missing destination: %v", err)
	}

	// The runner's export: enabled ones by default, the secret in its own
	// file, nothing but the IDs printed.
	dir := t.TempDir()
	ids, err := ExportDestinations(ctx, f.pool, f.box, nil, dir)
	if err != nil || len(ids) != 1 || ids[0] != g.ID {
		t.Fatalf("export enabled: %v %v", ids, err)
	}
	env, err := os.ReadFile(filepath.Join(dir, g.ID.String()+".env"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"OFFSITE_S3_PROVIDER=Other\n", "OFFSITE_S3_ENDPOINT=http://s3.example.net:3900\n",
		"OFFSITE_S3_BUCKET=backups\n", "OFFSITE_S3_PREFIX=core/prod\n", "OFFSITE_S3_REGION=garage\n",
		"OFFSITE_S3_ACCESS_KEY_ID=GK31c2\n", "OFFSITE_DESTINATION_ID=" + g.ID.String() + "\n", "OFFSITE_DESTINATION_VERSION=1\n"} {
		if !strings.Contains(string(env), want) {
			t.Errorf("env lacks %q:\n%s", want, env)
		}
	}
	if strings.Contains(string(env), "secret") {
		t.Fatalf("env holds the secret:\n%s", env)
	}
	secret, err := os.ReadFile(filepath.Join(dir, g.ID.String()+".secret"))
	if err != nil || string(secret) != "garage-secret-abcdef" {
		t.Fatalf("secret file: %q %v", secret, err)
	}
	if st, err := os.Stat(filepath.Join(dir, g.ID.String()+".secret")); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("secret file mode: %v %v", st.Mode(), err)
	}
	// Named explicitly, a disabled one is exported too (a test); the R2
	// provider maps to rclone's Cloudflare.
	dir2 := t.TempDir()
	if ids, err := ExportDestinations(ctx, f.pool, f.box, []uuid.UUID{d.ID}, dir2); err != nil || len(ids) != 1 {
		t.Fatalf("export named: %v %v", ids, err)
	}
	if env, _ := os.ReadFile(filepath.Join(dir2, d.ID.String()+".env")); !strings.Contains(string(env), "OFFSITE_S3_PROVIDER=Cloudflare\n") {
		t.Fatalf("R2 env:\n%s", env)
	}
	if _, err := ExportDestinations(ctx, f.pool, f.box, []uuid.UUID{uuid.New()}, t.TempDir()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("export of a missing destination: %v", err)
	}
	// Opened with another server secret, nothing is exported.
	other, _ := NewSecretBox([]byte("ffffffffffffffffffffffffffffffff"))
	if _, err := ExportDestinations(ctx, f.pool, other, nil, t.TempDir()); !errors.Is(err, ErrSealedSecret) {
		t.Fatalf("export under another key: %v", err)
	}

	// The limit.
	for i := range MaxDestinations - 2 {
		in := r2Input()
		in.Name = "extra " + string(rune('a'+i))
		if _, err := f.m.CreateDestination(ctx, f.admin, in); err != nil {
			t.Fatal(err)
		}
	}
	in = r2Input()
	in.Name = "one too many"
	if _, err := f.m.CreateDestination(ctx, f.admin, in); !errors.Is(err, ErrTooManyDestinations) {
		t.Fatalf("over the limit: %v", err)
	}

	if err := f.m.DeleteDestination(ctx, f.admin, g.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.m.DeleteDestination(ctx, f.admin, g.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete twice: %v", err)
	}
	if n := f.count(`SELECT count(*) FROM audit_logs WHERE action LIKE 'backups.destination_%'`); n != MaxDestinations+2 {
		t.Fatalf("audit entries: %d", n)
	}
	if n := f.count(`SELECT count(*) FROM audit_logs WHERE action LIKE 'backups.%' AND metadata::text LIKE '%secret-%'`); n != 0 {
		t.Fatal("a secret reached the audit log")
	}
}

func TestSettings(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	o, err := f.m.Overview(ctx, f.admin)
	if err != nil {
		t.Fatal(err)
	}
	s := o.Settings
	if s.PITRTime != "02:30" || s.LogicalTime != "03:45" || s.OffsiteWALMinutes != 5 || o.Runner != nil || o.Database == "" {
		t.Fatalf("defaults: %+v runner %+v", s, o.Runner)
	}
	s.LogicalKeepDays, s.PITRTime, s.FullWeekday = 30, "01:05", 6
	saved, err := f.m.SaveSettings(ctx, f.admin, 1, s)
	if err != nil || saved.Version != 2 || saved.PITRTime != "01:05" || saved.LogicalKeepDays != 30 || saved.UpdatedBy == nil {
		t.Fatalf("save: %+v %v", saved, err)
	}
	if _, err := f.m.SaveSettings(ctx, f.admin, 1, s); !errors.Is(err, ErrStale) {
		t.Fatalf("stale save: %v", err)
	}
	s.PITRTime, s.OffsiteWALMinutes, s.PITRKeepFull = "25:00", 0, 53
	if got := strings.Join(fieldsOf(func() error { _, err := f.m.SaveSettings(ctx, f.admin, 2, s); return err }()), ","); !strings.Contains(got, "pitr_time") ||
		!strings.Contains(got, "offsite_wal_minutes") || !strings.Contains(got, "pitr_keep_full") {
		t.Fatalf("validation: %q", got)
	}
}

func TestOperations(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.m.StartOperation(ctx, f.admin, KindBackupFull, nil); !errors.Is(err, ErrRunnerOffline) {
		t.Fatalf("without a runner: %v", err)
	}
	f.runner(f.now.Add(-RunnerTimeout), `{}`)
	if _, err := f.m.StartOperation(ctx, f.admin, KindBackupFull, nil); !errors.Is(err, ErrRunnerOffline) {
		t.Fatalf("with a silent runner: %v", err)
	}
	f.runner(f.now.Add(-10*time.Second), `{}`)
	op, err := f.m.StartOperation(ctx, f.admin, KindBackupFull, nil)
	if err != nil || op.Status != StatusQueued || op.Kind != KindBackupFull || op.RequestedByEmail == nil {
		t.Fatalf("start: %+v %v", op, err)
	}
	if _, err := f.m.StartOperation(ctx, f.admin, "shell", nil); fieldsOf(err) == nil {
		t.Fatalf("unknown kind: %v", err)
	}
	if _, err := f.m.StartOperation(ctx, f.admin, KindDestinationTest, nil); fieldsOf(err) == nil {
		t.Fatalf("test without a destination: %v", err)
	}
	if _, err := f.m.StartOperation(ctx, f.admin, KindDestinationTest, ptr(uuid.New())); fieldsOf(err) == nil {
		t.Fatalf("test of a missing destination: %v", err)
	}
	d, err := f.m.CreateDestination(ctx, f.admin, r2Input())
	if err != nil {
		t.Fatal(err)
	}
	test, err := f.m.StartOperation(ctx, f.admin, KindDestinationTest, &d.ID)
	if err != nil || test.Params.DestinationID == nil || *test.Params.DestinationID != d.ID {
		t.Fatalf("test: %+v %v", test, err)
	}

	// Overview: the newest queued operation is active.
	o, err := f.m.Overview(ctx, f.admin)
	if err != nil || o.Active == nil || len(o.Recent) != 2 || !o.Runner.Online || len(o.Destinations) != 1 {
		t.Fatalf("overview: %+v %v", o, err)
	}
	page, err := f.m.ListOperations(ctx, f.admin, o.Recent[0].ID, 10)
	if err != nil || len(page) != 1 || page[0].ID != o.Recent[1].ID {
		t.Fatalf("second page: %+v %v", page, err)
	}

	// Cancel: only queued.
	c, err := f.m.CancelOperation(ctx, f.admin, op.ID)
	if err != nil || c.Status != StatusCancelled || c.FinishedAt == nil {
		t.Fatalf("cancel: %+v %v", c, err)
	}
	if _, err := f.m.CancelOperation(ctx, f.admin, op.ID); !errors.Is(err, ErrNotCancellable) {
		t.Fatalf("cancel twice: %v", err)
	}
	if _, err := f.m.CancelOperation(ctx, f.admin, uuid.New()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cancel a missing operation: %v", err)
	}
	if n := f.count(`SELECT count(*) FROM audit_logs WHERE action IN ('backups.operation_queued', 'backups.operation_cancelled')`); n != 3 {
		t.Fatalf("audit entries: %d", n)
	}
}

const inventory = `{"logical":[{"name":"routevpn-20261216T034500Z","bytes":1000,"encrypted":true,"modified_at":"2026-12-16T03:45:10Z"},
	{"name":"routevpn-20261215T034500Z","bytes":900,"encrypted":false,"modified_at":"2026-12-15T03:45:10Z"}],
	"base":[{"id":"20261213T023000Z-full","kind":"full","modified_at":"2026-12-13T02:40:00Z"}]}`

const identity = "AGE-SECRET-KEY-1QQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQ"

func TestRestore(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.staff("super", "superadmin", PermRead, PermManage, PermRestore)
	f.runner(f.now, inventory)
	var dbName string
	if err := f.pool.QueryRow(ctx, `SELECT current_database()`).Scan(&dbName); err != nil {
		t.Fatal(err)
	}
	req := RestoreRequest{Method: "logical", Source: SourceLocal, Dump: "routevpn-20261216T034500Z", Reason: "drill",
		ConfirmDatabase: dbName, Password: "right password", Code: "123456", AgeIdentity: identity}

	// Checked before the code is used.
	bad := req
	bad.ConfirmDatabase = "routevpn_other"
	if _, err := f.m.StartRestore(ctx, f.admin, bad); !errors.Is(err, ErrDatabaseMismatch) {
		t.Fatalf("wrong database name: %v", err)
	}
	bad = req
	bad.AgeIdentity = ""
	if got := fieldsOf(func() error { _, err := f.m.StartRestore(ctx, f.admin, bad); return err }()); len(got) != 1 || got[0] != "age_identity" {
		t.Fatalf("encrypted dump without an identity: %v", got)
	}
	bad = req
	bad.Dump = "routevpn-20200101T000000Z"
	if got := fieldsOf(func() error { _, err := f.m.StartRestore(ctx, f.admin, bad); return err }()); len(got) != 1 || got[0] != "dump" {
		t.Fatalf("unknown dump: %v", got)
	}
	bad = RestoreRequest{Method: "pitr", Source: SourceDestination, Target: TargetTime, TargetTime: ptr(f.now.Add(time.Hour)),
		Reason: "", ConfirmDatabase: dbName, Password: "x", Code: "x", AgeIdentity: "not a key"}
	if got := strings.Join(fieldsOf(func() error { _, err := f.m.StartRestore(ctx, f.admin, bad); return err }()), ","); got != "target_time,destination_id,reason,age_identity" {
		t.Fatalf("pitr validation: %q", got)
	}
	if f.step.calls != 0 {
		t.Fatalf("the step-up ran %d times for invalid requests", f.step.calls)
	}
	bad = req
	bad.Password = "wrong"
	if _, err := f.m.StartRestore(ctx, f.admin, bad); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Fatalf("wrong password: %v", err)
	}
	bad = req
	bad.Code = "000000"
	if _, err := f.m.StartRestore(ctx, f.admin, bad); !errors.Is(err, auth.ErrInvalidMFACode) {
		t.Fatalf("wrong code: %v", err)
	}
	if n := f.count(`SELECT count(*) FROM backup_operations`); n != 0 {
		t.Fatalf("operations after refusals: %d", n)
	}

	op, err := f.m.StartRestore(ctx, f.admin, req)
	if err != nil || op.Kind != KindRestoreLogical || op.Status != StatusQueued || !op.Params.PreBackup ||
		op.Params.Dump != req.Dump || op.Reason == nil || *op.Reason != "drill" {
		t.Fatalf("restore: %+v %v", op, err)
	}
	if _, err := f.m.StartRestore(ctx, f.admin, req); !errors.Is(err, ErrRestorePending) {
		t.Fatalf("second restore: %v", err)
	}
	// The superadmin and the requester are told.
	if n := f.count(`SELECT count(*) FROM notifications WHERE template = 'database_restore' AND data->>'outcome' = 'requested'`); n != 2 {
		t.Fatalf("restore notices: %d", n)
	}
	if n := f.count(`SELECT count(*) FROM audit_logs WHERE action = 'backups.restore_requested'`); n != 1 {
		t.Fatalf("audit: %d", n)
	}
	if n := f.count(`SELECT count(*) FROM audit_logs WHERE metadata::text LIKE '%AGE-SECRET%'`); n != 0 {
		t.Fatal("the identity reached the audit log")
	}

	// The identity is taken once, only while running.
	if _, err := TakeOperationSecret(ctx, f.pool, f.box, op.ID, t.TempDir()); err == nil {
		t.Fatal("identity taken from a queued operation")
	}
	if _, err := f.owner.Exec(ctx, `UPDATE backup_operations SET status = 'running', started_at = now() WHERE id = $1`, op.ID); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	ok, err := TakeOperationSecret(ctx, f.pool, f.box, op.ID, dir)
	if err != nil || !ok {
		t.Fatalf("take: %v %v", ok, err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "identity")); err != nil || string(b) != identity+"\n" {
		t.Fatalf("identity file: %q %v", b, err)
	}
	if n := f.count(`SELECT count(*) FROM backup_operations WHERE secret_sealed IS NOT NULL`); n != 0 {
		t.Fatal("the identity was not wiped")
	}
	if ok, err := TakeOperationSecret(ctx, f.pool, f.box, op.ID, t.TempDir()); err != nil || ok {
		t.Fatalf("second take: %v %v", ok, err)
	}
	if _, err := f.m.CancelOperation(ctx, f.admin, op.ID); !errors.Is(err, ErrNotCancellable) {
		t.Fatalf("cancel a running restore: %v", err)
	}

	// After the swap the runner records the restore in the new database.
	var raw []byte
	if err := f.owner.QueryRow(ctx, `SELECT row_to_json(x) FROM (SELECT o.id, o.kind, o.params, o.reason, o.requested_by,
		u.email AS requested_by_email, o.created_at, o.started_at FROM backup_operations o
		LEFT JOIN users u ON u.id = o.requested_by WHERE o.id = $1) x`, op.ID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var rec RestoreRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		t.Fatal(err)
	}
	// As if the restored database had never seen it.
	if _, err := f.owner.Exec(ctx, `DELETE FROM backup_operations`); err != nil {
		t.Fatal(err)
	}
	if err := RecordRestore(ctx, f.pool, rec, StatusSucceeded, "", "step 1\nstep 2\n", f.now); err != nil {
		t.Fatal(err)
	}
	got, err := f.m.GetOperation(ctx, f.admin, op.ID)
	if err != nil || got.Status != StatusSucceeded || got.FinishedAt == nil || got.LogTail == nil || *got.Reason != "drill" {
		t.Fatalf("recorded: %+v %v", got, err)
	}
	if n := f.count(`SELECT count(*) FROM notifications WHERE template = 'database_restore' AND data->>'outcome' = 'succeeded'`); n != 2 {
		t.Fatalf("finished notices: %d", n)
	}
	if n := f.count(`SELECT count(*) FROM audit_logs WHERE action = 'backups.restore_finished'`); n != 1 {
		t.Fatalf("finished audit: %d", n)
	}
	// Recording again (a retry of the runner) updates the same row.
	if err := RecordRestore(ctx, f.pool, rec, StatusFailed, "boom", "", f.now); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.m.GetOperation(ctx, f.admin, op.ID); got.Status != StatusFailed || got.Error == nil || *got.Error != "boom" {
		t.Fatalf("re-recorded: %+v", got)
	}
	bogus := rec
	bogus.Kind = KindBackupFull
	if err := RecordRestore(ctx, f.pool, bogus, StatusSucceeded, "", "", f.now); err == nil {
		t.Fatal("a backup recorded as a restore")
	}

	// A point-in-time restore from a destination.
	d, err := f.m.CreateDestination(ctx, f.admin, r2Input())
	if err != nil {
		t.Fatal(err)
	}
	pitr := RestoreRequest{Method: "pitr", Source: SourceDestination, DestinationID: &d.ID, Target: TargetTime,
		TargetTime: ptr(f.now.Add(-time.Hour).Add(123 * time.Millisecond)), Reason: "lost data", ConfirmDatabase: dbName,
		Password: "right password", Code: "123456", AgeIdentity: identity}
	op2, err := f.m.StartRestore(ctx, f.admin, pitr)
	if err != nil || op2.Params.TargetTime == nil || !op2.Params.TargetTime.Equal(f.now.Add(-time.Hour)) || op2.Params.Source != SourceDestination {
		t.Fatalf("pitr restore: %+v %v", op2, err)
	}
	c, err := f.m.CancelOperation(ctx, f.admin, op2.ID)
	if err != nil || c.Status != StatusCancelled {
		t.Fatalf("cancel restore: %+v %v", c, err)
	}
	if n := f.count(`SELECT count(*) FROM backup_operations WHERE id = $1 AND secret_sealed IS NULL`, op2.ID); n != 1 {
		t.Fatal("a cancelled restore kept its identity")
	}
}

func TestKeyRotation(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	d, err := f.m.CreateDestination(ctx, f.admin, r2Input())
	if err != nil {
		t.Fatal(err)
	}
	next, _ := NewSecretBox([]byte("ffffffffffffffffffffffffffffffff"))
	k, err := PlanKeyRotation(ctx, f.pool, f.box, next)
	if err != nil || k.Values != 1 || k.Current != 1 {
		t.Fatalf("plan: %+v %v", k, err)
	}
	tx, err := f.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := LockForKeyRotation(ctx, tx); err != nil {
		t.Fatal(err)
	}
	if k, err := RotateKey(ctx, tx, f.box, next); err != nil || k.Current != 1 {
		t.Fatalf("rotate: %+v %v", k, err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if k, err := PlanKeyRotation(ctx, f.pool, f.box, next); err != nil || k.New != 1 || k.Current != 0 {
		t.Fatalf("after: %+v %v", k, err)
	}
	if _, err := ExportDestinations(ctx, f.pool, next, []uuid.UUID{d.ID}, t.TempDir()); err != nil {
		t.Fatalf("export under the new key: %v", err)
	}
}
