package stats

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"subhub/internal/identity"
)

func pathRow(marker string, origin, observed uint64, up, down int64) nativeRow {
	return nativeRow{Observed: observed, Upload: up, Download: down, Labels: nativeLabels{
		Origin: origin, Marker: marker, SourceIP: "::ffff:192.0.2.1", Host: "EXAMPLE.Org.", Rule: "DomainSuffix", RulePayload: "Example.ORG",
		Chain: []string{"shared", "manual", "视频"}, TerminalType: "Vmess", GroupTypes: []string{"Selector", "Selector"},
	}}
}

func pathMinute(at time.Time, rows ...nativeRow) nativeMinute {
	m := nativeMinute{From: at, To: at.Add(time.Minute), CoveredMs: 60000, Rows: rows}
	for _, r := range rows {
		m.Upload += r.Upload
		m.Download += r.Download
	}
	return m
}

func TestNativeAttributionQuery(t *testing.T) {
	ctx := t.Context()
	db := openTestDB(t, t.TempDir())
	in := dbMust[Instance](t)(db.CreateInstance(ctx, "home", "ws://router:9090", "", true))
	start := time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)
	at := func(i int) time.Time { return start.Add(time.Duration(i) * time.Minute) }
	lookup := func(id string) (identity.Output, error) {
		_, _, out := runtimeFixture(id)
		return out, nil
	}
	commit := func(i int, rows ...nativeRow) (Batch, Segment) {
		t.Helper()
		m := pathMinute(at(i), rows...)
		m.Seq = uint64(i + 1)
		b, current := nativeBatch(in.ID, nativePage{Process: "p", Minutes: []nativeMinute{m}}, lookup)
		b.Generation, b.Sequence = in.Generation, int64(i+1)
		if err := db.Commit(ctx, b); err != nil {
			t.Fatal(err)
		}
		return b, current
	}
	run := func(from, to int, group string, filters map[string][]string) Result {
		t.Helper()
		q := Query{From: at(from), To: at(to), Timezone: "UTC", GroupBy: group, Filters: filters}
		return dbMust[Result](t)(db.Query(ctx, q, q.To))
	}

	bad := pathRow("A", 1, 1, 1, 0)
	bad.Labels.TerminalType = "Trojan"
	first, unknown := commit(0, bad)
	if unknown.State != "unknown" || unknown.Config != "" || first.Rows[0].Origin.Config != "" {
		t.Fatalf("unverified: %+v", first)
	}
	matched, a1 := commit(1, pathRow("A", 1, 1, 2, 3), bad)
	if a1.State != "path" || a1.ID != unknown.ID || a1.Config != "A" || a1.Device != "router" || a1.CheckedAt != at(2) {
		t.Fatalf("unknown to matching observation: %+v -> %+v", unknown, a1)
	}
	goodOrigin, badOrigin := matched.Rows[0].Origin.ID, first.Rows[0].Origin.ID
	if goodOrigin == "" || badOrigin == "" || goodOrigin == badOrigin || matched.Rows[1].Origin.ID != badOrigin {
		t.Fatalf("same epoch must isolate unverified origins: %+v", matched.Rows)
	}
	_, b := commit(2, pathRow("A", 1, 2, 0, 5), pathRow("B", 2, 2, 7, 0))
	_, a2 := commit(3, pathRow("A", 3, 3, 11, 0), pathRow("A", 1, 3, 0, 13))
	if b.Config != "B" || a2.Config != "A" || a2.ID == a1.ID {
		t.Fatalf("A1 -> B -> A2: %+v %+v %+v", a1, b, a2)
	}
	_, oldOnly := commit(4, pathRow("A", 1, 4, 0, 17), pathRow("C", 9, 4, 0, 19))
	if oldOnly.State != "unknown" || oldOnly.Config != "" {
		t.Fatalf("old connection claimed current identity: %+v", oldOnly)
	}
	all := run(0, 5, "config", nil)
	if all.Summary.Total != (QueryAmount{22, 57}) || all.TotalRows != 4 || len(all.Sessions) != 4 {
		t.Fatalf("totals or timeline: %+v", all)
	}
	if s := all.Sessions[0]; s.ID != a1.ID || s.State != "path" || s.Config != "A" || s.From != at(0) || s.To != at(2) {
		t.Fatalf("old origin extended timeline or lost identity: %+v", all.Sessions)
	}
	dbCheck(t, db, 1, `SELECT count(*) FROM segments WHERE id=? AND device='router' AND generated_at_ns=? AND checked_at_ns=?`, a1.ID, a1.GeneratedAt.UnixNano(), at(2).UnixNano())
	if got := run(2, 3, "originSession", map[string][]string{"config": {"A"}, "observedSession": {b.ID}}); len(got.Sessions) != 1 || got.Sessions[0].ID != b.ID || len(got.Rows) != 1 || got.Rows[0].Key != goodOrigin || got.Summary.Total != (QueryAmount{0, 5}) {
		t.Fatalf("old origin outside B minute: %+v", got)
	}
	for _, tc := range []struct {
		dim, key string
		want     QueryAmount
	}{
		{"config", "A", QueryAmount{13, 38}}, {"config", "C", QueryAmount{0, 19}}, {"config", ":missing", QueryAmount{2, 0}},
		{"originSession", badOrigin, QueryAmount{2, 0}}, {"originSession", goodOrigin, QueryAmount{2, 38}},
		{"observedSession", a1.ID, QueryAmount{4, 3}}, {"observedSession", a2.ID, QueryAmount{11, 13}},
		{"provider", "v:provider-A", QueryAmount{13, 38}}, {"node", "v:shared", QueryAmount{2, 0}},
	} {
		got := run(0, 5, tc.dim, map[string][]string{tc.dim: {tc.key}})
		if got.Summary.Total != tc.want || len(got.Rows) != 1 || got.Rows[0].Key != tc.key {
			t.Errorf("filter %s=%s: %+v", tc.dim, tc.key, got)
		}
	}
	if got := run(4, 5, "config", nil); len(got.Sessions) != 1 || got.Sessions[0].ID != oldOnly.ID || got.Sessions[0].Config != "" {
		t.Fatalf("phantom observations for old connections: %+v", got.Sessions)
	}
	commit(5)
	commit(6, pathRow("A", 1, 4, 0, 1))
	if got := run(5, 6, "config", nil); len(got.Sessions) != 0 || got.Coverage.CoveredSeconds != 60 || got.TotalRows != 0 {
		t.Fatalf("covered idle minute invented a session: %+v", got)
	}
}

