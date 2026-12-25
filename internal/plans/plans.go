// Package plans owns subscription plans: duration, device limit, bandwidth
// limit, node tier and regions, and per-currency prices. Plans are archived,
// never deleted, and subscriptions copy their limits at activation, so editing
// a plan never changes an existing contract. Design: docs/modules/plans.md.
package plans

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// Status of a plan.
type Status string

// Plan statuses.
const (
	StatusActive   Status = "active"
	StatusArchived Status = "archived"
)

// Permissions used by this module (members of the admin catalogue).
const (
	PermRead  authctx.Permission = "plans:read"
	PermWrite authctx.Permission = "plans:write"
)

// Limits (mirrored by CHECK constraints in migration 00007).
const (
	MaxDurationDays = 3660
	MaxDeviceLimit  = 100
	maxRegions      = 50
	maxPrices       = 20
	maxAmountMinor  = 1_000_000_000_000
)

// Errors.
var (
	ErrNotFound  = errors.New("plans: plan not found")
	ErrCodeTaken = errors.New("plans: a plan with this code already exists")
	ErrForbidden = errors.New("plans: forbidden")
)

// Price is an amount in a currency's minor unit (cents, paisa), never a float.
type Price struct {
	Currency    string
	AmountMinor int64
}

// ResellerPrice is a plan's default price for resellers in one currency
// (migration 00027): what any reseller whose wallet is in that currency
// pays, unless the reseller has its own price for the plan.
type ResellerPrice struct {
	Currency       string
	WholesaleMinor int64
	// RetailMinor is a suggested retail price (nil: none).
	RetailMinor *int64
}

