package stats

import (
	"context"
	"slices"
	"time"
)

func (c *collector) runNative(ctx context.Context) {
	var retry backoff
	for ctx.Err() == nil {
		due := time.Now().Add(time.Minute)
		if !c.syncNative(ctx) {
			retry.wait(ctx)
			continue
		}
		retry = 0
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Until(due)):
		}
	}
}

// Always restart a round at the durable checkpoint, including the final poll
// after the previous worker has joined. Never retry a failed page in memory.
func (c *collector) syncNative(ctx context.Context) bool {
	m, id := c.manager, c.instance.ID
	secret, err := m.db.Secret(ctx, id)
	if err != nil {
		c.setStatus("storage_error")
		return false
	}
	client, err := m.controller(c.instance.Address, secret)
	if err != nil {
		c.setStatus("incompatible")
		return false
	}
	state, err := m.db.NativeState(ctx, id)
	if err != nil {
		c.setStatus("storage_error")
		return false
	}
	for range 6 {
		page, err := c.readMinutes(ctx, client, state.Cursor)
		if err != nil {
			if ctx.Err() == nil {
				c.controllerError(err)
			}
			return false
		}
		next := state
		next.Cursor = page.Next
		if page.Gap != "" {
			next.Gap, next.GapAt = page.Gap, time.Now().UTC()
		}
		if next != state && !c.commitPage(ctx, page, state, next) {
			return false
		}
		state = next
		c.mu.Lock()
		c.status, c.sample = "collecting", time.Now().UTC()
		c.mu.Unlock()
		if !page.More {
			break
		}
	}
	return true
}

func (c *collector) readMinutes(ctx context.Context, client controller, cur nativeCursor) (nativePage, error) {
	select {
	case c.manager.handshakes <- struct{}{}:
		defer func() { <-c.manager.handshakes }()
	case <-ctx.Done():
		return nativePage{}, ctx.Err()
	}
	return client.Minutes(ctx, cur)
}

func (c *collector) commitPage(parent context.Context, page nativePage, previous, next nativeState) bool {
	ctx, cancel := context.WithTimeout(parent, 12*time.Second)
	defer cancel()
	// A bucket crossing an activation/clear boundary cannot be split. Still
	// advance the cursor and retain any clock warning from skipped buckets.
	page.Minutes = slices.DeleteFunc(page.Minutes, func(m nativeMinute) bool { return m.From.Before(previous.Since) })
	id, lookup, slots := c.instance.ID, c.manager.lookup, c.manager.inspections
	select {
	case slots <- struct{}{}:
	case <-ctx.Done():
		c.setStatus("storage_error")
		return false
	}
	// Lookup is not cancellable. As for snapshot inspections, keep its slot
	// until it exits, but never let a late result write to storage.
	var b Batch
	var identity Segment
	done := make(chan struct{})
	go func() {
		defer func() { <-slots; close(done) }()
		b, identity = nativeBatch(id, page, lookup)
	}()
	select {
	case <-ctx.Done():
		c.setStatus("storage_error")
		return false
	case <-done:
	}
	b.Generation, b.Sequence = c.instance.Generation, c.instance.Sequence+1
	if err := c.manager.db.CommitNative(ctx, b, previous, next); err != nil {
		c.setStatus("storage_error")
		return false
	}
	c.instance.Sequence = b.Sequence
	c.mu.Lock()
	c.identity = identity
	c.mu.Unlock()
	return true
}
