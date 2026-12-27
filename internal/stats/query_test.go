package stats

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

func TestQuery(t *testing.T) {
	ctx := t.Context()
	db := openTestDB(t, t.TempDir())
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)
	q := Query{From: start, To: end, Timezone: "UTC", GroupBy: "instance"}
	run := func(q Query, now time.Time) Result { return dbMust[Result](t)(db.Query(ctx, q, now)) }
	empty := run(q, end)
	data := string(dbMust[[]byte](t)(json.Marshal(empty)))
	for _, part := range []string{`"sessions":[]`, `"rows":[]`, `"instances":[]`, `"totalRows":0`, `"expectedSeconds":0`, `"unknown":{"upload":0,"download":0}`} {
		if !strings.Contains(data, part) {
			t.Fatalf("empty response missing %s", part)
		}
	}
	one := dbMust[Instance](t)(db.CreateInstance(ctx, "one", "ws://one:1", "", true))
	two := dbMust[Instance](t)(db.CreateInstance(ctx, "two", "ws://two:1", "", false))
	for i, in := range []Instance{one, two} {
		from := start.Add(time.Duration(i) * 12 * time.Hour)
		if err := db.Commit(ctx, Batch{InstanceID: in.ID, Generation: in.Generation, Sequence: 1, Coverage: []CoverageSpan{
			{From: from, To: from.Add(time.Second), Conflicts: 1},
			{From: from, To: end, Conflicts: 2},
		}}); err != nil {
			t.Fatal(err)
		}
	}
	got := run(q, end)
	c := got.Coverage
	if c.CoveredSeconds != 36*3600 || c.ExpectedSeconds != 48*3600 || len(c.Instances) != 2 || c.Instances[0].CoveredSeconds != 86400 || c.Instances[1].CoveredSeconds != 43200 || got.Conflicts != 2 {
		t.Fatalf("coverage %+v, conflicts %d", c, got.Conflicts)
	}
	if got.Granularity != "hour" || len(got.Series) != 24 || got.Series[0].CoveredSeconds != 3600 || got.Series[12].CoveredSeconds != 7200 || got.Series[0].ExpectedSeconds != 7200 {
		t.Fatalf("hourly series %+v", got.Series)
	}
	q.Instances = []string{two.ID, two.ID}
	q.From = start.Add(12*time.Hour - 2*time.Minute)
	q.To = q.From.Add(4 * time.Minute)
	got = run(q, q.To.Add(-100500*time.Millisecond))
	if got.Granularity != "minute" || len(got.Series) != 4 || got.Summary.Total != (QueryAmount{}) || got.Conflicts != 1 || len(got.Coverage.Instances) != 1 {
		t.Fatalf("selected instance %+v", got)
	}
	if got.Series[0].CoveredSeconds != 0 || got.Series[0].ExpectedSeconds != 60 || got.Series[1].CoveredSeconds != 0 || got.Series[2].CoveredSeconds != 19.5 || got.Series[2].ExpectedSeconds != 19.5 || got.Series[3].ExpectedSeconds != 0 || got.Coverage.CoveredSeconds != 19.5 || got.Coverage.ExpectedSeconds != 139.5 {
		t.Fatalf("gap vs zero, current and future minutes: %+v", got)
	}
	q.Filters = map[string][]string{"instance": {one.ID}}
	if got := run(q, end); len(got.Coverage.Instances) != 0 || got.Conflicts != 0 {
		t.Fatalf("empty intersection selected all instances: %+v", got)
	}
}