// Plan is a sellable entitlement definition.
type Plan struct {
	ID                  uuid.UUID
	Code                string
	Name                string
	Description         string
	Status              Status
	Public              bool
	DurationDays        int
	DeviceLimit         int
	BandwidthLimitBytes *int64 // nil = unlimited
	Tier                string
	AllowedRegions      []string // empty = every region
	SortOrder           int
	ArchivedAt          *time.Time
	Prices              []Price
	ResellerPrices      []ResellerPrice
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

var (
	codePattern     = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,49}$`)
	tierPattern     = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	regionPattern   = regexp.MustCompile(`^[a-z]{2}(-[a-z0-9]{1,16})?$`)
	currencyPattern = regexp.MustCompile(`^[A-Z]{3}$`)
)

// Fields is the editable content of a plan. In a Patch, nil means unchanged.
type Fields struct {
	Name                *string
	Description         *string
	Public              *bool
	DurationDays        *int
	DeviceLimit         *int
	BandwidthLimitBytes *int64
	ClearBandwidthLimit bool // set unlimited
	Tier                *string
	AllowedRegions      *[]string
	SortOrder           *int
	Prices              *[]Price
	ResellerPrices      *[]ResellerPrice
	Status              *Status
}

type fieldErrors []users.FieldError

func (f *fieldErrors) add(field, reason string) {
	*f = append(*f, users.FieldError{Field: field, Reason: reason})
}

func (f fieldErrors) err() error {
	if len(f) == 0 {
		return nil
	}
	return &users.ValidationError{Fields: f}
}

func cleanText(s string) string { return strings.TrimSpace(s) }

func hasControl(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) && r != '\n' }) >= 0
}

// normalise validates and normalises f in place.
func (f *Fields) normalise() error {
	var fe fieldErrors
	if f.Name != nil {
		v := cleanText(*f.Name)
		if v == "" || utf8.RuneCountInString(v) > 100 || hasControl(v) || strings.Contains(v, "\n") {
			fe.add("name", "must be 1-100 characters on one line")
		}
		f.Name = &v
	}
	if f.Description != nil {
		v := cleanText(*f.Description)
		if utf8.RuneCountInString(v) > 1000 || hasControl(v) {
			fe.add("description", "must be at most 1000 characters without control characters")
		}
		f.Description = &v
	}
	if f.DurationDays != nil && (*f.DurationDays < 1 || *f.DurationDays > MaxDurationDays) {
		fe.add("duration_days", fmt.Sprintf("must be 1-%d", MaxDurationDays))
	}
	if f.DeviceLimit != nil && (*f.DeviceLimit < 1 || *f.DeviceLimit > MaxDeviceLimit) {
		fe.add("device_limit", fmt.Sprintf("must be 1-%d", MaxDeviceLimit))
	}
	if f.BandwidthLimitBytes != nil && *f.BandwidthLimitBytes <= 0 {
		fe.add("bandwidth_limit_bytes", "must be positive, or null for unlimited")
	}
	if f.Tier != nil {
		v := strings.ToLower(cleanText(*f.Tier))
		if !tierPattern.MatchString(v) {
			fe.add("tier", "must be 1-32 lowercase letters, digits, '_' or '-', starting with a letter")
		}
		f.Tier = &v
	}
	if f.AllowedRegions != nil {
		out := make([]string, 0, len(*f.AllowedRegions))
		for _, r := range *f.AllowedRegions {
			r = strings.ToLower(cleanText(r))
			if !regionPattern.MatchString(r) {
				fe.add("allowed_regions", fmt.Sprintf("%q is not a region code such as \"sg\" or \"us-east\"", r))
				break
			}
			out = append(out, r)
		}
		slices.Sort(out)
		out = slices.Compact(out)
		if len(out) > maxRegions {
			fe.add("allowed_regions", fmt.Sprintf("must have at most %d entries", maxRegions))
		}
		f.AllowedRegions = &out
	}
	if f.SortOrder != nil && (*f.SortOrder < -1000 || *f.SortOrder > 1000) {
		fe.add("sort_order", "must be -1000 to 1000")
	}
	if f.Prices != nil {
		seen := map[string]bool{}
		out := make([]Price, 0, len(*f.Prices))
		for _, p := range *f.Prices {
			p.Currency = strings.ToUpper(cleanText(p.Currency))
			switch {
			case !currencyPattern.MatchString(p.Currency):
				fe.add("prices", fmt.Sprintf("%q is not an ISO 4217 currency code", p.Currency))
			case seen[p.Currency]:
				fe.add("prices", fmt.Sprintf("currency %s appears twice", p.Currency))
			case p.AmountMinor < 0 || p.AmountMinor > maxAmountMinor:
				fe.add("prices", "amount_minor must be 0 to 1000000000000 (minor units)")
			}
			seen[p.Currency] = true
			out = append(out, p)
		}
		if len(out) > maxPrices {
			fe.add("prices", fmt.Sprintf("must have at most %d entries", maxPrices))
		}
		slices.SortFunc(out, func(a, b Price) int { return strings.Compare(a.Currency, b.Currency) })
		f.Prices = &out
	}
	if f.ResellerPrices != nil {
		seen := map[string]bool{}
		out := make([]ResellerPrice, 0, len(*f.ResellerPrices))
		for _, p := range *f.ResellerPrices {
			p.Currency = strings.ToUpper(cleanText(p.Currency))
			switch {
			case !currencyPattern.MatchString(p.Currency):
				fe.add("reseller_prices", fmt.Sprintf("%q is not an ISO 4217 currency code", p.Currency))
			case seen[p.Currency]:
				fe.add("reseller_prices", fmt.Sprintf("currency %s appears twice", p.Currency))
			case p.WholesaleMinor < 0 || p.WholesaleMinor > maxAmountMinor:
				fe.add("reseller_prices", "wholesale_minor must be 0 to 1000000000000 (minor units)")
			case p.RetailMinor != nil && (*p.RetailMinor < p.WholesaleMinor || *p.RetailMinor > maxAmountMinor):
				fe.add("reseller_prices", "retail_minor must be at least wholesale_minor and at most 1000000000000")
			}
			seen[p.Currency] = true
			out = append(out, p)
		}
		if len(out) > maxPrices {
			fe.add("reseller_prices", fmt.Sprintf("must have at most %d entries", maxPrices))
		}
		slices.SortFunc(out, func(a, b ResellerPrice) int { return strings.Compare(a.Currency, b.Currency) })
		f.ResellerPrices = &out
	}
	if f.Status != nil && *f.Status != StatusActive && *f.Status != StatusArchived {
		fe.add("status", "must be active or archived")
	}
	return fe.err()
}

const planColumns = `p.id, p.code, p.name, p.description, p.status, p.public, p.duration_days, p.device_limit,
	p.bandwidth_limit_bytes, p.tier, p.allowed_regions, p.sort_order, p.archived_at, p.created_at, p.updated_at`

func scanPlan(row pgx.Row) (*Plan, error) {
	var p Plan
	var status string
	err := row.Scan(&p.ID, &p.Code, &p.Name, &p.Description, &status, &p.Public, &p.DurationDays, &p.DeviceLimit,
		&p.BandwidthLimitBytes, &p.Tier, &p.AllowedRegions, &p.SortOrder, &p.ArchivedAt, &p.CreatedAt, &p.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("plans: scan: %w", err)
	}
	p.Status = Status(status)
	if p.AllowedRegions == nil {
		p.AllowedRegions = []string{}
	}
	return &p, nil
}

func loadPrices(ctx context.Context, db database.DBTX, plans []*Plan) error {
	if len(plans) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, len(plans))
	byID := make(map[uuid.UUID]*Plan, len(plans))
	for i, p := range plans {
		ids[i] = p.ID
		byID[p.ID] = p
		p.Prices = []Price{}
		p.ResellerPrices = []ResellerPrice{}
	}
	rows, err := db.Query(ctx, `SELECT plan_id, currency, amount_minor FROM plan_prices WHERE plan_id = ANY($1) ORDER BY currency`, ids)
	if err != nil {
		return fmt.Errorf("plans: load prices: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var pr Price
		if err := rows.Scan(&id, &pr.Currency, &pr.AmountMinor); err != nil {
			return fmt.Errorf("plans: scan price: %w", err)
		}
		byID[id].Prices = append(byID[id].Prices, pr)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rrows, err := db.Query(ctx, `SELECT plan_id, currency, wholesale_minor, retail_minor FROM plan_reseller_prices
		WHERE plan_id = ANY($1) ORDER BY currency`, ids)
	if err != nil {
		return fmt.Errorf("plans: load reseller prices: %w", err)
	}
	defer rrows.Close()
	for rrows.Next() {
		var id uuid.UUID
		var pr ResellerPrice
		if err := rrows.Scan(&id, &pr.Currency, &pr.WholesaleMinor, &pr.RetailMinor); err != nil {
			return fmt.Errorf("plans: scan reseller price: %w", err)
		}
		byID[id].ResellerPrices = append(byID[id].ResellerPrices, pr)
	}
	return rrows.Err()
}

// Get loads a plan with its prices.
func Get(ctx context.Context, db database.DBTX, id uuid.UUID) (*Plan, error) {
	p, err := scanPlan(db.QueryRow(ctx, `SELECT `+planColumns+` FROM plans p WHERE p.id = $1`, id))
	if err != nil {
		return nil, err
	}
	return p, loadPrices(ctx, db, []*Plan{p})
}

// GetForShare loads a plan and locks it against concurrent edits until tx
// ends (used when snapshotting it into a subscription).
func GetForShare(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*Plan, error) {
	return scanPlan(tx.QueryRow(ctx, `SELECT `+planColumns+` FROM plans p WHERE p.id = $1 FOR SHARE`, id))
}

func list(ctx context.Context, db database.DBTX, catalogueOnly bool) ([]*Plan, error) {
	q := `SELECT ` + planColumns + ` FROM plans p`
	if catalogueOnly {
		q += ` WHERE p.status = 'active' AND p.public`
	}
	q += ` ORDER BY p.sort_order, p.name, p.id LIMIT 500`
	rows, err := db.Query(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("plans: list: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (*Plan, error) { return scanPlan(r) })
	if err != nil {
		return nil, err
	}
	return out, loadPrices(ctx, db, out)
}

func setResellerPrices(ctx context.Context, tx pgx.Tx, id uuid.UUID, prices []ResellerPrice) error {
	if _, err := tx.Exec(ctx, `DELETE FROM plan_reseller_prices WHERE plan_id = $1`, id); err != nil {
		return fmt.Errorf("plans: clear reseller prices: %w", err)
	}
	for _, p := range prices {
		if _, err := tx.Exec(ctx, `INSERT INTO plan_reseller_prices (plan_id, currency, wholesale_minor, retail_minor) VALUES ($1, $2, $3, $4)`,
			id, p.Currency, p.WholesaleMinor, p.RetailMinor); err != nil {
			return fmt.Errorf("plans: insert reseller price: %w", err)
		}
	}
	return nil
}

func setPrices(ctx context.Context, tx pgx.Tx, id uuid.UUID, prices []Price) error {
	if _, err := tx.Exec(ctx, `DELETE FROM plan_prices WHERE plan_id = $1`, id); err != nil {
		return fmt.Errorf("plans: clear prices: %w", err)
	}
	for _, p := range prices {
		if _, err := tx.Exec(ctx, `INSERT INTO plan_prices (plan_id, currency, amount_minor) VALUES ($1, $2, $3)`, id, p.Currency, p.AmountMinor); err != nil {
			return fmt.Errorf("plans: insert price: %w", err)
		}
	}
	return nil
}

// Service implements the catalogue and plan administration.
type Service struct{ pool *pgxpool.Pool }

// NewService returns the plans service.
func NewService(pool *pgxpool.Pool) *Service { return &Service{pool: pool} }

// Catalogue returns the active, public plans (no authentication required).
func (s *Service) Catalogue(ctx context.Context) ([]*Plan, error) { return Catalogue(ctx, s.pool) }

// Catalogue is Service.Catalogue in the caller's transaction.
func Catalogue(ctx context.Context, db database.DBTX) ([]*Plan, error) { return list(ctx, db, true) }

// AdminList returns every plan, including archived and non-public ones.
func (s *Service) AdminList(ctx context.Context, actor *authctx.Principal) ([]*Plan, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	return list(ctx, s.pool, false)
}

// AdminGet returns one plan.
func (s *Service) AdminGet(ctx context.Context, actor *authctx.Principal, id uuid.UUID) (*Plan, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	return Get(ctx, s.pool, id)
}

// Create adds a plan. Required: code, name, duration_days, device_limit.
func (s *Service) Create(ctx context.Context, actor *authctx.Principal, code string, f Fields) (*Plan, error) {
	if !actor.Has(PermWrite) {
		return nil, ErrForbidden
	}
	var fe fieldErrors
	code = strings.ToLower(cleanText(code))
	if !codePattern.MatchString(code) {
		fe.add("code", "must be 2-50 lowercase letters, digits or '-', starting with a letter or digit")
	}
	if f.Name == nil {
		fe.add("name", "is required")
	}
	if f.DurationDays == nil {
		fe.add("duration_days", "is required")
	}
	if f.DeviceLimit == nil {
		fe.add("device_limit", "is required")
	}
	if f.Status != nil {
		fe.add("status", "cannot be set on creation")
	}
	if err := fe.err(); err != nil {
		return nil, err
	}
	if err := f.normalise(); err != nil {
		return nil, err
	}
	desc, tier, regions, public, sortOrder := "", "standard", []string{}, true, 0
	if f.Description != nil {
		desc = *f.Description
	}
	if f.Tier != nil {
		tier = *f.Tier
	}
	if f.AllowedRegions != nil {
		regions = *f.AllowedRegions
	}
	if f.Public != nil {
		public = *f.Public
	}
	if f.SortOrder != nil {
		sortOrder = *f.SortOrder
	}
	var out *Plan
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		id, err := uuid.NewV7()
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO plans (id, code, name, description, public, duration_days, device_limit,
			                   bandwidth_limit_bytes, tier, allowed_regions, sort_order)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
			id, code, *f.Name, desc, public, *f.DurationDays, *f.DeviceLimit, f.BandwidthLimitBytes, tier, regions, sortOrder)
		if err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "plans_code_uq" {
				return ErrCodeTaken
			}
			return fmt.Errorf("plans: insert: %w", err)
		}
		if f.Prices != nil {
			if err := setPrices(ctx, tx, id, *f.Prices); err != nil {
				return err
			}
		}
		if f.ResellerPrices != nil {
			if err := setResellerPrices(ctx, tx, id, *f.ResellerPrices); err != nil {
				return err
			}
		}
		if out, err = Get(ctx, tx, id); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.User(actor.UserID, "admin.plan_created").Target("plan", id.String()).With("code", code))
	})
	return out, err
}

// Update edits a plan. Existing subscriptions are unaffected (they hold a
// snapshot). Archiving removes the plan from the catalogue and from new
// grants; restoring makes it available again.
func (s *Service) Update(ctx context.Context, actor *authctx.Principal, id uuid.UUID, f Fields) (*Plan, error) {
	if !actor.Has(PermWrite) {
		return nil, ErrForbidden
	}
	if err := f.normalise(); err != nil {
		return nil, err
	}
	var sets []string
	var args []any
	set := func(col string, v any) {
		args = append(args, v)
		sets = append(sets, fmt.Sprintf("%s = $%d", col, len(args)+1))
	}
	var changed []string
	add := func(name string) { changed = append(changed, name) }
	if f.Name != nil {
		set("name", *f.Name)
		add("name")
	}
	if f.Description != nil {
		set("description", *f.Description)
		add("description")
	}
	if f.Public != nil {
		set("public", *f.Public)
		add("public")
	}
	if f.DurationDays != nil {
		set("duration_days", *f.DurationDays)
		add("duration_days")
	}
	if f.DeviceLimit != nil {
		set("device_limit", *f.DeviceLimit)
		add("device_limit")
	}
	if f.ClearBandwidthLimit {
		set("bandwidth_limit_bytes", nil)
		add("bandwidth_limit_bytes")
	} else if f.BandwidthLimitBytes != nil {
		set("bandwidth_limit_bytes", *f.BandwidthLimitBytes)
		add("bandwidth_limit_bytes")
	}
	if f.Tier != nil {
		set("tier", *f.Tier)
		add("tier")
	}
	if f.AllowedRegions != nil {
		set("allowed_regions", *f.AllowedRegions)
		add("allowed_regions")
	}
	if f.SortOrder != nil {
		set("sort_order", *f.SortOrder)
		add("sort_order")
	}
	if f.Status != nil {
		set("status", string(*f.Status))
		if *f.Status == StatusArchived {
			sets = append(sets, "archived_at = COALESCE(archived_at, now())")
		} else {
			sets = append(sets, "archived_at = NULL")
		}
		add("status")
	}
	if f.Prices != nil {
		add("prices")
	}
	if f.ResellerPrices != nil {
		add("reseller_prices")
	}
	var out *Plan
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT true FROM plans WHERE id = $1 FOR UPDATE`, id).Scan(&exists); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if len(sets) > 0 {
			q := "UPDATE plans SET " + strings.Join(sets, ", ") + " WHERE id = $1"
			if _, err := tx.Exec(ctx, q, append([]any{id}, args...)...); err != nil {
				return fmt.Errorf("plans: update: %w", err)
			}
		}
		if f.ResellerPrices != nil {
			if err := setResellerPrices(ctx, tx, id, *f.ResellerPrices); err != nil {
				return err
			}
		}
		if f.Prices != nil || f.ResellerPrices != nil {
			if f.Prices != nil {
				if err := setPrices(ctx, tx, id, *f.Prices); err != nil {
					return err
				}
			}
			if len(sets) == 0 {
				// Prices live in another table; bump the plan's updated_at.
				if _, err := tx.Exec(ctx, `UPDATE plans SET updated_at = now() WHERE id = $1`, id); err != nil {
					return err
				}
			}
		}
		var err error
		if out, err = Get(ctx, tx, id); err != nil {
			return err
		}
		if len(changed) == 0 {
			return nil
		}
		return audit.Record(ctx, tx, audit.User(actor.UserID, "admin.plan_updated").Target("plan", id.String()).With("fields", changed))
	})
	return out, err
}
