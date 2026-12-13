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
	tagline_en, tagline_bn, company, generation, updated_at, updated_by`

func scan(row pgx.Row) (*Record, error) {
	var r Record
	l, a := &r.Links, &r.About
	if err := row.Scan(&l.Renew, &l.Support, &l.FAQ, &l.Privacy, &l.Terms, &l.Website,
		&a.Tagline.EN, &a.Tagline.BN, &a.Company, &r.Generation, &r.UpdatedAt, &r.UpdatedBy); err != nil {
		return nil, err
	}
	return &r, nil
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
	r, err := scan(tx.QueryRow(ctx, `
		UPDATE app_info SET renew_url = $3, support_url = $4, faq_url = $5, privacy_url = $6, terms_url = $7, website_url = $8,
		                    tagline_en = $9, tagline_bn = $10, company = $11,
		                    generation = $12, updated_at = now(), updated_by = $13
		WHERE name = $1 AND generation = $2
		RETURNING `+columns,
		DefaultName, base, l.Renew, l.Support, l.FAQ, l.Privacy, l.Terms, l.Website,
		a.Tagline.EN, a.Tagline.BN, a.Company, generation, actor))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrStale
	}
	if err != nil {
		return nil, fmt.Errorf("appinfo: store: %w", err)
	}
	return r, nil
}
