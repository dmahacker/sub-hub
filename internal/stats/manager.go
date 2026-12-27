package stats

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

type controller interface {
	Stream(context.Context, func(Frame) error) error
	Inspect(context.Context, bool) (ProxyView, RuleView, error)
	Test(context.Context) error
}

// Manager serializes settings changes, not collection. A one-frame test may
// run alongside the existing stream; a failed test must not interrupt it.
type Manager struct {
	db                             *DB
	lookup                         Lookup
	controller                     func(address, secret string) (controller, error)
	tests, handshakes, inspections chan struct{}
	epoch                          atomic.Int64

	changes    sync.Mutex
	mu         sync.Mutex // Run and collector ownership; never held across a controller test
	ctx        context.Context
	collectors map[string]*collector
}

func NewManager(db *DB, lookup Lookup) *Manager {
	return &Manager{
		db:          db,
		lookup:      lookup,
		controller:  func(address, secret string) (controller, error) { return NewClient(address, secret) },
		tests:       make(chan struct{}, 4),
		handshakes:  make(chan struct{}, 4),
		inspections: make(chan struct{}, 4),
		collectors:  make(map[string]*collector),
	}
}

// Run blocks until all streams have stopped and attempted their final flush.
func (m *Manager) Run(ctx context.Context) {
	m.mu.Lock()
	if m.ctx != nil {
		m.mu.Unlock()
		return
	}
	m.ctx = ctx
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		for _, c := range m.collectors {
			c.stop()
		}
		m.ctx = nil
	}()

	var retry backoff
	for ctx.Err() == nil {
		m.mu.Lock()
		instances, err := m.db.Instances(ctx)
		for _, in := range instances {
			if c := m.collectors[in.ID]; c == nil || c.cancel == nil {
				m.start(in)
			}
		}
		m.mu.Unlock()
		if err == nil {
			break
		}
		retry.wait(ctx)
	}
	day := time.NewTicker(24 * time.Hour)
	defer day.Stop()
	for ctx.Err() == nil {
		if err := m.db.Purge(ctx, time.Now().Add(-DBRetentionDays*24*time.Hour)); err != nil {
			retry.wait(ctx)
			continue
		}
		retry = 0
		select {
		case <-ctx.Done():
			return
		case <-day.C:
		}
	}
}

// Called with mu held and any prior worker joined. Preserve an uncommitted
// batch across settings updates, but never across Clear or Delete.
func (m *Manager) start(in Instance) {
	if m.ctx == nil || m.ctx.Err() != nil {
		return
	}
	c := m.collectors[in.ID]
	if c == nil {
		if !in.Enabled {
			return
		}
		c = &collector{manager: m}
		m.collectors[in.ID] = c
	}
	c.instance = in
	if !in.Enabled && !c.hasPending() {
		c.setStatus("disabled")
		return
	}
	if !c.hasPending() {
		c.setStatus("connecting")
	}
	ctx, cancel := context.WithCancel(m.ctx)
	c.cancel, c.done = cancel, make(chan struct{})
	go func() {
		defer close(c.done)
		c.run(ctx)
	}()
}

func (m *Manager) List(ctx context.Context) ([]InstanceStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	instances, err := m.db.Instances(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]InstanceStatus, 0, len(instances))
	for _, in := range instances {
		s := InstanceStatus{Instance: in, Status: "disabled", Identity: IdentityStatus{State: "unknown"}}
		if in.Enabled {
			s.Status = "connecting"
		}
		if c := m.collectors[in.ID]; c != nil {
			c.mu.Lock()
			if c.status != "" {
				s.Status = c.status
			}
			s.LastSample = optionalTime(c.sample)
			if i := c.identity; i.State != "" {
				s.Identity = IdentityStatus{State: i.State, Device: i.Device, Config: i.Config,
					ResponseTooLarge: c.responseTooLarge,
					GeneratedAt:      optionalTime(i.GeneratedAt), LatestAt: optionalTime(i.LatestAt), CheckedAt: optionalTime(i.CheckedAt)}
			}
			c.mu.Unlock()
		}
		out = append(out, s)
	}
	return out, nil
}

func optionalTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func (m *Manager) Test(ctx context.Context, id, address string, secret *string) error {
	if (id == "") == (address == "") {
		return ErrInvalidInstance
	}
	var key string
	if id != "" {
		in, err := m.db.Instance(ctx, id)
		if err != nil {
			return err
		}
		address = in.Address
		if secret == nil {
			key, err = m.db.Secret(ctx, id)
			if err != nil {
				return err
			}
		}
	}
	if secret != nil {
		key = *secret
	}
	client, err := m.controller(address, key)
	if err != nil {
		return ErrInvalidInstance
	}
	select {
	case m.tests <- struct{}{}:
		defer func() { <-m.tests }()
	case <-ctx.Done():
		return ctx.Err()
	}
	return client.Test(ctx)
}

func (m *Manager) preflight(ctx context.Context, id, address, secret string) error {
	instances, err := m.db.Instances(ctx)
	if err != nil {
		return err
	}
	for _, in := range instances {
		if in.Enabled && in.Address == address && in.ID != id {
			return ErrInvalidInstance
		}
	}
	return m.Test(ctx, "", address, &secret)
}

func (m *Manager) Create(ctx context.Context, name, address, secret string, enabled bool) error {
	address, err := NormalizeAddress(address)
	if err != nil || !validName(name) {
		return ErrInvalidInstance
	}
	m.changes.Lock()
	defer m.changes.Unlock()
	if enabled {
		if err := m.preflight(ctx, "", address, secret); err != nil {
			return err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	in, err := m.db.CreateInstance(ctx, name, address, secret, enabled)
	if err == nil {
		m.start(in)
	}
	return err
}

func (m *Manager) Update(ctx context.Context, id, name string, enabled bool, secret *string) error {
	if !validName(name) {
		return ErrInvalidInstance
	}
	m.changes.Lock()
	defer m.changes.Unlock()
	in, err := m.db.Instance(ctx, id)
	if err != nil {
		return err
	}
	if enabled && (!in.Enabled || secret != nil) {
		key, err := m.db.Secret(ctx, id)
		if err != nil {
			return err
		}
		changed := secret != nil && key != *secret
		if changed {
			key = *secret
		}
		if !in.Enabled || changed {
			if err := m.preflight(ctx, id, in.Address, key); err != nil {
				return err
			}
		}
	}
	return m.replace(id, func() (Instance, error) { return m.db.UpdateInstance(ctx, id, name, enabled, secret) }, false)
}

func (m *Manager) Clear(ctx context.Context, id string) error {
	m.changes.Lock()
	defer m.changes.Unlock()
	return m.replace(id, func() (Instance, error) {
		in, err := m.db.Instance(ctx, id)
		if err != nil {
			return Instance{}, err
		}
		in.Generation++
		in.Sequence, in.LastCommit = 0, nil
		return in, m.db.Clear(ctx, id)
	}, true)
}

func (m *Manager) Delete(ctx context.Context, id string) error {
	m.changes.Lock()
	defer m.changes.Unlock()
	return m.replace(id, func() (Instance, error) { return Instance{}, m.db.DeleteInstance(ctx, id) }, true)
}

func (m *Manager) replace(id string, write func() (Instance, error), discard bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	old := m.collectors[id]
	if old != nil {
		old.stop()
	}
	in, err := write()
	if err != nil {
		if old != nil {
			m.start(old.instance)
		}
		return err
	}
	if discard {
		delete(m.collectors, id)
	}
	if in.ID != "" {
		m.start(in)
	}
	return nil
}
