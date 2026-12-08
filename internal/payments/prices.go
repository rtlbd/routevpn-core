package payments

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/billing"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
)

// Per-customer prices (migration 00027; docs/modules/pricing.md) are plan
// settings, so they need the plans permissions, not the payments ones.
const (
	PermPlansRead  authctx.Permission = "plans:read"
	PermPlansWrite authctx.Permission = "plans:write"
)

// CustomerPrices lists a customer's own prices (plans:read).
func (s *Service) CustomerPrices(ctx context.Context, actor *authctx.Principal, userID uuid.UUID) ([]billing.CustomerPrice, error) {
	if !actor.Has(PermPlansRead) {
		return nil, ErrForbidden
	}
	if err := s.userExists(ctx, userID); err != nil {
		return nil, err
	}
	return billing.CustomerPrices(ctx, s.pool, userID)
}

// SetCustomerPrice gives a customer their own price for a plan
// (plans:write). Invoices already issued keep their amounts.
func (s *Service) SetCustomerPrice(ctx context.Context, actor *authctx.Principal, userID, planID uuid.UUID, currency string, amountMinor int64) ([]billing.CustomerPrice, error) {
	if !actor.Has(PermPlansWrite) {
		return nil, ErrForbidden
	}
	if err := s.userExists(ctx, userID); err != nil {
		return nil, err
	}
	if err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		return billing.SetCustomerPrice(ctx, tx, actor, userID, planID, currency, amountMinor)
	}); err != nil {
		return nil, err
	}
	return billing.CustomerPrices(ctx, s.pool, userID)
}

// DeleteCustomerPrice removes a customer's own price (plans:write): the
// plan's price applies again.
func (s *Service) DeleteCustomerPrice(ctx context.Context, actor *authctx.Principal, userID, planID uuid.UUID, currency string) error {
	if !actor.Has(PermPlansWrite) {
		return ErrForbidden
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		return billing.DeleteCustomerPrice(ctx, tx, actor, userID, planID, currency)
	})
}

// MyPrices lists the caller's own prices, so the catalogue can show what
// they pay.
func (s *Service) MyPrices(ctx context.Context, p *authctx.Principal) ([]billing.CustomerPrice, error) {
	return billing.CustomerPrices(ctx, s.pool, p.UserID)
}

func (s *Service) userExists(ctx context.Context, userID uuid.UUID) error {
	var ok bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1 AND deleted_at IS NULL)`, userID).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return billing.ErrUserNotFound
	}
	return nil
}