func TestQueryAttribution(t *testing.T) {
	ctx := t.Context()
	db := openTestDB(t, t.TempDir())
	in := dbMust[Instance](t)(db.CreateInstance(ctx, "router", "ws://one:1", "", true))
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	segment := func(i int, id, config string) Segment {
		at := start.Add(time.Duration(i) * time.Minute)
		return Segment{ID: id, Config: config, Device: "historical", State: "old", From: at, To: at.Add(59 * time.Second)}
	}
	a, b, again := segment(0, "a1", "A"), segment(1, "b", "B"), segment(2, "a2", "A")
	other := segment(3, "other", "")
	rows := []BucketRow{
		{Minute: a.From, Observed: a, Origin: a, Outbound: "proxy", Domain: "first", Provider: "p", Node: "n", Rule: "MATCH", Line: "L", Chain: `["n","L"]`, Category: "video", SourceIP: "::1", Upload: 3},
		{Minute: b.From, Observed: b, Origin: a, Outbound: "proxy", Domain: "first", Provider: "p", Download: 7},
		{Minute: b.From, Observed: b, Origin: b, Outbound: "direct", Domain: "second", Provider: DBNotApplicable, Download: 10},
		{Minute: b.From, Observed: b, UnknownReason: "gap", Download: 2},
		{Minute: b.From, Observed: b, UnknownReason: "conflict", Upload: 1},
		{Minute: again.From, Observed: again, Origin: again, Outbound: "proxy", Domain: "third", Provider: ":missing", Upload: 5},
		{Minute: again.From, Observed: again, UnknownReason: "outbound", Domain: "first", Provider: "不适用", Download: 1},
		{Minute: other.From, Observed: other, Upload: 100},
	}
	if err := db.Commit(ctx, Batch{InstanceID: in.ID, Generation: in.Generation, Sequence: 1, Rows: rows, Coverage: []CoverageSpan{{From: start, To: again.To, Conflicts: 1}}}); err != nil {
		t.Fatal(err)
	}
	q := Query{From: start, To: other.From, Timezone: "UTC"}
	run := func(group string, filters map[string][]string) Result {
		q.GroupBy, q.Filters = group, filters
		return dbMust[Result](t)(db.Query(ctx, q, other.To))
	}
	all := run("config", nil)
	if all.Summary != (QuerySummary{Total: QueryAmount{9, 20}, Direct: QueryAmount{0, 10}, Proxy: QueryAmount{8, 7}, Unknown: QueryAmount{1, 3}}) || all.Coverage.Unknown != all.Summary.Unknown || all.TotalRows != 3 || len(all.Rows) != 3 || all.Rows[0].Key != "A" || all.Rows[0].Download != 7 || all.Rows[0].Upload != 8 {
		t.Fatalf("totals and origin config: %+v", all)
	}
	observed := run("originSession", map[string][]string{"observedSession": {"b"}})
	if observed.Summary.Total != (QueryAmount{1, 19}) || observed.Series[1].Download != 19 || observed.Series[2].Upload != 0 || observed.Rows[1].Key != "a1" || observed.Rows[1].Download != 7 || len(observed.Sessions) != 3 || observed.Sessions[2].ID != "a2" || observed.Sessions[0].Device != "historical" {
		t.Fatalf("observed B: %+v", observed)
	}
	matched := run("observedSession", map[string][]string{"config": {"A"}, "originSession": {"a1", "a2"}, "domain": {"v:first", "v:third"}})
	if matched.Summary.Total != all.Summary.Proxy || matched.Summary.Unknown != (QueryAmount{}) || matched.Coverage.Unknown != all.Summary.Unknown || matched.Coverage.CoveredSeconds != 179 || matched.Conflicts != 1 || len(matched.Rows) != 3 || matched.Rows[0].Key != "b" {
		t.Fatalf("multiple filters: %+v", matched)
	}
	for _, dim := range []string{"instance", "sourceIP", "domain", "rule", "category", "line", "provider", "node", "outbound", "chain", "config", "originSession", "observedSession"} {
		groups := run(dim, nil)
		if dim == "provider" && len(groups.Rows) != 5 || dim == "instance" && (groups.Rows[0].Key != in.ID || groups.Rows[0].Label != in.Name) {
			t.Fatalf("%s: %+v", dim, groups.Rows)
		}
		var sum QueryAmount
		for _, row := range groups.Rows {
			got := run(dim, map[string][]string{dim: {row.Key}})
			if row.Key == "" || row.Label == "" || len(got.Rows) != 1 || got.Rows[0] != row || got.Summary.Total != row.QueryAmount {
				t.Fatalf("%s group %+v roundtrip: %+v", dim, row, got)
			}
			sum.Upload += row.Upload
			sum.Download += row.Download
		}
		if sum != all.Summary.Total {
			t.Fatalf("%s sum %+v", dim, sum)
		}
	}
	q.From = b.From
	long := run("originSession", map[string][]string{"config": {"A"}, "observedSession": {"b"}})
	if len(long.Sessions) != 2 || long.Sessions[0].ID != "b" || long.Summary.Total != (QueryAmount{0, 7}) || long.Rows[0].Key != "a1" {
		t.Fatalf("origin outside range: %+v", long)
	}
	q.From, q.Limit = start, 1
	for i, want := range []string{"v:first", "v:second", "v:third", ":missing"} {
		q.Offset = i
		page := run("domain", nil)
		if len(page.Rows) != 1 || page.Rows[0].Key != want || page.TotalRows != 4 || page.Summary != all.Summary {
			t.Fatalf("page %d: %+v", i, page)
		}
	}
	q.Offset = math.MaxInt
	if page := run("domain", nil); page.TotalRows != 4 || page.Rows == nil || len(page.Rows) != 0 {
		t.Fatalf("offset past end: %+v", page)
	}
	q.Offset = 1
	if page := run("domain", map[string][]string{"outbound": {"v:direct", "v:proxy"}}); page.Rows[0].Key != "v:second" || page.Summary.Total != (QueryAmount{8, 17}) {
		t.Fatalf("stable tie break: %+v", page)
	}
	q.Offset = 0
	if noMatch := run("domain", map[string][]string{"domain": {"v:it's a label"}}); noMatch.TotalRows != 0 || noMatch.Coverage.Unknown != all.Summary.Unknown || noMatch.Series[0].CoveredSeconds == 0 {
		t.Fatalf("no match: %+v", noMatch)
	}
}

