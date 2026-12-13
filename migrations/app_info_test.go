package migrations_test

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
)

// TestAppInfoConstraints: migration 00037 seeds the one app_info row,
// grants app:read and app:write to superadmin and admin only, and its
// CHECKs refuse values the application must never store.
func TestAppInfoConstraints(t *testing.T) {
	pool, appURL := dbtest.NewMigratedPool(t)
	ctx := context.Background()

	var name, company string
	var generation int64
	var others int
	if err := pool.QueryRow(ctx, `SELECT name, generation, company,
		num_nonnulls(renew_url, support_url, faq_url, privacy_url, terms_url, website_url, tagline_en, tagline_bn, updated_at, updated_by)
		FROM app_info`).Scan(&name, &generation, &company, &others); err != nil {
		t.Fatalf("seeded row: %v", err)
	}
	if name != "default" || generation != 1 || company != "Route Technologies" || others != 0 {
		t.Fatalf("seeded row: %s %d %q, %d other values set", name, generation, company, others)
	}

	rows, err := pool.Query(ctx, `SELECT r.name, array_agg(rp.permission ORDER BY rp.permission)
		FROM role_permissions rp JOIN roles r ON r.id = rp.role_id
		WHERE rp.permission LIKE 'app:%' GROUP BY r.name ORDER BY r.name`)
	if err != nil {
		t.Fatal(err)
	}
	granted := map[string]string{}
	for rows.Next() {
		var role string
		var perms []string
		if err := rows.Scan(&role, &perms); err != nil {
			t.Fatal(err)
		}
		granted[role] = strings.Join(perms, ",")
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(granted) != 2 || granted["superadmin"] != "app:read,app:write" || granted["admin"] != "app:read,app:write" {
		t.Fatalf("app permissions granted to %v", granted)
	}

	set := func(col, val string) string {
		return `UPDATE app_info SET ` + col + ` = ` + val + ` WHERE name = 'default'`
	}
	long := func(n int) string {
		return `'https://routevpn.example/' || repeat('a', ` + strconv.Itoa(n-len("https://routevpn.example/")) + `)`
	}
	bad := map[string]string{
		"http link":            set("renew_url", `'http://routevpn.example/'`),
		"upper-case scheme":    set("support_url", `'HTTPS://routevpn.example/'`),
		"link with a space":    set("faq_url", `'https://routevpn.example/a b'`),
		"non-ASCII link":       set("privacy_url", `'https://bücher.example/'`),
		"empty link":           set("terms_url", `''`),
		"link of 2049 bytes":   set("website_url", long(2049)),
		"empty tagline":        set("tagline_en", `''`),
		"tagline of 161 chars": set("tagline_bn", `repeat('ক', 161)`),
		"tagline on two lines": set("tagline_en", `E'one\ntwo'`),
		"tagline with a tab":   set("tagline_bn", `E'a\tb'`),
		"line separator":       set("tagline_en", `'a' || chr(8232) || 'b'`),
		"company of 101 chars": set("company", `repeat('x', 101)`),
		"company C1 control":   set("company", `'a' || chr(133) || 'b'`),
		"generation zero":      set("generation", `0`),
		"saved without a time": set("generation", `2`),
		"bad name":             `UPDATE app_info SET name = 'Default' WHERE name = 'default'`,
	}
	owner := dbtest.OwnerPool(t, appURL)
	for what, q := range bad {
		_, err := pool.Exec(ctx, q)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || !strings.HasPrefix(pgErr.Code, "23") {
			t.Errorf("%s: want an integrity-constraint violation, got %v", what, err)
		}
	}
	// The same shapes with valid values are accepted, so each case above
	// fails on the rule it names.
	for what, q := range map[string]string{
		"link of 2048 bytes":   set("website_url", long(2048)),
		"Bengali with ZWJ":     set("tagline_bn", `'র' || chr(8205) || '্যাব'`),
		"tagline of 160 chars": set("tagline_en", `repeat('ক', 160)`),
		"company of 100 chars": set("company", `repeat('x', 100)`),
		"a save":               set("generation", `2, updated_at = now()`),
	} {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatalf("valid %s rejected: %v", what, err)
		}
	}
	// The editor's account going away clears updated_by only.
	var userID string
	if err := owner.QueryRow(ctx, `INSERT INTO users (email, password_hash) VALUES ('editor@example.com', '!') RETURNING id`).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE app_info SET updated_by = $1`, userID); err != nil {
		t.Fatal(err)
	}
	if _, err := owner.Exec(ctx, `DELETE FROM users WHERE id = $1`, userID); err != nil {
		t.Fatal(err)
	}
	var updatedBy *string
	if err := pool.QueryRow(ctx, `SELECT updated_by::text FROM app_info`).Scan(&updatedBy); err != nil || updatedBy != nil {
		t.Fatalf("updated_by after the account was deleted: %v %v", updatedBy, err)
	}
}
