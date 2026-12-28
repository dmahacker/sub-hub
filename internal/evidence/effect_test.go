package evidence

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"subhub/internal/stats"
)

type response struct {
	Summary string
	Rows    []struct {
		Device, Domain, Instance, Line string
		Before, After                  int64
	}
}

func (f *fixture) effect(t *testing.T, db *stats.DB, scope stats.AIScope, domains ...string) response {
	t.Helper()
	got, err := Effect(t.Context(), db, f.st, scope, f.now, f.version, domains)
	check(t, err)
	b, err := json.Marshal(got)
	check(t, err)
	if strings.Contains(string(b), "secret") {
		t.Fatalf("leaked sensitive data: %s", b)
	}
	var result response
	check(t, json.Unmarshal(b, &result))
	return result
}

func TestEffect(t *testing.T) {
	f := setup(t, 2)
	before, after := f.at.Add(-time.Minute), f.at.Add(time.Minute)
	for i := range f.instances {
		f.commit(t, i,
			sample(f.previous, before, "one.example", "Fast", 5),
			sample(f.current, after, "one.example", "Slow", 6),
			sample(f.previous, after, "one.example", "Fast", 11),
			sample(f.previous, f.at.Add(-11*time.Minute), "one.example", "Fast", 17),
			sample(f.current, after, "one.example", "", 19),
			sample(f.current, after, "unrelated.example", "Slow", 23),
		)
	}
	got := f.effect(t, f.db, f.scope())
	for _, want := range []string{"已发布", "已生成", "已观测", "50.0%", "10 分钟"} {
		if !strings.Contains(got.Summary, want) {
			t.Fatalf("missing %q in summary %s", want, got.Summary)
		}
	}
	if len(got.Rows) != 4 {
		t.Fatalf("unexpected rows: %+v", got)
	}
	for _, in := range f.instances {
		var fast, slow bool
		for _, row := range got.Rows {
			if row.Instance != in.ID || row.Device != "d" || row.Domain != "one.example" {
				continue
			}
			if row.Line == "fast" && row.Before == 5 && row.After == 0 {
				fast = true
			}
			if row.Line == "slow" && row.Before == 0 && row.After == 6 {
				slow = true
			}
		}
		if !fast || !slow {
			t.Fatalf("wrong comparison for %s: %+v", in.ID, got)
		}
	}
}

func TestEffectFetchedWithoutAdoption(t *testing.T) {
	f := setup(t, 1)
	check(t, f.st.MarkFetched("d", f.at.Add(time.Minute)))
	f.commit(t, 0, sample(f.previous, f.at.Add(-time.Minute), "one.example", "Fast", 5), sample(f.previous, f.at.Add(time.Minute), "one.example", "Fast", 6))
	for _, db := range []*stats.DB{nil, f.db} {
		got := f.effect(t, db, f.scope(), "one.example")
		if len(got.Rows) != 0 || !strings.Contains(got.Summary, "已拉取") || !strings.Contains(got.Summary, "待观察") || strings.Contains(got.Summary, "已观测") {
			t.Fatalf("incorrect adoption: %+v", got)
		}
	}
}

func TestEffectScopeAndCrossInstance(t *testing.T) {
	f := setup(t, 2)
	f.commit(t, 0, sample(f.previous, f.at.Add(-time.Minute), "one.example", "Fast", 5))
	f.commit(t, 1, sample(f.current, f.at.Add(time.Minute), "one.example", "Slow", 7))
	got := f.effect(t, f.db, f.scope(), "one.example")
	if len(got.Rows) != 0 || !strings.Contains(got.Summary, "待观察") {
		t.Fatalf("different instances compared: %+v", got)
	}
	s := f.scope()
	s.Devices = nil
	got = f.effect(t, f.db, s, "one.example")
	if len(got.Rows) != 0 || strings.Contains(got.Summary, "已生成") {
		t.Fatalf("empty scope: %+v", got)
	}
}
