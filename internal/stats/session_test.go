package stats

import (
	"testing"
	"time"
)

func inspection(o Observation, seq int64, from, to int) Observation {
	o.Generation, o.Sequence = 1, seq
	o.From = sampleTime.Add(time.Duration(from) * time.Second)
	o.To = sampleTime.Add(time.Duration(to) * time.Second)
	return o
}

func runtimeProof(id string) Observation {
	p, r, out := runtimeFixture(id)
	return Recognize(p, r, lookupFixture(out))
}

func onlyRow(t *testing.T, b Batch) BucketRow {
	t.Helper()
	if len(b.Rows) != 1 {
		t.Fatalf("expected one row, got %+v", b.Rows)
	}
	return b.Rows[0]
}

const manualChain = `["shared","manual","视频"]`

func TestSessionSequence(t *testing.T) {
	var c Counter
	w := NewWindow(1)
	var batches []Batch
	check := func(id string, sec int) Batch {
		b := w.Observe(inspection(runtimeProof(id), int64(len(batches)+1), sec, sec))
		batches = append(batches, b)
		return b
	}
	long := func(down int64) string { return connectionJSON("long", 2, 0, down, manualChain) }
	during := func(down int64) string { return connectionJSON("during", 6, 0, down, manualChain) }
	w.Add(c.Push(snapshot(t, 1, 0, 0)))
	check("A", 1)
	w.Add(c.Push(snapshot(t, 3, 0, 5, long(5))))
	first := onlyRow(t, check("A", 3))
	if first.Observed.ID == "" || first.Origin.ID != first.Observed.ID || first.Origin.Config != "A" {
		t.Fatal(first)
	}
	w.Add(c.Push(snapshot(t, 5, 0, 5, long(5))))
	check("", 5)
	external := w.Current()
	w.Add(c.Push(snapshot(t, 7, 0, 7, long(5), during(2))))
	switching := onlyRow(t, check("B", 7))
	if switching.Observed.State != "switching" || switching.Origin.ID != "" || switching.Provider != "" || switching.Outbound != "unknown" || switching.Node != "" || switching.Chain != manualChain {
		t.Fatal(switching)
	}
	w.Add(c.Push(snapshot(t, 9, 0, 14, long(12), during(2))))
	cross := onlyRow(t, check("B", 9))
	if cross.Observed.Config != "B" || cross.Origin.ID != first.Origin.ID || cross.Origin.Config != "A" || cross.Download != 7 || cross.Provider != "provider-A" || cross.Origin.To.After(first.Observed.To) {
		t.Fatal(cross)
	}
	w.Add(c.Push(snapshot(t, 11, 0, 16, long(12), during(4))))
	if got := onlyRow(t, check("B", 11)); got.Origin.ID != "" || got.Provider != "" || got.Outbound != "unknown" {
		t.Fatal(got)
	}
	w.Add(c.Push(snapshot(t, 13, 0, 16)))
	check("A", 13)
	second := w.Current()
	ids := map[string]bool{first.Observed.ID: true, external.ID: true, cross.Observed.ID: true, second.ID: true}
	if ids[""] || len(ids) != 4 || external.State != "unknown" || second.Config != "A" {
		t.Fatal(ids, external, second)
	}
	w.Add(c.Push(snapshot(t, 15, 1, 20, connectionJSON("long", 14, 1, 3, manualChain))))
	check("A", 15)
	for _, origin := range []bool{true, false} {
		groups := map[string]int64{}
		var total Bytes
		for _, b := range batches {
			for _, row := range b.Rows {
				if row.Minute != sampleTime.Add(time.Second) {
					t.Fatal(row.Minute)
				}
				id := row.Observed.ID
				if origin {
					id = row.Origin.ID
				}
				groups[id] += row.Download
				total.Upload += row.Upload
				total.Download += row.Download
			}
		}
		if total != (Bytes{1, 20}) || origin && (groups[first.Origin.ID] != 12 || groups[second.ID] != 3 || groups[""] != 5) || !origin && groups[cross.Observed.ID] != 9 {
			t.Fatal(total, groups)
		}
	}
}

