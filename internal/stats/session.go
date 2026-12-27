package stats

import (
	"crypto/rand"
	"encoding/json"
	"time"
)

const (
	maxPending     = 30 * time.Second
	maxPendingRows = 65536
)

// A connection keeps only its first labels and the proposed attribution, never
// a frame. Pending aggregates use the same value, without a connection key.
type attribution struct {
	row       BucketRow
	firstSeen time.Time // receive time of the frame proposing a new origin
	proposal
}

// Window is owned by the serial event loop for a single stream generation.
// The manager supplies storage instance, generation and sequence at commit.
type Window struct {
	generation, sequence int64
	lastFrame, invalidAt time.Time
	evidenceFrom         time.Time
	proof                Observation
	run, boundary        Segment
	active               map[ConnectionKey]attribution
	pending              map[attribution]Bytes
	coverage             []CoverageSpan
	ready                Batch
}

func NewWindow(generation int64) *Window { return &Window{generation: generation} }

func (w *Window) Current() Segment {
	if w.proof.Identity.ID == "" {
		return Segment{State: "unknown"}
	}
	return w.proof.Identity
}

func (w *Window) NeedsFull() bool { return !w.invalidAt.IsZero() }

func (w *Window) CanReuse(p ProxyView) bool {
	return !w.NeedsFull() && w.proof.rules.Rules != nil && sameProxies(w.proof.proxies, p)
}

func baseRow(l Labels) BucketRow {
	r := BucketRow{SourceIP: l.SourceIP, Domain: l.Host, Rule: l.Rule, Outbound: string(OutboundUnknown), UnknownReason: "unknown-outbound"}
	if l.RulePayload != "" {
		r.Rule += "," + l.RulePayload
	}
	if len(l.Chain) > 0 {
		chain, _ := json.Marshal(l.Chain)
		r.Chain = string(chain)
	}
	if l.Outbound == OutboundDirect {
		r.Outbound, r.UnknownReason = string(OutboundDirect), ""
		r.Line, r.Provider, r.Node = DBNotApplicable, DBNotApplicable, DBNotApplicable
	}
	return r
}

func (w *Window) resolve(a attribution, observed Segment, proof *Observation) BucketRow {
	r := a.row
	// A response may describe the controller as of dispatch. Never bind a
	// start first seen in flight, even if both inspections returned A.
	if proof != nil && a.firstSeen.After(proof.From) {
		return r
	}
	if proof != nil && a.terminal != "" {
		r.Outbound, r.UnknownReason, r.Node = string(OutboundProxy), "", a.terminal
		// A reused output ID can have revised source metadata on the
		// server. Reject just this mapping, without inventing a switch.
		if w.proof.output.Nodes[r.Node] != proof.output.Nodes[r.Node] {
			return r
		}
	}
	if proof != nil && a.matched {
		r.Origin, r.Category = observed, a.category
		if a.terminal != "" {
			r.Line, r.Provider, r.Node = a.line, a.provider, a.node
		}
	}
	if r.Origin.ID == observed.ID {
		r.Origin = observed
	}
	return r
}

// A delayed frame can arrive after the inspection that overlapped it. Do
// not let the next poll adopt that start either. A stable check wholly
// between start and first sighting need not break continuity.
func (o Observation) overlapsStart(start, firstSeen time.Time) bool {
	return firstSeen.After(o.From) && !firstSeen.After(o.To) ||
		!start.Before(o.From) && !start.After(o.To)
}
// Add receives every frame, including baselines and idle connections. Only a
// Started key can propose a new origin. Even zero-byte starts must be resolved.
func (w *Window) Add(i Interval) {
	if i.From.IsZero() && (!w.lastFrame.IsZero() || i.To.IsZero()) {
		w.degrade()
		w.active = nil
		w.run, w.boundary, w.proof = Segment{}, Segment{}, Observation{}
		w.invalidAt, w.evidenceFrom = i.To, time.Time{}
	}
	w.lastFrame = i.To
	crosses := !i.From.IsZero() && i.From.Before(w.run.From)
	next := make(map[ConnectionKey]attribution, len(i.Present))
	for key, p := range i.Present {
		if old, ok := w.active[key]; ok && p.State == Continuing {
			next[key] = old
			continue
		}
		a := attribution{row: baseRow(p.Labels)}
		if p.State == Started && !i.From.Before(w.evidenceFrom) && !w.proof.overlapsStart(key.Start, i.To) {
			a.firstSeen = i.To
			var contradiction bool
			a.proposal, contradiction = w.proof.propose(p.Labels)
			if contradiction {
				w.invalidAt = i.To
			}
		}
		next[key] = a
	}
	w.active = next
	if i.From.IsZero() {
		return
	}
	span := CoverageSpan{From: i.From, To: i.To}
	if i.UploadConflict {
		span.Conflicts++
	}
	if i.DownloadConflict {
		span.Conflicts++
	}
	w.coverage = append(w.coverage, span)
	if w.pending == nil {
		w.pending = make(map[attribution]Bytes)
	}
	for _, d := range i.Rows {
		a := next[d.Key]
		if d.Gap != "" {
			a.row = BucketRow{Outbound: string(OutboundUnknown), UnknownReason: string(d.Gap)}
		}
		a.row.Minute = i.To.UTC().Truncate(time.Minute)
		if crosses {
			a.row.Observed = w.boundary
		}
		b := w.pending[a]
		w.pending[a] = Bytes{Upload: b.Upload + d.Upload, Download: b.Download + d.Download}
	}
	if i.To.Sub(w.coverage[0].From) > maxPending || len(w.pending) >= maxPendingRows {
		w.degrade()
		w.invalidAt = i.To
	}
}

