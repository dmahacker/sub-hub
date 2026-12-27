package stats

import (
	"context"
	"errors"
	"math/rand/v2"
	"sync"
	"time"
)

type backoff time.Duration

func (b *backoff) wait(ctx context.Context) {
	d := min(30*time.Second, max(time.Second, 2*time.Duration(*b)))
	*b = backoff(d)
	select {
	case <-ctx.Done():
	case <-time.After(d + rand.N(d)):
	}
}

type collector struct {
	manager *Manager
	cancel  context.CancelFunc
	done    chan struct{}

	// The worker owns the sequence and uncommitted data until joined.
	instance Instance
	pending  Batch

	mu               sync.Mutex
	status           string
	sample           time.Time
	identity         Segment
	responseTooLarge bool
}

func (c *collector) stop() {
	if c.cancel != nil {
		c.cancel()
		<-c.done
		c.cancel = nil
	}
}

func (c *collector) setStatus(status string) {
	c.mu.Lock()
	c.status = status
	c.mu.Unlock()
}

func (c *collector) add(b Batch) {
	c.pending.Segments = append(c.pending.Segments, b.Segments...)
	c.pending.Rows = append(c.pending.Rows, b.Rows...)
	c.pending.Coverage = append(c.pending.Coverage, b.Coverage...)
}

func (c *collector) hasPending() bool {
	return len(c.pending.Segments)+len(c.pending.Rows)+len(c.pending.Coverage) != 0
}

func (c *collector) flush(ctx context.Context) bool {
	if !c.hasPending() {
		return true
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	c.pending.InstanceID, c.pending.Generation = c.instance.ID, c.instance.Generation
	c.pending.Sequence = c.instance.Sequence + 1
	if err := c.manager.db.Commit(ctx, c.pending); err != nil {
		c.setStatus("storage_error")
		return false
	}
	c.instance.Sequence = c.pending.Sequence
	c.pending = Batch{}
	return true
}

func (c *collector) run(ctx context.Context) {
	if c.instance.Mode == ModeNative {
		c.runNative(ctx)
		return
	}
	defer func() { c.flush(context.Background()) }()
	var retry backoff
	for ctx.Err() == nil {
		// On write failure retain just the current batch plus the terminal
		// Drain. Never start another stream until this data is durable.
		if !c.flush(ctx) {
			retry.wait(ctx)
			continue
		}
		if !c.instance.Enabled {
			c.setStatus("disabled")
			return
		}
		secret, err := c.manager.db.Secret(ctx, c.instance.ID)
		if err != nil {
			c.setStatus("storage_error")
			retry.wait(ctx)
			continue
		}
		client, err := c.manager.controller(c.instance.Address, secret)
		if err != nil {
			c.setStatus("incompatible")
			return
		}
		c.setStatus("connecting")
		err = c.stream(ctx, client, &retry)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			c.controllerError(err)
			c.flush(ctx)
		}
		retry.wait(ctx)
	}
}

func (c *collector) controllerError(err error) {
	switch {
	case errors.Is(err, ErrUnauthorized):
		c.setStatus("unauthorized")
	case errors.Is(err, ErrInvalidPage):
		c.setStatus("invalid_page")
	case errors.Is(err, ErrIncompatible):
		c.setStatus("incompatible")
	default:
		c.setStatus("offline")
	}
}

func (c *collector) stream(parent context.Context, client controller, retry *backoff) error {
	ctx, cancel := context.WithCancel(parent)
	var workers sync.WaitGroup
	defer func() { cancel(); workers.Wait() }()
	frames := make(chan Frame)
	ended := make(chan error, 1)
	workers.Go(func() {
		select {
		case c.manager.handshakes <- struct{}{}:
		case <-ctx.Done():
			return
		}
		first := true
		err := client.Stream(ctx, func(f Frame) error {
			if first {
				<-c.manager.handshakes
				first = false
			}
			select {
			case frames <- f:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
		if first {
			<-c.manager.handshakes
		}
		ended <- err
	})

	var counter Counter
	checks := newInspections(c.manager, client)
	defer func() { c.add(checks.window.Drain()) }()
	commit := time.NewTicker(10 * time.Second)
	defer commit.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-ended:
			return err
		case frame := <-frames:
			interval := counter.Push(frame)
			checks.window.Add(interval)
			// A controller sends a baseline immediately, even on a flapping stream.
			if !interval.From.IsZero() {
				*retry = 0
			}
			c.mu.Lock()
			c.status, c.sample, c.identity = "collecting", frame.At, checks.window.Current()
			if c.identity.CheckedAt.IsZero() {
				c.responseTooLarge = false
			}
			c.mu.Unlock()
			if checks.sequence == 0 {
				checks.start(ctx, &workers)
			}
		case <-checks.next:
			checks.start(ctx, &workers)
		case p := <-checks.partial:
			checks.reuse <- checks.canReuse(p)
		case result := <-checks.results:
			c.add(checks.finish(result))
			c.mu.Lock()
			c.identity = checks.window.Current()
			c.responseTooLarge = result.responseTooLarge
			c.mu.Unlock()
			if result.recheck {
				checks.start(ctx, &workers)
			}
		case <-commit.C:
			if !c.flush(ctx) {
				return nil
			}
		}
		if checks.window.NeedsFull() {
			checks.start(ctx, &workers)
		}
		if len(c.pending.Rows)+len(c.pending.Segments)+len(c.pending.Coverage) >= maxPendingRows && !c.flush(ctx) {
			return nil
		}
	}
}
