package api

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/payments"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/subscriptions"
)

// planSales starts accounts that administrators create on a plan
// (auth.PlanSales, ADR-0045): a grant or a manual payment inside the
// transaction that creates the account.
type planSales struct {
	subs     *subscriptions.Service
	payments *payments.Service
}

func (p planSales) GrantTx(ctx context.Context, tx pgx.Tx, actor *authctx.Principal, userID, planID uuid.UUID, reason string) error {
	_, err := p.subs.GrantTx(ctx, tx, actor, userID, planID, reason)
	return err
}

func (p planSales) RecordManualTx(ctx context.Context, tx pgx.Tx, actor *authctx.Principal, userID, planID uuid.UUID,
	currency, reference, note string) error {
	_, err := p.payments.RecordManualTx(ctx, tx, actor, userID, planID, currency, reference, note)
	return err
}

func (p planSales) Granted() { p.subs.Observe("activated") }
