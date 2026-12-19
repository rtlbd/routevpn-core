//go:build e2e

// Package backups tests the dashboard's backups end to end (ADR-0042): the
// admin API queues an operation, scripts/backup-runner.sh (run here once per
// step, as root) carries it out against the compose stack and an
// S3-compatible server, and the API shows the result. A test restore checks
// the off-host copy in a scratch database; the last step restores the
// database from it.
//
//	ROUTEVPN_BACKUPS_RUNNER_TEST=1 \
//	ROUTEVPN_E2E_BASE_URL=http://127.0.0.1:8080 \
//	ROUTEVPN_E2E_ADMIN_EMAIL=... ROUTEVPN_E2E_ADMIN_PASSWORD=... \
//	ROUTEVPN_BACKUPS_S3_ENDPOINT=http://s3:9000 ROUTEVPN_BACKUPS_S3_BUCKET=... \
//	ROUTEVPN_BACKUPS_S3_PREFIX=... [ROUTEVPN_BACKUPS_S3_REGION=us-east-1] OFFSITE_S3_ACCESS_KEY_ID=... OFFSITE_S3_SECRET_ACCESS_KEY=... \
//	AGE_IDENTITY_FILE=... BACKUP_AGE_RECIPIENT=... BACKUP_DIR=... BACKUP_RUNNER_RUN_DIR=... \
//	BACKUP_RUNNER_STATE_DIR=... BACKUP_RUNNER_OFFSITE_STATE_DIR=... \
//	go test -tags e2e -count=1 -v ./tests/backups/
//
// The superadmin must not have 2FA yet (a fresh stack). The runner's other
// settings (COMPOSE_PROJECT_NAME, OFFSITE_DOCKER_NETWORK, ...) come from the
// environment, as on a host from /etc/routevpn/backup.env. It replaces the
// stack's database: never point it at one that matters.
// .github/workflows/backups.yml runs it.
package backups

import (
	"bytes"
	"encoding/base32"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rtlbd/routevpn-core/internal/auth"
)

type response struct {
	status int
	body   map[string]any
	raw    string
}

func (r response) data() map[string]any {
	d, _ := r.body["data"].(map[string]any)
	return d
}

func (r response) code() string {
	e, _ := r.body["error"].(map[string]any)
	c, _ := e["code"].(string)
	return c
}

type suite struct {
	t      *testing.T
	base   string
	root   string
	token  string
	client *http.Client
}

func env(t *testing.T, name string) string {
	t.Helper()
	v := os.Getenv(name)
	if v == "" {
		t.Fatalf("%s is not set", name)
	}
	return v
}

