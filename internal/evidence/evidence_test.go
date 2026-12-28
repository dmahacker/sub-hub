package evidence

import (
	"fmt"
	"testing"
	"time"

	"subhub/internal/identity"
	"subhub/internal/model"
	"subhub/internal/stats"
	"subhub/internal/store"
)

type fixture struct {
	st                *store.Store
	db                *stats.DB
	now, at           time.Time
	previous, current stats.Segment
	version           int64
	instances         []stats.Instance
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func setup(t *testing.T, n int) *fixture {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(dir)
	check(t, err)
	t.Cleanup(func() { _ = st.Close() })
	db, err := stats.Open(dir)
	check(t, err)
	t.Cleanup(func() { _ = db.Close() })
	now := time.Now().UTC().Truncate(time.Minute).Add(30 * time.Second)
	f := &fixture{st: st, db: db, now: now, at: now.Truncate(time.Minute).Add(-10 * time.Minute)}
	for i := range n {
		in, err := db.CreateInstance(t.Context(), fmt.Sprintf("local%d", i), fmt.Sprintf("ws://example.test:%d", 9090+i), "secret", true)
		check(t, err)
		f.instances = append(f.instances, in)
	}
	f.previous = f.publish(t, f.at.Add(-time.Hour), "old", localConfig("fast", false))
	f.current = f.publish(t, f.at, "new", localConfig("slow", false))
	return f
}

func (f *fixture) publish(t *testing.T, at time.Time, name string, cfg model.Config) stats.Segment {
	t.Helper()
	v, err := f.st.Publish(cfg, at)
	check(t, err)
	f.version = v
	generated := at.Add(time.Second)
	out := store.Output{Device: "d", ConfigVersion: v, Content: []byte("secret"), At: generated}
	meta := identity.Output{ID: name, Device: "d", ContentKey: name, DeviceName: "secret"}
	check(t, f.st.SaveOutput(out, meta))
	return stats.Segment{ID: name, State: "latest", From: generated, To: f.now, Device: "secret", Config: name, GeneratedAt: generated}
}

func (f *fixture) commit(t *testing.T, idx int, rows ...stats.BucketRow) {
	t.Helper()
	in := f.instances[idx]
	check(t, f.db.Commit(t.Context(), stats.Batch{InstanceID: in.ID, Generation: in.Generation, Sequence: 1, Rows: rows,
		Coverage: []stats.CoverageSpan{{From: f.at.Add(-5 * time.Minute), To: f.at.Add(5 * time.Minute)}},
	}))
}

func sample(seg stats.Segment, at time.Time, domain, line string, bytes int64) stats.BucketRow {
	r := stats.BucketRow{Minute: at, Observed: seg, Origin: seg, Domain: domain, Line: line, Outbound: "proxy", Download: bytes}
	if line == "direct" {
		r.Line, r.Outbound = stats.DBNotApplicable, "direct"
	}
	if line == "" {
		r.Outbound, r.UnknownReason = "unknown", "gap"
	}
	return r
}
