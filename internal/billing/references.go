package billing

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Money staff receive outside a provider is named by the reference of the
// transfer (a bKash or Nagad TrxID, a bank transfer ID). It is entered in
// two places: a manual payment (internal/payments) and a wallet top-up
// (internal/wallet). These two functions make both compare the same form,
// one after the other, so that one transfer is never counted twice
// (ADR-0054).

// referencePrefixes are the words people type in front of a TrxID.
var referencePrefixes = []string{"BKASH", "NAGAD", "TRXID", "TXNID"}

// minReferenceKey is the fewest characters that say which payment it is.
const minReferenceKey = 4

// NormalizeReference is the form references are compared in: capital
// letters and digits (A-Z, 0-9) only, with Bangla digits as digits and
// without "bKash", "Nagad", "TrxID" or "TxnID" in front. Spaces, dashes,
// hidden characters and other letters make no difference. "" when fewer
// than 4 characters are left. It equals the SQL function
// payment_reference_key (migration 00076), which returns NULL for "".
func NormalizeReference(ref string) string {
	key := strings.Map(func(r rune) rune {
		switch {
		case r >= '০' && r <= '৯':
			return '0' + r - '০'
		case r >= 'a' && r <= 'z':
			return r - 'a' + 'A'
		case r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			return r
		}
		return -1
	}, ref)
	for again := true; again; {
		again = false
		for _, p := range referencePrefixes {
			if rest, found := strings.CutPrefix(key, p); found {
				key, again = rest, true
			}
		}
	}
	if len(key) < minReferenceKey {
		return ""
	}
	return key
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
