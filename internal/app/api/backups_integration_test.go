package api

import (
	"context"
	"encoding/base32"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/auth"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// staffWithSecret is staffWithMFA that also returns the authenticator
// secret, for a step-up.
func (s *stack) staffWithSecret(name, role string) (access string, secret []byte) {
	s.t.Helper()
	email, access, _ := s.signUp(name)
	ctx := context.Background()
	u, err := users.GetByEmail(ctx, s.pool, email)
	if err != nil {
		s.t.Fatal(err)
	}
	if err := (admin.Repository{}).GrantRole(ctx, s.pool, u.ID, role, nil); err != nil {
		s.t.Fatal(err)
	}
	r := s.do("POST", "/api/v1/profile/2fa/setup", access, nil)
	s.expect(r, 200, "")
	enc := r.data()["secret"].(string)
	secret, err = base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(enc)
	if err != nil {
		s.t.Fatal(err)
	}
	s.expect(s.do("POST", "/api/v1/profile/2fa/enable", access, map[string]string{"password": pw, "code": totpNow(s.t, enc, time.Now())}), 200, "")
	return access, secret
}

// ownerPool connects as the owner to the stack's database: the runner's
// tables are not the application's to write.
func (s *stack) ownerPool() *pgxpool.Pool {
	s.t.Helper()
	var name string
	if err := s.pool.QueryRow(context.Background(), `SELECT current_database()`).Scan(&name); err != nil {
		s.t.Fatal(err)
	}
	u, err := url.Parse(dbtest.AdminURL(s.t))
	if err != nil {
		s.t.Fatal(err)
	}
	u.Path = "/" + name
	p, err := pgxpool.New(context.Background(), u.String())
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(p.Close)
	return p
}

// TestBackupsHTTPFlow drives the admin Backups API (ADR-0042) without a
// runner process: permissions, a destination whose key is never shown,
// queuing and cancelling, the schedule, and the restore's checks and
// step-up. tests/backups runs the runner itself.
func TestBackupsHTTPFlow(t *testing.T) {
	s := newStack(t)
	ctx := context.Background()
	boss, bossSecret := s.staffWithSecret("boss", admin.RoleSuperadmin)
	adm, admSecret := s.staffWithSecret("adm", admin.RoleAdmin)
	support, _ := s.staffWithMFA("support", admin.RoleSupport)
	_, cust, _ := s.signUp("cust")
	owner := s.ownerPool()
	idem := func() map[string]string { return map[string]string{"Idempotency-Key": "bk-" + uuid.NewString()} }

	const base = "/api/v1/admin/backups"

	// Reading: backups:read, which admins and superadmins have.
	s.expect(s.do("GET", base, "", nil), 401, "unauthenticated")
	s.expect(s.do("GET", base, cust, nil), 403, "")
	s.expect(s.do("GET", base, support, nil), 403, "forbidden")
	s.expect(s.do("GET", base+"/operations", support, nil), 403, "forbidden")
	r := s.do("GET", base, adm, nil)
	s.expect(r, 200, "")
	if r.data()["runner"] != nil {
		t.Fatalf("a runner before any heartbeat: %s", r.raw)
	}
	database := r.data()["database"].(string)
	s.expect(s.do("GET", base, boss, nil), 200, "")

	// Destinations: backups:manage; the secret key goes in and never out.
	dest := map[string]any{
		"name": "RouteS3", "provider": "garage", "endpoint": "https://s3.example.test", "bucket": "routevpn-backups",
		"prefix": "core", "region": "garage", "access_key_id": "GKexample", "secret_access_key": "garage-secret-key-0123", "enabled": true,
	}
	s.expect(s.doH("POST", base+"/destinations", "", dest, idem()), 401, "unauthenticated")
	s.expect(s.doH("POST", base+"/destinations", support, dest, idem()), 403, "forbidden")
	r2 := map[string]any{}
	for k, v := range dest {
		r2[k] = v
	}
	r2["name"], r2["provider"], r2["endpoint"], r2["region"] = "R2", "cloudflare_r2", "http://acct.r2.cloudflarestorage.com", "auto"
	s.expect(s.doH("POST", base+"/destinations", adm, r2, idem()), 422, "validation_failed")
	r = s.doH("POST", base+"/destinations", adm, dest, idem())
	s.expect(r, 201, "")
	destID := r.data()["id"].(string)
	if strings.Contains(r.raw, "garage-secret-key-0123") {
		t.Fatalf("the secret key came back: %s", r.raw)
	}
	var sealed []byte
	if err := owner.QueryRow(ctx, `SELECT secret_sealed FROM backup_destinations WHERE id = $1`, destID).Scan(&sealed); err != nil ||
		strings.Contains(string(sealed), "garage-secret-key-0123") {
		t.Fatalf("the secret key is not sealed: %v", err)
	}
	s.expect(s.doH("POST", base+"/destinations", boss, dest, idem()), 409, "conflict")

	// Without a runner nothing is queued.
	s.expect(s.doH("POST", base+"/operations", adm, map[string]any{"kind": "backup_logical"}, idem()), 409, "conflict")

	// A runner that reports, with an encrypted dump on the host.
	if _, err := owner.Exec(ctx, `INSERT INTO backup_runner_state (heartbeat_at, hostname, runner_version, inventory)
		VALUES (now(), 'db1', '1', '{"logical":[{"name":"routevpn-20261216T034500Z","bytes":1000,"encrypted":true,"modified_at":"2026-12-16T03:45:10Z"}],"base":[]}')`); err != nil {
		t.Fatal(err)
	}
	s.expect(s.doH("POST", base+"/operations", support, map[string]any{"kind": "backup_logical"}, idem()), 403, "forbidden")
	s.expect(s.doH("POST", base+"/operations", adm, map[string]any{"kind": "restore_logical"}, idem()), 422, "validation_failed")
	s.expect(s.doH("POST", base+"/operations", adm, map[string]any{"kind": "destination_test"}, idem()), 422, "validation_failed")
	r = s.doH("POST", base+"/operations", adm, map[string]any{"kind": "backup_logical"}, idem())
	s.expect(r, 202, "")
	opID := r.data()["id"].(string)
	if r.data()["status"] != "queued" {
		t.Fatalf("operation: %s", r.raw)
	}
	s.expect(s.doH("POST", base+"/operations", adm, map[string]any{"kind": "destination_test", "destination_id": destID}, idem()), 202, "")
	s.expect(s.do("POST", base+"/operations/"+opID+"/cancel", cust, nil), 403, "")
	r = s.do("POST", base+"/operations/"+opID+"/cancel", adm, nil)
	s.expect(r, 200, "")
	if r.data()["status"] != "cancelled" {
		t.Fatalf("cancel: %s", r.raw)
	}
	s.expect(s.do("POST", base+"/operations/"+opID+"/cancel", adm, nil), 409, "conflict")
	s.expect(s.do("GET", base+"/operations/"+uuid.NewString(), adm, nil), 404, "not_found")

	// The schedule: backups:manage, with the version it was read at.
	settings := s.do("GET", base, adm, nil).data()["settings"].(map[string]any)
	body := map[string]any{"logical_keep_days": 21, "pitr_keep_full": 3, "full_weekday": 6, "pitr_time": "01:30",
		"prune_time": "02:15", "logical_time": "03:00", "offsite_time": "04:00", "offsite_wal_minutes": 10, "base_version": settings["version"]}
	s.expect(s.do("PUT", base+"/settings", support, body), 403, "forbidden")
	bad := map[string]any{}
	for k, v := range body {
		bad[k] = v
	}
	bad["pitr_time"], bad["offsite_wal_minutes"] = "25:00", 0
	s.expect(s.do("PUT", base+"/settings", adm, bad), 422, "validation_failed")
	r = s.do("PUT", base+"/settings", adm, body)
	s.expect(r, 200, "")
	if r.data()["logical_keep_days"] != float64(21) || r.data()["version"] != float64(2) {
		t.Fatalf("settings: %s", r.raw)
	}
	s.expect(s.do("PUT", base+"/settings", adm, body), 409, "conflict")

	// A restore: backups:restore, the database's name, the key the dump
	// needs, the password and a fresh authenticator code.
	restore := map[string]any{
		"method": "logical", "source": "local", "dump": "routevpn-20261216T034500Z", "reason": "drill",
		"confirm_database": database, "password": pw, "code": "000000",
		"age_identity": "AGE-SECRET-KEY-1" + strings.Repeat("Q", 58),
	}
	s.expect(s.do("POST", base+"/restores", "", restore), 401, "unauthenticated")
	s.expect(s.do("POST", base+"/restores", support, restore), 403, "forbidden")
	without := func(k string) map[string]any {
		m := map[string]any{}
		for kk, v := range restore {
			if kk != k {
				m[kk] = v
			}
		}
		return m
	}
	s.expect(s.do("POST", base+"/restores", boss, without("reason")), 422, "validation_failed")
	s.expect(s.do("POST", base+"/restores", boss, without("age_identity")), 422, "validation_failed")
	wrongDB := without("confirm_database")
	wrongDB["confirm_database"] = database + "x"
	s.expect(s.do("POST", base+"/restores", boss, wrongDB), 422, "validation_failed")
	other := without("dump")
	other["dump"] = "routevpn-20200101T000000Z"
	s.expect(s.do("POST", base+"/restores", boss, other), 422, "validation_failed")
	wrongPW := without("password")
	wrongPW["password"] = "not the password"
	s.expect(s.do("POST", base+"/restores", boss, wrongPW), 401, "")
	s.expect(s.do("POST", base+"/restores", boss, restore), 401, "invalid_mfa_code")
	var n int
	if err := owner.QueryRow(ctx, `SELECT count(*) FROM backup_operations WHERE kind LIKE 'restore_%'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("a refused restore was queued: %d %v", n, err)
	}
	// The enrolment used this step's code; the next step's is accepted.
	restore["code"] = auth.TOTPCode(bossSecret, time.Now().Add(30*time.Second))
	r = s.do("POST", base+"/restores", boss, restore)
	s.expect(r, 202, "")
	restoreID := r.data()["id"].(string)
	if strings.Contains(r.raw, "AGE-SECRET-KEY") || r.data()["reason"] != "drill" {
		t.Fatalf("restore: %s", r.raw)
	}
	var stored []byte
	if err := owner.QueryRow(ctx, `SELECT secret_sealed FROM backup_operations WHERE id = $1`, restoreID).Scan(&stored); err != nil ||
		len(stored) == 0 || strings.Contains(string(stored), "AGE-SECRET-KEY") {
		t.Fatalf("the identity is not sealed: %v", err)
	}
	if err := owner.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action = 'backups.restore_requested' AND target_id = $1`, restoreID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("restore audit: %d %v", n, err)
	}
	// One restore at a time.
	restore["code"] = auth.TOTPCode(bossSecret, time.Now().Add(60*time.Second))
	s.expect(s.do("POST", base+"/restores", boss, restore), 409, "conflict")
	// Cancelling it wipes the key.
	s.expect(s.do("POST", base+"/operations/"+restoreID+"/cancel", adm, nil), 200, "")
	if err := owner.QueryRow(ctx, `SELECT count(*) FROM backup_operations WHERE id = $1 AND secret_sealed IS NULL`, restoreID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("the key outlived the cancellation: %d %v", n, err)
	}

	// A test restore: backups:restore, the key the dump needs, the
	// password and a fresh code; no database name, nothing is replaced.
	verify := map[string]any{"source": "local", "dump": "routevpn-20261216T034500Z", "password": pw, "code": "000000",
		"age_identity": "AGE-SECRET-KEY-1" + strings.Repeat("Q", 58)}
	s.expect(s.do("POST", base+"/verifications", "", verify), 401, "unauthenticated")
	s.expect(s.do("POST", base+"/verifications", support, verify), 403, "forbidden")
	s.expect(s.do("POST", base+"/verifications", cust, verify), 403, "")
	noKey := map[string]any{"source": "local", "dump": "routevpn-20261216T034500Z", "password": pw, "code": "000000"}
	s.expect(s.do("POST", base+"/verifications", adm, noKey), 422, "validation_failed")
	s.expect(s.do("POST", base+"/verifications", adm, map[string]any{"source": "local", "dump": "routevpn-20261216T034500Z"}), 422, "validation_failed")
	extra := map[string]any{"confirm_database": database}
	for k, v := range verify {
		extra[k] = v
	}
	s.expect(s.do("POST", base+"/verifications", adm, extra), 422, "validation_failed")
	s.expect(s.do("POST", base+"/verifications", adm, verify), 401, "invalid_mfa_code")
	verify["code"] = auth.TOTPCode(admSecret, time.Now().Add(30*time.Second))
	r = s.do("POST", base+"/verifications", adm, verify)
	s.expect(r, 202, "")
	verifyID := r.data()["id"].(string)
	if strings.Contains(r.raw, "AGE-SECRET-KEY") || r.data()["kind"] != "verify_logical" {
		t.Fatalf("test restore: %s", r.raw)
	}
	if err := owner.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action = 'backups.verify_requested' AND target_id = $1`, verifyID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("test restore audit: %d %v", n, err)
	}
	verify["code"] = auth.TOTPCode(admSecret, time.Now().Add(60*time.Second))
	s.expect(s.do("POST", base+"/verifications", adm, verify), 409, "conflict")
	if r = s.do("GET", base, adm, nil); r.data()["last_verified"] != nil {
		t.Fatalf("last verified before any success: %s", r.raw)
	}
	s.expect(s.do("POST", base+"/operations/"+verifyID+"/cancel", adm, nil), 200, "")

	// Deleting a destination: backups:manage.
	s.expect(s.do("DELETE", base+"/destinations/"+destID, support, nil), 403, "forbidden")
	s.expect(s.do("DELETE", base+"/destinations/"+destID, adm, nil), 204, "")
	s.expect(s.do("DELETE", base+"/destinations/"+destID, adm, nil), 404, "not_found")
}
