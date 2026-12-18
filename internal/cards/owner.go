package cards

import (
	"strings"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// A card's owner (ADR-0041, amended 2026-12-18): the account the card was
// activated or redeemed on, shown in card listings as much as the reader
// may see of it.

// AccountKind tells what kind of account owns a card.
type AccountKind string

// Account kinds.
const (
	// AccountKindEmail: an account that signs in with its e-mail address.
	AccountKindEmail AccountKind = "email"
	// AccountKindCard: a card account (ADR-0031); it has no address.
	AccountKindCard AccountKind = "card"
	// AccountKindDeleted: the account was deleted; its address is gone.
	AccountKindDeleted AccountKind = "deleted"
)

// Account is a card's owner as the reader may see it.
type Account struct {
	// ID is nil when the reader may not open the account.
	ID   *uuid.UUID
	Kind AccountKind
	// Email is nil for card and deleted accounts, and partly hidden
	// (MaskEmail) for a reseller when the owner is not their customer.
	Email *string
}

// owner is a card's owner as stored, before Viewer.show decides what the
// reader sees. It never leaves the package.
type owner struct {
	id     uuid.UUID
	kind   string
	status string
	email  string
	// customerOf is the reseller the owner is a customer of (nil: none).
	customerOf *uuid.UUID
}

func (o *owner) accountKind() AccountKind {
	switch {
	case o.status == string(users.StatusDeleted):
		return AccountKindDeleted
	case o.kind == string(users.KindCard):
		return AccountKindCard
	}
	return AccountKindEmail
}

// Viewer is who reads a card, which decides what Card.Account shows. The
// zero Viewer shows no owner.
type Viewer struct {
	// staff: an administrator holding users:read (every owner in full).
	staff bool
	// reseller: a reseller (their own customers in full, others partly).
	reseller uuid.UUID
}

// StaffViewer is an administrator: every card's owner in full, with the
// account's id, only with users:read; nothing without it.
func StaffViewer(p *authctx.Principal) Viewer {
	return Viewer{staff: p != nil && p.Has(users.PermUsersRead)}
}

// ResellerViewer is a reseller: the full address and the account's id for
// their own customers (reseller_customers); for anyone else no id and a
// partly hidden address.
func ResellerViewer(resellerID uuid.UUID) Viewer {
	return Viewer{reseller: resellerID}
}

// show sets c.Account for the viewer and forgets the stored owner.
func (v Viewer) show(c *Card) {
	o := c.owner
	c.owner, c.Account = nil, nil
	if o == nil {
		return
	}
	kind := o.accountKind()
	id := o.id
	a := &Account{Kind: kind}
	switch {
	case v.staff:
		a.ID = &id
		if kind == AccountKindEmail {
			email := o.email
			a.Email = &email
		}
	case v.reseller != uuid.Nil:
		own := o.customerOf != nil && *o.customerOf == v.reseller
		if own {
			a.ID = &id
		}
		if kind == AccountKindEmail {
			email := o.email
			if !own {
				email = MaskEmail(email)
			}
			a.Email = &email
		}
	default:
		return
	}
	c.Account = a
}

func (v Viewer) showAll(list []*Card) {
	for _, c := range list {
		v.show(c)
	}
}

// emailMask stands for the hidden part of an address.
const emailMask = "\u2022\u2022\u2022"

// MaskEmail hides most of an address's local part: it keeps the first two
// characters (one if the local part has 1-3), then "•••", then "@" and the
// domain unchanged ("rahim@gmail.com" -> "ra•••@gmail.com"). Characters
// are runes, so a non-ASCII address is never cut inside a character. A
// value without "@" is hidden entirely.
func MaskEmail(email string) string {
	at := strings.LastIndex(email, "@")
	if at < 0 {
		return emailMask
	}
	local, domain := []rune(email[:at]), email[at+1:]
	keep := 2
	if len(local) < 4 {
		keep = min(1, len(local))
	}
	return string(local[:keep]) + emailMask + "@" + domain
}