func TestSessionContinuity(t *testing.T) {
	var c Counter
	w := NewWindow(1)
	o := runtimeProof("A")
	conn := func(start int, down int64) string { return connectionJSON("reuse", start, 0, down, manualChain) }
	w.Add(c.Push(snapshot(t, 0, 0, 10, conn(-1, 10))))
	w.Observe(inspection(o, 1, 0, 0))
	w.Add(c.Push(snapshot(t, 2, 0, 11, conn(-1, 11))))
	if row := onlyRow(t, w.Observe(inspection(o, 2, 2, 2))); row.Origin.ID != "" || row.Provider != "" {
		t.Fatal(row)
	}
	w.Add(c.Push(snapshot(t, 4, 0, 11, conn(3, 0))))
	w.Observe(inspection(o, 3, 4, 4))
	w.Add(c.Push(snapshot(t, 6, 0, 13, conn(3, 2))))
	if row := onlyRow(t, w.Observe(inspection(o, 4, 6, 6))); row.Origin.Config != "A" {
		t.Fatal(row)
	}
	w.Add(c.Push(snapshot(t, 8, 0, 13, conn(3, 0))))
	w.Add(c.Push(snapshot(t, 10, 0, 14, conn(3, 1))))
	if row := onlyRow(t, w.Observe(inspection(o, 5, 10, 10))); row.Origin.ID != "" {
		t.Fatal(row)
	}
	prior := w.Current()
	w.Add(c.Push(snapshot(t, 12, 0, 0, conn(3, 0))))
	if !w.NeedsFull() {
		t.Fatal("rollback retained proof")
	}
	w.Observe(inspection(o, 6, 12, 12))
	w.Add(c.Push(snapshot(t, 14, 0, 2, conn(3, 2))))
	if row := onlyRow(t, w.Observe(inspection(o, 7, 14, 14))); row.Origin.ID != "" || row.Observed.ID == prior.ID {
		t.Fatal(row)
	}
}

func TestSessionDrainAfterDelayedFrame(t *testing.T) {
	for _, tc := range []struct{ name, config string }{{"known", "A"}, {"unknown", ""}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			db := openTestDB(t, t.TempDir())
			in := dbMust[Instance](t)(db.CreateInstance(ctx, "home", "ws://router:9090", "", true))
			commit := func(seq int64, b Batch) {
				t.Helper()
				b.InstanceID, b.Generation, b.Sequence = in.ID, in.Generation, seq
				if err := db.Commit(ctx, b); err != nil {
					t.Fatalf("commit %d: %v; segments: %+v", seq, err, b.Segments)
				}
			}
			var c Counter
			w := NewWindow(1)
			o := runtimeProof(tc.config)
			w.Add(c.Push(snapshot(t, 0, 0, 0)))
			commit(1, w.Observe(inspection(o, 1, 0, 0)))
			commit(2, w.Observe(inspection(o, 2, 3, 3)))
			checked := w.Current()
			// The 2s frame finished decoding after the 3s inspection.
			w.Add(c.Push(snapshot(t, 2, 0, 7)))
			b := w.Drain()
			commit(3, b)
			s := onlyRow(t, b).Observed
			if s.State != "unknown" || s.To != checked.To || s.To.Before(s.From) {
				t.Fatal("degradation moved the timeline backwards", s)
			}
			if tc.config != "" && s.From != checked.To {
				t.Fatal("degradation overlapped the confirmed run", s)
			}
			if tc.config == "" && s.ID != checked.ID {
				t.Fatal("split an existing unknown run", s)
			}
			dbCheck(t, db, 7, `SELECT sum(download) FROM buckets WHERE origin=''`)
			dbCheck(t, db, int64(2*time.Second), `SELECT sum(to_ns-from_ns) FROM coverage`)
		})
	}
}

