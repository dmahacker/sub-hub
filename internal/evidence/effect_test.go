package evidence

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"subhub/internal/identity"
	"subhub/internal/routing"
	"subhub/internal/stats"
	"subhub/internal/store"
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

func TestEffectReplacedSameSecondGenerations(t *testing.T) {
	f := setup(t, 1)
	publish := func(at time.Time, name, line string) stats.Segment {
		v, err := f.st.Publish(localConfig(line, false), at)
		check(t, err)
		f.version = v
		check(t, f.st.SaveOutput(store.Output{Device: "d", ConfigVersion: v, At: at.Add(time.Millisecond), Content: []byte(name)}, identity.Output{Device: "d", ID: name, ContentKey: name}))
		return stats.Segment{ID: name, State: "latest", From: at, To: f.now, Config: name, GeneratedAt: at}
	}
	parent := publish(f.at.Add(time.Minute), "parent", "fast")
	child := publish(f.at.Add(4*time.Minute), "child", "slow")
	version := f.version
	// Both outputs are replaced. Identical parent content reuses its marker.
	publish(f.at.Add(7*time.Minute), "parent", "fast")
	f.version = version
	f.commit(t, 0,
		sample(parent, f.at.Add(3*time.Minute), "one.example", "Fast", 17),
		sample(child, f.at.Add(5*time.Minute), "one.example", "Slow", 19),
		sample(parent, f.at.Add(5*time.Minute), "one.example", "Fast", 23),
	)
	got := f.effect(t, f.db, f.scope(), "one.example")
	if len(got.Rows) != 2 || got.Rows[0].Before != 17 || got.Rows[0].After != 0 || got.Rows[1].After != 19 {
		t.Fatalf("lost or misattributed same-second output: %+v", got)
	}
}

func TestPreviewAmbiguousSameSecondMarker(t *testing.T) {
	f := setup(t, 1)
	at := f.current.GeneratedAt
	v, err := f.st.Publish(localConfig("slow", false), at)
	check(t, err)
	out, err := f.st.Output("d")
	check(t, err)
	out.ConfigVersion = v
	meta, err := f.st.Identity(f.current.Config)
	check(t, err)
	check(t, f.st.SaveOutput(out, meta))
	f.commit(t, 0, sample(f.current, at.Add(time.Minute), "one.example", "Slow", 31))
	report, err := Preview(t.Context(), f.db, f.st, f.scope(), f.now, simulation())
	check(t, err)
	if report.UnknownBytes != 31 || report.Routes[0].Bytes != 0 {
		t.Fatalf("attributed an ambiguous shared marker: %+v", report)
	}
}

