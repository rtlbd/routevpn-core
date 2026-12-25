package subscriptions

import (
	"math"
	"math/big"
	"time"

	"github.com/rtlbd/routevpn-core/internal/usage"
)

// The data of a changed plan (ADR-0056) follows its price: the customer pays
// the difference between the plans for the days left, and gets the
// difference between their data for the same days.

const day = 24 * time.Hour

// DaysUntil counts the days from now to end, a started one included.
func DaysUntil(now, end time.Time) int {
	return max(0, int((end.Sub(now)+day-1)/day))
}

// MoreData is the share of limit (for term days) that falls on days, less
// the share of oldLimit (for oldTerm days) on oldDays; it can be negative.
func MoreData(limit int64, term, days int, oldLimit int64, oldTerm, oldDays int) int64 {
	mul := func(ns ...int64) *big.Int {
		out := big.NewInt(1)
		for _, n := range ns {
			out.Mul(out, big.NewInt(n))
		}
		return out
	}
	n := mul(limit, int64(days), int64(oldTerm))
	n.Sub(n, mul(oldLimit, int64(oldDays), int64(term)))
	n.Div(n, mul(int64(term), int64(oldTerm)))
	if !n.IsInt64() {
		return int64(n.Sign()) * math.MaxInt64
	}
	return n.Int64()
}

// dataLeft is what is left in the term, at least one byte; nil: unlimited.
func dataLeft(t *usage.Term) *int64 {
	if t.LimitBytes == nil {
		return nil
	}
	left := max(1, *t.LimitBytes-t.Bytes)
	return &left
}

// dataPlan is the data of one of the two plans for the time that is left:
// limit per term, for days, then for more terms, each with the whole limit.
type dataPlan struct {
	limit             *int64
	term, days, terms int
}

// changedData is the data of the days until the first full term of the new
// plan (to), when left was still there in the current term of the old one
// (from). It is the difference between the plans on top of left, and never
// so little that the customer has less in total than without the change.
func changedData(left *int64, to, from dataPlan) *int64 {
	switch {
	case to.limit == nil:
		return nil
	case left == nil || from.limit == nil:
		out := max(1, MoreData(*to.limit, to.term, to.days, 0, 1, 0))
		return &out
	}
	more := max(0, MoreData(*to.limit, to.term, to.days, *from.limit, from.term, from.days),
		MoreData(*from.limit, 1, from.terms, *to.limit, 1, to.terms))
	out := *left + min(more, math.MaxInt64-*left)
	return &out
}