func TestSessionChecks(t *testing.T) {
	var c Counter
	w := NewWindow(1)
	a := runtimeProof("A")
	w.Add(c.Push(snapshot(t, 0, 0, 0)))
	w.Observe(inspection(a, 2, 0, 0))
	initial := w.Current()
	p, r, out := runtimeFixture("A")
	other, _, _ := runtimeFixture("B")
	if !w.CanReuse(p) || w.CanReuse(other) {
		t.Fatal("marker change must invalidate cached rules")
	}
	w.Add(c.Push(snapshot(t, 2, 0, 2, connectionJSON("x", 1, 0, 2, manualChain))))
	stale := inspection(runtimeProof("B"), 3, 1, 2)
	stale.Generation = 0
	for _, o := range []Observation{stale, inspection(runtimeProof("B"), 1, 1, 2), inspection(runtimeProof("B"), 3, -2, -1)} {
		if b := w.Observe(o); len(b.Coverage) != 0 || w.Current().Config != "A" {
			t.Fatal("stale inspection accepted", b)
		}
	}
	out.LatestID = "B"
	row := onlyRow(t, w.Observe(inspection(Recognize(p, r, lookupFixture(out)), 4, 2, 3)))
	if row.Origin.ID != initial.ID || w.Current().ID != initial.ID || w.Current().State != "old" || w.Current().CheckedAt != sampleTime.Add(3*time.Second) {
		t.Fatal(row, w.Current())
	}
	w.Add(c.Push(snapshot(t, 4, 0, 3, connectionJSON("y", 3, 0, 1, manualChain))))
	r.Rules[0].Extra.Disabled = true
	modified := Recognize(p, r, lookupFixture(out))
	row = onlyRow(t, w.Observe(inspection(modified, 5, 3, 5)))
	if row.Observed.State != "switching" || row.Origin.ID != "" || w.Current().State != "modified" || w.Current().ID == initial.ID {
		t.Fatal(row, w.Current())
	}
	w.Add(c.Push(snapshot(t, 6, 0, 4, connectionJSON("overlap", 5, 0, 1, manualChain))))
	row = onlyRow(t, w.Observe(inspection(modified, 6, 6, 6)))
	if row.Origin.ID != "" || row.Observed.State != "switching" {
		t.Fatal(row)
	}
	w.Add(c.Push(snapshot(t, 8, 0, 5, connectionJSON("z", 7, 0, 1, `["shared","视频"]`))))
	if !w.NeedsFull() || w.CanReuse(p) {
		t.Fatal("contradictory chain must invalidate cached rules")
	}
	if row := onlyRow(t, w.Observe(inspection(modified, 7, 8, 8))); row.Origin.ID != "" || row.Line != "" || w.NeedsFull() {
		t.Fatal(row)
	}
	fresh := NewWindow(2)
	if b := fresh.Observe(inspection(a, 100, 8, 8)); len(b.Segments) != 0 || fresh.Current().State != "unknown" {
		t.Fatal("previous generation resurrected", b)
	}
}

func TestSessionDegrade(t *testing.T) {
	for _, tc := range []string{"shutdown", "timeout", "overlapping-checks", "error", "unknown"} {
		t.Run(tc, func(t *testing.T) {
			var c Counter
			w := NewWindow(1)
			o := runtimeProof("A")
			if tc == "unknown" {
				o = runtimeProof("")
			}
			w.Add(c.Push(snapshot(t, 0, 0, 0)))
			w.Observe(inspection(o, 1, -1, 0))
			initial := w.Current()
			w.Add(c.Push(snapshot(t, 2, 0, 1, connectionJSON("x", 1, 0, 1, manualChain))))
			var b Batch
			switch tc {
			case "shutdown":
				b = w.Drain()
			case "timeout":
				for s := 4; s <= 32; s += 2 {
					w.Add(c.Push(snapshot(t, s, 0, 1)))
				}
				b = w.Observe(inspection(o, 2, 32, 32))
			case "overlapping-checks":
				b = w.Observe(inspection(o, 2, -1, 2))
			case "error":
				b = w.Observe(inspection(Observation{}, 2, 2, 2))
			case "unknown":
				b = w.Observe(inspection(Observation{}, 2, 2, 2))
				if w.Current().ID != initial.ID {
					t.Fatal("split unknown sessions")
				}
			}
			row := onlyRow(t, b)
			if row.Origin.ID != "" || row.Provider != "" || row.Download != 1 || row.Observed.Config != "" || len(b.Coverage) == 0 || len(w.Drain().Rows) != 0 {
				t.Fatal(b)
			}
		})
	}
}