func TestEffectSubscriptionRequestWithoutAdoption(t *testing.T) {
	f := setup(t, 1)
	check(t, f.st.MarkFetched("d", f.at.Add(time.Minute)))
	f.commit(t, 0, sample(f.previous, f.at.Add(-time.Minute), "one.example", "Fast", 5), sample(f.previous, f.at.Add(time.Minute), "one.example", "Fast", 6))
	for _, db := range []*stats.DB{nil, f.db} {
		got := f.effect(t, db, f.scope(), "one.example")
		if len(got.Rows) != 0 || !strings.Contains(got.Summary, "收到订阅请求") || strings.Contains(got.Summary, "已拉取") || !strings.Contains(got.Summary, "待观察") || strings.Contains(got.Summary, "已观测") {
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

func TestPreviewAndEffectReusedMarker(t *testing.T) {
	f := setup(t, 1)
	at := f.at.Add(5 * time.Minute)
	// Publish A again after B. One A connection survived both changes.
	reused := f.publish(t, at, f.previous.Config, localConfig("fast", false))
	reused.ID = "second-A"
	post := at.Add(time.Minute)
	stale := sample(f.previous, post, "one.example", "Fast", 13)
	stale.Observed = reused
	missing := stale
	missing.Origin.ID = "undated"
	missing.Origin.GeneratedAt = time.Time{}
	missing.Download = 17
	f.commit(t, 0, sample(f.current, at.Add(-time.Minute), "one.example", "Slow", 5), stale, missing, sample(reused, post, "one.example", "Fast", 7))
	r := simulation()
	r.Routes[0].Before, r.Routes[0].After = "fast", "slow"
	preview, err := Preview(t.Context(), f.db, f.st, f.scope(), f.now, r)
	check(t, err)
	if preview.Routes[0].Bytes != 7 || preview.UnknownBytes != 35 {
		t.Errorf("reused marker preview = %+v", preview)
	}
	got := f.effect(t, f.db, f.scope(), "one.example")
	if len(got.Rows) != 2 || got.Rows[0].Line != "fast" || got.Rows[0].After != 7 || got.Rows[1].Before != 5 {
		t.Fatalf("reused marker effect = %+v", got)
	}
}

func TestPreviewAndEffectSameVersionRegeneration(t *testing.T) {
	f := setup(t, 1)
	out, err := f.st.Output("d")
	check(t, err)
	meta, err := f.st.Identity(f.current.Config)
	check(t, err)
	out.At = f.at.Add(2 * time.Minute)
	check(t, f.st.SaveOutput(out, meta))

	// Identical content keeps the original segment and generation time.
	// A different origin from the publication second remains ambiguous.
	tied := f.current
	tied.ID, tied.GeneratedAt = "boundary", f.at
	f.commit(t, 0,
		sample(f.previous, f.at.Add(-time.Minute), "one.example", "Fast", 5),
		sample(f.current, f.at.Add(time.Minute), "one.example", "Slow", 7),
		sample(f.current, f.at.Add(3*time.Minute), "one.example", "Slow", 11),
		sample(tied, f.at.Add(3*time.Minute), "one.example", "Slow", 13),
	)
	preview, err := Preview(t.Context(), f.db, f.st, f.scope(), f.now, simulation())
	check(t, err)
	if preview.Routes[0].Bytes != 18 || preview.UnknownBytes != 18 {
		t.Errorf("regenerated preview = %+v", preview)
	}
	got := f.effect(t, f.db, f.scope(), "one.example")
	if len(got.Rows) != 2 || got.Rows[0].Before != 5 || got.Rows[1].Line != "slow" || got.Rows[1].After != 18 {
		t.Fatalf("regenerated effect = %+v", got)
	}
}

func TestPreviewAndEffectLineAliases(t *testing.T) {
	f := setup(t, 1)
	at := f.at.Add(5 * time.Minute)
	cfg := localConfig("fast", false)
	cfg.Lines[1].Name = "secret private.line"
	cfg.Lines[0].Name = "direct"
	seg := f.publish(t, at, "aliased", cfg)
	post := at.Add(time.Minute)
	f.commit(t, 0, sample(f.current, at.Add(-time.Minute), "one.example", "Slow", 5), sample(seg, post, "one.example", cfg.Lines[1].Name, 7), sample(seg, post, "one.example", "direct", 11))
	r := simulation()
	r.Routes[0].Before, r.Routes[0].After = "fast", "slow"
	preview, err := Preview(t.Context(), f.db, f.st, f.scope(), f.now, r)
	check(t, err)
	if preview.Routes[0].Bytes != 7 || preview.UnknownBytes != 16 || strings.Contains(strings.Join(preview.Warnings, " "), "secret") {
		t.Errorf("aliased preview = %+v", preview)
	}
	got := f.effect(t, f.db, f.scope(), "one.example")
	if len(got.Rows) != 3 || got.Rows[0].Line != "direct" || got.Rows[0].After != 11 || got.Rows[1].Line != "fast" || got.Rows[1].After != 7 {
		t.Fatalf("aliased effect = %+v", got)
	}
}

func dynamicPublication(t *testing.T, f *fixture) routing.Pattern {
	t.Helper()
	before, after, result := dynamicSimulation(t, false)
	f.at = f.at.Add(5 * time.Minute)
	f.previous = f.publish(t, f.at.Add(-4*time.Minute), "parent", before)
	f.current = f.publish(t, f.at, "child", after)
	pattern, ok := result.DynamicPattern()
	if !ok {
		t.Fatal("missing dynamic pattern")
	}
	return pattern
}

func TestDynamicEffect(t *testing.T) {
	f := setup(t, 2)
	pattern := dynamicPublication(t, f)
	before, after := f.at.Add(-time.Minute), f.at.Add(time.Minute)
	for i := range f.instances {
		f.commit(t, i,
			sample(f.previous, before, "r2.example.org", "Slow", 5),
			sample(f.current, after, "r2.example.org", "direct", 7),
			sample(f.previous, after, "r2.example.org", "Slow", 11),
			sample(f.current, after, "r9.example.org", "direct", 13),
			sample(f.previous, before, "r8.example.org", "Slow", 17),
			sample(f.previous, after, "r8.example.org", "Slow", 19),
			sample(f.current, after, "r6.example.org", "", 23),
			sample(f.previous, before, "example.org", "Slow", 29),
			sample(f.current, after, "example.org", "direct", 31),
			sample(f.previous, before, "other.example.org", "Slow", 37),
			sample(f.current, after, "other.example.org", "direct", 41),
		)
	}
	effect := func(db *stats.DB, scope stats.AIScope) effectReport {
		t.Helper()
		got, err := EffectForPattern(t.Context(), db, f.st, scope, f.now, f.version, pattern)
		check(t, err)
		return got.(effectReport)
	}
	s := f.scope()
	s.Devices = append(s.Devices, "other")
	got := effect(f.db, s)
	if len(got.Rows) != 4 || !strings.Contains(got.Summary, "已生成") || !strings.Contains(got.Summary, "已观测") || !strings.Contains(got.Summary, "仅发布后核验到 1 个域名") || strings.Contains(got.Summary, "other") {
		t.Fatalf("wrong scope or new host attribution: %+v", got)
	}
	for _, row := range got.Rows {
		if row.Domain != "r2.example.org" || row.Device != "d" || !(row.Line == "slow" && row.Before == 5 && row.After == 0 || row.Line == "direct" && row.Before == 0 && row.After == 7) {
			t.Fatalf("compared unverified or nonmatching traffic: %+v", row)
		}
	}
	if got := effect(nil, s); len(got.Rows) != 0 || !strings.Contains(got.Summary, "已生成") || !strings.Contains(got.Summary, "待观察") || strings.Contains(got.Summary, "已观测") {
		t.Fatalf("no collector: %+v", got)
	}
	s.Devices = []string{"other"}
	s.AllTraffic = true
	if got := effect(f.db, s); len(got.Rows) != 0 || strings.Contains(got.Summary, "已生成") || strings.Contains(got.Summary, "已观测") {
		t.Fatalf("unaffected device: %+v", got)
	}
}

func TestDynamicEffectOnlyNewHost(t *testing.T) {
	f := setup(t, 1)
	pattern := dynamicPublication(t, f)
	f.commit(t, 0, sample(f.current, f.at.Add(time.Minute), "r9.example.org", "direct", 17))
	got, err := EffectForPattern(t.Context(), f.db, f.st, f.scope(), f.now, f.version, pattern)
	check(t, err)
	r := got.(effectReport)
	if len(r.Rows) != 0 || !strings.Contains(r.Summary, "已观测") || !strings.Contains(r.Summary, "待观察") {
		t.Fatalf("new observation isn't a comparison: %+v", r)
	}
}

func TestDynamicPreviewAndEffectTruncation(t *testing.T) {
	f := setup(t, 1)
	pattern := dynamicPublication(t, f)
	_, _, result := dynamicSimulation(t, false)
	rows := []stats.BucketRow{sample(f.previous, f.at.Add(-time.Minute), "r2.example.org", "Slow", 7)}
	for i := range 1001 {
		rows = append(rows, sample(f.current, f.at.Add(time.Minute), fmt.Sprintf("r%d.example.org", i), "direct", 9))
	}
	f.commit(t, 0, rows...)
	preview, err := Preview(t.Context(), f.db, f.st, f.scope(), f.now, result)
	check(t, err)
	if !preview.Truncated || !strings.Contains(preview.Coverage, "截断") || len(preview.Routes) != 1000 {
		t.Fatalf("truncated=%v coverage=%s routes=%d", preview.Truncated, preview.Coverage, len(preview.Routes))
	}
	got, err := EffectForPattern(t.Context(), f.db, f.st, f.scope(), f.now, f.version, pattern)
	check(t, err)
	r := got.(effectReport)
	if len(r.Rows) != 0 || !strings.Contains(r.Summary, "截断") || strings.Contains(r.Summary, "仅发布后核验到") {
		t.Fatalf("compared partial samples: %+v", r)
	}
}
