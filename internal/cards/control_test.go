package cards_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/cards"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/ratelimit"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// TestSuperadminBatchIsApprovedWhenMade: a holder of cards:approve_own
// (superadmin) makes a staff batch that works at once, recorded as
// self-approved; an administrator's batch still waits (ADR-0041).
func TestSuperadminBatchIsApprovedWhenMade(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if !f.boss.Has(cards.PermApproveOwn) || f.maker.Has(cards.PermApproveOwn) {
		t.Fatal("cards:approve_own must be the superadmin's alone")
	}
	b, numbers, err := f.svc.CreateBatch(ctx, f.boss, cards.NewBatch{Name: "Mine", PlanID: f.plan.ID, Count: 2})
	if err != nil {
		t.Fatal(err)
	}
	if b.Status != cards.BatchActive || !b.SelfApproved || b.ApprovedAt == nil || b.ApprovedBy == nil || *b.ApprovedBy != f.boss.UserID ||
		b.Counts.NotActive != 2 {
		t.Fatalf("superadmin batch %+v", b)
	}
	if _, err := f.svc.Activate(f.ctx(), numbers[0], device(t)); err != nil {
		t.Fatalf("a card of a self-approved batch: %v", err)
	}
	// Its creator still cannot redeem its cards on their own account.
	if _, err := f.svc.Redeem(f.ctx(), f.boss, numbers[1]); !errors.Is(err, cards.ErrInvalidCard) {
		t.Fatalf("creator redeems own card: %v", err)
	}
	var audited bool
	if err := f.pool.QueryRow(ctx, `SELECT (metadata->>'self_approved')::boolean FROM audit_logs
		WHERE action = 'admin.card_batch_created' AND target_id = $1`, b.ID.String()).Scan(&audited); err != nil || !audited {
		t.Fatalf("audit self_approved=%v %v", audited, err)
	}

	p, _, err := f.svc.CreateBatch(ctx, f.maker, cards.NewBatch{Name: "Theirs", PlanID: f.plan.ID, Count: 1})
	if err != nil {
		t.Fatal(err)
	}
	if p.Status != cards.BatchPending || p.SelfApproved {
		t.Fatalf("admin batch %+v", p)
	}
	if _, err := f.svc.ApproveBatch(ctx, f.maker, p.ID, "mine"); !errors.Is(err, cards.ErrSelfApproval) {
		t.Fatalf("admin approves own batch: %v", err)
	}
	if p, err = f.svc.ApproveBatch(ctx, f.boss, p.ID, "checked"); err != nil || p.SelfApproved || p.Status != cards.BatchActive {
		t.Fatalf("superadmin approves another's batch: %+v %v", p, err)
	}
	// The database refuses a creator as approver without self_approved.
	if _, err := f.pool.Exec(ctx, `UPDATE card_batches SET approved_by = created_by WHERE id = $1`, p.ID); err == nil {
		t.Fatal("a self-approval without self_approved was stored")
	}
}

