package evidence

import (
	"testing"
	"time"
)

func TestComparisonWindows(t *testing.T) {
	m := time.Minute
	at := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	for _, tt := range []struct {
		name                                   string
		published, previous, next, first, last time.Time
		minutes                                int
	}{
		{"recent", at, at.Add(-10 * m), time.Time{}, at.Add(-60 * m), at.Add(3*m + 10*time.Second), 3},
		{"inside minute", at.Add(10 * time.Second), at.Add(-10 * m), time.Time{}, at.Add(-60 * m), at.Add(3 * m), 2},
		{"scope", at, at.Add(-10 * m), time.Time{}, at.Add(-3*m + time.Second), at.Add(20 * m), 2},
		{"parent published", at, at.Add(-3*m + time.Second), time.Time{}, at.Add(-60 * m), at.Add(20 * m), 2},
		{"superseded", at, at.Add(-10 * m), at.Add(4*m + time.Second), at.Add(-60 * m), at.Add(20 * m), 4},
		{"just published", at, at.Add(-10 * m), time.Time{}, at.Add(-60 * m), at.Add(50 * time.Second), 0},
		{"expired", at, at.Add(-10 * m), time.Time{}, at.Add(time.Second), at.Add(20 * m), 0},
		{"simultaneous", at, at, time.Time{}, at.Add(-60 * m), at.Add(20 * m), 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			before, after, ok := comparisonWindows(tt.published, tt.previous, tt.next, tt.first, tt.last)
			if ok != (tt.minutes > 0) {
				t.Fatalf("ok=%t, want %d min", ok, tt.minutes)
			}
			if !ok {
				return
			}
			start := at
			if tt.published.After(at) {
				start = at.Add(m)
			}
			span := time.Duration(tt.minutes) * m
			if !before.from.Equal(at.Add(-span)) || !before.to.Equal(at) || !after.from.Equal(start) || !after.to.Equal(start.Add(span)) {
				t.Fatalf("unexpected windows: %v %v", before, after)
			}
		})
	}
}
