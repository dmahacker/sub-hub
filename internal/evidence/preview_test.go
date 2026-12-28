package evidence

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"subhub/internal/identity"
	"subhub/internal/model"
	"subhub/internal/routing"
	"subhub/internal/rules"
	"subhub/internal/stats"
	"subhub/internal/store"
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

func TestLimitSamplesPreservesRisksAtJSONBoundary(t *testing.T) {
	r := Report{MatchedDomains: new(int), UnknownBytes: 42, Coverage: "完整",
		Diff: []string{"+ suffix"}, Conflicts: []routing.Conflict{{Detail: strings.Repeat("冲突", 500)}},
		Warnings: []string{strings.Repeat("冲突", 500), "估算有误差", "观测"}, observationCount: 1,
		Routes: []Route{{Route: routing.Route{Domain: "one.example"}}, {Route: routing.Route{Domain: "two.example"}}},
	}
	want := r
	want.Truncated = true
	want.Warnings = []string{"估算有误差"}
	encoded, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{2, 1} {
		limit := len(encoded) - (2 - n)
		got, err := r.LimitSamples(limit)
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(got)
		if err != nil || len(data) > limit || !got.Truncated || len(got.Routes) != n || len(got.Conflicts) != 1 || !slices.Equal(got.Warnings, want.Warnings) || got.UnknownBytes != 42 {
			t.Fatalf("budget=%d, encoded=%d, routes=%d, warnings=%d, error=%v", limit, len(data), len(got.Routes), len(got.Warnings), err)
		}
	}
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
	if strings.Contains(string(encoded), `"matchedDomains"`) {
		t.Fatalf("static exact routes aren't observed hosts: %s", encoded)
	}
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

func dynamicSimulation(t *testing.T, uncertain bool) (model.Config, model.Config, routing.Result) {
	t.Helper()
	local := model.Overlay{
		Categories: []model.CategoryOp{{Op: "add", Name: "downloads", Target: &model.Target{Kind: "line", Line: "slow"}}},
		Sections:   []model.SectionOp{{Op: "add", ID: "early", Category: "downloads", Rules: []string{"DOMAIN,r1.example.org"}}},
	}
	if uncertain {
		local.Sections[0].Rules = append(local.Sections[0].Rules, "DOMAIN-REGEX,^secret$")
	}
	local.Sections = append(local.Sections, model.SectionOp{Op: "add", ID: "anchor", Category: "downloads", Rules: []string{"DOMAIN-SUFFIX,example.org"}})
	cfg := model.Config{
		DefaultLine: "fast", Lines: localConfig("slow", false).Lines,
		Layers: []model.Layer{
			{ID: "local", Overlay: local},
			{ID: "override", Overlay: model.Overlay{
				Categories: []model.CategoryOp{{Op: "set", Name: "downloads", Target: &model.Target{Kind: "line", Line: "fast"}}},
			}},
			{ID: routing.LayerID},
		},
		Devices: []model.Device{
			{ID: "d", Format: "mihomo", Layers: []string{"local", routing.LayerID}},
			{ID: "second", Format: "mihomo", Layers: []string{"local", "override", routing.LayerID}},
			{ID: "other", Format: "mihomo", Layers: []string{"local"}},
		},
	}
	resolve := func(cfg model.Config, enabled []string) (rules.Resolved, error) {
		in := rules.Input{Lines: cfg.Lines, DefaultLine: cfg.DefaultLine, Base: rules.INI{Final: "rest", Defaults: map[string]model.Target{"rest": {Kind: "default"}}}}
		for _, l := range cfg.Layers {
			if slices.Contains(enabled, l.ID) {
				in.Layers = append(in.Layers, rules.Layer{ID: l.ID, Overlay: l.Overlay})
			}
		}
		return rules.Resolve(in), nil
	}
	change := routing.Change{Action: "set", Match: "regex", Domain: "Example.org", Pattern: `r[0-9]+`, Line: "direct"}
	next, result, err := routing.Preview(cfg, []string{"d", "second"}, []routing.Change{change}, resolve)
	check(t, err)
	return cfg, next, result
}

func TestDynamicPreview(t *testing.T) {
	f := setup(t, 2)
	_, _, result := dynamicSimulation(t, false)
	preview := func(db *stats.DB, scope stats.AIScope, result routing.Result, want int) Report {
		t.Helper()
		got, err := Preview(t.Context(), db, f.st, scope, f.now, result)
		check(t, err)
		encoded, err := json.Marshal(got)
		check(t, err)
		var wire struct {
			MatchedDomains *int               `json:"matchedDomains"`
			Conflicts      []routing.Conflict `json:"conflicts"`
		}
		check(t, json.Unmarshal(encoded, &wire))
		if wire.MatchedDomains == nil || *wire.MatchedDomains != want || !slices.Equal(got.Diff, result.Diff) || !got.Manual {
			t.Fatalf("wrong matched host count or static diff: %s", encoded)
		}
		if len(wire.Conflicts) == 0 || !slices.Equal(wire.Conflicts, result.Conflicts) || strings.Contains(string(encoded), "secret") {
			t.Fatalf("missing or unsafe dynamic evidence: %s", encoded)
		}
		for _, c := range wire.Conflicts {
			if !slices.Contains(got.Warnings, c.Detail) {
				t.Fatalf("conflict missing original warning: %+v", c)
			}
		}
		return got
	}
	for _, db := range []*stats.DB{nil, f.db} {
		if got := preview(db, f.scope(), result, 0); len(got.Routes) != 0 || len(got.Diff) == 0 {
			t.Fatalf("invented traffic for a static change: %+v", got)
		}
	}
	at := f.at.Add(time.Minute)
	gap := sample(f.current, at, "r4.example.org", "Slow", 29)
	gap.Origin = stats.Segment{}
	unrelated := gap
	unrelated.Domain = "miss.example.org"
	f.commit(t, 0,
		sample(f.current, at, "r1.example.org", "Slow", 5),
		sample(f.current, at, "r2.example.org", "Slow", 7),
		sample(f.current, at, "r2.example.org", "", 11),
		sample(f.previous, at, "r3.example.org", "Fast", 13),
		sample(f.current, at, "", "Slow", 17), gap, unrelated,
		sample(f.current, at, "example.org", "Slow", 100),
		sample(f.current, at, "r5.notexample.org", "Slow", 100),
		sample(f.current, at, "r6.example.org.evil", "Slow", 100),
		sample(f.current, at, "miss.example.org", "", 100),
	)
	f.commit(t, 1, sample(f.current, at, "r2.example.org", "Slow", 19))
	s := f.scope()
	s.Instances = s.Instances[:1]
	got := preview(f.db, s, result, 3)
	if len(got.Routes) != 3 || got.UnknownBytes != 41 || !strings.Contains(got.Coverage, "%") || got.Truncated {
		t.Fatalf("incorrect observed sample scope: %+v", got)
	}
	wantBytes := map[string]int64{"r1.example.org": 0, "r2.example.org": 7, "r3.example.org": 0}
	for _, r := range got.Routes {
		want, ok := result.RouteFor("d", r.Domain)
		bytes, observed := wantBytes[r.Domain]
		if !ok || !observed || r.Route != want || r.Instance != s.Instances[0] || r.Shadowed != (r.Domain == "r1.example.org") || r.Bytes != bytes {
			t.Fatalf("incorrect route or estimate: %+v", r)
		}
		delete(wantBytes, r.Domain)
	}
	s.AllTraffic = true
	if got := preview(f.db, s, result, 3); got.UnknownBytes != 70 {
		t.Fatalf("unattributed traffic: %+v", got)
	}
	s.AllTraffic = false
	_, _, uncertain := dynamicSimulation(t, true)
	if got := preview(f.db, s, uncertain, 3); got.UnknownBytes != 48 || !slices.ContainsFunc(got.Routes, func(r Route) bool { return r.Domain == "r2.example.org" && r.Uncertain && r.Bytes == 0 }) {
		t.Fatalf("uncertain traffic: %+v", got)
	}
	both := preview(f.db, f.scope(), result, 3)
	if !reflect.DeepEqual(both, preview(f.db, f.scope(), result, 3)) {
		t.Fatalf("unstable preview: %+v", both)
	}
	if len(both.Routes) != 4 || both.UnknownBytes != 0 || !slices.ContainsFunc(both.Routes, func(r Route) bool {
		return r.Instance == f.instances[1].ID && r.Domain == "r2.example.org" && r.Bytes == 19
	}) {
		t.Fatalf("combined instances: %+v", both)
	}
	s.Devices = []string{"other"}
	if got := preview(f.db, s, result, 0); len(got.Routes) != 0 || got.UnknownBytes != 0 {
		t.Fatalf("outside grant: %+v", got)
	}
	s = f.scope()
	s.BeforeRead = func(time.Time) error { return stats.ErrInvalidQuery }
	if _, err := Preview(t.Context(), f.db, f.st, s, f.now, result); err != stats.ErrInvalidQuery {
		t.Fatalf("masked sampling failure: %v", err)
	}
}

func TestDynamicPreviewObservedDevicePairs(t *testing.T) {
	f := setup(t, 1)
	_, _, result := dynamicSimulation(t, false)
	second := f.current
	second.ID, second.Config = "second-marker", "second-marker"
	check(t, f.st.SaveOutput(store.Output{Device: "second", ConfigVersion: f.version, Content: []byte("second"), At: second.GeneratedAt}, identity.Output{Device: "second", ID: second.Config, ContentKey: second.Config}))
	at := f.at.Add(time.Minute)
	f.commit(t, 0,
		sample(f.current, at, "r2.example.org", "Slow", 5),
		sample(second, at, "r2.example.org", "Fast", 7),
		sample(second, at, "r3.example.org", "Fast", 11),
	)
	s := f.scope()
	s.Devices = append(s.Devices, "second")
	got, err := Preview(t.Context(), f.db, f.st, s, f.now, result)
	check(t, err)
	if got.MatchedDomains == nil || *got.MatchedDomains != 2 || len(got.Routes) != 3 || got.UnknownBytes != 0 {
		t.Fatalf("wrong device/host scope: %+v", got)
	}
	want := map[target]int64{{"d", "r2.example.org"}: 5, {"second", "r2.example.org"}: 7, {"second", "r3.example.org"}: 11}
	for _, route := range got.Routes {
		key := target{route.Device, route.Domain}
		if b, ok := want[key]; !ok || b != route.Bytes || route.After != "direct" {
			t.Fatalf("wrong device attribution: %+v", route)
		}
		delete(want, key)
	}
}