func TestSessionAggregate(t *testing.T) {
	var c Counter
	w := NewWindow(1)
	o := runtimeProof("A")
	w.Observe(inspection(o, 1, 0, 0))
	w.Add(c.Push(snapshot(t, 0, 0, 0)))
	w.Add(c.Push(snapshot(t, 2, 0, 3, connectionJSON("x", 1, 1, 3, manualChain))))
	w.Add(c.Push(snapshot(t, 4, 0, 6, connectionJSON("x", 1, 1, 5, manualChain), connectionJSON("y", 3, 0, 1, manualChain))))
	w.Add(c.Push(snapshot(t, 6, 0, 6)))
	b := w.Observe(inspection(o, 2, 6, 6))
	row := onlyRow(t, b)
	if row.Download != 6 || row.Upload != 0 || row.Origin.Config != "A" || len(b.Coverage) != 3 || b.Coverage[0].Conflicts != 1 {
		t.Fatal(b)
	}
}

func TestSessionInspectionCutoff(t *testing.T) {
	var c Counter
	w := NewWindow(1)
	a := runtimeProof("A")
	w.Add(c.Push(snapshot(t, 0, 0, 0)))
	w.Observe(inspection(a, 1, 0, 0))
	initial := w.Current().ID
	// Identical labels in one minute must not coalesce across dispatch.
	before := connectionJSON("before", 1, 0, 3, manualChain)
	w.Add(c.Push(snapshot(t, 2, 0, 3, before)))
	w.Add(c.Push(snapshot(t, 4, 0, 7, before, connectionJSON("during", 4, 0, 4, manualChain), connectionJSON("idle", 3, 0, 0, manualChain))))
	b := w.Observe(inspection(a, 2, 3, 5))
	if len(b.Segments) != 1 || b.Segments[0].ID != initial || len(b.Rows) != 2 || len(b.Coverage) != 2 {
		t.Fatal("stable inspection split the run or merged pending starts", b)
	}
	for _, row := range b.Rows {
		if row.Download == 3 && row.Provider == "provider-A" && row.Origin.ID == initial ||
			row.Download == 4 && row.Provider == "" && row.Origin.ID == "" && row.Outbound == "unknown" {
			continue
		}
		t.Fatal(row)
	}
	// Idle starts are settled too. A later stable result cannot adopt them.
	w.Add(c.Push(snapshot(t, 6, 0, 8, connectionJSON("idle", 3, 0, 1, manualChain))))
	if row := onlyRow(t, w.Observe(inspection(a, 3, 6, 6))); row.Origin.ID != "" || row.Outbound != "unknown" {
		t.Fatal(row)
	}
}

func TestSessionStableCheckBetweenFrames(t *testing.T) {
	var c Counter
	w := NewWindow(1)
	a := runtimeProof("A")
	w.Add(c.Push(snapshot(t, 0, 0, 0)))
	w.Observe(inspection(a, 1, 0, 0))
	initial := w.Current().ID
	w.Observe(inspection(a, 2, 2, 3))
	// The start predates dispatch. A matching check *after* the first
	// frame still confirms it; an intervening stable poll is not a switch.
	w.Add(c.Push(snapshot(t, 4, 0, 1, connectionJSON("early", 1, 0, 1, manualChain))))
	if row := onlyRow(t, w.Observe(inspection(a, 3, 5, 5))); row.Origin.ID != initial || row.Provider != "provider-A" {
		t.Fatal(row)
	}
}

func TestSessionOverlapDecodedLate(t *testing.T) {
	var c Counter
	w := NewWindow(1)
	a := runtimeProof("A")
	w.Add(c.Push(snapshot(t, 0, 0, 0)))
	w.Observe(inspection(a, 1, 0, 0))
	w.Observe(inspection(a, 2, 1, 3))
	// Decode finished after inspection delivery, but reception was in flight.
	w.Add(c.Push(snapshot(t, 2, 0, 1, connectionJSON("during", 2, 0, 1, manualChain))))
	w.Add(c.Push(snapshot(t, 4, 0, 2, connectionJSON("first-visible-later", 3, 0, 1, manualChain))))
	if row := onlyRow(t, w.Observe(inspection(a, 3, 4, 4))); row.Download != 2 || row.Origin.ID != "" || row.Outbound != "unknown" {
		t.Fatal(row)
	}
}

