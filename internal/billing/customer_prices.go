package billing

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/plans"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
)

// Per-customer prices (migration 00027): a customer's own price for a plan
// in one currency, overriding the plan's price for every invoice issued to
// them, whether they check out themselves or staff record the payment.
// Design: docs/modules/pricing.md.

// Errors.
var (
	ErrUserNotFound    = errors.New("billing: user not found")
	ErrPlanNotFound    = errors.New("billing: plan not found")
	ErrPriceNotFound   = errors.New("billing: no customer price for this plan and currency")
	ErrInvalidCurrency = errors.New("billing: invalid currency")
)

var currencyPattern = regexp.MustCompile(`^[A-Z]{3}$`)

const maxAmountMinor = 1_000_000_000_000

// CustomerPrice is one customer's own price for a plan.
type CustomerPrice struct {
	PlanID      uuid.UUID
	PlanCode    string
	PlanName    string
	Currency    string
	AmountMinor int64
	// DefaultMinor is the plan's own price in the currency (nil: none).
	DefaultMinor *int64
	UpdatedAt    time.Time
	UpdatedBy    *uuid.UUID
}

// PriceFor returns what the customer pays for one term of the plan in
// currency: their own price if they have one, else the plan's. custom
// reports which.
func PriceFor(ctx context.Context, db database.DBTX, userID uuid.UUID, p *plans.Plan, currency string) (price int64, custom bool, err error) {
	err = db.QueryRow(ctx, `SELECT amount_minor FROM customer_plan_prices WHERE user_id = $1 AND plan_id = $2 AND currency = $3`,
		userID, p.ID, currency).Scan(&price)
	switch {
	case err == nil:
		return price, true, nil
	case !errors.Is(err, pgx.ErrNoRows):
		return 0, false, fmt.Errorf("billing: load customer price: %w", err)
	}
	price, err = Price(p, currency)
	return price, false, err
}

// CustomerPrices lists a customer's own prices.
func CustomerPrices(ctx context.Context, db database.DBTX, userID uuid.UUID) ([]CustomerPrice, error) {
	rows, err := db.Query(ctx, `SELECT c.plan_id, p.code, p.name, c.currency, c.amount_minor, pp.amount_minor, c.updated_at, c.updated_by
		FROM customer_plan_prices c JOIN plans p ON p.id = c.plan_id
		LEFT JOIN plan_prices pp ON pp.plan_id = c.plan_id AND pp.currency = c.currency
		WHERE c.user_id = $1 ORDER BY p.sort_order, p.name, c.currency`, userID)
	if err != nil {
		return nil, fmt.Errorf("billing: list customer prices: %w", err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (CustomerPrice, error) {
		var c CustomerPrice
		err := r.Scan(&c.PlanID, &c.PlanCode, &c.PlanName, &c.Currency, &c.AmountMinor, &c.DefaultMinor, &c.UpdatedAt, &c.UpdatedBy)
		return c, err
	})
}

// SetCustomerPrice sets (or changes) a customer's own price for a plan, in
// tx. Invoices already issued keep their amounts.
func SetCustomerPrice(ctx context.Context, tx pgx.Tx, actor *authctx.Principal, userID, planID uuid.UUID, currency string, amountMinor int64) error {
	currency = strings.ToUpper(strings.TrimSpace(currency))
	if !currencyPattern.MatchString(currency) {
		return ErrInvalidCurrency
	}
	if amountMinor < 0 || amountMinor > maxAmountMinor {
		return ErrInvalidAmount
	}
	var old *int64
	_ = tx.QueryRow(ctx, `SELECT amount_minor FROM customer_plan_prices WHERE user_id = $1 AND plan_id = $2 AND currency = $3 FOR UPDATE`,
		userID, planID, currency).Scan(&old)
	_, err := tx.Exec(ctx, `INSERT INTO customer_plan_prices (user_id, plan_id, currency, amount_minor, updated_by)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (user_id, plan_id, currency) DO UPDATE SET amount_minor = EXCLUDED.amount_minor,
			updated_by = EXCLUDED.updated_by, updated_at = now()`, userID, planID, currency, amountMinor, actor.UserID)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23503" {
			if strings.Contains(pgErr.ConstraintName, "plan_id") {
				return ErrPlanNotFound
			}
			return ErrUserNotFound
		}
		return fmt.Errorf("billing: set customer price: %w", err)
	}
	ev := audit.User(actor.UserID, "admin.customer_price_set").Target("user", userID.String()).
		With("plan_id", planID.String()).With("currency", currency).With("amount_minor", amountMinor)
	if old != nil {
		ev = ev.With("previous_minor", *old)
	}
	return audit.Record(ctx, tx, ev)
}

// DeleteCustomerPrice removes a customer's own price: the plan's price
// applies again.
func DeleteCustomerPrice(ctx context.Context, tx pgx.Tx, actor *authctx.Principal, userID, planID uuid.UUID, currency string) error {
	currency = strings.ToUpper(strings.TrimSpace(currency))
	if !currencyPattern.MatchString(currency) {
		return ErrInvalidCurrency
	}
	var old int64
	err := tx.QueryRow(ctx, `DELETE FROM customer_plan_prices WHERE user_id = $1 AND plan_id = $2 AND currency = $3 RETURNING amount_minor`,
		userID, planID, currency).Scan(&old)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrPriceNotFound
	}
	if err != nil {
		return fmt.Errorf("billing: delete customer price: %w", err)
	}
	return audit.Record(ctx, tx, audit.User(actor.UserID, "admin.customer_price_removed").Target("user", userID.String()).
		With("plan_id", planID.String()).With("currency", currency).With("previous_minor", old))
}
