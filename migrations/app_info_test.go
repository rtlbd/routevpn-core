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

// TestAppInfoLoginConstraints: the CHECKs of migration 00071 refuse a
// notice or banner the application must never store.
func TestAppInfoLoginConstraints(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	set := func(assignments string) string {
		return `UPDATE app_info SET ` + assignments + ` WHERE name = 'default'`
	}
	const banner = `banner_style = 'news', banner_title_en = 'Japan is live'`
	exec := func(q string) error {
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }() // every case starts from the seeded row
		_, err = tx.Exec(ctx, q)
		return err
	}
	for constraint, q := range map[string]string{
		"app_info_notice_en_valid":       set(`notice_en = repeat('x', 61)`),
		"app_info_notice_bn_valid":       set(`notice_bn = E'a\nb'`),
		"app_info_notice_url_valid":      set(`notice_en = 'x', notice_url = 'http://a.example'`),
		"app_info_notice_complete":       set(`notice_ends_at = now()`),
		"app_info_banner_style_valid":    set(`banner_style = 'red', banner_title_en = 'x'`),
		"app_info_banner_icon_valid":     set(banner + `, banner_icon = 'star'`),
		"app_info_banner_country_valid":  set(banner + `, banner_icon = 'flag', banner_country = 'jp'`),
		"app_info_banner_flag_country":   set(banner + `, banner_icon = 'flag'`),
		"app_info_banner_title_en_valid": set(`banner_style = 'news', banner_title_en = repeat('x', 31)`),
		"app_info_banner_title_bn_valid": set(banner + `, banner_title_bn = ''`),
		"app_info_banner_text_en_valid":  set(banner + `, banner_text_en = repeat('x', 61)`),
		"app_info_banner_text_bn_valid":  set(banner + `, banner_text_bn = 'a' || chr(8232)`),
		"app_info_banner_url_valid":      set(banner + `, banner_url = 'https://bücher.example/'`),
		"app_info_banner_complete":       set(`banner_style = 'news'`),
	} {
		var pgErr *pgconn.PgError
		if err := exec(q); !errors.As(err, &pgErr) || pgErr.ConstraintName != constraint {
			t.Errorf("%s: got %v", constraint, err)
		}
	}
	for what, q := range map[string]string{
		"notice in Bengali only": set(`notice_bn = repeat('ক', 60), notice_url = 'https://a.example/', notice_ends_at = now()`),
		"banner with a flag":     set(banner + `, banner_icon = 'flag', banner_country = 'JP', banner_text_bn = 'নতুন'`),
	} {
		if err := exec(q); err != nil {
			t.Errorf("valid %s rejected: %v", what, err)
		}
	}
}

// TestAppInfoHomeConstraints: the CHECKs of migration 00072 refuse a
// main-screen banner the application must never store, and leave the login
// screen's banner alone.
func TestAppInfoHomeConstraints(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	set := func(assignments string) string {
		return `UPDATE app_info SET ` + assignments + ` WHERE name = 'default'`
	}
	const banner = `home_banner_style = 'news', home_banner_title_en = 'Japan is live'`
	exec := func(q string) error {
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }() // every case starts from the seeded row
		_, err = tx.Exec(ctx, q)
		return err
	}
	for constraint, q := range map[string]string{
		"app_info_home_banner_style_valid":    set(`home_banner_style = 'red', home_banner_title_en = 'x'`),
		"app_info_home_banner_icon_valid":     set(banner + `, home_banner_icon = 'star'`),
		"app_info_home_banner_country_valid":  set(banner + `, home_banner_icon = 'flag', home_banner_country = 'jp'`),
		"app_info_home_banner_flag_country":   set(banner + `, home_banner_icon = 'flag'`),
		"app_info_home_banner_title_en_valid": set(`home_banner_style = 'news', home_banner_title_en = repeat('x', 31)`),
		"app_info_home_banner_title_bn_valid": set(banner + `, home_banner_title_bn = ''`),
		"app_info_home_banner_text_en_valid":  set(banner + `, home_banner_text_en = repeat('x', 61)`),
		"app_info_home_banner_text_bn_valid":  set(banner + `, home_banner_text_bn = 'a' || chr(8232)`),
		"app_info_home_banner_url_valid":      set(banner + `, home_banner_url = 'https://bücher.example/'`),
		"app_info_home_banner_complete":       set(`home_banner_style = 'news'`),
	} {
		var pgErr *pgconn.PgError
		if err := exec(q); !errors.As(err, &pgErr) || pgErr.ConstraintName != constraint {
			t.Errorf("%s: got %v", constraint, err)
		}
	}
	// Without a style no other value may be set.
	for column, value := range map[string]string{
		"home_banner_title_en": `'x'`, "home_banner_title_bn": `'x'`, "home_banner_text_en": `'x'`, "home_banner_text_bn": `'x'`,
		"home_banner_url": `'https://a.example/'`, "home_banner_ends_at": `now()`, "home_banner_icon": `'tag'`,
	} {
		var pgErr *pgconn.PgError
		if err := exec(set(column + ` = ` + value)); !errors.As(err, &pgErr) || pgErr.ConstraintName != "app_info_home_banner_complete" {
			t.Errorf("%s without a style: got %v", column, err)
		}
	}
	for what, q := range map[string]string{
		"banner with a flag": set(banner + `, home_banner_icon = 'flag', home_banner_country = 'JP', home_banner_text_bn = 'নতুন'`),
		"title in Bengali only, at the limits": set(`home_banner_style = 'offer', home_banner_title_bn = repeat('ক', 30),
			home_banner_text_en = repeat('x', 60), home_banner_url = 'https://a.example/', home_banner_ends_at = now()`),
		"both banners": set(banner + `, banner_style = 'offer', banner_title_en = 'Eid offer'`),
	} {
		if err := exec(q); err != nil {
			t.Errorf("valid %s rejected: %v", what, err)
		}
	}
}

// TestAppPagesConstraints: migration 00075 seeds the three pages and its
// CHECKs refuse what the application must never store.
func TestAppPagesConstraints(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	var seeded int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM app_pages WHERE sections = '[]' AND generation = 1 AND updated_at IS NULL
		AND page IN ('faq', 'privacy', 'terms')`).Scan(&seeded); err != nil || seeded != 3 {
		t.Fatalf("seeded pages: %d %v", seeded, err)
	}
	exec := func(assignments string) error {
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		_, err = tx.Exec(ctx, `UPDATE app_pages SET `+assignments+` WHERE page = 'faq'`)
		return err
	}
	const items = `sections = (SELECT jsonb_agg('{}'::jsonb) FROM generate_series(1, `
	for what, tc := range map[string][2]string{
		"unknown page":        {`page = 'about'`, "app_pages_page_valid"},
		"object":              {`sections = '{}'`, "app_pages_sections_valid"},
		"51 sections":         {items + `51))`, "app_pages_sections_valid"},
		"too large":           {`sections = jsonb_build_array(repeat('x', 600000))`, "app_pages_sections_size"},
		"generation zero":     {`generation = 0`, "app_pages_generation_positive"},
		"saved without a day": {`generation = 2`, "app_pages_saved_has_time"},
	} {
		var pgErr *pgconn.PgError
		if err := exec(tc[0]); !errors.As(err, &pgErr) || pgErr.ConstraintName != tc[1] {
			t.Errorf("%s: want %s, got %v", what, tc[1], err)
		}
	}
	if err := exec(items + `50)), generation = 2, updated_at = now()`); err != nil {
		t.Errorf("50 sections: %v", err)
	}
}
