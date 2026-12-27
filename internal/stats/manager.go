package stats

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type controller interface {
	Stream(context.Context, func(Frame) error) error
	Inspect(context.Context, bool) (ProxyView, RuleView, error)
	Test(context.Context) error
	Minutes(context.Context, nativeCursor) (nativePage, error)
}

// Manager serializes settings changes, not collection. Testing a target mode
// may run alongside the existing worker; a failed test must not interrupt it.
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
		// A settings change may have joined a worker for a final native poll.
		m.changes.Lock()
		m.mu.Lock()
		instances, err := m.db.Instances(ctx)
		for _, in := range instances {
			if c := m.collectors[in.ID]; c == nil || c.cancel == nil {
				m.start(in)
			}
		}
		m.mu.Unlock()
		m.changes.Unlock()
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
		if in.Mode == ModeNative {
			state, err := m.db.NativeState(ctx, in.ID)
			if err != nil {
				return nil, err
			}
			s.LastSealedAt = optionalTime(state.Cursor.To)
			switch state.Gap {
			case "restart", "expired", "clock", "boundary":
				s.LastGap, s.LastGapAt = state.Gap, optionalTime(state.GapAt)
			}
			if state.PendingBaseline && in.Enabled {
				s.LastGap, s.LastGapAt = "boundary", optionalTime(state.Since)
			}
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
	return m.TestMode(ctx, id, address, secret, "")
}

func validCollectionMode(mode, key string) bool {
	return mode == ModeSnapshot || (mode == ModeNative && strings.TrimSpace(key) != "")
}

func (m *Manager) TestMode(ctx context.Context, id, address string, secret *string, mode string) error {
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
		if mode == "" {
			mode = in.Mode
		}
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
	if mode == "" {
		mode = ModeSnapshot
	}
	_, err := m.testController(ctx, address, key, mode)
	return err
}

func (m *Manager) testController(ctx context.Context, address, key, mode string) (nativeCursor, error) {
	if !validCollectionMode(mode, key) {
		return nativeCursor{}, ErrInvalidInstance
	}
	client, err := m.controller(address, key)
	if err != nil {
		return nativeCursor{}, ErrInvalidInstance
	}
	select {
	case m.tests <- struct{}{}:
		defer func() { <-m.tests }()
	case <-ctx.Done():
		return nativeCursor{}, ctx.Err()
	}
	if mode == ModeNative {
		page, err := client.Minutes(ctx, nativeCursor{})
		return page.Next, err
	}
	return nativeCursor{}, client.Test(ctx)
}

func (m *Manager) preflight(ctx context.Context, id, address, secret, mode string) (nativeCursor, error) {
	instances, err := m.db.Instances(ctx)
	if err != nil {
		return nativeCursor{}, err
	}
	for _, in := range instances {
		if in.Enabled && in.Address == address && in.ID != id {
			return nativeCursor{}, ErrInvalidInstance
		}
	}
	return m.testController(ctx, address, secret, mode)
}

func (m *Manager) Create(ctx context.Context, name, address, secret string, enabled bool) error {
	return m.CreateMode(ctx, name, address, secret, enabled, ModeSnapshot)
}

func (m *Manager) CreateMode(ctx context.Context, name, address, secret string, enabled bool, mode string) error {
	if mode == "" {
		mode = ModeSnapshot
	}
	address, err := NormalizeAddress(address)
	if err != nil || !validName(name) || !validCollectionMode(mode, secret) {
		return ErrInvalidInstance
	}
	m.changes.Lock()
	defer m.changes.Unlock()
	var baseline nativeCursor
	if enabled {
		if baseline, err = m.preflight(ctx, "", address, secret, mode); err != nil {
			return err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	in, err := m.db.createInstanceMode(ctx, name, address, secret, enabled, mode, baseline)
	if err == nil {
		m.start(in)
	}
	return err
}

func (m *Manager) Update(ctx context.Context, id, name string, enabled bool, secret *string) error {
	return m.UpdateMode(ctx, id, name, enabled, secret, "")
}

func (m *Manager) UpdateMode(ctx context.Context, id, name string, enabled bool, secret *string, mode string) error {
	if !validName(name) {
		return ErrInvalidInstance
	}
	m.changes.Lock()
	defer m.changes.Unlock()
	in, err := m.db.Instance(ctx, id)
	if err != nil {
		return err
	}
	if mode == "" {
		mode = in.Mode
	}
	key, err := m.db.Secret(ctx, id)
	if err != nil {
		return err
	}
	changed := secret != nil && key != *secret
	if changed {
		key = *secret
	}
	if !validCollectionMode(mode, key) {
		return ErrInvalidInstance
	}
	var baseline nativeCursor
	if enabled && (!in.Enabled || changed || mode != in.Mode) {
		if baseline, err = m.preflight(ctx, id, in.Address, key, mode); err != nil {
			return err
		}
	} else if !enabled && mode != in.Mode {
		if err := m.TestMode(ctx, "", in.Address, &key, mode); err != nil {
			return err
		}
	}
	return m.replace(id, func(old *collector) (Instance, error) {
		if old != nil && mode != in.Mode && old.hasPending() {
			return Instance{}, errors.New("traffic snapshot flush failed")
		}
		if in.Mode == ModeNative && in.Enabled && (!enabled || mode != in.Mode) {
			// Never hold the status lock across controller I/O. changes prevents
			// another settings change or startup from replacing this worker.
			m.mu.Unlock()
			flush, cancel := context.WithTimeout(ctx, 5*time.Second)
			if old == nil {
				old = &collector{manager: m, instance: in}
			}
			old.syncNative(flush)
			cancel()
			m.mu.Lock()
		}
		return m.db.updateInstanceMode(ctx, id, name, enabled, secret, mode, baseline)
	}, mode != in.Mode || (mode == ModeNative && enabled != in.Enabled))
}

func (m *Manager) Clear(ctx context.Context, id string) error {
	m.changes.Lock()
	defer m.changes.Unlock()
	return m.replace(id, func(*collector) (Instance, error) {
		return m.db.clearInstance(ctx, id)
	}, true)
}

func (m *Manager) Delete(ctx context.Context, id string) error {
	m.changes.Lock()
	defer m.changes.Unlock()
	return m.replace(id, func(*collector) (Instance, error) { return Instance{}, m.db.DeleteInstance(ctx, id) }, true)
}

func (m *Manager) replace(id string, write func(*collector) (Instance, error), discard bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	old := m.collectors[id]
	if old != nil {
		old.stop()
	}
	in, err := write(old)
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
