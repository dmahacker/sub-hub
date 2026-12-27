package stats

import (
	"context"
	"errors"
	"sync"
	"time"
)

// One outstanding inspection per stream. Only the stream loop touches the
// window; slow controller requests and subscription lookups run off that loop.
type inspections struct {
	manager         *Manager
	client          controller
	window          *Window
	epoch, sequence int64
	busy            bool
	next            <-chan time.Time
	rules           RuleView
	expires         time.Time
	partial         chan ProxyView
	reuse           chan bool
	results         chan inspectionResult
}

type inspectionResult struct {
	observation      Observation
	full             bool
	rules            RuleView
	recheck          bool
	responseTooLarge bool
}

func newInspections(m *Manager, client controller) *inspections {
	epoch := m.epoch.Add(1)
	return &inspections{
		manager: m, client: client, window: NewWindow(epoch), epoch: epoch,
		partial: make(chan ProxyView), reuse: make(chan bool), results: make(chan inspectionResult, 1),
	}
}

func (s *inspections) canReuse(p ProxyView) bool {
	return time.Now().Before(s.expires) && s.window.CanReuse(p)
}

func (s *inspections) start(parent context.Context, workers *sync.WaitGroup) {
	if s.busy {
		return
	}
	s.busy = true
	s.sequence++
	stamp := Observation{Generation: s.epoch, Sequence: s.sequence, From: time.Now().UTC()}
	full := s.window.NeedsFull() || s.rules.Rules == nil || !stamp.From.Before(s.expires)
	s.next = nil
	cached := s.rules
	workers.Go(func() {
		ctx, cancel := context.WithTimeout(parent, 12*time.Second)
		defer cancel()
		result := s.inspect(ctx, full, cached)
		o := &result.observation
		if ctx.Err() != nil || o.To.IsZero() {
			*o = Observation{To: time.Now().UTC()}
		}
		o.Generation, o.Sequence, o.From = stamp.Generation, stamp.Sequence, stamp.From
		s.results <- result
	})
}

func (s *inspections) inspect(ctx context.Context, full bool, cached RuleView) inspectionResult {
	select {
	case s.manager.inspections <- struct{}{}:
	case <-ctx.Done():
		return inspectionResult{}
	}
	p, r, err := s.client.Inspect(ctx, full)
	to := time.Now().UTC()
	if err == nil && !full {
		// Do not pair a new marker or topology with the previous rules.
		select {
		case s.partial <- p:
		case <-ctx.Done():
			<-s.manager.inspections
			return inspectionResult{}
		}
		if reuse := <-s.reuse; !reuse {
			// Settle the short check without proof before dispatching a new
			// full check. Even if it returns A, we already observed A → B.
			<-s.manager.inspections
			return inspectionResult{observation: Observation{To: to}, recheck: true}
		}
		r = cached
	}
	if err != nil || ctx.Err() != nil || r.Rules == nil {
		<-s.manager.inspections
		return inspectionResult{responseTooLarge: errors.Is(err, ErrTooLarge)}
	}
	// Lookup has no context parameter. Keep its slot until it really exits,
	// without retaining the stream/window or blocking collection or shutdown.
	lookup, slots := s.manager.lookup, s.manager.inspections
	recognized := make(chan Observation, 1)
	go func() {
		defer func() { <-slots }()
		recognized <- Recognize(p, r, lookup)
	}()
	select {
	case <-ctx.Done():
		return inspectionResult{}
	case o := <-recognized:
		// A slow store lookup must not extend controller evidence to later frames.
		o.To = to
		return inspectionResult{observation: o, full: full, rules: r}
	}
}

func (s *inspections) finish(result inspectionResult) Batch {
	s.busy = false
	o := result.observation
	if !result.full && (s.window.NeedsFull() || !time.Now().Before(s.expires)) {
		o = Observation{Generation: o.Generation, Sequence: o.Sequence, From: o.From, To: o.To}
	}
	// Even a late response can release previously settled data.
	batch := s.window.Observe(o)
	if o.Identity.State == "" || !s.window.Current().CheckedAt.Equal(o.To) || s.window.NeedsFull() {
		s.rules, s.expires = RuleView{}, time.Time{}
	} else if result.full {
		s.rules, s.expires = result.rules, o.From.Add(5*time.Minute)
	}
	// Keep the 15s cadence measured from dispatch, including after urgent checks.
	due := o.From.Add(15 * time.Second)
	if s.rules.Rules != nil && s.expires.Before(due) {
		due = s.expires
	}
	s.next = time.After(time.Until(due))
	return batch
}
