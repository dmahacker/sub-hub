package evidence

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"subhub/internal/routing"
	"subhub/internal/stats"
)

func (f *fixture) scope() stats.AIScope {
	s := stats.AIScope{Days: 1, Now: f.now, Lookup: f.st.Identity, Devices: []string{"d"}}
	for _, in := range f.instances {
		s.Instances = append(s.Instances, in.ID)
	}
	return s
}

func simulation() routing.Result {
	return routing.Result{Manual: true, Diff: []string{"+ DOMAIN,one.example"}, Devices: []string{"d"}, Warnings: []string{"manual"}, Routes: []routing.Route{
		{Device: "d", Domain: "one.example", Before: "slow", After: "fast"},
		{Device: "d", Domain: "two.example", Before: "direct", After: "slow", Uncertain: true},
	}}
}

func TestPreview(t *testing.T) {
	f := setup(t, 1)
	at := f.at.Add(time.Minute)
	f.commit(t, 0,
		sample(f.current, at, "one.example", "Slow", 7),
		sample(f.current, at, "one.example", "", 11),
		sample(f.current, at, "one.example", "Fast", 13),
		sample(f.previous, at, "one.example", "Slow", 17),
		sample(f.current, at, "two.example", "direct", 19),
		sample(f.current, at, "", "Slow", 23),
		sample(f.current, at, "unrelated.example", "Slow", 1000),
	)
	result := simulation()
	report, err := Preview(t.Context(), f.db, f.st, f.scope(), f.now, result)
	check(t, err)
	if !report.Manual || !slices.Equal(report.Diff, result.Diff) || !slices.Equal(report.Devices, result.Devices) || !slices.Contains(report.Warnings, "manual") || len(report.Routes) != 2 || report.Routes[0].Bytes != 7 || report.Routes[1].Bytes != 0 || report.UnknownBytes != 83 || report.Truncated {
		t.Fatalf("preview = %+v", report)
	}
	encoded, err := json.Marshal(report)
	check(t, err)
	if !strings.Contains(report.Coverage, "%") || strings.Contains(string(encoded), "secret") || !strings.Contains(strings.Join(report.Warnings, " "), "观测") {
		t.Fatalf("coverage/paths = %s", encoded)
	}
	s := f.scope()
	s.Now = f.now.Add(time.Second)
	again, err := Preview(t.Context(), f.db, f.st, s, s.Now, result)
	check(t, err)
	if !reflect.DeepEqual(again, report) {
		t.Fatalf("unstable preview: %+v", again)
	}
}

func TestPreviewSeparateInstances(t *testing.T) {
	f := setup(t, 2)
	for i := range f.instances {
		f.commit(t, i, sample(f.current, f.at.Add(time.Minute), "one.example", "Slow", 7), sample(f.current, f.at.Add(time.Minute), "one.example", "", 9))
	}
	result := simulation()
	result.Routes = result.Routes[:1]
	report, err := Preview(t.Context(), f.db, f.st, f.scope(), f.now, result)
	check(t, err)
	if report.UnknownBytes != 0 || len(report.Routes) != 2 || report.Routes[0].Instance == report.Routes[1].Instance || report.Routes[0].Bytes != 7 || report.Routes[1].Bytes != 7 || !strings.Contains(strings.Join(report.Warnings, " "), "9") {
		t.Fatalf("combined potential cascade: %+v", report)
	}
}

func TestPreviewStatic(t *testing.T) {
	f := setup(t, 1)
	for _, db := range []*stats.DB{nil, f.db} {
		s := f.scope()
		if db != nil {
			s.Instances = nil
		}
		got, err := Preview(t.Context(), db, f.st, s, f.now, simulation())
		check(t, err)
		if len(got.Routes) != 2 || got.Routes[0].Bytes != 0 || !strings.Contains(got.Coverage, "静态") {
			t.Fatalf("missing static report %+v", got)
		}
	}
}

func TestPreviewAndEffectTruncation(t *testing.T) {
	f := setup(t, 1)
	rows := []stats.BucketRow{sample(f.previous, f.at.Add(-time.Minute), "one.example", "Fast", 1)}
	for i := range 1001 {
		rows = append(rows, sample(f.current, f.at.Add(time.Minute), "one.example", fmt.Sprintf("path%d", i), 2))
	}
	f.commit(t, 0, rows...)
	r, err := Preview(t.Context(), f.db, f.st, f.scope(), f.now, simulation())
	check(t, err)
	if !r.Truncated || !strings.Contains(r.Coverage, "截断") || r.Routes[0].Bytes != 0 {
		t.Fatal(r)
	}
	got := f.effect(t, f.db, f.scope(), "one.example")
	if len(got.Rows) > 0 || !strings.Contains(got.Summary, "截断") || !strings.Contains(got.Summary, "待观察") {
		t.Fatal(got)
	}
}

func TestPreviewAndEffectFailedGeneration(t *testing.T) {
	f := setup(t, 1)
	at := f.current.GeneratedAt
	v, err := f.st.Publish(localConfig("fast", false), at)
	check(t, err)
	f.version = v
	check(t, f.st.OutputFailed("d", "secret", at.Add(time.Second)))
	f.commit(t, 0, sample(f.current, at.Add(time.Minute), "one.example", "Slow", 31))
	r, err := Preview(t.Context(), f.db, f.st, f.scope(), f.now, simulation())
	check(t, err)
	if r.UnknownBytes != 31 || r.Routes[0].Bytes != 0 {
		t.Fatalf("previous output counted at version boundary: %+v", r)
	}
	got := f.effect(t, f.db, f.scope(), "one.example")
	if !strings.Contains(got.Summary, "生成失败") || !strings.Contains(got.Summary, "待观察") || strings.Contains(got.Summary, "已观测") {
		t.Fatal(got)
	}
}

func TestPreviewUnattributedAndDuplicates(t *testing.T) {
	f := setup(t, 1)
	at := f.at.Add(time.Minute)
	gap := sample(f.current, at, "one.example", "Slow", 31)
	gap.Origin = stats.Segment{}
	f.commit(t, 0, sample(f.current, at, "one.example", "Slow", 7), gap)
	r := simulation()
	r.Routes = append(r.Routes, r.Routes[0])
	for _, all := range []bool{false, true} {
		s := f.scope()
		s.AllTraffic = all
		got, err := Preview(t.Context(), f.db, f.st, s, f.now, r)
		check(t, err)
		var want int64
		if all {
			want = 31
		}
		if len(got.Routes) != 2 || got.Routes[0].Bytes != 7 || got.UnknownBytes != want {
			t.Fatalf("all=%t: %+v", all, got)
		}
	}
}
