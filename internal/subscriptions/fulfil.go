package subscriptions

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/plans"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
	"github.com/rtlbd/routevpn-core/internal/usage"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// Sources of a subscription.
const (
	SourceAdmin    = "admin"
	SourcePayment  = "payment"
	SourceCard     = "card"
	SourceReseller = "reseller"
)

// PlanChange says what Fulfil does when the current subscription is for
// another plan (ADR-0056).
type PlanChange int

const (
	// NoPlanChange refuses with ErrPlanChange.
	NoPlanChange PlanChange = iota
	// ChangeKeepingEnd changes the plan now; the end stays. Days is not used.
	ChangeKeepingEnd
	// ChangeAddingTerm changes the plan now and adds Days to the end.
	ChangeAddingTerm
)

// ErrPlanChange means the user's current subscription is for another plan,
// and the request does not ask for a change.
var ErrPlanChange = errors.New("subscriptions: the current subscription is for another plan")

// FulfilRequest is one purchased term of a plan.
type FulfilRequest struct {
	UserID uuid.UUID
	PlanID uuid.UUID
	Source string
	// Days is the term length bought; 0 means the plan's current duration.
	Days int
	// Actor is the user who acted (the redeemer, the reseller); nil means
	// the system (a payment).
	Actor *authctx.Principal
	// AllowArchived honours a term bought while the plan was still active
	// (a payment or a card); a new sale requires an active plan.
	AllowArchived bool
	// Reason is recorded in the subscription history (no secrets).
	Reason string
	// Change allows, and then requires, a current active subscription to
	// another plan.
	Change PlanChange
}

// Fulfilment is the result of Fulfil.
type Fulfilment struct {
	Subscription *Subscription
	// Created is true for a new subscription, false for an extension.
	Created bool
}

// Fulfil gives the user one term of the plan inside tx: a new subscription
// if the user has no current one, otherwise an extension of the current
// subscription, which must be for the same plan unless r.Change says
// otherwise. A scheduled cancellation of an extended subscription is
// withdrawn, because the user paid to continue. The caller authorises
// the operation and records the audit event.
//
// Locks, in this order: the user row (FOR UPDATE, as Grant), the plan (FOR
// SHARE), the current subscription (FOR UPDATE). In the same transaction
// it queues the fleet reconciliation of the user's devices
// (vpn.fleet_reconcile_device, ADR-0048 Phase 3D): an extension renews
// their installations' not_after, a new subscription reinstalls devices
// that hold a fleet address.
func (s *Service) Fulfil(ctx context.Context, tx pgx.Tx, r FulfilRequest) (*Fulfilment, error) {
	switch r.Source {
	case SourcePayment, SourceCard, SourceReseller:
	default:
		return nil, fmt.Errorf("subscriptions: invalid fulfilment source %q", r.Source)
	}
	reason, err := validReason(r.Reason, false)
	if err != nil {
		return nil, err
	}
	u, err := users.GetByIDForUpdate(ctx, tx, r.UserID)
	if err != nil {
		return nil, err
	}
	if u.Status != users.StatusActive {
		return nil, ErrAccountNotEligible
	}
	p, err := plans.GetForShare(ctx, tx, r.PlanID)
	if err != nil {
		return nil, err
	}
	if p.Status != plans.StatusActive && !r.AllowArchived {
		return nil, ErrPlanArchived
	}
	days := r.Days
	if days == 0 {
		days = p.DurationDays
	}
	if days < 1 || days > MaxExtendDays {
		return nil, fmt.Errorf("subscriptions: invalid term length %d", days)
	}

	cur, err := scanSub(tx.QueryRow(ctx, `SELECT `+subColumns+` FROM subscriptions s
		WHERE s.user_id = $1 AND s.status IN ('active', 'suspended') FOR UPDATE`, r.UserID))
	switch {
	case errors.Is(err, ErrNotFound) && r.Change != NoPlanChange:
		return nil, ErrInvalidState
	case errors.Is(err, ErrNotFound):
		id, err := uuid.NewV7()
		if err != nil {
			return nil, err
		}
		var grantedBy *uuid.UUID
		if r.Actor != nil {
			grantedBy = &r.Actor.UserID
		}
		out, err := scanSub(tx.QueryRow(ctx, `
			INSERT INTO subscriptions AS s (id, user_id, plan_id, status, source, plan_code, plan_name, duration_days,
			                           device_limit, bandwidth_limit_bytes, tier, allowed_regions, starts_at, ends_at, granted_by)
			VALUES ($1, $2, $3, 'active', $4, $5, $6, $7, $8, $9, $10, $11, now(), now() + make_interval(days => $7), $12)
			RETURNING `+subColumns,
			id, r.UserID, r.PlanID, r.Source, p.Code, p.Name, days, p.DeviceLimit, p.BandwidthLimitBytes, p.Tier, p.AllowedRegions, grantedBy))
		if err != nil {
			return nil, err
		}
		if err := addHistory(ctx, tx, out, "activated", nil, nil, r.Actor, reason); err != nil {
			return nil, err
		}
		if err := scheduleExpiry(ctx, tx, out); err != nil {
			return nil, err
		}
		if err := renewFleet(ctx, tx, out); err != nil {
			return nil, err
		}
		s.observe("activated")
		return &Fulfilment{Subscription: out, Created: true}, nil
	case err != nil:
		return nil, err
	}

	if r.Change != NoPlanChange {
		return s.changePlan(ctx, tx, cur, p, days, r, reason)
	}
	if cur.PlanID != r.PlanID {
		return nil, ErrPlanChange
	}
	from := cur.Status
	if cur.CancelAtPeriodEnd {
		withdrawn, err := scanSub(tx.QueryRow(ctx, `UPDATE subscriptions s SET cancel_at_period_end = false WHERE id = $1 RETURNING `+subColumns, cur.ID))
		if err != nil {
			return nil, err
		}
		if err := addHistory(ctx, tx, withdrawn, "cancellation_withdrawn", &from, nil, r.Actor, reason); err != nil {
			return nil, err
		}
		s.observe("cancellation_withdrawn")
	}
	before := cur.EndsAt
	out, err := scanSub(tx.QueryRow(ctx, `
		UPDATE subscriptions s SET ends_at = GREATEST(ends_at, now()) + make_interval(days => $2)
		WHERE id = $1 RETURNING `+subColumns, cur.ID, days))
	if err != nil {
		return nil, err
	}
	if err := addHistory(ctx, tx, out, "extended", &from, &before, r.Actor, reason); err != nil {
		return nil, err
	}
	if err := scheduleExpiry(ctx, tx, out); err != nil {
		return nil, err
	}
	if err := renewFleet(ctx, tx, out); err != nil {
		return nil, err
	}
	s.observe("extended")
	return &Fulfilment{Subscription: out}, nil
}

