package billing

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/plans"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
)

// These tests need no database: the validation they cover runs before the
// transaction is used, so a nil pgx.Tx proves nothing is written.

func TestPrice(t *testing.T) {
	p := &plans.Plan{Prices: []plans.Price{{Currency: "BDT", AmountMinor: 30000}, {Currency: "USD", AmountMinor: 299}, {Currency: "EUR", AmountMinor: 0}}}
	for _, tc := range []struct {
		currency string
		want     int64
		err      error
	}{
		{"BDT", 30000, nil},
		{"USD", 299, nil},
		{"EUR", 0, nil}, // a free price is a price, not a missing one
		{"usd", 0, ErrNoPrice},
		{"GBP", 0, ErrNoPrice},
		{"", 0, ErrNoPrice},
	} {
		got, err := Price(p, tc.currency)
		if got != tc.want || !errors.Is(err, tc.err) {
			t.Errorf("Price(%q) = %d, %v; want %d, %v", tc.currency, got, err, tc.want, tc.err)
		}
	}
	if _, err := Price(&plans.Plan{}, "BDT"); !errors.Is(err, ErrNoPrice) {
		t.Errorf("plan without prices: %v", err)
	}
}

func TestPlanLine(t *testing.T) {
	if l := (&Invoice{}).PlanLine(); l != nil {
		t.Fatalf("no lines: %+v", l)
	}
	inv := &Invoice{Lines: []Line{{Kind: "other", AmountMinor: 1}, {Kind: "plan", AmountMinor: 30000}}}
	l := inv.PlanLine()
	if l == nil || l.AmountMinor != 30000 {
		t.Fatalf("plan line: %+v", l)
	}
	// It points into the invoice, not at a copy.
	l.AmountMinor = 1
	if inv.Lines[1].AmountMinor != 1 {
		t.Fatal("PlanLine returned a copy")
	}
}

func TestLimitOf(t *testing.T) {
	for _, tc := range []struct{ in, want int }{
		{-1, MaxListed}, {0, MaxListed}, {1, 1}, {50, 50}, {MaxListed, MaxListed}, {MaxListed + 1, MaxListed}, {1 << 30, MaxListed},
	} {
		if got := limitOf(tc.in); got != tc.want {
			t.Errorf("limitOf(%d) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

// The ledger sign rule: payments are money in (>= 0), refunds money out
// (< 0). Anything else is refused before the database is touched.
func TestRecordRejectsWrongSignAndKind(t *testing.T) {
	for _, tc := range []struct {
		kind   string
		amount int64
	}{
		{KindPayment, -1},
		{KindPayment, -1_000_000_000_000},
		{KindRefund, 0},
		{KindRefund, 1},
		{KindRefund, 30000},
		{"adjustment", 100},
		{"adjustment", -100},
		{"", 0},
	} {
		got, err := Record(context.Background(), nil, Transaction{Kind: tc.kind, AmountMinor: tc.amount, Currency: "BDT"})
		if got != nil || !errors.Is(err, ErrInvalidAmount) {
			t.Errorf("Record(%s, %d) = %+v, %v; want ErrInvalidAmount", tc.kind, tc.amount, got, err)
		}
	}
}

func TestSetStatusRejectsUnknownTarget(t *testing.T) {
	for _, status := range []string{InvoiceOpen, "", "PAID", "cancelled"} {
		if err := SetStatus(context.Background(), nil, uuid.New(), status); err == nil {
			t.Errorf("SetStatus(%q) accepted", status)
		}
	}
}

func TestCustomerPriceValidation(t *testing.T) {
	ctx := context.Background()
	actor := &authctx.Principal{UserID: uuid.New()}
	user, plan := uuid.New(), uuid.New()
	for _, tc := range []struct {
		currency string
		amount   int64
		want     error
	}{
		{"TAKA", 1, ErrInvalidCurrency},
		{"BD", 1, ErrInvalidCurrency},
		{"B D T", 1, ErrInvalidCurrency},
		{"", 1, ErrInvalidCurrency},
		{"৳৳৳", 1, ErrInvalidCurrency},
		{"BDT", -1, ErrInvalidAmount},
		{"BDT", maxAmountMinor + 1, ErrInvalidAmount},
		// Lower case and spaces are normalised, so the amount is what fails.
		{" usd ", maxAmountMinor + 1, ErrInvalidAmount},
		{"usd", -1, ErrInvalidAmount},
	} {
		if err := SetCustomerPrice(ctx, nil, actor, user, plan, tc.currency, tc.amount); !errors.Is(err, tc.want) {
			t.Errorf("SetCustomerPrice(%q, %d) = %v, want %v", tc.currency, tc.amount, err, tc.want)
		}
	}
	for _, cur := range []string{"TAKA", "", "12A"} {
		if err := DeleteCustomerPrice(ctx, nil, actor, user, plan, cur); !errors.Is(err, ErrInvalidCurrency) {
			t.Errorf("DeleteCustomerPrice(%q) = %v", cur, err)
		}
	}
	// The ceiling matches the schema's CHECK (amount_minor <= 10^12).
	if maxAmountMinor != 1_000_000_000_000 {
		t.Fatalf("maxAmountMinor = %d, schema allows 1000000000000", maxAmountMinor)
	}
}