func TestQueryOutboundLabels(t *testing.T) {
	for value, want := range map[string]string{"direct": "直连", "proxy": "代理", "unknown": "未识别"} {
		key, label := queryKey("outbound", value)
		if key != "v:"+value || label != want {
			t.Errorf("%s: got %q %q", value, key, label)
		}
	}
}

func TestQueryTrafficLabels(t *testing.T) {
	ctx := t.Context()
	db := openTestDB(t, t.TempDir())
	in := dbMust[Instance](t)(db.CreateInstance(ctx, "home", "ws://router:9090", "", true))
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	s := Segment{ID: "s", State: "latest", From: at, To: at.Add(time.Minute)}
	rows := []BucketRow{
		{Minute: at, Observed: s, Outbound: "direct", Provider: DBNotApplicable, Line: DBNotApplicable, Node: DBNotApplicable, Download: 40},
		{Minute: at, Observed: s, Outbound: "proxy", Provider: DBNotApplicable, Line: "L", Node: "N", Upload: 20},
		{Minute: at, Observed: s, Outbound: "proxy", Provider: "直连", Download: 10},
		{Minute: at, Observed: s, Outbound: "proxy", Provider: "自建节点", Download: 5},
		{Minute: at, Observed: s, Outbound: "proxy", Upload: 3},
	}
	if err := db.Commit(ctx, Batch{InstanceID: in.ID, Generation: in.Generation, Sequence: 1, Rows: rows}); err != nil {
		t.Fatal(err)
	}
	run := func(dim string, filters map[string][]string) Result {
		q := Query{From: at, To: s.To, Timezone: "UTC", GroupBy: dim, Filters: filters}
		return dbMust[Result](t)(db.Query(ctx, q, s.To))
	}
	all := run("provider", nil)
	want := []QueryRow{
		{Key: ":direct", Label: "直连", QueryAmount: QueryAmount{Download: 40}},
		{Key: ":own", Label: "自建节点", QueryAmount: QueryAmount{Upload: 20}},
		{Key: "v:直连", Label: "直连", QueryAmount: QueryAmount{Download: 10}},
		{Key: "v:自建节点", Label: "自建节点", QueryAmount: QueryAmount{Download: 5}},
		{Key: ":missing", Label: "未识别", QueryAmount: QueryAmount{Upload: 3}},
	}
	if all.TotalRows != len(want) || all.Summary.Total != (QueryAmount{23, 55}) {
		t.Fatalf("provider breakdown: %+v", all.Rows)
	}
	for i, row := range want {
		filtered := run("node", map[string][]string{"provider": {row.Key}})
		if all.Rows[i] != row || filtered.Summary.Total != row.QueryAmount {
			t.Fatalf("want %+v; got %+v, filtered %+v", row, all.Rows[i], filtered.Summary)
		}
	}
	for _, dim := range []string{"line", "node"} {
		got := run(dim, map[string][]string{dim: {":direct"}})
		if len(got.Rows) != 1 || got.Rows[0] != want[0] {
			t.Fatalf("%s direct: %+v", dim, got.Rows)
		}
	}
	for _, keys := range [][]string{{":direct", ":own"}, {":na"}} {
		got := run("domain", map[string][]string{"provider": keys})
		if got.Summary.Total != (QueryAmount{20, 40}) || got.Rows[0].Label != "无域名" {
			t.Fatalf("combined %v: %+v", keys, got.Rows)
		}
	}
	mixed := run("node", map[string][]string{"provider": {":own", "v:直连"}, "line": {"v:L"}})
	if mixed.Summary.Total != want[1].QueryAmount || mixed.Rows[0].Label != "N" {
		t.Fatalf("mixed filters: %+v", mixed.Rows)
	}
}