func TestSessionDelayedInspection(t *testing.T) {
	var c Counter
	w := NewWindow(1)
	a := runtimeProof("A")
	w.Observe(inspection(a, 1, 0, 0))
	w.Add(c.Push(snapshot(t, 0, 0, 0)))
	w.Add(c.Push(snapshot(t, 2, 0, 1, connectionJSON("new", 2, 0, 1, manualChain))))
	// The response was already complete before this sample but delivered late.
	b := w.Observe(inspection(runtimeProof("B"), 2, 0, 1))
	if len(b.Coverage) != 0 || w.Current().Config == "B" || !w.NeedsFull() {
		t.Fatal("late inspection published past its end", b, w.Current())
	}
	if row := onlyRow(t, w.Observe(inspection(a, 3, 2, 3))); row.Origin.ID != "" || row.Observed.Config != "" {
		t.Fatal(row)
	}
}

func TestSessionChangedSource(t *testing.T) {
	var c Counter
	w := NewWindow(1)
	w.Observe(inspection(runtimeProof("A"), 1, 0, 0))
	initial := w.Current().ID
	w.Add(c.Push(snapshot(t, 0, 0, 0)))
	w.Add(c.Push(snapshot(t, 2, 0, 1, connectionJSON("same", 1, 0, 1, manualChain))))
	p, r, out := runtimeFixture("A")
	n := out.Nodes["shared"]
	n.Source, n.SourceName = "other", "other provider"
	out.Nodes["shared"] = n
	row := onlyRow(t, w.Observe(inspection(Recognize(p, r, lookupFixture(out)), 2, 2, 2)))
	if row.Provider != "" || row.Origin.ID != "" || row.Observed.ID != initial {
		t.Fatal("server metadata change cannot prove a switch or a unique source", row)
	}
}

func TestSessionMinutesAndConflict(t *testing.T) {
	var c Counter
	w := NewWindow(1)
	o := runtimeProof("A")
	w.Observe(inspection(o, 1, -3, -3))
	w.Add(c.Push(snapshot(t, -3, 0, 0)))
	conn := func(down int64) string { return connectionJSON("x", -2, 0, down, manualChain) }
	w.Add(c.Push(snapshot(t, -1, 0, 2, conn(2))))
	w.Add(c.Push(snapshot(t, 1, 0, 6, conn(6))))
	w.Add(c.Push(snapshot(t, 3, 0, 7, conn(8))))
	b := w.Observe(inspection(o, 2, 3, 3))
	if len(b.Rows) != 3 || len(b.Coverage) != 3 || b.Coverage[2].Conflicts != 1 {
		t.Fatal(b)
	}
	for _, row := range b.Rows {
		switch row.Download {
		case 2:
			if row.Minute != sampleTime.Truncate(time.Minute) || row.Origin.Config != "A" {
				t.Fatal(row)
			}
		case 4:
			if row.Minute != sampleTime.Add(time.Second) || row.Origin.Config != "A" {
				t.Fatal(row)
			}
		case 1:
			if row.UnknownReason != string(CountConflict) || row.Origin.ID != "" || row.Outbound != "unknown" {
				t.Fatal(row)
			}
		default:
			t.Fatal(row)
		}
	}
}

func TestSessionUnknownFromStartup(t *testing.T) {
	var c Counter
	w := NewWindow(1)
	w.Add(c.Push(snapshot(t, 0, 0, 0)))
	w.Add(c.Push(snapshot(t, 2, 0, 1)))
	first := onlyRow(t, w.Observe(inspection(Observation{}, 1, 2, 2)))
	w.Add(c.Push(snapshot(t, 4, 0, 2)))
	second := onlyRow(t, w.Observe(inspection(runtimeProof(""), 2, 4, 4)))
	if first.Observed.State != "unknown" || first.Observed.ID != second.Observed.ID || first.Observed.ID != w.Current().ID {
		t.Fatal(first.Observed, second.Observed)
	}
}