func TestRevealNumber(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	b, numbers := f.batch(3)
	list, err := f.svc.AdminListCards(ctx, f.boss, cards.CardFilter{BatchID: b.ID, Serial: 1})
	if err != nil || len(list) != 1 || !list[0].NumberKept {
		t.Fatalf("card: %+v %v", list, err)
	}
	first := list[0]

	for name, actor := range map[string]*authctx.Principal{
		"support":   f.staff(admin.RoleSupport),
		"customer":  {UserID: f.emailUser()},
		"no access": {UserID: uuid.New(), Permissions: []authctx.Permission{cards.PermRead, cards.PermWrite}},
	} {
		if _, err := f.svc.Reveal(ctx, actor, first.ID, "asked"); !errors.Is(err, cards.ErrForbidden) {
			t.Fatalf("%s reveals: %v", name, err)
		}
	}
	// A reason that is given is validated as before.
	var ve *users.ValidationError
	for _, bad := range []string{"bad\x00reason", strings.Repeat("x", 501)} {
		if _, err := f.svc.Reveal(ctx, f.checker, first.ID, bad); !errors.As(err, &ve) {
			t.Fatalf("reveal with an invalid reason: %v", err)
		}
	}
	if _, err := f.svc.Reveal(ctx, f.checker, uuid.New(), "asked"); !errors.Is(err, cards.ErrCardNotFound) {
		t.Fatalf("unknown card: %v", err)
	}

	// An unused card, then an active one: an administrator sees both.
	rev, err := f.svc.Reveal(ctx, f.checker, first.ID, "customer lost the receipt")
	if err != nil {
		t.Fatal(err)
	}
	if rev.Number != numbers[0] || rev.Card.RevealCount != 1 || rev.Card.RevealedBy == nil || *rev.Card.RevealedBy != f.checker.UserID ||
		rev.Card.RevealedAt == nil {
		t.Fatalf("reveal %+v", rev.Card)
	}
	a, err := f.svc.Activate(f.ctx(), numbers[1], device(t))
	if err != nil {
		t.Fatal(err)
	}
	if rev, err = f.svc.Reveal(ctx, f.boss, a.CardID, "support call"); err != nil || rev.Number != numbers[1] || rev.Card.Status != cards.Active {
		t.Fatalf("reveal an active card: %+v %v", rev, err)
	}
	// Audited with the reason, never the number.
	var reason, raw string
	if err := f.pool.QueryRow(ctx, `SELECT metadata->>'reason', metadata::text FROM audit_logs
		WHERE action = 'admin.card_revealed' AND target_id = $1`, first.ID.String()).Scan(&reason, &raw); err != nil ||
		reason != "customer lost the receipt" {
		t.Fatalf("audit %q %v", reason, err)
	}
	for _, n := range numbers {
		if strings.Contains(raw, n) {
			t.Fatal("the audit log holds a card number")
		}
	}

	// The reason is optional (amendment of 2026-12-18): none, or a blank
	// one, is audited without a reason and counted like any reveal.
	for _, none := range []string{"", "  "} {
		if rev, err = f.svc.Reveal(ctx, f.checker, first.ID, none); err != nil || rev.Number != numbers[0] {
			t.Fatalf("reveal without a reason (%q): %+v %v", none, rev, err)
		}
	}
	if rev.Card.RevealCount != 3 {
		t.Fatalf("reveal count %d, want 3", rev.Card.RevealCount)
	}
	var withReason, without int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE metadata->>'reason' IS NOT NULL),
		count(*) FILTER (WHERE metadata->>'reason' IS NULL)
		FROM audit_logs WHERE action = 'admin.card_revealed' AND target_id = $1`, first.ID.String()).Scan(&withReason, &without); err != nil ||
		withReason != 1 || without != 2 {
		t.Fatalf("audit: %d with a reason, %d without, %v", withReason, without, err)
	}

	// A card made before numbers were sealed cannot be shown.
	if _, err := f.pool.Exec(ctx, `UPDATE cards SET code_sealed = NULL WHERE batch_id = $1 AND serial = 3`, b.ID); err != nil {
		t.Fatal(err)
	}
	old, _ := f.svc.AdminListCards(ctx, f.boss, cards.CardFilter{BatchID: b.ID, Serial: 3})
	if len(old) != 1 || old[0].NumberKept {
		t.Fatalf("unsealed card %+v", old)
	}
	if _, err := f.svc.Reveal(ctx, f.boss, old[0].ID, "x"); !errors.Is(err, cards.ErrNumberUnavailable) {
		t.Fatalf("unsealed card: %v", err)
	}

	// 20 an hour per administrator, failing closed.
	f.lim.clear("cards.reveal.user")
	for i := range 20 {
		if _, err := f.svc.Reveal(ctx, f.checker, first.ID, "again"); err != nil {
			t.Fatalf("reveal %d: %v", i, err)
		}
	}
	var rl *ratelimit.ExceededError
	if _, err := f.svc.Reveal(ctx, f.checker, first.ID, "again"); !errors.As(err, &rl) {
		t.Fatalf("21st reveal: %v", err)
	}
}

// subStatus reads a subscription's status.
func (f *fixture) subStatus(id uuid.UUID) string {
	f.t.Helper()
	var st string
	if err := f.pool.QueryRow(context.Background(), `SELECT status FROM subscriptions WHERE id = $1`, id).Scan(&st); err != nil {
		f.t.Fatal(err)
	}
	return st
}

func TestSuspendUnusedCard(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	b, numbers := f.batch(2)
	list, _ := f.svc.AdminListCards(ctx, f.boss, cards.CardFilter{BatchID: b.ID, Serial: 1})
	id := list[0].ID

	if _, err := f.svc.SuspendCard(ctx, f.staff(admin.RoleSupport), id, "x"); !errors.Is(err, cards.ErrForbidden) {
		t.Fatalf("support suspends: %v", err)
	}
	var ve *users.ValidationError
	if _, err := f.svc.SuspendCard(ctx, f.checker, id, ""); !errors.As(err, &ve) {
		t.Fatalf("suspend without a reason: %v", err)
	}
	c, err := f.svc.SuspendCard(ctx, f.checker, id, "stolen from the shop")
	if err != nil {
		t.Fatal(err)
	}
	if c.Status != cards.Suspended || c.SuspendedAt == nil || c.SuspendReason == nil || *c.SuspendReason != "stolen from the shop" {
		t.Fatalf("suspended card %+v", c)
	}
	if _, err := f.svc.SuspendCard(ctx, f.checker, id, "again"); !errors.Is(err, cards.ErrCardState) {
		t.Fatalf("suspend twice: %v", err)
	}
	// It neither activates nor redeems; the other card of the batch does.
	if _, err := f.svc.Activate(f.ctx(), numbers[0], device(t)); !errors.Is(err, cards.ErrInvalidCard) {
		t.Fatalf("activate a suspended card: %v", err)
	}
	if _, err := f.svc.Redeem(f.ctx(), &authctx.Principal{UserID: f.emailUser()}, numbers[0]); !errors.Is(err, cards.ErrInvalidCard) {
		t.Fatalf("redeem a suspended card: %v", err)
	}
	if st, err := f.svc.AdminStats(ctx, f.boss, cards.Issuer{}); err != nil || st.Suspended != 1 || st.NotActive != 1 {
		t.Fatalf("stats %+v %v", st, err)
	}
	if e, err := f.svc.AdminExportUnused(ctx, f.boss, b.ID); err != nil || len(e.Cards) != 1 || e.Cards[0].Serial != 2 {
		t.Fatalf("export leaves the suspended card out: %+v %v", e, err)
	}
	if c, err = f.svc.ReactivateCard(ctx, f.checker, id, "found"); err != nil || c.Status != cards.NotActive || c.SuspendedAt != nil {
		t.Fatalf("reactivate %+v %v", c, err)
	}
	if _, err := f.svc.ReactivateCard(ctx, f.checker, id, "again"); !errors.Is(err, cards.ErrCardState) {
		t.Fatalf("reactivate twice: %v", err)
	}
	if _, err := f.svc.Activate(f.ctx(), numbers[0], device(t)); err != nil {
		t.Fatalf("activate after reactivation: %v", err)
	}
	// An unused card of a removed batch stays removed.
	r, _ := f.batch(1)
	if _, err := f.svc.RemoveBatch(ctx, f.boss, r.ID, "misprint"); err != nil {
		t.Fatal(err)
	}
	gone, _ := f.svc.AdminListCards(ctx, f.boss, cards.CardFilter{BatchID: r.ID})
	if _, err := f.svc.SuspendCard(ctx, f.boss, gone[0].ID, "x"); !errors.Is(err, cards.ErrBatchRemoved) {
		t.Fatalf("suspend a removed card: %v", err)
	}
	if _, err := f.svc.SuspendCard(ctx, f.boss, uuid.New(), "x"); !errors.Is(err, cards.ErrCardNotFound) {
		t.Fatalf("unknown card: %v", err)
	}
}

func TestSuspendActiveCardStopsItsService(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	_, numbers := f.batch(1)
	a, err := f.svc.Activate(f.ctx(), numbers[0], device(t))
	if err != nil {
		t.Fatal(err)
	}
	c, err := f.svc.SuspendCard(ctx, f.checker, a.CardID, "fraud report")
	if err != nil {
		t.Fatal(err)
	}
	if c.Status != cards.Suspended || f.subStatus(a.Subscription.ID) != "suspended" {
		t.Fatalf("card %s, subscription %s", c.Status, f.subStatus(a.Subscription.ID))
	}
	// The account's VPN peers are revoked by the subscription suspension.
	var jobs int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE kind = 'vpn.revoke_peers'
		AND payload->>'reason' = 'subscription_suspended'`).Scan(&jobs); err != nil || jobs != 1 {
		t.Fatalf("revoke jobs %d %v", jobs, err)
	}
	// The card signs in nowhere, and cannot be reset.
	if _, err := f.svc.Activate(f.ctx(), numbers[0], device(t)); !errors.Is(err, cards.ErrInvalidCard) {
		t.Fatalf("sign in with a suspended card: %v", err)
	}
	if _, err := f.svc.AdminResetByID(ctx, f.boss, a.CardID, "lost phone"); !errors.Is(err, cards.ErrCardState) {
		t.Fatalf("reset a suspended card: %v", err)
	}
	// Support finds the account's card.
	found, err := f.svc.AccountCards(ctx, f.staff(admin.RoleSupport), []uuid.UUID{a.UserID, f.emailUser()})
	if err != nil || len(found) != 1 || found[a.UserID].ID != a.CardID || found[a.UserID].Serial != 1 || found[a.UserID].Hint != numbers[0][8:] {
		t.Fatalf("account cards %+v %v", found, err)
	}
	if _, err := f.svc.AccountCards(ctx, &authctx.Principal{UserID: a.UserID}, []uuid.UUID{a.UserID}); !errors.Is(err, cards.ErrForbidden) {
		t.Fatalf("customer reads account cards: %v", err)
	}

	// Reactivating the card lifts the suspension it caused.
	if c, err = f.svc.ReactivateCard(ctx, f.checker, a.CardID, "cleared"); err != nil || c.Status != cards.Active {
		t.Fatalf("reactivate %+v %v", c, err)
	}
	if st := f.subStatus(a.Subscription.ID); st != "active" {
		t.Fatalf("subscription after reactivation: %s", st)
	}
	if again, err := f.svc.Activate(f.ctx(), numbers[0], device(t)); err != nil || again.UserID != a.UserID {
		t.Fatalf("sign in after reactivation: %v", err)
	}

	// A suspension made some other way is left alone: suspend the
	// subscription first, then the card; reactivating the card does not
	// lift the subscription's.
	if _, err := f.pool.Exec(ctx, `UPDATE subscriptions SET status = 'suspended', suspended_at = now(), suspend_reason = 'unpaid'
		WHERE id = $1`, a.Subscription.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SuspendCard(ctx, f.checker, a.CardID, "x"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.ReactivateCard(ctx, f.checker, a.CardID, "y"); err != nil {
		t.Fatal(err)
	}
	if st := f.subStatus(a.Subscription.ID); st != "suspended" {
		t.Fatalf("a suspension the card did not make was lifted: %s", st)
	}
}

// TestCardOwnerForStaff: a card's owner (account) is shown to staff only
// with users:read: the account's id and, for an e-mail account, its full
// address; a card account and a deleted one without an address (ADR-0041,
// amended 2026-12-18). Listings, the reveal and suspend answers alike.
func TestCardOwnerForStaff(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	b, numbers := f.batch(4)
	// numbers[0]: a card account; [1]: an e-mail account; [2]: an e-mail
	// account deleted since; [3]: never used.
	act, err := f.svc.Activate(f.ctx(), numbers[0], device(t))
	if err != nil {
		t.Fatal(err)
	}
	mail, gone := f.emailUser(), f.emailUser()
	for i, u := range []uuid.UUID{mail, gone} {
		if _, err := f.svc.Redeem(f.ctx(), &authctx.Principal{UserID: u}, numbers[i+1]); err != nil {
			t.Fatal(err)
		}
	}
	mailUser, err := users.GetByID(ctx, f.pool, mail)
	if err != nil {
		t.Fatal(err)
	}
	if err := users.Anonymise(ctx, f.pool, gone); err != nil {
		t.Fatal(err)
	}
	cardAccount, err := users.GetByID(ctx, f.pool, act.UserID)
	if err != nil {
		t.Fatal(err)
	}

	bySerial := func(list []*cards.Card) map[int]*cards.Card {
		out := map[int]*cards.Card{}
		for _, c := range list {
			out[c.Serial] = c
		}
		return out
	}
	// Superadmin, admin and support hold users:read.
	for name, actor := range map[string]*authctx.Principal{"superadmin": f.boss, "admin": f.checker, "support": f.staff(admin.RoleSupport)} {
		list, err := f.svc.AdminListCards(ctx, actor, cards.CardFilter{BatchID: b.ID})
		if err != nil || len(list) != 4 {
			t.Fatalf("%s lists: %d %v", name, len(list), err)
		}
		c := bySerial(list)
		if a := c[1].Account; a == nil || a.Kind != cards.AccountKindCard || a.ID == nil || *a.ID != act.UserID || a.Email != nil {
			t.Fatalf("%s: card account %+v", name, a)
		}
		if a := c[2].Account; a == nil || a.Kind != cards.AccountKindEmail || a.ID == nil || *a.ID != mail || a.Email == nil ||
			*a.Email != mailUser.Email {
			t.Fatalf("%s: e-mail account %+v", name, a)
		}
		if a := c[3].Account; a == nil || a.Kind != cards.AccountKindDeleted || a.ID == nil || *a.ID != gone || a.Email != nil {
			t.Fatalf("%s: deleted account %+v", name, a)
		}
		if c[4].Account != nil {
			t.Fatalf("%s: unused card has an owner %+v", name, c[4].Account)
		}
		// The card account's placeholder address is never shown.
		for _, x := range list {
			if x.Account != nil && x.Account.Email != nil && *x.Account.Email == cardAccount.Email {
				t.Fatalf("%s: a card account's placeholder address was shown", name)
			}
		}
	}

	// Without users:read: cards, but no owners.
	blind := &authctx.Principal{UserID: f.emailUser(), Permissions: []authctx.Permission{cards.PermRead, cards.PermWrite, cards.PermReveal}}
	list, err := f.svc.AdminListCards(ctx, blind, cards.CardFilter{BatchID: b.ID})
	if err != nil || len(list) != 4 {
		t.Fatalf("list without users:read: %d %v", len(list), err)
	}
	for _, c := range list {
		if c.Account != nil {
			t.Fatalf("owner shown without users:read: %+v", c.Account)
		}
	}
	mailCard := bySerial(list)[2].ID
	rev, err := f.svc.Reveal(ctx, blind, mailCard, "")
	if err != nil || rev.Card.Account != nil {
		t.Fatalf("reveal without users:read: %+v %v", rev, err)
	}
	if rev, err = f.svc.Reveal(ctx, f.checker, mailCard, ""); err != nil || rev.Card.Account == nil || *rev.Card.Account.Email != mailUser.Email {
		t.Fatalf("reveal with users:read: %+v %v", rev, err)
	}
	unused := bySerial(list)[4].ID
	c, err := f.svc.SuspendCard(ctx, blind, unused, "lost in the post")
	if err != nil || c.Account != nil {
		t.Fatalf("suspend without users:read: %+v %v", c, err)
	}
	c, err = f.svc.SuspendCard(ctx, f.checker, act.CardID, "fraud report")
	if err != nil || c.Account == nil || c.Account.Kind != cards.AccountKindCard {
		t.Fatalf("suspend with users:read: %+v %v", c, err)
	}
	if c, err = f.svc.ReactivateCard(ctx, blind, unused, "found"); err != nil || c.Account != nil {
		t.Fatalf("reactivate without users:read: %+v %v", c, err)
	}
	// A listing without a Viewer (tools) shows no owner either.
	all, err := f.svc.ListCards(ctx, f.pool, cards.CardFilter{BatchID: b.ID})
	if err != nil || len(all) != 4 {
		t.Fatal(err)
	}
	for _, c := range all {
		if c.Account != nil {
			t.Fatalf("owner shown without a viewer: %+v", c.Account)
		}
	}
}