func TestQueryCalendar(t *testing.T) {
	ctx := t.Context()
	db := openTestDB(t, t.TempDir())
	in := dbMust[Instance](t)(db.CreateInstance(ctx, "one", "ws://one:1", "", true))
	zone := "America/New_York"
	loc := dbMust[*time.Location](t)(time.LoadLocation(zone))
	for i, tc := range []struct {
		month                 time.Month
		day, hours, afterJump int
	}{{time.March, 8, 23, 3}, {time.November, 1, 25, 1}} {
		from := time.Date(2026, tc.month, tc.day, 0, 0, 0, 0, loc)
		to := from.AddDate(0, 0, 1)
		if err := db.Commit(ctx, Batch{InstanceID: in.ID, Generation: in.Generation, Sequence: int64(i + 1), Coverage: []CoverageSpan{{From: from, To: to}}}); err != nil {
			t.Fatal(err)
		}
		q := Query{From: from.UTC(), To: to.UTC(), Timezone: zone, GroupBy: "domain"}
		got := dbMust[Result](t)(db.Query(ctx, q, to))
		if got.Granularity != "hour" || len(got.Series) != tc.hours || got.Series[1].From.Hour() != 1 || got.Series[2].From.Hour() != tc.afterJump || got.Series[1].To != got.Series[2].From {
			t.Fatalf("DST hours %+v", got.Series)
		}
		q.From, q.To = from.AddDate(0, 0, -1).UTC(), to.AddDate(0, 0, 7).UTC()
		got = dbMust[Result](t)(db.Query(ctx, q, q.To))
		if got.Granularity != "day" || len(got.Series) != 9 || !got.Series[1].From.Equal(from) || !got.Series[1].To.Equal(to) || got.Series[1].CoveredSeconds != float64(tc.hours*3600) || got.Series[1].ExpectedSeconds != got.Series[1].CoveredSeconds || got.Series[2].CoveredSeconds != 0 {
			t.Fatalf("DST days %+v", got.Series)
		}
	}
	// Lord Howe repeats only 01:30–02:00, so the second 01 bucket is short.
	loc = dbMust[*time.Location](t)(time.LoadLocation("Australia/Lord_Howe"))
	from := time.Date(2026, 4, 5, 0, 0, 0, 0, loc)
	q := Query{From: from, To: from.AddDate(0, 0, 1), Timezone: loc.String(), GroupBy: "domain"}
	got := dbMust[Result](t)(db.Query(ctx, q, q.To))
	if len(got.Series) != 25 || got.Series[2].From.Minute() != 30 || got.Series[2].ExpectedSeconds != 1800 {
		t.Fatalf("fractional DST change: %d points, third %+v", len(got.Series), got.Series[2])
	}
}

