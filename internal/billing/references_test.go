package billing_test

import (
	"context"
	"testing"

	"github.com/rtlbd/routevpn-core/internal/billing"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
)

// referenceKeys are references as people type and paste them, and the form
// they are compared in.
var referenceKeys = map[string]string{
	"9KD3XY71QA":                         "9KD3XY71QA",
	"9kd3xy71qa":                         "9KD3XY71QA",
	" 9kd3 xy71\tqa\r\n":                 "9KD3XY71QA",
	"9KD3\u00a0XY71\u202fQA":             "9KD3XY71QA", // no-break spaces
	"\ufeff9KD3XY71QA\u200b\u200e\u2060": "9KD3XY71QA", // zero width, direction marks
	"9KD3-XY71\u2013QA\u2014":            "9KD3XY71QA", // dashes
	"৯KD৩XY৭১QA":                         "9KD3XY71QA",
	"০১২৩৪৫৬৭৮৯":                         "0123456789",
	"TrxID: 9KD3XY71QA":                  "9KD3XY71QA",
	"TxnID 9KD3XY71QA":                   "9KD3XY71QA",
	"bKash TrxID: 9KD3XY71QA":            "9KD3XY71QA",
	"Nagad-TxnID-9KD3XY71QA":             "9KD3XY71QA",
	"trxid trxid nagad bkash 9KD3XY71QA": "9KD3XY71QA",
	"বিকাশ 9KD3XY71QA":                   "9KD3XY71QA", // Bangla letters are left out
	"9KD3XY71QA bKash":                   "9KD3XY71QABKASH",
	"XBKASH123":                          "XBKASH123", // in front only
	"FT/2026.1_7":                        "FT202617",
	"stra\u00dfe 12":                     "STRAE12",
	"\u00e9\u0131\u0130\u017f\u212aab12": "AB12", // no case mapping outside ASCII
	"\uff19\uff2b\uff24\uff13ABCD":       "ABCD", // full-width forms
	"\u0669\u0661ABCD":                   "ABCD", // Arabic digits
	"\u041d\u0410ABCD":                   "ABCD", // Cyrillic look-alikes
	"\U0001f600ABCD":                     "ABCD",
	"A1-B2":                              "A1B2",
	"":                                   "",
	"a-1":                                "",
	"ABC":                                "",
	"TrxID: 123":                         "",
	"bKash":                              "",
	"নগদ":                                "",
	"\u200b\u00a0":                       "",
}

// TestNormalizeReferenceEqualsTheDatabase: Go stores and asks with
// NormalizeReference, and the index of manual payments is built with
// payment_reference_key. If they differ, money is counted twice.
func TestNormalizeReferenceEqualsTheDatabase(t *testing.T) {
	for raw, want := range referenceKeys {
		if got := billing.NormalizeReference(raw); got != want {
			t.Errorf("NormalizeReference(%q) = %q, want %q", raw, got, want)
		}
	}
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	check := func(raw string) {
		t.Helper()
		var got string
		if err := pool.QueryRow(ctx, `SELECT COALESCE(payment_reference_key($1), '')`, raw).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if want := billing.NormalizeReference(raw); got != want {
			t.Errorf("%q: database %q, Go %q", raw, got, want)
		}
	}
	for raw := range referenceKeys {
		check(raw)
	}
	// Every character up to the end of the Bangla block, and the ranges
	// with letters and digits that look like ours.
	for _, span := range [][2]rune{{1, 0x09ff}, {0x1e00, 0x206f}, {0x2100, 0x218f}, {0xfb00, 0xfb06}, {0xff00, 0xffef}, {0x1d7ce, 0x1d7ff}} {
		var all []rune
		for r := span[0]; r <= span[1]; r++ {
			all = append(all, r)
		}
		check(string(all))
	}
}