func TestNativeAttributionEvidence(t *testing.T) {
	at := sampleTime.Truncate(time.Minute)
	mapRow := func(t *testing.T, out identity.Output, row nativeRow) (BucketRow, Segment) {
		t.Helper()
		b, s := nativeBatch("i", nativePage{Process: "p", Minutes: []nativeMinute{pathMinute(at, row)}}, lookupFixture(out))
		return onlyRow(t, b), s
	}
	for _, tc := range []string{"terminal", "group type", "group count", "edge", "role", "legacy", "lookup", "privacy"} {
		t.Run(tc, func(t *testing.T) {
			_, _, out := runtimeFixture("A")
			r := pathRow("A", 1, 1, 1, 0)
			switch tc {
			case "terminal":
				r.Labels.TerminalType = "Trojan"
			case "group type":
				r.Labels.GroupTypes[1] = "URLTest"
			case "group count":
				r.Labels.GroupTypes = nil
			case "edge":
				r.Labels.Chain[1], r.Labels.GroupTypes[0] = "line", "Fallback"
			case "role":
				out.Groups["manual"] = identity.Group{Role: "other", Type: "Selector", Members: []string{"shared"}}
			case "legacy":
				out.Nodes["shared"] = identity.Node{Name: "shared"}
			case "lookup":
				r.Labels.Marker = "absent"
			case "privacy":
				r.Labels.Chain[0] = "hidden@private"
				r.Labels.SourceIP, r.Labels.Host, r.Labels.Rule, r.Labels.RulePayload = "fe80::1%zone", "host/path", "ProcessPath", "/private"
			}
			got, s := mapRow(t, out, r)
			if got.Origin.Config != "" || got.Category != "" || got.Line != "" || got.Provider != "" || s.State != "unknown" || got.Outbound != "proxy" {
				t.Fatalf("unverified path claimed: %+v %+v", got, s)
			}
			if tc == "privacy" && (got.Chain != "" || got.Node != "" || got.SourceIP != "" || got.Domain != "" || got.Rule != "PROCESS-PATH") {
				t.Fatalf("unsafe labels: %+v", got)
			}
		})
	}
	_, _, out := runtimeFixture("A")
	out.LatestID = "B"
	r := pathRow("A", 1, 0, 1, 2)
	got, s := mapRow(t, out, r)
	if got.Origin.State != "path" || got.Origin.Config != "A" || s.Config != "" || got.Observed.Config != "" || got.SourceIP != "192.0.2.1" || got.Domain != "example.org" || got.Rule != "DOMAIN-SUFFIX,example.org" || got.Provider != "provider-A" || got.Node != "node-A" || got.Category != "视频" || got.Line != "manual" {
		t.Fatalf("observed=0: %+v %+v", got, s)
	}
	r = pathRow("", 0, 1, 1, 2)
	got, s = mapRow(t, out, r)
	if got.Origin.ID != "" || s.Config != "" || got.Outbound != "proxy" || got.Node != "shared" || got.Provider != "" {
		t.Fatalf("origin=0: %+v %+v", got, s)
	}
	r = pathRow("A", 1, 1, 1, 2)
	r.Labels.Chain, r.Labels.GroupTypes, r.Labels.TerminalType = []string{"DIRECT", "视频"}, []string{"Selector"}, ""
	if got, _ := mapRow(t, out, r); got.Outbound != "unknown" || got.Origin.Config != "" {
		t.Fatalf("DIRECT by name alone: %+v", got)
	}
	r.Labels.TerminalType = "Direct"
	if got, s := mapRow(t, out, r); got.Outbound != "direct" || got.Provider != DBNotApplicable || got.Category != "视频" || s.State != "path" {
		t.Fatalf("typed direct: %+v", got)
	}
}