func TestQueryValidation(t *testing.T) {
	db := openTestDB(t, t.TempDir())
	start := time.Date(2026, 12, 1, 0, 15, 0, 0, time.UTC)
	base := Query{From: start, To: start.Add(35 * 24 * time.Hour), Timezone: "UTC", GroupBy: "instance", Limit: 100}
	for hours, granularity := range map[int]string{6: "minute", 7 * 24: "hour", 35 * 24: "day"} {
		q := base
		q.To = start.Add(time.Duration(hours) * time.Hour)
		got := dbMust[Result](t)(db.Query(t.Context(), q, q.To))
		if got.Granularity != granularity || !got.From.Equal(start) || !got.To.Equal(q.To) || !got.Series[0].From.Equal(start) || !got.Series[len(got.Series)-1].To.Equal(q.To) {
			t.Fatalf("%d hours: %+v", hours, got)
		}
	}
	for i, change := range []func(*Query){
		func(q *Query) { q.From = time.Time{} }, func(q *Query) { q.To = q.From },
		func(q *Query) { q.From = q.From.Add(time.Second) }, func(q *Query) { q.To = q.To.Add(-time.Nanosecond) },
		func(q *Query) { q.To = q.To.Add(time.Minute) }, func(q *Query) { q.Timezone = "" },
		func(q *Query) { q.Timezone = "Local" }, func(q *Query) { q.Timezone = "nowhere" },
		func(q *Query) { q.Limit = -1 }, func(q *Query) { q.Limit = 101 }, func(q *Query) { q.Offset = -1 },
		func(q *Query) { q.GroupBy = "secret" }, func(q *Query) { q.Filters = map[string][]string{"other": {}} },
		func(q *Query) { q.Filters = map[string][]string{"domain": {""}} },
	} {
		q := base
		change(&q)
		if _, err := db.Query(t.Context(), q, q.To); !errors.Is(err, ErrInvalidQuery) {
			t.Fatalf("bad query %d: %v", i, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := db.Query(ctx, base, base.To); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled query: %v", err)
	}
}

func TestQuerySnapshot(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	db := openTestDB(t, t.TempDir())
	in := dbMust[Instance](t)(db.CreateInstance(ctx, "router", "ws://one:1", "", true))
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	q := Query{From: start, To: start.Add(time.Hour), Timezone: "UTC", GroupBy: "domain"}
	// Each commit changes four tables together. Even during writes each
	// response must describe exactly one committed prefix of the stream.
	writer := make(chan error, 1)
	go func() {
		for i := 1; i <= 24; i++ {
			at := start.Add(time.Duration(i) * time.Minute)
			s := Segment{ID: fmt.Sprint(i), From: at, To: at.Add(time.Second)}
			if err := db.Commit(ctx, Batch{InstanceID: in.ID, Generation: in.Generation, Sequence: int64(i),
				Rows:     []BucketRow{{Minute: at, Observed: s, Upload: 1}},
				Coverage: []CoverageSpan{{From: s.From, To: s.To, Conflicts: 1}},
			}); err != nil {
				writer <- err
				return
			}
		}
		writer <- nil
	}()
	for {
		got := dbMust[Result](t)(db.Query(ctx, q, q.To))
		n := got.Summary.Total.Upload
		if int64(len(got.Sessions)) != n || got.Conflicts != n || got.Coverage.CoveredSeconds != float64(n) || got.Coverage.Unknown.Upload != n {
			t.Fatalf("torn snapshot: upload=%d sessions=%d conflicts=%d coverage=%+v", n, len(got.Sessions), got.Conflicts, got.Coverage)
		}
		select {
		case err := <-writer:
			if err != nil {
				t.Fatal(err)
			}
			if final := dbMust[Result](t)(db.Query(ctx, q, q.To)); final.Summary.Total.Upload != 24 {
				t.Fatalf("final total: %+v", final.Summary)
			}
			return
		default:
		}
	}
}

func TestQueryMinuteBoundary(t *testing.T) {
	ctx := t.Context()
	db := openTestDB(t, t.TempDir())
	in := dbMust[Instance](t)(db.CreateInstance(ctx, "router", "ws://one:1", "", true))
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	s := Segment{ID: "s", From: at, To: at}
	if err := db.Commit(ctx, Batch{InstanceID: in.ID, Generation: in.Generation, Sequence: 1,
		Rows:     []BucketRow{{Minute: at, Observed: s, Download: 7}},
		Coverage: []CoverageSpan{{From: at.Add(-1500 * time.Millisecond), To: at, Conflicts: 1}},
	}); err != nil {
		t.Fatal(err)
	}
	q := Query{From: at, To: at.Add(time.Minute), Timezone: "UTC", GroupBy: "config"}
	got := dbMust[Result](t)(db.Query(ctx, q, q.To))
	if len(got.Sessions) != 1 || got.Conflicts != 1 || got.Series[0].CoveredSeconds != 0 || got.Series[0].Download != 7 || got.Rows[0].Key != ":missing" {
		t.Fatalf("later frame at boundary: %+v", got)
	}
	q.From, q.To = at.Add(-time.Minute), at
	got = dbMust[Result](t)(db.Query(ctx, q, at))
	if len(got.Sessions) != 0 || got.Conflicts != 0 || got.Series[0].CoveredSeconds != 1.5 || got.Series[0].Download != 0 {
		t.Fatalf("interval before boundary: %+v", got)
	}
}

func TestQueryPageLimit(t *testing.T) {
	ctx := t.Context()
	db := openTestDB(t, t.TempDir())
	in := dbMust[Instance](t)(db.CreateInstance(ctx, "router", "ws://one:1", "", true))
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	s := Segment{ID: "s", From: at, To: at.Add(time.Minute)}
	batch := Batch{InstanceID: in.ID, Generation: in.Generation, Sequence: 1}
	for i := range 101 {
		batch.Rows = append(batch.Rows, BucketRow{Minute: at, Observed: s, Domain: fmt.Sprintf("d%03d.test", i), Upload: 1})
	}
	batch.Rows[100].Download = math.MaxInt64
	if err := db.Commit(ctx, batch); err != nil {
		t.Fatal(err)
	}
	q := Query{From: at, To: s.To, GroupBy: "domain", Timezone: "UTC"}
	first := dbMust[Result](t)(db.Query(ctx, q, q.To))
	if len(first.Rows) != 100 || first.TotalRows != 101 || first.Summary.Total.Upload != 101 || first.Rows[0].Download != math.MaxInt64 || first.Rows[99].Key != "v:d098.test" {
		t.Fatalf("first page: %+v", first)
	}
	q.Offset = 100
	if last := dbMust[Result](t)(db.Query(ctx, q, q.To)); len(last.Rows) != 1 || last.Rows[0].Key != "v:d099.test" || last.Summary != first.Summary {
		t.Fatalf("last page: %+v", last)
	}
	batch.Sequence++
	batch.Rows = []BucketRow{{Minute: at, Observed: s, Domain: "overflow.test", Download: 1}}
	if err := db.Commit(ctx, batch); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Query(ctx, q, q.To); err == nil {
		t.Fatal("accepted overflowing download total")
	}
}

func BenchmarkQuery(b *testing.B) {
	ctx := b.Context()
	db, err := Open(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	in, err := db.CreateInstance(ctx, "one", "ws://one:1", "", true)
	if err != nil {
		b.Fatal(err)
	}
	month := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	start := month.AddDate(0, 0, -4)
	end := month.AddDate(0, 1, 0)
	mid := month.AddDate(0, 0, 15)
	a := Segment{ID: "a1", From: start, To: mid, Config: "A"}
	second := Segment{ID: "b1", From: mid, To: end, Config: "B"}
	batch := Batch{InstanceID: in.ID, Generation: in.Generation, Sequence: 1, Segments: []Segment{a, second}}
	for i := range 20 {
		batch.Rows = append(batch.Rows, BucketRow{Minute: start, Observed: a, Origin: a, Domain: fmt.Sprintf("d%d.test", i), Outbound: "proxy", Upload: 100, Download: 200})
	}
	if err := db.Commit(ctx, batch); err != nil {
		b.Fatal(err)
	}
	// Populate the remaining minutes in bulk, outside the query timings.
	_, err = db.db.ExecContext(ctx, `WITH RECURSIVE minutes(m) AS (
		VALUES(?) UNION ALL SELECT m+60 FROM minutes WHERE m+60<?)
		INSERT INTO coverage SELECT ?,m,m*1000000000,(m+60)*1000000000 FROM minutes`, start.Unix(), end.Unix(), in.ID)
	if err != nil {
		b.Fatal(err)
	}
	res, err := db.db.ExecContext(ctx, `INSERT INTO buckets
		SELECT c.instance_id,c.minute,CASE WHEN c.minute<? THEN 'a1' ELSE 'b1' END,
		CASE WHEN c.minute<? THEN 'a1' ELSE 'b1' END,l.id,100,200
		FROM coverage c CROSS JOIN labels l WHERE c.minute>?`, mid.Unix(), mid.Unix(), start.Unix())
	if err != nil {
		b.Fatal(err)
	}
	if n, err := res.RowsAffected(); err != nil || n+20 != 35*1440*20 {
		b.Fatalf("seeded %d additional rows: %v", n, err)
	}
	// A single bulk insert leaves an atypically large WAL. Measure retained
	// size after checkpointing rather than counting the same pages twice.
	if _, err := db.db.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		b.Fatal(err)
	}
	size, err := db.SizeBytes()
	if err != nil {
		b.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		filters map[string][]string
		days    int64
	}{
		{"MonthDomain", nil, 31},
		{"MonthDomainConfigA", map[string][]string{"config": {"A"}}, 15},
	} {
		b.Run(tc.name, func(b *testing.B) {
			q := Query{From: month, To: end, GroupBy: "domain", Timezone: "UTC", Filters: tc.filters}
			for b.Loop() {
				got, err := db.Query(b.Context(), q, end)
				if err != nil || got.TotalRows != 20 || got.Summary.Total.Upload != tc.days*1440*20*100 || got.Coverage.CoveredSeconds != 31*86400 {
					b.Fatalf("unexpected monthly result: %+v, %v", got.Summary, err)
				}
			}
			b.ReportMetric(float64(size), "db-bytes")
		})
	}
}
