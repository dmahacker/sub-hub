//go:build minute_lab

// Overlay this file into the patched Mihomo tunnel/statistic package only.
package statistic

import (
	"fmt"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestMinuteRetentionLoad(t *testing.T) {
	now := time.Unix(0, 0)
	ledger := NewLedger(func() time.Time { return now })
	const groups = 4096
	// Distinct maximum-length JSON keys, including across windows. This
	// deliberately exercises the ledger, not tracker validation or the API.
	pad := strings.Repeat("x", 1016-len(`{"key":"00000000"}`))
	for seq := uint64(1); seq <= 101; seq++ {
		for i := 0; i < groups; i++ {
			key := fmt.Sprintf(`{"key":"%04d%04d%s"}`, seq, i, pad)
			ledger.Add(key, seq, 3, 5)
		}
		if ledger.current.groups.Load() != 1024 {
			t.Fatalf("minute %d not full", seq)
		}
		if seq > 1 && (seq-1)%10 == 0 {
			// Both the current minute and the ten retained buckets are full.
			runtime.GC()
			var mem runtime.MemStats
			runtime.ReadMemStats(&mem)
			stat, err := os.ReadFile("/proc/self/statm")
			if err != nil {
				t.Fatal(err)
			}
			var size, resident uint64
			if _, err := fmt.Sscan(string(stat), &size, &resident); err != nil {
				t.Fatal(err)
			}
			t.Logf("sealed=%d liveHeapB=%d rssKiB=%d", seq-1, mem.HeapAlloc, resident*uint64(os.Getpagesize())/1024)
		}
		now = now.Add(time.Minute)
		page, err := ledger.Page(ledger.process, seq-1)
		earliest := uint64(1)
		if seq > 10 {
			earliest = seq - 9
		}
		if err != nil || len(page.Minutes) != 1 || page.Latest != seq || page.Earliest != earliest || page.Gap != "" {
			t.Fatalf("minute %d: bad retention or cursor: %v", seq, err)
		}
		m := page.Minutes[0]
		if m.Seq != seq || m.Upload != groups*3 || m.Download != groups*5 || len(m.Rows) != 1025 {
			t.Fatalf("minute %d: totals or row count", seq)
		}
		// Snapshot sorts by observed and label bytes. With equal observed and
		// zero-padded indices, the first 1024 admitted keys must appear once each.
		for i, r := range m.Rows[:1024] {
			want := fmt.Sprintf(`{"key":"%04d%04d%s"}`, seq, i, pad)
			if r.Reason != "" || r.Upload != 3 || r.Download != 5 || r.Observed != seq ||
				len(r.Labels) != 1016 || string(r.Labels) != want {
				t.Fatalf("minute %d: invalid detail at index %d", seq, i)
			}
		}
		if r := m.Rows[1024]; r.Reason != "overflow" || r.Upload != 3072*3 || r.Download != 3072*5 {
			t.Fatalf("minute %d: invalid overflow", seq)
		}
	}
}