func TestSessionExternalTypeChange(t *testing.T) {
	var c Counter
	w := NewWindow(1)
	w.Add(c.Push(snapshot(t, 0, 0, 0)))
	w.Observe(inspection(Observation{}, 1, 0, 0))
	external := runtimeProof("")
	w.Observe(inspection(external, 2, 1, 2))
	w.Add(c.Push(snapshot(t, 3, 0, 1, connectionJSON("early", 1, 0, 1, manualChain))))
	row := onlyRow(t, w.Observe(inspection(external, 3, 3, 3)))
	if row.Outbound != "unknown" || row.Observed.ID != w.Current().ID {
		t.Fatal("external type applied across an uncertain boundary", row)
	}
}

func TestSessionUnknownTimeout(t *testing.T) {
	var c Counter
	w := NewWindow(1)
	w.Add(c.Push(snapshot(t, 0, 0, 0)))
	w.Observe(inspection(runtimeProof(""), 1, 0, 0))
	initial := w.Current()
	for sec := 2; sec <= 32; sec += 2 {
		w.Add(c.Push(snapshot(t, sec, 0, 1)))
	}
	b := w.Observe(inspection(Observation{}, 2, 32, 32))
	if row := onlyRow(t, b); row.Observed.ID != initial.ID || row.Download != 1 {
		t.Fatalf("timeout created a second unknown run: %+v", b.Segments)
	}
	end := sampleTime.Add(32 * time.Second)
	if len(b.Segments) != 1 || b.Segments[0].ID != initial.ID || b.Segments[0].State != "unknown" || b.Segments[0].From != initial.From || b.Segments[0].To != end {
		t.Fatal("overlapping unknown segments", b.Segments)
	}
	w.Add(c.Push(snapshot(t, 34, 0, 2)))
	if row := onlyRow(t, w.Observe(inspection(runtimeProof("A"), 3, 34, 34))); row.Observed.From.Before(end) {
		t.Fatal("reopened settled coverage", row.Observed)
	}
}

func TestSessionLateInspectionsReleaseReady(t *testing.T) {
	var c Counter
	w := NewWindow(1)
	w.Add(c.Push(snapshot(t, 0, 0, 0)))
	w.Observe(inspection(runtimeProof("A"), 1, 0, 0))
	initial := w.Current()
	for round := 1; round <= 3; round++ {
		end := round * 32
		for sec := end - 30; sec <= end; sec += 2 {
			w.Add(c.Push(snapshot(t, sec, 0, int64(sec))))
		}
		late := inspection(runtimeProof("B"), int64(round+1), end-2, end-1)
		if round == 1 {
			late = inspection(runtimeProof("B"), late.Sequence, -2, -1)
		}
		stale := late
		stale.Generation = 0
		if b := w.Observe(stale); len(b.Coverage) != 0 || len(b.Rows) != 0 {
			t.Fatal("old generation consumed ready batch")
		}
		b := w.Observe(late)
		if len(b.Coverage) != 16 || b.Coverage[15].To != sampleTime.Add(time.Duration(end)*time.Second) {
			t.Fatalf("round %d: got %d settled intervals, want 16", round, len(b.Coverage))
		}
		var download int64
		for _, row := range b.Rows {
			if row.Observed.State != "unknown" || row.Origin.ID != "" {
				t.Fatal(row)
			}
			download += row.Download
		}
		if download != 32 || w.Current() != initial || !w.NeedsFull() {
			t.Fatal(download, w.Current())
		}
	}
	w.Add(c.Push(snapshot(t, 98, 0, 98)))
	row := onlyRow(t, w.Observe(inspection(runtimeProof("B"), 5, 98, 98)))
	if row.Download != 2 || row.Observed.From.Before(sampleTime.Add(96*time.Second)) {
		t.Fatal("fresh check overlapped previously delivered data", row)
	}
	if b := w.Drain(); len(b.Coverage) != 0 || len(b.Rows) != 0 {
		t.Fatal("duplicate delivery on drain", b)
	}
}
