package money

import (
	"math"
	"testing"
)

func TestFormat(t *testing.T) {
	for _, c := range []struct {
		minor    int64
		currency string
		want     string
	}{
		{30000, "BDT", "BDT 300.00"}, {299, "USD", "USD 2.99"}, {5, "USD", "USD 0.05"}, {0, "EUR", "EUR 0.00"},
		{-150, "USD", "USD -1.50"}, {1500, "JPY", "JPY 1500"}, {1234, "KWD", "KWD 1.234"}, {7, "KWD", "KWD 0.007"},
		{math.MinInt64, "USD", "USD -92233720368547758.08"}, {math.MaxInt64, "USD", "USD 92233720368547758.07"},
	} {
		if got := Format(c.minor, c.currency); got != c.want {
			t.Errorf("Format(%d, %s) = %q, want %q", c.minor, c.currency, got, c.want)
		}
	}
}

func TestValidCurrency(t *testing.T) {
	for in, want := range map[string]bool{"BDT": true, "USD": true, "bdt": false, "US": false, "USDT": false, "U$D": false, "": false, "ÄBC": false} {
		if got := ValidCurrency(in); got != want {
			t.Errorf("ValidCurrency(%q) = %v", in, got)
		}
	}
}
