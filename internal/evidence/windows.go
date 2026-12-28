// Package evidence relates static rule simulations to scoped, observed traffic.
package evidence

import "time"

type window struct{ from, to time.Time }

func ceilMinute(t time.Time) time.Time {
	return t.Add(time.Minute - 1).Truncate(time.Minute)
}

// Use only whole minutes inside both the authorized interval and the lifetime
// of the corresponding version. Never split a bucket spanning a publication.
func comparisonWindows(published, previous, next, first, last time.Time) (before, after window, ok bool) {
	if previous.After(first) {
		first = previous
	}
	if !next.IsZero() && next.Before(last) {
		last = next
	}
	before.to, after.from = published.Truncate(time.Minute), ceilMinute(published)
	span := min(before.to.Sub(ceilMinute(first)), last.Truncate(time.Minute).Sub(after.from))
	if span <= 0 {
		return window{}, window{}, false
	}
	before.from, after.to = before.to.Add(-span), after.from.Add(span)
	return before, after, true
}
