package stats

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"subhub/internal/identity"
)

func aiFixture(t *testing.T) (*DB, AIScope, string) {
	t.Helper()
	ctx := t.Context()
	db := openTestDB(t, t.TempDir())
	one := dbMust[Instance](t)(db.CreateInstance(ctx, "sensitive-name", "ws://one:1", "secret", true))
	two := dbMust[Instance](t)(db.CreateInstance(ctx, "other", "ws://two:1", "", true))
	at := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	boundary, end := at.Add(time.Minute), at.Add(2*time.Minute)
	segment := func(id, state string) Segment {
		// Both subscriptions had the same display name, equal to an authorized ID.
		return Segment{ID: "private-session-" + id, State: state, Device: "home", Config: id, From: at, To: end}
	}
	old, current, other := segment("before", "old"), segment("after", "path"), segment("other", "latest")
	rows := []BucketRow{
		{Minute: at, Observed: other, Origin: old, Domain: "cdn.example", Line: "Premium", SourceIP: "192.168.1.9", Outbound: "proxy", Node: "n@node.example:443", Provider: "sensitive-provider", Category: "video-192.168.1.9", Rule: "SRC-IP-CIDR,192.168.1.0/24", Upload: 4, Download: 3},
		{Minute: at, Observed: old, Origin: old, Domain: "cdn.example", Line: "Premium", SourceIP: "192.168.1.9", Outbound: "proxy", Download: 2},
		{Minute: boundary, Observed: current, Origin: current, Domain: "cdn.example", Line: DBNotApplicable, SourceIP: "192.168.1.9", Outbound: "direct", Rule: "DOMAIN,cdn.example", Download: 15},
		{Minute: boundary, Observed: current, Origin: old, Domain: "cdn.example", Line: "Premium", SourceIP: "192.168.1.9", Outbound: "proxy", Download: 1},
		{Minute: boundary, Observed: current, Origin: current, Domain: "partial.example", Line: "", Outbound: "proxy", Download: 6},
		{Minute: boundary, Observed: current, Origin: current, Line: "host.node.example:443", Outbound: "proxy", Download: 5},
		{Minute: at, Observed: old, Origin: other, Domain: "forbidden.example", Outbound: "proxy", Download: 100},
		{Minute: at, Observed: old, Origin: segment("expired", "old"), Domain: "expired.example", Download: 200},
		{Minute: at, Observed: old, Origin: segment("mismatch", "path"), Domain: "mismatch.example", Download: 300},
		{Minute: at, Observed: old, Origin: segment("unknown", "unknown"), Domain: "unknown.example", Download: 400},
		{Minute: at, Observed: old, Domain: "gap.example", Download: 500},
	}
	if err := db.Commit(ctx, Batch{InstanceID: one.ID, Generation: one.Generation, Sequence: 1, Rows: rows, Coverage: []CoverageSpan{
		{From: at.Add(15 * time.Second), To: boundary.Add(20 * time.Second)}, {From: boundary, To: boundary.Add(30 * time.Second)},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := db.Commit(ctx, Batch{InstanceID: two.ID, Generation: two.Generation, Sequence: 1, Rows: []BucketRow{
		{Minute: at, Observed: old, Origin: old, Domain: "cdn.example", Line: "Premium", Outbound: "proxy", Download: 2000},
	}}); err != nil {
		t.Fatal(err)
	}
	lookup := func(id string) (identity.Output, error) {
		switch id {
		case "other":
			return identity.Output{ID: id, Device: "office"}, nil
		case "expired":
			return identity.Output{}, errors.New("secret lookup error")
		case "mismatch":
			return identity.Output{ID: "before", Device: "home"}, nil
		}
		return identity.Output{ID: id, Device: "home", DeviceName: "sensitive-name"}, nil
	}
	return db, AIScope{Instances: []string{one.ID}, Devices: []string{"home"}, Days: 1, Now: end, Lookup: lookup}, two.ID
}

func TestAISamplesOriginAndWindows(t *testing.T) {
	db, scope, second := aiFixture(t)
	end := scope.Now
	start, mid := end.Add(-2*time.Minute), end.Add(-time.Minute)
	samples := func(from, to time.Time, domains ...string) AISampleResult {
		return dbMust[AISampleResult](t)(db.AISamples(t.Context(), scope, from, to, domains))
	}
	before := samples(start, mid, "CDN.Example.", "cdn.example")
	if len(before.Rows) != 1 || before.Truncated || before.Coverage.CoveredSeconds != 45 || before.Coverage.ExpectedSeconds != 60 || before.Coverage.Unknown != (QueryAmount{}) {
		t.Fatalf("before: %+v", before)
	}
	a := before.Rows[0]
	if a.Instance != scope.Instances[0] || a.Device != "home" || a.Domain != "cdn.example" || a.Line != "Premium" || a.Config != "before" || a.Bytes != 9 || !a.Verified {
		t.Fatal(a)
	}
	after := samples(mid, end, "cdn.example")
	if len(after.Rows) != 2 || after.Coverage.CoveredSeconds != 30 || after.Rows[0].Bytes != 15 || after.Rows[0].Config != "after" || after.Rows[0].Line != "direct" || !after.Rows[0].Verified || after.Rows[1].Config != "before" || after.Rows[1].Bytes != 1 {
		t.Fatalf("after, including continuing connection: %+v", after)
	}
	all := samples(start, end)
	if got := samples(start, end, "cdn.example", ""); len(got.Rows) != 3 || got.Rows[2].Domain != "" || got.Rows[2].Verified || got.Rows[2].Bytes != 5 {
		t.Fatalf("target and missing-domain rows: %+v", got)
	}
	if got := samples(start, end, ""); len(got.Rows) != 1 || got.Rows[0].Domain != "" || got.Rows[0].Verified || got.Rows[0].Bytes != 5 {
		t.Fatalf("missing domain only: %+v", got)
	}
	if len(all.Rows) != 4 || all.Rows[2].Verified || all.Rows[3].Verified || all.Rows[3].Domain != "" || strings.Contains(all.Rows[3].Line, "node.example") || all.Coverage.Unknown != (QueryAmount{}) {
		t.Fatalf("scoped: %+v", all)
	}
	scope.Instances = append(scope.Instances, second)
	if got := samples(start, end, "cdn.example"); len(got.Rows) != 3 || got.Rows[0].Instance != second || got.Rows[0].Bytes != 2000 || got.Coverage.ExpectedSeconds != 240 {
		t.Fatalf("cascades: %+v", got)
	}
	scope.Devices = []string{"office"}
	if got := samples(start, end); len(got.Rows) != 1 || got.Rows[0].Device != "office" || got.Rows[0].Bytes != 100 {
		t.Fatalf("wrong owner: %+v", got)
	}
	scope.AllTraffic, scope.Devices = true, nil
	got := samples(start, end)
	if len(got.Rows) != 10 || got.Rows[1].Verified || got.Rows[1].Device != "" || got.Coverage.Unknown.Download != 1400 {
		t.Fatalf("whole instance: %+v", got)
	}
}

func TestAISamplesUnderDomain(t *testing.T) {
	db, scope, _ := aiFixture(t)
	ctx := t.Context()
	end := scope.Now
	start, mid := end.Add(-2*time.Minute), end.Add(-time.Minute)
	home := Segment{ID: "home-origin", Config: "after", State: "latest", From: mid, To: end}
	office := Segment{ID: "office-origin", Config: "other", State: "latest", From: mid, To: end}
	batch := Batch{InstanceID: scope.Instances[0], Generation: 1, Sequence: 2, Rows: []BucketRow{
		{Minute: mid, Observed: home, Origin: home, Domain: "a.b.cdn.example", Outbound: "direct", Download: 20},
		{Minute: mid, Observed: home, Origin: home, Domain: "notcdn.example", Download: 2000},
		{Minute: mid, Observed: home, Origin: home, Domain: "cdn.example.evil", Download: 3000},
		{Minute: mid, Observed: home, Origin: office, Domain: "private.cdn.example", Download: 4000},
		{Minute: mid, Observed: home, Origin: office, Download: 5000},
	}}
	if err := db.Commit(ctx, batch); err != nil {
		t.Fatal(err)
	}
	got := dbMust[AISampleResult](t)(db.AISamplesUnderDomain(ctx, scope, start, end, "CDN.Example."))
	if got.Truncated || len(got.Rows) != 4 || got.Coverage.Unknown != (QueryAmount{}) || got.Coverage.CoveredSeconds != 75 {
		t.Fatalf("domain boundary and coverage: %+v", got)
	}
	for i, domain := range []string{"a.b.cdn.example", "cdn.example", "cdn.example", ""} {
		row := got.Rows[i]
		if row.Instance != scope.Instances[0] || row.Device != "home" || row.Domain != domain || row.Verified != (domain != "") {
			t.Fatalf("row %d: %+v", i, row)
		}
	}
	before := dbMust[AISampleResult](t)(db.AISamplesUnderDomain(ctx, scope, start, mid, "cdn.example"))
	if len(before.Rows) != 1 || before.Rows[0].Bytes != 9 {
		t.Fatalf("exclusive end: %+v", before)
	}
	exact := dbMust[AISampleResult](t)(db.AISamples(ctx, scope, start, end, []string{"cdn.example"}))
	if len(exact.Rows) != 2 || exact.Rows[0].Bytes != 15 || exact.Rows[1].Bytes != 10 {
		t.Fatalf("exact samples: %+v", exact)
	}
	for _, domain := range []string{"", "*.example", "(?i).*", "%._", "' OR 1=1 --", "https://cdn.example", "127.0.0.1"} {
		if _, err := db.AISamplesUnderDomain(ctx, scope, start, end, domain); !errors.Is(err, ErrInvalidQuery) {
			t.Errorf("domain %q: %v", domain, err)
		}
	}
	if _, err := db.AISamplesUnderDomain(ctx, scope, end.Add(-25*time.Hour), end, "cdn.example"); !errors.Is(err, ErrInvalidQuery) {
		t.Errorf("outside authorized window: %v", err)
	}

	batch.Sequence++
	batch.Rows = nil
	for i := 1; i <= aiSampleLimit+1; i++ {
		batch.Rows = append(batch.Rows, BucketRow{Minute: mid, Observed: home, Origin: home, Domain: fmt.Sprintf("%d.many.example", i), Download: int64(i)})
	}
	if err := db.Commit(ctx, batch); err != nil {
		t.Fatal(err)
	}
	many := dbMust[AISampleResult](t)(db.AISamplesUnderDomain(ctx, scope, mid, end, "many.example"))
	if !many.Truncated || len(many.Rows) != aiSampleLimit || many.Rows[0].Bytes != aiSampleLimit+1 || many.Coverage.Unknown.Download != (aiSampleLimit+1)*(aiSampleLimit+2)/2 {
		t.Fatalf("truncated=%t rows=%d unknown=%+v", many.Truncated, len(many.Rows), many.Coverage.Unknown)
	}
}

func TestAISamplesKeepOriginGenerationsSeparate(t *testing.T) {
	db, scope, _ := aiFixture(t)
	at := scope.Now.Add(-time.Minute)
	old := Segment{ID: "A1", Config: "before", State: "old", GeneratedAt: at.Add(-time.Hour), From: at, To: scope.Now}
	current := old
	current.ID, current.GeneratedAt, current.State = "A2", at, "latest"
	rows := []BucketRow{
		{Minute: at, Observed: current, Origin: old, Domain: "reuse.example", Line: "line", Outbound: "proxy", Download: 13},
		{Minute: at, Observed: current, Origin: current, Domain: "reuse.example", Line: "line", Outbound: "proxy", Download: 7},
	}
	if err := db.Commit(t.Context(), Batch{InstanceID: scope.Instances[0], Generation: 1, Sequence: 2, Rows: rows}); err != nil {
		t.Fatal(err)
	}
	got := dbMust[AISampleResult](t)(db.AISamples(t.Context(), scope, at, scope.Now, []string{"reuse.example"}))
	if len(got.Rows) != 2 || got.Rows[0].Bytes != 13 || got.Rows[1].Bytes != 7 || !got.Rows[0].OriginGeneratedAt.Equal(old.GeneratedAt) || !got.Rows[1].OriginGeneratedAt.Equal(current.GeneratedAt) {
		t.Fatalf("merged distinct origin generations: %+v", got.Rows)
	}
}

func TestAIQueryAliasesCredentialLabels(t *testing.T) {
	db, scope, _ := aiFixture(t)
	at := scope.Now.Add(-time.Minute)
	seg := Segment{ID: "credentials", Config: "before", State: "latest", From: at, To: scope.Now}
	row := BucketRow{Minute: at, Observed: seg, Origin: seg, Domain: "labels.example", Line: "sk-example", Category: "SK-private", Outbound: "proxy", Download: 13}
	if err := db.Commit(t.Context(), Batch{InstanceID: scope.Instances[0], Generation: 1, Sequence: 2, Rows: []BucketRow{row}}); err != nil {
		t.Fatal(err)
	}
	for _, dim := range []string{"line", "category"} {
		q := Query{GroupBy: dim, Filters: map[string][]string{"domain": {"v:labels.example"}}}
		got := dbMust[any](t)(db.AIQuery(t.Context(), scope, scope.Now, q)).(aiQueryResult)
		if len(got.Rows) != 1 || !strings.HasPrefix(got.Rows[0].Label, dim+":") || strings.Contains(strings.ToLower(got.Rows[0].Key), "sk-") {
			t.Errorf("credential-like %s not aliased: %+v", dim, got.Rows)
			continue
		}
		q.Filters[dim] = []string{got.Rows[0].Key}
		again := dbMust[any](t)(db.AIQuery(t.Context(), scope, scope.Now, q)).(aiQueryResult)
		if len(again.Rows) != 1 || again.Rows[0] != got.Rows[0] {
			t.Fatal("alias drill-down failed")
		}
	}
}

func TestAIQuerySafeDrilldown(t *testing.T) {
	db, scope, second := aiFixture(t)
	run := func(q Query) aiQueryResult {
		t.Helper()
		response := dbMust[any](t)(db.AIQuery(t.Context(), scope, scope.Now, q))
		data := string(dbMust[[]byte](t)(json.Marshal(response)))
		for _, sensitive := range []string{"secret", "192.168", "sensitive", "private-session", "node.example", "forbidden", "expired", "gap.example", "mismatch", "unknown.example", "office"} {
			if strings.Contains(data, sensitive) {
				t.Fatalf("%s leaked %s: %s", q.GroupBy, sensitive, data)
			}
		}
		return response.(aiQueryResult)
	}
	result := run(Query{Limit: 1})
	if !result.From.Equal(scope.Now.Add(-24*time.Hour)) || result.Coverage.CoveredSeconds != 75 || result.Coverage.Unknown != (QueryAmount{}) || len(result.Rows) != 1 || result.Rows[0].Label != "cdn.example" || result.Rows[0].Upload != 4 || result.Rows[0].Download != 21 || result.TotalRows != 3 || !result.Truncated {
		t.Fatalf("scoped default: %+v", result)
	}
	if got := run(Query{Offset: 1}); len(got.Rows) != 2 || got.Rows[0].Label != "partial.example" {
		t.Fatal(got)
	}
	for _, dim := range []string{"device", "sourceIP", "instance", "config", "domain", "node", "provider", "rule", "line", "category", "outbound"} {
		q := Query{GroupBy: dim}
		rows := run(q).Rows
		if len(rows) == 0 {
			t.Fatal(dim)
		}
		for _, row := range rows {
			q.Filters = map[string][]string{dim: {row.Key}}
			if got := run(q); len(got.Rows) != 1 || got.Rows[0] != row {
				t.Fatalf("%s %+v round trip: %+v", dim, row, got)
			}
		}
	}
	ips := run(Query{GroupBy: "sourceIP"})
	if ips.Rows[0].Key == ":missing" || ips.Rows[0].Download != 21 {
		t.Fatal(ips)
	}
	got := run(Query{GroupBy: "line", Filters: map[string][]string{"sourceIP": {ips.Rows[0].Key}, "domain": {"v:cdn.example"}, "config": {"before"}}})
	if len(got.Rows) != 1 || got.Rows[0].Label != "Premium" || got.Rows[0].Download != 6 {
		t.Fatal(got)
	}
	if got := run(Query{Filters: map[string][]string{"sourceIP": {"v:192.168.1.9"}}}); len(got.Rows) != 0 {
		t.Fatal("raw IP accepted as an oracle")
	}
	scope.Instances = append(scope.Instances, second)
	scope.Days = 35
	if got := run(Query{}); len(got.Rows) != 4 || got.Rows[0].Instance != second || got.Rows[0].Download != 2000 || !got.From.Equal(scope.Now.Add(-7*24*time.Hour)) {
		t.Fatal(got)
	}
	if got := run(Query{Instances: []string{second}, Filters: map[string][]string{"instance": {scope.Instances[0]}}}); len(got.Rows) != 0 || len(got.Coverage.Instances) != 0 {
		t.Fatal(got)
	}
}

func TestAIQueryTime(t *testing.T) {
	db, scope, second := aiFixture(t)
	start := scope.Now.Add(-2 * time.Minute)
	mid := start.Add(time.Minute)
	run := func(q Query) aiQueryResult {
		t.Helper()
		return dbMust[any](t)(db.AIQuery(t.Context(), scope, scope.Now, q)).(aiQueryResult)
	}
	q := Query{GroupBy: "time", From: start, To: scope.Now, Limit: 1}
	first := run(q)
	if !first.Truncated || first.TotalRows != 2 || len(first.Rows) != 1 || first.Rows[0].QueryAmount != (QueryAmount{4, 5}) || first.Coverage.Unknown != (QueryAmount{}) {
		t.Fatalf("scope and first minute: %+v", first)
	}
	if first.Granularity != "minute" || !first.Rows[0].From.Equal(start) || !first.Rows[0].To.Equal(mid) {
		t.Fatalf("first interval: %+v", first)
	}
	q.Offset = 1
	last := run(q)
	if last.Truncated || len(last.Rows) != 1 || last.Rows[0].Download != 27 || last.Rows[0].Key == first.Rows[0].Key {
		t.Fatalf("second minute: %+v", last)
	}
	q.Offset, q.Limit, q.To = 0, 0, mid
	if got := run(q); len(got.Rows) != 1 || got.Rows[0] != first.Rows[0] {
		t.Fatalf("exclusive end: %+v", got)
	}
	q.To = scope.Now
	q.Filters = map[string][]string{"time": {last.Rows[0].Key}, "domain": {"v:cdn.example"}}
	q.GroupBy = "line"
	if got := run(q); len(got.Rows) != 2 || got.Rows[0].Download != 15 || got.Rows[1].Download != 1 {
		t.Fatalf("time drilldown: %+v", got)
	}
	scope.Instances = append(scope.Instances, second)
	q = Query{GroupBy: "time", From: start, To: scope.Now}
	if got := run(q); got.TotalRows != 3 || got.Rows[2].Instance != scope.Instances[0] || got.Rows[2].Download != 27 {
		t.Fatalf("separate instances: %+v", got)
	}
}

func TestAIQueryTimeCalendar(t *testing.T) {
	db, scope, _ := aiFixture(t)
	scope.Days = 10
	at := scope.Now.Add(-2 * time.Minute)
	before := at.Add(-time.Minute)
	s := Segment{ID: "earlier", State: "latest", Config: "before", From: before, To: at}
	if err := db.Commit(t.Context(), Batch{InstanceID: scope.Instances[0], Generation: 1, Sequence: 2, Rows: []BucketRow{
		{Minute: before, Observed: s, Origin: s, Domain: "cdn.example", Download: 42},
	}}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		zone     string
		duration time.Duration
		label    string
	}{
		{"UTC", 7 * time.Hour, "2026-12-28T10:00:00Z/2026-12-28T10:02:00Z"},
		{"Pacific/Honolulu", 8 * 24 * time.Hour, "2026-12-28T00:00:00-10:00/2026-12-28T00:02:00-10:00"},
	} {
		q := Query{GroupBy: "time", Timezone: tc.zone, From: scope.Now.Add(-tc.duration), To: scope.Now, Filters: map[string][]string{"domain": {"v:cdn.example"}}}
		got := dbMust[any](t)(db.AIQuery(t.Context(), scope, scope.Now, q)).(aiQueryResult)
		if len(got.Rows) != 2 || got.Rows[0].Download != 42 || got.Rows[1].QueryAmount != (QueryAmount{4, 21}) || got.Rows[1].Label != tc.label {
			t.Errorf("%s hour/day boundary: %+v", tc.zone, got)
		}
	}
}

func TestAIQueryPersistentAliases(t *testing.T) {
	db, scope, _ := aiFixture(t)
	query := func(db *DB, scope AIScope, q Query) aiQueryResult {
		t.Helper()
		return dbMust[any](t)(db.AIQuery(t.Context(), scope, scope.Now, q)).(aiQueryResult)
	}
	q := Query{GroupBy: "sourceIP"}
	// Simulate upgrading an existing traffic.db without a key table.
	if _, err := db.db.Exec(`DROP TABLE ai_alias_key`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = openTestDB(t, filepath.Dir(db.path))
	original := query(db, scope, q).Rows[0]
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := openTestDB(t, filepath.Dir(db.path))
	if got := query(reopened, scope, q).Rows[0]; got != original {
		t.Fatal("IP alias changed on reopen")
	}
	filter := Query{Filters: map[string][]string{"sourceIP": {original.Key}}}
	if got := query(reopened, scope, filter); len(got.Rows) != 1 || got.Rows[0].Download != 21 {
		t.Fatalf("stored alias drilldown: %+v", got)
	}
	other, otherScope, _ := aiFixture(t)
	if query(other, otherScope, q).Rows[0].Key == original.Key {
		t.Fatal("separate databases share the same alias key")
	}
}

func TestAIScopeRestrictions(t *testing.T) {
	db, scope, second := aiFixture(t)
	ctx := t.Context()
	end := scope.Now
	start := end.Add(-time.Hour)
	for _, change := range []func(*AIScope){
		func(s *AIScope) { s.Instances = nil }, func(s *AIScope) { s.Devices = nil }, func(s *AIScope) { s.Devices = []string{""} }, func(s *AIScope) { s.Lookup = nil },
		func(s *AIScope) { s.Days = 0 }, func(s *AIScope) { s.Days = 36 }, func(s *AIScope) { s.Instances = nil; s.AllTraffic = true },
	} {
		bad := scope
		change(&bad)
		if _, err := db.AIQuery(ctx, bad, end, Query{}); !errors.Is(err, ErrInvalidQuery) {
			t.Fatalf("scope %+v: %v", bad, err)
		}
		if _, err := db.AISamples(ctx, bad, start, end, nil); !errors.Is(err, ErrInvalidQuery) {
			t.Fatalf("scope %+v: %v", bad, err)
		}
	}
	for _, times := range [][2]time.Time{{end.Add(-25 * time.Hour), start}, {start, end.Add(time.Minute)}, {start.Add(time.Second), end}, {end, end}, {end, start}} {
		if _, err := db.AISamples(ctx, scope, times[0], times[1], nil); !errors.Is(err, ErrInvalidQuery) {
			t.Errorf("samples %v: %v", times, err)
		}
		if _, err := db.AIQuery(ctx, scope, end, Query{From: times[0], To: times[1]}); !errors.Is(err, ErrInvalidQuery) {
			t.Errorf("query %v: %v", times, err)
		}
	}
	for _, q := range []Query{{GroupBy: "originSession"}, {GroupBy: "chain"}, {Limit: 101}, {Offset: -1}, {Timezone: "oops"}, {Instances: []string{second}}, {Filters: map[string][]string{"instance": {second}}}, {Filters: map[string][]string{"custom": {}}}} {
		if _, err := db.AIQuery(ctx, scope, end, q); !errors.Is(err, ErrInvalidQuery) {
			t.Errorf("query %+v: %v", q, err)
		}
	}
	if _, err := db.AISamples(ctx, scope, start, end, []string{"https://secret"}); !errors.Is(err, ErrInvalidQuery) {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := db.AIQuery(cancelled, scope, end, Query{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestAISamplesTruncationAndOverflow(t *testing.T) {
	db, scope, _ := aiFixture(t)
	start := scope.Now.Add(-time.Minute)
	s := Segment{ID: "many", State: "latest", Config: "after", From: start, To: scope.Now}
	b := Batch{InstanceID: scope.Instances[0], Generation: 1, Sequence: 2}
	for i := 0; i <= aiSampleLimit; i++ {
		b.Rows = append(b.Rows, BucketRow{Minute: start, Observed: s, Origin: s, Domain: fmt.Sprintf("%d.example", i), Outbound: "direct", Download: int64(i + 1)})
	}
	if err := db.Commit(t.Context(), b); err != nil {
		t.Fatal(err)
	}
	got := dbMust[AISampleResult](t)(db.AISamples(t.Context(), scope, start, scope.Now, nil))
	if !got.Truncated || len(got.Rows) != aiSampleLimit || got.Rows[0].Bytes != aiSampleLimit+1 {
		t.Fatalf("truncated=%t rows=%d", got.Truncated, len(got.Rows))
	}
	b.Sequence++
	b.Rows = b.Rows[:1]
	b.Rows[0].Upload = math.MaxInt64
	if err := db.Commit(t.Context(), b); err != nil {
		t.Fatal(err)
	}
	if _, err := db.AISamples(t.Context(), scope, start, scope.Now, []string{"0.example"}); err == nil {
		t.Fatal("overflow accepted")
	}
}
