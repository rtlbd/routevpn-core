package billing

import (
	"context"
	"fmt"
	"strings"
	"unicode"

	"github.com/jackc/pgx/v5"
)

// Money staff receive outside a provider is named by the reference of the
// transfer (a bKash or Nagad TrxID, a bank transfer ID). It is entered in
// two places: a manual payment (internal/payments) and a wallet top-up
// (internal/wallet). These two functions make both compare the same form,
// one after the other, so that one transfer is never counted twice
// (ADR-0054).

// NormalizeReference is the form references are compared in: without
// white space, in upper case.
func NormalizeReference(ref string) string {
	return strings.ToUpper(strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, ref))
}

// LockReference holds a normalised reference until tx ends. Take it after
// the customer's row (and the top-up's), check whether the reference was
// used, then record it.
func LockReference(ctx context.Context, tx pgx.Tx, normalized string) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('routevpn.payment_reference:' || $1, 0))`, normalized); err != nil {
		return fmt.Errorf("billing: lock reference: %w", err)
	}
	return nil
}
