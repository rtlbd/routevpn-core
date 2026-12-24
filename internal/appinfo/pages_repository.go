package appinfo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/platform/database"
)

const pageColumns = `page, sections, generation, updated_at, updated_by`

func scanPage(row pgx.Row) (*Page, error) {
	var p Page
	var sections []byte
	if err := row.Scan(&p.Name, &sections, &p.Generation, &p.UpdatedAt, &p.UpdatedBy); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(sections, &p.Sections); err != nil {
		return nil, fmt.Errorf("sections of %s: %w", p.Name, err)
	}
	return &p, nil
}

func loadPage(ctx context.Context, db database.DBTX, name string) (*Page, error) {
	p, err := scanPage(db.QueryRow(ctx, `SELECT `+pageColumns+` FROM app_pages WHERE page = $1`, name))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrPageNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("appinfo: load page: %w", err)
	}
	return p, nil
}

func loadPages(ctx context.Context, db database.DBTX) ([]*Page, error) {
	rows, err := db.Query(ctx, `SELECT `+pageColumns+` FROM app_pages ORDER BY array_position($1::text[], page)`, PageNames)
	if err != nil {
		return nil, fmt.Errorf("appinfo: load pages: %w", err)
	}
	pages, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*Page, error) { return scanPage(row) })
	if err != nil {
		return nil, fmt.Errorf("appinfo: load pages: %w", err)
	}
	return pages, nil
}

// loadPageVersions returns the generation of every written page, without
// reading the texts.
func loadPageVersions(ctx context.Context, db database.DBTX) (map[string]int64, error) {
	rows, err := db.Query(ctx, `SELECT page, generation FROM app_pages WHERE sections <> '[]'`)
	if err != nil {
		return nil, fmt.Errorf("appinfo: page versions: %w", err)
	}
	versions := make(map[string]int64, len(PageNames))
	var name string
	var generation int64
	if _, err := pgx.ForEachRow(rows, []any{&name, &generation}, func() error {
		versions[name] = generation
		return nil
	}); err != nil {
		return nil, fmt.Errorf("appinfo: page versions: %w", err)
	}
	return versions, nil
}

// storePage writes sections as the generation after base by actor, if the
// stored generation is still base, and returns the stored page (ErrStale
// otherwise).
func storePage(ctx context.Context, tx pgx.Tx, name string, sections []Section, base int64, actor uuid.UUID) (*Page, error) {
	raw, err := json.Marshal(sections)
	if err != nil {
		return nil, fmt.Errorf("appinfo: store page: %w", err)
	}
	p, err := scanPage(tx.QueryRow(ctx, `
		UPDATE app_pages SET sections = $3, generation = generation + 1, updated_at = now(), updated_by = $4
		WHERE page = $1 AND generation = $2
		RETURNING `+pageColumns, name, base, raw, actor))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrStale
	}
	if err != nil {
		return nil, fmt.Errorf("appinfo: store page: %w", err)
	}
	return p, nil
}
