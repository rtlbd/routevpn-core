package appinfo

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/platform/database"
)

const columns = `renew_url, support_url, faq_url, privacy_url, terms_url, website_url,
	tagline_en, tagline_bn, company, generation, updated_at, updated_by,
	notice_en, notice_bn, notice_url, notice_ends_at,
	banner_style, banner_icon, banner_country, banner_title_en, banner_title_bn,
	banner_text_en, banner_text_bn, banner_url, banner_ends_at,
	home_banner_style, home_banner_icon, home_banner_country, home_banner_title_en, home_banner_title_bn,
	home_banner_text_en, home_banner_text_bn, home_banner_url, home_banner_ends_at`

func scan(row pgx.Row) (*Record, error) {
	var r Record
	l, a := &r.Links, &r.About
	var n Notice
	var login, home bannerRow
	if err := row.Scan(&l.Renew, &l.Support, &l.FAQ, &l.Privacy, &l.Terms, &l.Website,
		&a.Tagline.EN, &a.Tagline.BN, &a.Company, &r.Generation, &r.UpdatedAt, &r.UpdatedBy,
		&n.Text.EN, &n.Text.BN, &n.URL, &n.EndsAt,
		&login.style, &login.Icon, &login.Country, &login.Title.EN, &login.Title.BN,
		&login.Text.EN, &login.Text.BN, &login.URL, &login.EndsAt,
		&home.style, &home.Icon, &home.Country, &home.Title.EN, &home.Title.BN,
		&home.Text.EN, &home.Text.BN, &home.URL, &home.EndsAt); err != nil {
		return nil, err
	}
	// app_info_notice_complete and app_info_(home_)banner_complete: nothing
	// else is set without a text or a style.
	if !n.Text.empty() {
		r.Login.Notice = &n
	}
	r.Login.Banner, r.Home.Banner = login.banner(), home.banner()
	return &r, nil
}

// bannerRow is a banner as stored: without a style there is none.
type bannerRow struct {
	Banner
	style *string
}

func newBannerRow(b *Banner) bannerRow {
	if b == nil {
		return bannerRow{}
	}
	return bannerRow{Banner: *b, style: &b.Style}
}

func (r bannerRow) banner() *Banner {
	if r.style == nil {
		return nil
	}
	r.Style = *r.style
	return &r.Banner
}

// Load returns the record the apps are served (one primary-key read), or
// nil when it does not exist.
func Load(ctx context.Context, db database.DBTX) (*Record, error) {
	r, err := scan(db.QueryRow(ctx, `SELECT `+columns+` FROM app_info WHERE name = $1`, DefaultName))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("appinfo: load: %w", err)
	}
	return r, nil
}

// lock serialises savers for the rest of tx.
func lock(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('app_info'))`); err != nil {
		return fmt.Errorf("appinfo: lock: %w", err)
	}
	return nil
}

// store writes c as generation by actor, if the stored generation is
// still base, and returns the stored record (ErrStale otherwise).
func store(ctx context.Context, tx pgx.Tx, c Content, base, generation int64, actor uuid.UUID) (*Record, error) {
	l, a := c.Links, c.About
	var n Notice
	if c.Login.Notice != nil {
		n = *c.Login.Notice
	}
	login, home := newBannerRow(c.Login.Banner), newBannerRow(c.Home.Banner)
	r, err := scan(tx.QueryRow(ctx, `
		UPDATE app_info SET renew_url = $3, support_url = $4, faq_url = $5, privacy_url = $6, terms_url = $7, website_url = $8,
		                    tagline_en = $9, tagline_bn = $10, company = $11,
		                    generation = $12, updated_at = now(), updated_by = $13,
		                    notice_en = $14, notice_bn = $15, notice_url = $16, notice_ends_at = $17,
		                    banner_style = $18, banner_icon = $19, banner_country = $20,
		                    banner_title_en = $21, banner_title_bn = $22, banner_text_en = $23, banner_text_bn = $24,
		                    banner_url = $25, banner_ends_at = $26,
		                    home_banner_style = $27, home_banner_icon = $28, home_banner_country = $29,
		                    home_banner_title_en = $30, home_banner_title_bn = $31, home_banner_text_en = $32, home_banner_text_bn = $33,
		                    home_banner_url = $34, home_banner_ends_at = $35
		WHERE name = $1 AND generation = $2
		RETURNING `+columns,
		DefaultName, base, l.Renew, l.Support, l.FAQ, l.Privacy, l.Terms, l.Website,
		a.Tagline.EN, a.Tagline.BN, a.Company, generation, actor,
		n.Text.EN, n.Text.BN, n.URL, n.EndsAt,
		login.style, login.Icon, login.Country, login.Title.EN, login.Title.BN, login.Text.EN, login.Text.BN, login.URL, login.EndsAt,
		home.style, home.Icon, home.Country, home.Title.EN, home.Title.BN, home.Text.EN, home.Text.BN, home.URL, home.EndsAt))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrStale
	}
	if err != nil {
		return nil, fmt.Errorf("appinfo: store: %w", err)
	}
	return r, nil
}
