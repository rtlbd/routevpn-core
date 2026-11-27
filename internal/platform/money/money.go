// Package money formats integer minor-unit amounts. Amounts are never
// floats anywhere in RouteVPN; this package only renders them for people.
package money

import (
	"strconv"
	"strings"
)

// exponents lists the ISO 4217 currencies whose minor unit is not 1/100.
var exponents = map[string]int{
	// No minor unit.
	"BIF": 0, "CLP": 0, "DJF": 0, "GNF": 0, "ISK": 0, "JPY": 0, "KMF": 0, "KRW": 0, "PYG": 0,
	"RWF": 0, "UGX": 0, "UYI": 0, "VND": 0, "VUV": 0, "XAF": 0, "XOF": 0, "XPF": 0,
	// Thousandths.
	"BHD": 3, "IQD": 3, "JOD": 3, "KWD": 3, "LYD": 3, "OMR": 3, "TND": 3,
}

// Exponent returns the number of minor-unit digits of the currency (2 by
// default).
func Exponent(currency string) int {
	if e, ok := exponents[currency]; ok {
		return e
	}
	return 2
}

// Format renders an amount as "BDT 300.00" (no rounding: exact digits).
func Format(minor int64, currency string) string {
	neg := minor < 0
	digits := strings.TrimPrefix(strconv.FormatInt(minor, 10), "-") // exact, also for math.MinInt64
	e := Exponent(currency)
	if e > 0 {
		if len(digits) <= e {
			digits = strings.Repeat("0", e-len(digits)+1) + digits
		}
		digits = digits[:len(digits)-e] + "." + digits[len(digits)-e:]
	}
	if neg {
		digits = "-" + digits
	}
	return currency + " " + digits
}

// MaxAmount bounds a single amount in minor units (the database's CHECK
// constraints use the same bound).
const MaxAmount = 1_000_000_000_000

// ValidCurrency reports whether s has the form of an ISO 4217 code (three
// upper-case letters).
func ValidCurrency(s string) bool {
	if len(s) != 3 {
		return false
	}
	for i := 0; i < 3; i++ {
		if s[i] < 'A' || s[i] > 'Z' {
			return false
		}
	}
	return true
}