func TestNativeAttributionCoverageAndEpochs(t *testing.T) {
	_, _, out := runtimeFixture("A")
	at := sampleTime.Truncate(time.Minute)
	m := pathMinute(at, pathRow("A", 3, 3, 1, 2), pathRow("A", 1, 2, 3, 0), nativeRow{Reason: "overflow", Upload: 4}, nativeRow{Reason: "unsafe", Download: 5})
	m.From, m.CoveredMs = at.Add(30*time.Second), 30000
	idle := pathMinute(m.To)
	page := nativePage{Process: "p", Minutes: []nativeMinute{m, idle}}
	b, latest := nativeBatch("i", page, lookupFixture(out))
	if latest.State != "path" || latest.ID != b.Rows[0].Observed.ID || b.Rows[1].Observed.Config != "" || b.Rows[1].Origin.Config != "A" || len(b.Coverage) != 2 || b.Coverage[0].From != m.From || b.Coverage[0].To != m.To || b.Coverage[1].To != idle.To || b.Rows[0].Minute != at {
		t.Fatalf("partial, idle, same-minute epochs: %+v %+v", b, latest)
	}
	if b.Rows[2].UnknownReason != "overflow" || b.Rows[2].Upload != 4 || b.Rows[3].UnknownReason != "unsafe" || b.Rows[3].Download != 5 || b.Rows[3].Outbound != "unknown" || b.Rows[2].Origin.ID != "" {
		t.Fatalf("lost exceptional traffic: %+v", b.Rows)
	}
	other, _ := nativeBatch("j", page, lookupFixture(out))
	page.Process = "restarted"
	restart, _ := nativeBatch("i", page, lookupFixture(out))
	for _, r := range []BucketRow{other.Rows[0], restart.Rows[0]} {
		if r.Origin.ID == b.Rows[0].Origin.ID || r.Observed.ID == b.Rows[0].Observed.ID {
			t.Fatalf("instance/process collision: %+v", r)
		}
	}
	m.To, m.Gap, m.CoveredMs = m.From, "clock", 0
	page.Minutes = []nativeMinute{m}
	if b, _ := nativeBatch("i", page, nil); len(b.Rows) != 4 || len(b.Coverage) != 0 {
		t.Fatalf("zero-duration fragment: %+v", b)
	}
	page.Minutes = []nativeMinute{idle}
	if b, s := nativeBatch("i", page, nil); len(b.Segments)+len(b.Rows) != 0 || len(b.Coverage) != 1 || s.ID != "" {
		t.Fatalf("invented idle identity: %+v %+v", b, s)
	}
}

func TestNativeAttributionLookupBound(t *testing.T) {
	calls := make(map[string]int)
	lookup := func(id string) (identity.Output, error) {
		calls[id]++
		_, _, out := runtimeFixture(id)
		if id == "missing" {
			return out, errors.New("expired")
		}
		return out, nil
	}
	m := pathMinute(sampleTime.Truncate(time.Minute), pathRow("missing", 1, 1, 1, 0), pathRow("A", 2, 2, 2, 0))
	for i := range 128 {
		m.Rows = append(m.Rows, pathRow(fmt.Sprintf("%032x", i), uint64(i+3), uint64(i+3), 1, 0))
	}
	next := pathMinute(m.To, m.Rows[:2]...)
	b, last := nativeBatch("i", nativePage{Process: "p", Minutes: []nativeMinute{m, next}}, lookup)
	if len(calls) != nativeLookupLimit || calls["missing"] != 1 || calls["A"] != 1 || b.Rows[0].Origin.Config != "" || last.Config != "A" || len(b.Rows) != 132 {
		t.Fatalf("page cache or latest evidence: %v %+v (%d rows)", calls, last, len(b.Rows))
	}
}