func newSegment(s Segment, from, to time.Time) Segment {
	s.ID, s.From, s.To = rand.Text(), from, to
	return s
}

func (w *Window) Observe(o Observation) Batch {
	if o.Generation != w.generation || o.Sequence <= w.sequence || o.From.IsZero() || o.To.Before(o.From) {
		return Batch{}
	}
	w.sequence = o.Sequence
	if o.To.Before(w.proof.To) {
		return w.take()
	}
	// A queued response might already be behind a newer frame. It cannot
	// confirm the whole window, nor can the next check safely bridge it.
	if o.To.Before(w.lastFrame) {
		w.invalidAt = w.lastFrame
		// Previously settled intervals do not depend on this response.
		return w.take()
	}
	if o.Identity.State == "" || o.To.Sub(o.From) > maxPending {
		o = Observation{From: o.From, To: o.To, Identity: Segment{State: "unknown"}}
	}
	o.Identity.CheckedAt = o.To
	w.advance(o)
	// Pin live status to the last accepted inspection. A timeout may advance
	// the historical timeline without giving us any new controller evidence.
	o.Identity.ID, o.Identity.From, o.Identity.To = w.run.ID, w.run.From, w.run.To
	w.proof = o
	if !o.From.Before(w.invalidAt) {
		w.invalidAt = time.Time{}
	}
	return w.take()
}

func (w *Window) advance(o Observation) {
	stable := !w.NeedsFull() && !o.From.Before(w.proof.To) && o.To.Sub(w.proof.To) <= maxPending && w.proof.sameEvidence(o)
	var evidence *Observation
	if stable {
		evidence = &o
	} else {
		// Unknown-to-unknown can retain the same run while the runtime
		// node types changed. Do not backdate that type evidence.
		w.evidenceFrom = o.To
	}
	// A missing or changed marker does not imply a new external subscription.
	unknown := o.Identity.State == "unknown" && w.run.Config == ""
	if stable || unknown {
		if w.run.ID == "" {
			w.run = newSegment(o.Identity, w.windowStart(o.To), o.To)
		}
		w.run.To = o.To
	} else {
		// A whole sample crossing a changed detection boundary belongs to
		// neither side. Keep that boundary for the next frame as well.
		state := "switching"
		if w.run.ID == "" {
			state = "unknown"
		}
		w.boundary = newSegment(Segment{State: state}, w.windowStart(o.To), o.To)
		w.finish(w.boundary, nil)
		w.run = newSegment(o.Identity, o.To, o.To)
	}
	if len(w.coverage) == 0 {
		w.recordSegment(w.run)
	} else {
		w.finish(w.run, evidence)
	}
}

func (w *Window) windowStart(end time.Time) time.Time {
	if !w.run.To.IsZero() {
		return w.run.To
	}
	if len(w.coverage) > 0 {
		return w.coverage[0].From
	}
	if !w.lastFrame.IsZero() {
		return w.lastFrame
	}
	return end
}

func (w *Window) recordSegment(s Segment) {
	// A check may extend the unknown segment just settled by a timeout.
	if n := len(w.ready.Segments); n > 0 && w.ready.Segments[n-1].ID == s.ID {
		w.ready.Segments[n-1] = s
		return
	}
	w.ready.Segments = append(w.ready.Segments, s)
}

func (w *Window) finish(observed Segment, proof *Observation) {
	if len(w.coverage) == 0 {
		return
	}
	w.ready.Coverage = append(w.ready.Coverage, w.coverage...)
	w.recordSegment(observed)
	rows := make(map[BucketRow]Bytes, len(w.pending))
	for a, b := range w.pending {
		r := w.resolve(a, observed, proof)
		if r.Observed.ID == "" {
			r.Observed = observed
		}
		total := rows[r]
		rows[r] = Bytes{Upload: total.Upload + b.Upload, Download: total.Download + b.Download}
	}
	for r, b := range rows {
		r.Upload, r.Download = b.Upload, b.Download
		w.ready.Rows = append(w.ready.Rows, r)
	}
	for key, a := range w.active {
		w.active[key] = attribution{row: w.resolve(a, observed, proof)}
	}
	w.pending, w.coverage = nil, nil
}

func (w *Window) degrade() {
	if len(w.coverage) == 0 {
		return
	}
	// An inspection can settle history before an earlier frame finishes
	// decoding. Never move that endpoint back or extend the known identity.
	if w.run.State != "unknown" {
		start := w.windowStart(w.lastFrame)
		w.run = newSegment(Segment{State: "unknown"}, start, start)
	}
	if w.lastFrame.After(w.run.To) {
		w.run.To = w.lastFrame
	}
	w.finish(w.run, nil)
}

func (w *Window) take() Batch {
	b := w.ready
	w.ready = Batch{}
	return b
}

// Drain is the terminal flush of a stream. Never bind pending starts on exit.
func (w *Window) Drain() Batch {
	w.degrade()
	return w.take()
}