func (s *suite) call(method, path string, body any) response {
	s.t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			s.t.Fatal(err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, s.base+path, rd)
	if err != nil {
		s.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if s.token != "" {
		req.Header.Set("Authorization", "Bearer "+s.token)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	out := response{status: resp.StatusCode, raw: string(b)}
	if len(b) > 0 && strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
		if err := json.Unmarshal(b, &out.body); err != nil {
			s.t.Fatalf("%s %s: not JSON: %s", method, path, b)
		}
	}
	return out
}

func (s *suite) must(r response, status int, code string) response {
	s.t.Helper()
	if r.status != status || (code != "" && r.code() != code) {
		s.t.Fatalf("got %d %s; want %d %s", r.status, r.raw, status, code)
	}
	return r
}

// runnerEnv is this process's environment without passwords, secrets and
// tokens, as NAME=value arguments.
func runnerEnv() []string {
	var out []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		upper := strings.ToUpper(name)
		if strings.Contains(upper, "PASSWORD") || strings.Contains(upper, "SECRET") || strings.Contains(upper, "TOKEN") ||
			!validEnvName(name) {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func validEnvName(name string) bool {
	for i, c := range name {
		if !(c == '_' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || i > 0 && c >= '0' && c <= '9') {
			return false
		}
	}
	return name != ""
}

// asRoot runs a command as root, as the runner is: what it writes (umask
// 077) only root can read.
func asRoot(args ...string) ([]byte, error) {
	if os.Geteuid() != 0 {
		args = append([]string{"sudo", "--"}, args...)
	}
	return exec.Command(args[0], args[1:]...).Output()
}

// runner runs scripts/backup-runner.sh once, as root.
func (s *suite) runner() string {
	s.t.Helper()
	args := []string{"scripts/backup-runner.sh", "once"}
	if os.Geteuid() != 0 {
		// sudo resets the environment, and a policy may refuse to keep it
		// (--preserve-env is refused on GitHub's runners): pass it to env as
		// arguments, PATH for age and docker included. Passwords, secrets and
		// tokens stay out of the command line; the runner needs none of them.
		args = append(append([]string{"sudo", "env"}, runnerEnv()...), args...)
	}
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = s.root
	out, err := cmd.CombinedOutput()
	s.t.Logf("backup-runner:\n%s", out)
	if err != nil {
		s.t.Fatalf("backup-runner: %v", err)
	}
	return string(out)
}

// sql runs a query as the database owner.
func (s *suite) sql(q string) string {
	s.t.Helper()
	cmd := exec.Command("docker", "compose", "exec", "-T", "postgres", "sh", "-c",
		`psql -X -At -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$POSTGRES_DB" -c "$1"`, "--", q)
	cmd.Dir = s.root
	out, err := cmd.CombinedOutput()
	if err != nil {
		s.t.Fatalf("psql %q: %v: %s", q, err, out)
	}
	return strings.TrimSpace(string(out))
}

// operation queues one and runs the runner; it returns the finished operation.
func (s *suite) operation(body map[string]any) map[string]any {
	s.t.Helper()
	op := s.must(s.call("POST", "/api/v1/admin/backups/operations", body), 202, "").data()
	if op["status"] != "queued" {
		s.t.Fatalf("queued operation: %v", op)
	}
	s.runner()
	return s.finished(op["id"].(string))
}

func (s *suite) finished(id string) map[string]any {
	s.t.Helper()
	op := s.must(s.call("GET", "/api/v1/admin/backups/operations/"+id, nil), 200, "").data()
	if op["status"] != "succeeded" {
		s.t.Fatalf("operation %s: %v", id, op)
	}
	return op
}

// nextStep waits for the next TOTP step: a code is accepted once.
func nextStep() {
	now := time.Now()
	time.Sleep(now.Truncate(30 * time.Second).Add(31 * time.Second).Sub(now))
}

func TestBackupRunner(t *testing.T) {
	if os.Getenv("ROUTEVPN_BACKUPS_RUNNER_TEST") != "1" {
		t.Skip("ROUTEVPN_BACKUPS_RUNNER_TEST is not 1 (the test replaces the stack's database)")
	}
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	s := &suite{t: t, base: strings.TrimRight(env(t, "ROUTEVPN_E2E_BASE_URL"), "/"), root: root,
		client: &http.Client{Timeout: 30 * time.Second}}
	email, password := env(t, "ROUTEVPN_E2E_ADMIN_EMAIL"), env(t, "ROUTEVPN_E2E_ADMIN_PASSWORD")
	identity, err := os.ReadFile(env(t, "AGE_IDENTITY_FILE"))
	if err != nil {
		t.Fatal(err)
	}
	var ageKey string
	for _, l := range strings.Split(string(identity), "\n") {
		if strings.HasPrefix(l, "AGE-SECRET-KEY-") {
			ageKey = strings.TrimSpace(l)
		}
	}

	// A superadmin with 2FA.
	login := s.must(s.call("POST", "/api/v1/auth/login", map[string]string{"email": email, "password": password}), 200, "").data()
	if login["mfa_required"] == true {
		t.Skip("the superadmin already has 2FA (stack reused); run against a fresh stack")
	}
	s.token = login["tokens"].(map[string]any)["access_token"].(string)
	setup := s.must(s.call("POST", "/api/v1/profile/2fa/setup", nil), 200, "").data()
	secret, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(setup["secret"].(string))
	if err != nil {
		t.Fatal(err)
	}
	s.must(s.call("POST", "/api/v1/profile/2fa/enable", map[string]string{"password": password, "code": auth.TOTPCode(secret, time.Now())}), 200, "")

	// Without a heartbeat nothing can be queued.
	s.must(s.call("POST", "/api/v1/admin/backups/operations", map[string]any{"kind": "backup_logical"}), 409, "")

	// A stand-in for systemctl: the schedule's drop-ins are written into a
	// directory of the test's and the calls are recorded.
	// The runner writes here as root: removed the same way.
	work, err := os.MkdirTemp("", "backup-runner-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if out, err := asRoot("rm", "-rf", "--", work); err != nil {
			t.Errorf("removing %s: %v: %s", work, err, out)
		}
	})
	if err := os.Chmod(work, 0o755); err != nil {
		t.Fatal(err)
	}
	systemctl := filepath.Join(work, "systemctl")
	if err := os.WriteFile(systemctl, []byte("#!/bin/sh\necho \"$*\" >> "+work+"/systemctl.log\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BACKUP_RUNNER_SYSTEMCTL", systemctl)
	t.Setenv("ROUTEVPN_SYSTEMD_DIR", filepath.Join(work, "systemd"))

	out := s.runner()
	if strings.Contains(out, "refused") {
		t.Fatalf("runner refused something: %s", out)
	}
	overview := s.must(s.call("GET", "/api/v1/admin/backups", nil), 200, "").data()
	runner, _ := overview["runner"].(map[string]any)
	if runner == nil || runner["online"] != true || runner["age_recipient"] != os.Getenv("BACKUP_AGE_RECIPIENT") {
		t.Fatalf("runner after a heartbeat: %v", runner)
	}
	settings := overview["settings"].(map[string]any)
	if fmt.Sprint(runner["settings_version"]) != fmt.Sprint(settings["version"]) || runner["settings_error"] != nil {
		t.Fatalf("settings not applied: runner %v, settings %v", runner, settings)
	}
	database := overview["database"].(string)

	// The schedule: a change reaches the timers' drop-ins.
	settings["base_version"] = settings["version"]
	settings["full_weekday"] = 3
	settings["pitr_time"] = "01:10"
	settings["logical_keep_days"] = 9
	settings["offsite_wal_minutes"] = 7
	for _, k := range []string{"version", "updated_at", "updated_by"} {
		delete(settings, k)
	}
	s.must(s.call("PUT", "/api/v1/admin/backups/settings", settings), 200, "")
	s.runner()
	for unit, want := range map[string]string{
		"routevpn-pitr-full.timer":        "OnCalendar=Wed *-*-* 01:10:00",
		"routevpn-pitr-incremental.timer": "OnCalendar=Sun,Mon,Tue,Thu,Fri,Sat *-*-* 01:10:00",
		"routevpn-backup.service":         "BACKUP_KEEP_DAYS=9 scripts/backup.sh",
		"routevpn-offsite-wal.timer":      "OnCalendar=*:0/7",
	} {
		b, err := asRoot("cat", filepath.Join(work, "systemd", unit+".d", "50-dashboard.conf"))
		if err != nil || !strings.Contains(string(b), want) {
			t.Fatalf("%s drop-in: %v %q; want %q", unit, err, b, want)
		}
	}
	if b, _ := asRoot("cat", filepath.Join(work, "systemctl.log")); !strings.HasPrefix(string(b), "daemon-reload\ntry-restart ") {
		t.Fatalf("systemctl calls: %q", b)
	}
	runner = s.must(s.call("GET", "/api/v1/admin/backups", nil), 200, "").data()["runner"].(map[string]any)
	if fmt.Sprint(runner["settings_version"]) != "2" || runner["settings_error"] != nil {
		t.Fatalf("settings version 2 not applied: %v", runner)
	}

	// A destination (our own Garage-style S3) and its connection test. The
	// region is the one the test server checks signatures against (Garage's
	// own default is "garage").
	region := os.Getenv("ROUTEVPN_BACKUPS_S3_REGION")
	if region == "" {
		region = "us-east-1"
	}
	dest := s.must(s.call("POST", "/api/v1/admin/backups/destinations", map[string]any{
		"name": "RouteS3 test", "provider": "garage", "endpoint": env(t, "ROUTEVPN_BACKUPS_S3_ENDPOINT"),
		"bucket": env(t, "ROUTEVPN_BACKUPS_S3_BUCKET"), "prefix": env(t, "ROUTEVPN_BACKUPS_S3_PREFIX"), "region": region,
		"access_key_id": env(t, "OFFSITE_S3_ACCESS_KEY_ID"), "secret_access_key": env(t, "OFFSITE_S3_SECRET_ACCESS_KEY"), "enabled": true,
	}), 201, "").data()
	destID := dest["id"].(string)
	if _, leaked := dest["secret_access_key"]; leaked {
		t.Fatal("the secret key is returned")
	}
	op := s.operation(map[string]any{"kind": "destination_test", "destination_id": destID})
	if r, _ := op["result"].(map[string]any); r == nil || r["bytes"] == nil {
		t.Fatalf("destination test result: %v", op)
	}

	// Write A, a logical dump, a copy to the destination; write B.
	s.sql("CREATE TABLE ci_runner_marker (v text PRIMARY KEY)")
	s.sql("INSERT INTO ci_runner_marker VALUES ('A')")
	dumpOp := s.operation(map[string]any{"kind": "backup_logical"})
	inv := s.must(s.call("GET", "/api/v1/admin/backups", nil), 200, "").data()["runner"].(map[string]any)["inventory"].(map[string]any)
	logical, _ := inv["logical"].([]any)
	if len(logical) == 0 {
		t.Fatalf("inventory after a dump: %v", inv)
	}
	op = s.operation(map[string]any{"kind": "offsite_copy", "destination_id": destID})
	if n := s.sql("SELECT count(*) FROM backup_runs WHERE kind = 'offsite' AND destination_id = '" + destID + "'"); n == "0" {
		t.Fatalf("the copy was not recorded for the destination: %v", op)
	}
	op = s.operation(map[string]any{"kind": "destination_list", "destination_id": destID})
	listed := op["result"].(map[string]any)["logical"].([]any)
	if len(listed) == 0 {
		t.Fatalf("destination list: %v", op)
	}
	dump := listed[0].(string)
	s.sql("INSERT INTO ci_runner_marker VALUES ('B')")

	// A test restore of the copy: into a scratch database that is dropped
	// afterwards; the database and the services are not touched.
	verify := map[string]any{"source": "destination", "destination_id": destID, "dump": dump, "password": password,
		"code": "000000", "age_identity": ageKey}
	s.must(s.call("POST", "/api/v1/admin/backups/verifications", verify), 401, "")
	nextStep()
	verify["code"] = auth.TOTPCode(secret, time.Now())
	verifyID := s.must(s.call("POST", "/api/v1/admin/backups/verifications", verify), 202, "").data()["id"].(string)
	if out := s.runner(); !strings.Contains(out, verifyID+": verify_logical succeeded") {
		t.Fatalf("test restore: %s", out)
	}
	op = s.finished(verifyID)
	res, _ := op["result"].(map[string]any)
	counts, _ := res["row_counts"].(map[string]any)
	if res == nil || res["dump"] != dump || counts == nil || counts["users"] == nil || res["migrated_to"] == nil ||
		res["audit_entries"] == nil || fmt.Sprint(res["audit_entries"]) != fmt.Sprint(counts["audit_logs"]) {
		t.Fatalf("test restore result: %v", op)
	}
	if n := s.sql("SELECT count(*) FROM pg_database WHERE datname = 'routevpn_verify'"); n != "0" {
		t.Fatal("the scratch database was not dropped")
	}
	if got := s.sql("SELECT string_agg(v, ',' ORDER BY v) FROM ci_runner_marker"); got != "A,B" {
		t.Fatalf("markers after the test restore: %q", got)
	}
	if n := s.sql("SELECT count(*) FROM backup_operations WHERE id = '" + verifyID + "' AND secret_sealed IS NOT NULL"); n != "0" {
		t.Fatal("the identity outlived the test restore")
	}
	lv, _ := s.must(s.call("GET", "/api/v1/admin/backups", nil), 200, "").data()["last_verified"].(map[string]any)
	if lv == nil || lv["id"] != verifyID {
		t.Fatalf("last verified: %v", lv)
	}

	// A restore needs the step-up and the database's name.
	restore := map[string]any{
		"method": "logical", "source": "destination", "destination_id": destID, "dump": dump,
		"reason": "runner test", "confirm_database": "not-" + database, "password": password,
		"code": "000000", "age_identity": ageKey,
	}
	s.must(s.call("POST", "/api/v1/admin/backups/restores", restore), 422, "")
	restore["confirm_database"] = database
	s.must(s.call("POST", "/api/v1/admin/backups/restores", restore), 401, "")
	nextStep()
	restore["code"] = auth.TOTPCode(secret, time.Now())
	queued := s.must(s.call("POST", "/api/v1/admin/backups/restores", restore), 202, "").data()
	restoreID := queued["id"].(string)
	if n := s.sql("SELECT count(*) FROM backup_operations WHERE id = '" + restoreID + "' AND secret_sealed IS NOT NULL"); n != "1" {
		t.Fatal("the identity is not sealed with the operation")
	}

	out = s.runner()
	if !strings.Contains(out, restoreID+": restore_logical succeeded") {
		t.Fatalf("restore: %s", out)
	}
	// The API comes back with the restored database: A, not B.
	deadline := time.Now().Add(2 * time.Minute)
	for {
		if r := s.call("GET", "/api/v1/admin/backups", nil); r.status == 200 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the API did not come back after the restore")
		}
		time.Sleep(2 * time.Second)
	}
	if got := s.sql("SELECT string_agg(v, ',' ORDER BY v) FROM ci_runner_marker"); got != "A" {
		t.Fatalf("markers after the restore: %q", got)
	}
	op = s.finished(restoreID)
	// The dump holds its own operation as running; the runner writes back
	// that it succeeded.
	s.finished(dumpOp["id"].(string))
	if op["reason"] != "runner test" || op["requested_by_email"] != email {
		t.Fatalf("restore record: %v", op)
	}
	if n := s.sql("SELECT count(*) FROM backup_operations WHERE id = '" + restoreID + "' AND secret_sealed IS NOT NULL"); n != "0" {
		t.Fatal("the identity outlived the restore")
	}
	if n := s.sql("SELECT count(*) FROM audit_logs WHERE action = 'backups.restore_finished' AND target_id = '" + restoreID + "'"); n != "1" {
		t.Fatalf("restore audit entries: %s", n)
	}
	// The database the restore replaced is kept.
	if n := s.sql("SELECT count(*) FROM pg_database WHERE datname LIKE 'routevpn_pre_restore_%'"); n == "0" {
		t.Fatal("the previous database was not kept")
	}
	// Nothing of the operation is left in the runner's tmpfs.
	left, err := asRoot("find", env(t, "BACKUP_RUNNER_RUN_DIR"), "-mindepth", "1", "-maxdepth", "1", "-name", "op-*")
	if err != nil || len(bytes.TrimSpace(left)) != 0 {
		t.Fatalf("left in the run directory: %v %s", err, left)
	}
}