// changePlan replaces the plan of a locked current subscription (ADR-0056).
// The row stays, with what refers to it (the card it came from, the
// agreement to renew); its limits become the new plan's and a new traffic
// term starts. Connections to nodes the new plan does not include end.
func (s *Service) changePlan(ctx context.Context, tx pgx.Tx, cur *Subscription, p *plans.Plan, days int, r FulfilRequest, reason string) (*Fulfilment, error) {
	if cur.Status != StatusActive || cur.PlanID == p.ID {
		return nil, ErrInvalidState
	}
	var now time.Time
	if err := tx.QueryRow(ctx, `SELECT now()`).Scan(&now); err != nil {
		return nil, err
	}
	was, err := usage.CurrentTerm(ctx, tx, cur.ID)
	if err != nil {
		return nil, err
	}
	// The full terms of the new plan end with the subscription, and start
	// when the current term is over. Before them, the customer has the data
	// that was left, and the difference between the plans.
	ends, full, first := cur.EndsAt, cur.EndsAt, dataLeft(was)
	if ends.Before(now) {
		ends, full = now, now
	}
	if r.Change == ChangeAddingTerm {
		ends = ends.AddDate(0, 0, days)
	} else {
		after := ends.Sub(was.EndsAt)
		terms := int(after / day / time.Duration(p.DurationDays))
		full = ends.AddDate(0, 0, -terms*p.DurationDays)
		first = changedData(first,
			dataPlan{p.BandwidthLimitBytes, p.DurationDays, DaysUntil(now, full), terms},
			dataPlan{cur.BandwidthLimitBytes, cur.DurationDays, DaysUntil(now, was.EndsAt), (DaysUntil(was.EndsAt, ends) + cur.DurationDays - 1) / cur.DurationDays})
	}
	from, before := cur.Status, cur.EndsAt
	out, err := scanSub(tx.QueryRow(ctx, `
		UPDATE subscriptions s SET plan_id = $2, plan_code = $3, plan_name = $4, duration_days = $5, device_limit = $6,
		       bandwidth_limit_bytes = $7, tier = $8, allowed_regions = $9, ends_at = $10,
		       terms_from = $11, terms_base = $12, terms_first_bytes = $13
		WHERE id = $1 RETURNING `+subColumns,
		cur.ID, p.ID, p.Code, p.Name, p.DurationDays, p.DeviceLimit, p.BandwidthLimitBytes, p.Tier, p.AllowedRegions,
		ends, full, was.Term+2, first))
	if err != nil {
		return nil, err
	}
	if err := addHistory(ctx, tx, out, "plan_changed", &from, &before, r.Actor, strings.TrimSuffix(cur.PlanCode+" to "+p.Code+", "+reason, ", ")); err != nil {
		return nil, err
	}
	if err := scheduleExpiry(ctx, tx, out); err != nil {
		return nil, err
	}
	if err := provisioning.RevokeUnserved(ctx, tx, out.UserID); err != nil {
		return nil, err
	}
	if err := renewFleet(ctx, tx, out); err != nil {
		return nil, err
	}
	s.observe("plan_changed")
	return &Fulfilment{Subscription: out}, nil
}
