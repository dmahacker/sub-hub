package stats

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"

	"subhub/internal/identity"
)

func managerRun(t *testing.T, m *Manager) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); m.Run(ctx) }()
	stop := func() {
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("manager did not shut down")
		}
	}
	t.Cleanup(stop)
	return stop
}

func managerStatus(t *testing.T, m *Manager) InstanceStatus {
	t.Helper()
	list := dbMust[[]InstanceStatus](t)(m.List(t.Context()))
	if len(list) != 1 {
		t.Fatalf("got %d instances, want 1", len(list))
	}
	return list[0]
}

func TestManagerSettings(t *testing.T) {
	ctx := t.Context()
	var offline atomic.Bool
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.RequestURI != "/connections?interval=2000" || r.Header.Get("Authorization") != "Bearer private" || offline.Load() {
			http.Error(w, "private", 401)
			return
		}
		controllerSocket(t, w, r, []byte(controllerFrame))
	}))
	defer srv.Close()
	address := "ws" + strings.TrimPrefix(srv.URL, "http")
	db := openTestDB(t, t.TempDir())
	m := NewManager(db, nil)
	if got := dbMust[[]InstanceStatus](t)(m.List(ctx)); got == nil || len(got) != 0 {
		t.Fatal("initial list must be []")
	}
	if err := m.Create(ctx, " ", address, "", false); !errors.Is(err, ErrInvalidInstance) {
		t.Fatal(err)
	}
	if err := m.Create(ctx, "home", address+"/bad", "", false); !errors.Is(err, ErrInvalidInstance) {
		t.Fatal(err)
	}
	if err := m.Create(ctx, "home", address+"/", "private", false); err != nil {
		t.Fatal(err)
	}
	s := managerStatus(t, m)
	if requests.Load() != 0 || s.Status != "disabled" || !s.HasSecret || s.Address != address || s.Identity.State != "unknown" || s.LastSample != nil {
		t.Fatal(s)
	}
	if err := m.Test(ctx, s.ID, address, nil); !errors.Is(err, ErrInvalidInstance) {
		t.Fatal(err)
	}
	if err := m.Test(ctx, "", "", nil); !errors.Is(err, ErrInvalidInstance) {
		t.Fatal(err)
	}
	if err := m.Test(ctx, s.ID, "", nil); err != nil {
		t.Fatal(err)
	}
	if err := m.Test(ctx, "", address, nil); !errors.Is(err, ErrUnauthorized) || strings.Contains(err.Error(), "private") {
		t.Fatal(err)
	}
	bad := "bad"
	if err := m.Update(ctx, s.ID, "new", true, &bad); !errors.Is(err, ErrUnauthorized) {
		t.Fatal(err)
	}
	if managerStatus(t, m).Enabled {
		t.Fatal("enabled after failed test")
	}
	if err := m.Update(ctx, s.ID, "new", true, nil); err != nil {
		t.Fatal(err)
	}
	if err := m.Update(ctx, s.ID, "bad", true, &bad); !errors.Is(err, ErrUnauthorized) {
		t.Fatal(err)
	}
	if got := dbMust[string](t)(db.Secret(ctx, s.ID)); got != "private" {
		t.Fatal("failed update changed secret")
	}
	offline.Store(true)
	n := requests.Load()
	if err := m.Create(ctx, "other", address+"/", "", true); !errors.Is(err, ErrInvalidInstance) {
		t.Fatal(err)
	}
	if err := m.Update(ctx, s.ID, "renamed", true, nil); err != nil {
		t.Fatal(err)
	}
	if err := m.Update(ctx, s.ID, "renamed", false, nil); err != nil {
		t.Fatal(err)
	}
	if requests.Load() != n {
		t.Fatal("duplicate, rename, or disable performed a test")
	}
	if raw := dbMust[[]byte](t)(json.Marshal(managerStatus(t, m))); strings.Contains(string(raw), "private") {
		t.Fatal("secret in status")
	}
	dbCheck(t, db, 0, "SELECT count(*) FROM segments")
	if err := m.Delete(ctx, s.ID); err != nil {
		t.Fatal(err)
	}
	for _, err := range []error{m.Clear(ctx, s.ID), m.Delete(ctx, s.ID), m.Test(ctx, s.ID, "", nil), m.Update(ctx, s.ID, "home", true, nil)} {
		if !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(err)
		}
	}
}

func TestManagerBackgroundStream(t *testing.T) {
	blocked := make(chan struct{})
	proceed := make(chan struct{})
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer rejected" {
			http.Error(w, "rejected", http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/proxies" {
			once.Do(func() { close(blocked) })
			<-r.Context().Done()
			return
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		ctx := conn.CloseRead(r.Context())
		if conn.Write(ctx, websocket.MessageText, []byte(controllerFrame)) != nil {
			return
		}
		select {
		case <-proceed:
		case <-ctx.Done():
			return
		}
		if conn.Write(ctx, websocket.MessageText, []byte(`{"uploadTotal":8,"downloadTotal":2,"connections":[]}`)) != nil {
			return
		}
		<-ctx.Done()
	}))
	t.Cleanup(srv.Close)
	db := openTestDB(t, t.TempDir())
	dbMust[Instance](t)(db.CreateInstance(t.Context(), "home", "ws"+strings.TrimPrefix(srv.URL, "http"), "", true))
	m := NewManager(db, nil)
	stop := managerRun(t, m)
	select {
	case <-blocked:
	case <-time.After(2 * time.Second):
		t.Fatal("identity inspection not started")
	}
	before := managerStatus(t, m)
	rejected := "rejected"
	if err := m.Update(t.Context(), before.ID, "changed", true, &rejected); !errors.Is(err, ErrUnauthorized) {
		t.Fatal(err)
	}
	if after := managerStatus(t, m); after.Name != before.Name || after.HasSecret || after.Status != "collecting" {
		t.Fatal("failed update interrupted old configuration")
	}
	start := time.Now()
	close(proceed)
	for {
		s := managerStatus(t, m)
		if s.Status == "collecting" && s.LastSample != nil && s.LastSample.After(start) {
			break
		}
		if time.Since(start) > time.Second {
			t.Fatalf("identity blocked sampling: %+v", s)
		}
		time.Sleep(time.Millisecond)
	}
	stop()
	dbCheck(t, db, 7, "SELECT sum(upload) FROM buckets")
}

// The fake controller runs on synctest's clock, including reconnect and expiry.
type managerController struct {
	frames                     chan Frame
	minutes                    func(context.Context, nativeCursor) (nativePage, error)
	inspect                    func(context.Context, bool) (ProxyView, RuleView, error)
	streamError                error
	streams, active, maxActive atomic.Int32
}

func (c *managerController) Stream(ctx context.Context, accept func(Frame) error) error {
	c.streams.Add(1)
	active := c.active.Add(1)
	if active > c.maxActive.Load() {
		c.maxActive.Store(active)
	}
	defer c.active.Add(-1)
	if c.streamError != nil {
		return c.streamError
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case frame := <-c.frames:
			if frame.total.Upload < 0 {
				return ErrOffline
			}
			if err := accept(frame); err != nil {
				return err
			}
		}
	}
}

func (c *managerController) Inspect(ctx context.Context, full bool) (ProxyView, RuleView, error) {
	if c.inspect == nil {
		return ProxyView{}, RuleView{}, ErrUnauthorized
	}
	return c.inspect(ctx, full)
}

func (c *managerController) send(n int64) {
	c.frames <- Frame{At: time.Now().UTC(), total: Bytes{Upload: n}}
	synctest.Wait()
}

func newManagerTest(t *testing.T) (*Manager, *managerController) {
	db := openTestDB(t, t.TempDir())
	dbMust[Instance](t)(db.CreateInstance(t.Context(), "home", "ws://test.invalid:9090", "", true))
	m := NewManager(db, nil)
	c := &managerController{frames: make(chan Frame)}
	m.controller = func(address, secret string) (controller, error) { return c, nil }
	return m, c
}

func TestManagerBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c := newManagerTest(t)
		c.streamError = ErrUnauthorized
		stop := managerRun(t, m)
		synctest.Wait()
		if got := managerStatus(t, m); got.Status != "unauthorized" || got.LastSample != nil {
			t.Fatal(got)
		}
		time.Sleep(time.Second - time.Nanosecond)
		synctest.Wait()
		if c.streams.Load() != 1 {
			t.Fatal("no backoff")
		}
		time.Sleep(10 * time.Minute)
		synctest.Wait()
		if c.streams.Load() < 11 || c.streams.Load() > 30 || c.maxActive.Load() != 1 {
			t.Fatalf("reconnects %d active %d", c.streams.Load(), c.maxActive.Load())
		}
		stop()
	})
}

func TestManagerBaselineOnlyBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c := newManagerTest(t)
		stop := managerRun(t, m)
		for i, delay := range []time.Duration{time.Second, 2 * time.Second, 4 * time.Second} {
			c.send(100)
			c.send(-1)
			time.Sleep(delay - time.Nanosecond)
			synctest.Wait()
			if got := c.streams.Load(); got != int32(i+1) {
				t.Fatalf("attempt %d: reconnected before %v after a baseline only", got, delay)
			}
			time.Sleep(delay + time.Nanosecond)
			synctest.Wait()
			if c.active.Load() != 1 {
				t.Fatal("did not reconnect within jitter bound")
			}
		}
		dbCheck(t, m.db, 0, "SELECT count(*) FROM coverage")
		c.send(100)
		time.Sleep(2 * time.Second)
		c.send(100) // a valid idle interval is enough for recovery
		c.send(-1)
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if c.streams.Load() != 5 || c.active.Load() != 1 {
			t.Fatal("successful coverage did not reset backoff")
		}
		stop()
		dbCheck(t, m.db, 1, "SELECT count(*) FROM coverage")
	})
}

func TestManagerStorageRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c := newManagerTest(t)
		db := m.db
		dbMust[sql.Result](t)(db.db.Exec(`CREATE TRIGGER fail BEFORE INSERT ON buckets BEGIN SELECT RAISE(FAIL,'storage failure'); END`))
		stop := managerRun(t, m)
		c.send(100)
		time.Sleep(2 * time.Second)
		c.send(107)
		time.Sleep(18 * time.Second)
		synctest.Wait()
		if s := managerStatus(t, m); s.Status != "storage_error" || c.active.Load() != 0 {
			t.Fatalf("%+v active=%d", s, c.active.Load())
		}
		time.Sleep(time.Hour)
		synctest.Wait()
		if c.streams.Load() != 1 {
			t.Fatal("sampling continued during storage outage")
		}
		dbCheck(t, db, 0, "SELECT count(*) FROM coverage")
		dbMust[sql.Result](t)(db.db.Exec("DROP TRIGGER fail"))
		time.Sleep(time.Minute)
		synctest.Wait()
		dbCheck(t, db, 7, "SELECT sum(upload) FROM buckets")
		c.send(9000)
		time.Sleep(2 * time.Second)
		c.send(9003)
		stop()
		dbCheck(t, db, 10, "SELECT sum(upload) FROM buckets")
		if c.streams.Load() != 2 || c.maxActive.Load() != 1 || c.active.Load() != 0 {
			t.Fatal("overlapping streams or leaked worker")
		}
	})
}

func TestManagerRules(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c := newManagerTest(t)
		var fulls, shorts atomic.Int32
		var changed, fail atomic.Bool
		c.inspect = func(_ context.Context, full bool) (ProxyView, RuleView, error) {
			id := "a"
			if changed.Load() {
				id = "b"
			}
			p, r, _ := runtimeFixture(id)
			if full {
				fulls.Add(1)
			} else {
				shorts.Add(1)
				r = RuleView{}
			}
			if fail.Load() {
				return ProxyView{}, RuleView{}, ErrOffline
			}
			return p, r, nil
		}
		m.lookup = func(id string) (identity.Output, error) { _, _, out := runtimeFixture(id); return out, nil }
		managerRun(t, m)
		c.send(1)
		advance := func(d time.Duration) { time.Sleep(d); synctest.Wait() }
		advance(5*time.Minute - time.Second)
		if fulls.Load() != 1 || shorts.Load() != 19 || managerStatus(t, m).Identity.State != "latest" {
			t.Fatalf("full=%d short=%d", fulls.Load(), shorts.Load())
		}
		advance(time.Second)
		if fulls.Load() != 2 {
			t.Fatal("reused expired rules")
		}
		changed.Store(true)
		advance(15 * time.Second)
		if fulls.Load() != 3 || managerStatus(t, m).Identity.Config != "b" {
			t.Fatal("did not immediately recheck changed identity")
		}
		fail.Store(true)
		advance(15 * time.Second)
		if s := managerStatus(t, m); s.Identity.State != "unknown" || s.Status != "collecting" {
			t.Fatal(s)
		}
		fail.Store(false)
		advance(15 * time.Second)
		if fulls.Load() != 4 {
			t.Fatal("reused rules following failed inspection")
		}
		c.send(0)
		if fulls.Load() != 5 {
			t.Fatal("missing urgent check on reset")
		}
	})
}

func TestManagerLookupTimeoutAndLateResult(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c := newManagerTest(t)
		release := make(chan struct{})
		var calls atomic.Int32
		c.inspect = func(ctx context.Context, full bool) (ProxyView, RuleView, error) {
			if !full {
				t.Error("reused rules from a timed out lookup")
			}
			id := "a"
			if calls.Add(1) > 1 {
				id = "b"
			}
			p, r, _ := runtimeFixture(id)
			return p, r, nil
		}
		m.lookup = func(id string) (identity.Output, error) {
			if id == "a" {
				<-release
			}
			_, _, out := runtimeFixture(id)
			return out, nil
		}
		managerRun(t, m)
		defer close(release)
		c.send(100)
		time.Sleep(2 * time.Second)
		c.send(101)
		time.Sleep(14 * time.Second)
		synctest.Wait()
		if s := managerStatus(t, m); s.Identity.Config != "b" || s.Status != "collecting" {
			t.Fatalf("stuck identity lookup: %+v", s)
		}
		release <- struct{}{}
		synctest.Wait()
		if s := managerStatus(t, m); s.Identity.Config != "b" {
			t.Fatal("accepted late result")
		}
		time.Sleep(4 * time.Second)
		synctest.Wait()
		dbCheck(t, m.db, 1, "SELECT sum(upload) FROM buckets")
	})
}

func TestManagerConcurrentChanges(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c := newManagerTest(t)
		ctx := t.Context()
		managerRun(t, m)
		c.send(10)
		time.Sleep(time.Second)
		c.send(12)
		id := managerStatus(t, m).ID
		if err := m.Clear(ctx, id); err != nil {
			t.Fatal(err)
		}
		c.send(52)
		time.Sleep(time.Second)
		c.send(55)
		c.send(-1)
		dbCheck(t, m.db, 3, "SELECT sum(upload) FROM buckets")
		if s := managerStatus(t, m); s.Generation != 2 || s.Sequence != 1 || s.LastCommit == nil || s.Status != "offline" {
			t.Fatal(s)
		}
		var wg sync.WaitGroup
		for i := range 12 {
			wg.Go(func() {
				var err error
				switch i % 3 {
				case 0:
					err = m.Update(ctx, id, "new", false, nil)
				case 1:
					err = m.Update(ctx, id, "home", true, nil)
				case 2:
					err = m.Clear(ctx, id)
				}
				if err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		if err := m.Update(ctx, id, "home", true, nil); err != nil {
			t.Fatal(err)
		}
		c.send(60)
		time.Sleep(time.Second)
		c.send(70)
		wg.Go(func() {
			if err := m.Clear(ctx, id); err != nil && !errors.Is(err, sql.ErrNoRows) {
				t.Error(err)
			}
		})
		wg.Go(func() {
			if err := m.Delete(ctx, id); err != nil {
				t.Error(err)
			}
		})
		wg.Wait()
		time.Sleep(time.Minute)
		synctest.Wait()
		if c.maxActive.Load() != 1 || c.active.Load() != 0 {
			t.Fatal("stream overlap or leak")
		}
		for _, table := range []string{"instances", "buckets", "coverage", "segments"} {
			dbCheck(t, m.db, 0, "SELECT count(*) FROM "+table)
		}
	})
}

func (c *managerController) Test(context.Context) error { return nil }

func (c *managerController) Minutes(ctx context.Context, cur nativeCursor) (nativePage, error) {
	return c.minutes(ctx, cur)
}

func TestManagerNativeSettings(t *testing.T) {
	ctx := t.Context()
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		switch {
		case r.URL.Path == "/connections":
			w.WriteHeader(404)
		case r.URL.Path != "/traffic/minutes" || r.Method != "GET":
			t.Error("unexpected request", r.URL.Path)
		case r.Header.Get("Authorization") != "Bearer private":
			http.Error(w, "private", 401)
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"version":1,"process":"11111111-1111-4111-8111-111111111111","earliest":0,"latest":0,"gap":"","more":false,"minutes":[]}`))
		}
	}))
	t.Cleanup(srv.Close)
	address := "ws" + strings.TrimPrefix(srv.URL, "http")
	m := NewManager(openTestDB(t, t.TempDir()), nil)
	for _, err := range []error{
		m.CreateMode(ctx, "test", address, "", false, ModeNative),
		m.CreateMode(ctx, "test", address, "private", true, "auto"),
		m.TestMode(ctx, "", address, nil, ModeNative),
	} {
		if !errors.Is(err, ErrInvalidInstance) || requests.Load() != 0 {
			t.Fatal(err)
		}
	}
	if err := m.CreateMode(ctx, "home", address, "private", true, ModeNative); err != nil {
		t.Fatal(err)
	}
	stop := managerRun(t, m)
	s := waitNativeStatus(t, m, "collecting")
	if requests.Load() != 2 || s.Mode != ModeNative || s.LastSample == nil || s.LastSealedAt != nil {
		t.Fatal(s)
	}
	state := dbMust[nativeState](t)(m.db.NativeState(ctx, s.ID))
	if state.Cursor.Process == "" {
		t.Fatal("empty page did not pin process")
	}
	if err := m.Test(ctx, s.ID, "", nil); err != nil {
		t.Fatal(err)
	}
	bad := "bad"
	if err := m.Update(ctx, s.ID, "bad", true, &bad); !errors.Is(err, ErrUnauthorized) {
		t.Fatal(err)
	}
	if err := m.UpdateMode(ctx, s.ID, "bad", false, nil, ModeSnapshot); !errors.Is(err, ErrIncompatible) {
		t.Fatal(err)
	}
	if got := managerStatus(t, m); got.Name != s.Name || got.Mode != s.Mode || got.Status != "collecting" || !got.Enabled || requests.Load() != 5 {
		t.Fatal(got)
	}
	if got := dbMust[nativeState](t)(m.db.NativeState(ctx, s.ID)); got != state {
		t.Fatal(got)
	}
	if err := m.Update(ctx, s.ID, "new", true, nil); err != nil {
		t.Fatal(err)
	}
	if got := waitNativeStatus(t, m, "collecting"); got.Mode != ModeNative || got.Name != "new" || got.Sequence != 1 {
		t.Fatal(got)
	}
	stop()
}

func TestManagerNativeHTTPResume(t *testing.T) {
	ctx := t.Context()
	start := time.Now().UTC().Truncate(time.Minute).Add(-3 * time.Minute)
	minute := func(seq int) string {
		from := start.Add(time.Duration(seq-1) * time.Minute)
		return fmt.Sprintf(`{"seq":%d,"from":%q,"to":%q,"coveredMs":60000,"gap":"","upload":1,"download":0,"rows":[%s]}`,
			seq, from.Format(time.RFC3339), from.Add(time.Minute).Format(time.RFC3339), clientUnsafe)
	}
	var recovered atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body string
		switch r.RequestURI {
		case "/traffic/minutes":
			if recovered.Load() {
				t.Error("ignored saved cursor")
			}
			body = clientWindow(1, 3, "", true, minute(1), minute(2))
		case "/traffic/minutes?process=" + clientProcess + "&after=2":
			if recovered.Load() {
				body = clientWindow(1, 3, "", false, minute(3))
			} else {
				body = clientWindow(1, 3, "", false) // invalid empty page with backlog
			}
		default:
			t.Error("unexpected controller request", r.URL.Path)
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	db := openTestDB(t, t.TempDir())
	in := dbMust[Instance](t)(db.CreateInstanceMode(ctx, "home", "ws"+strings.TrimPrefix(srv.URL, "http"), "private", true, ModeNative))
	// Mimic a prior activation during the first indivisible minute.
	dbMust[sql.Result](t)(db.db.Exec(`UPDATE native_state SET since_ns=?`, start.Add(time.Second).UnixNano()))
	m := NewManager(db, nil)
	stop := managerRun(t, m)
	waitNativeStatus(t, m, "invalid_page")
	stop()
	if state := dbMust[nativeState](t)(db.NativeState(ctx, in.ID)); state.Cursor.After != 2 || state.Cursor.Latest != 3 {
		t.Fatal(state)
	}
	dbCheck(t, db, 1, "SELECT sum(upload) FROM buckets")
	recovered.Store(true)
	m = NewManager(db, nil)
	stop = managerRun(t, m)
	s := waitNativeStatus(t, m, "collecting")
	stop()
	if s.LastSealedAt == nil || !s.LastSealedAt.Equal(start.Add(3*time.Minute)) {
		t.Fatal(s)
	}
	dbCheck(t, db, 2, "SELECT sum(upload) FROM buckets")
	dbCheck(t, db, 2, "SELECT count(*) FROM coverage")
}

func waitNativeStatus(t *testing.T, m *Manager, want string) InstanceStatus {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		s := managerStatus(t, m)
		if s.Status == want {
			return s
		}
		if time.Now().After(deadline) {
			t.Fatalf("want %s, got %+v", want, s)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestManagerDisableAndClearDuringStorageError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c := newManagerTest(t)
		db := m.db
		dbMust[sql.Result](t)(db.db.Exec(`CREATE TRIGGER fail BEFORE INSERT ON buckets BEGIN SELECT RAISE(FAIL,'storage failure'); END`))
		managerRun(t, m)
		c.send(1)
		time.Sleep(time.Second)
		c.send(2)
		id := managerStatus(t, m).ID
		if err := m.Update(t.Context(), id, "disabled", false, nil); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if s := managerStatus(t, m); s.Enabled || s.Status != "storage_error" || c.active.Load() != 0 {
			t.Fatal(s)
		}
		if err := m.Clear(t.Context(), id); err != nil {
			t.Fatal(err)
		}
		dbMust[sql.Result](t)(db.db.Exec("DROP TRIGGER fail"))
		time.Sleep(time.Minute)
		synctest.Wait()
		dbCheck(t, m.db, 0, "SELECT count(*) FROM buckets")
		if s := managerStatus(t, m); s.Status != "disabled" || s.LastCommit != nil || s.LastSample != nil {
			t.Fatal(s)
		}
	})
}

func TestManagerReconnectAndReset(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c := newManagerTest(t)
		var calls atomic.Int32
		release := make(chan struct{})
		c.inspect = func(ctx context.Context, full bool) (ProxyView, RuleView, error) {
			if !full {
				t.Error("reused rules after reset or reconnect")
			}
			if calls.Add(1) == 2 {
				select {
				case <-release:
				case <-ctx.Done():
					return ProxyView{}, RuleView{}, ctx.Err()
				}
			}
			p, r, _ := runtimeFixture("a")
			return p, r, nil
		}
		stop := managerRun(t, m)
		c.send(100)
		for _, n := range []int64{105, 90, 80, 70} {
			time.Sleep(time.Second)
			c.send(n)
		}
		if calls.Load() != 2 {
			t.Fatal("urgent inspections not coalesced")
		}
		close(release)
		synctest.Wait()
		if calls.Load() != 3 {
			t.Fatal("no follow-up after a reset during the check")
		}
		c.send(-1)
		time.Sleep(2 * time.Second)
		c.send(9000)
		time.Sleep(2 * time.Second)
		c.send(9003)
		stop()
		if calls.Load() != 4 || c.streams.Load() != 2 {
			t.Fatal("did not inspect the new stream")
		}
		dbCheck(t, m.db, 8, "SELECT sum(upload) FROM buckets")
	})
}

func TestManagerDailyPurge(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db := openTestDB(t, t.TempDir())
		ctx := t.Context()
		in := dbMust[Instance](t)(db.CreateInstance(ctx, "home", "ws://test.invalid:9090", "", false))
		at := time.Now().Add(-35 * 24 * time.Hour)
		if err := db.Commit(ctx, Batch{InstanceID: in.ID, Generation: 1, Sequence: 1, Coverage: []CoverageSpan{{From: at, To: at.Add(time.Second)}}}); err != nil {
			t.Fatal(err)
		}
		managerRun(t, NewManager(db, nil))
		synctest.Wait()
		dbCheck(t, db, 1, "SELECT count(*) FROM coverage")
		time.Sleep(24 * time.Hour)
		synctest.Wait()
		dbCheck(t, db, 0, "SELECT count(*) FROM coverage")
	})
}

func TestManagerShutdownWithBlockedLookup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c := newManagerTest(t)
		var lookups atomic.Int32
		release := make(chan struct{})
		defer close(release)
		c.inspect = func(ctx context.Context, full bool) (ProxyView, RuleView, error) {
			p, r, _ := runtimeFixture("a")
			return p, r, nil
		}
		m.lookup = func(id string) (identity.Output, error) {
			lookups.Add(1)
			<-release
			return identity.Output{}, sql.ErrNoRows
		}
		stop := managerRun(t, m)
		c.send(10)
		time.Sleep(time.Second)
		c.send(15)
		time.Sleep(10 * time.Minute)
		synctest.Wait()
		if lookups.Load() != 4 {
			t.Fatalf("unbounded or blocked inspection slots: %d", lookups.Load())
		}
		dbCheck(t, m.db, 5, "SELECT sum(upload) FROM buckets")
		stop()
	})
}

func TestManagerInspectionOverlap(t *testing.T) {
	for _, tc := range []struct {
		name string
		at   time.Duration
		full bool
	}{{"short", 15 * time.Second, false}, {"full", 5 * time.Minute, true}} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m, c := newManagerTest(t)
				start := time.Now()
				m.lookup = func(id string) (identity.Output, error) { _, _, out := runtimeFixture(id); return out, nil }
				var delayed atomic.Bool
				c.inspect = func(_ context.Context, full bool) (ProxyView, RuleView, error) {
					id := "A"
					elapsed := time.Since(start)
					if elapsed > tc.at {
						id = "B"
					} else if elapsed == tc.at {
						delayed.Store(true)
						if full != tc.full {
							t.Error("unexpected inspection kind")
						}
						// The controller captured A, but B is active before delivery.
						time.Sleep(1500 * time.Millisecond)
					}
					p, r, _ := runtimeFixture(id)
					if !full {
						r = RuleView{}
					}
					return p, r, nil
				}
				stop := managerRun(t, m)
				c.send(0)
				for time.Since(start) < tc.at-time.Second {
					time.Sleep(min(2*time.Second, tc.at-time.Second-time.Since(start)))
					c.send(0)
				}
				key := ConnectionKey{ID: "new", Start: start.Add(tc.at + 400*time.Millisecond).UTC()}
				for n := int64(1); n <= 16; n++ {
					time.Sleep(2 * time.Second)
					bytes := Bytes{Upload: n}
					c.frames <- Frame{At: time.Now().UTC(), total: bytes, connections: map[ConnectionKey]connection{
						key: {bytes: bytes, labels: chainLabels([]string{"shared", "manual", "视频"})},
					}}
					synctest.Wait()
				}
				if !delayed.Load() {
					t.Fatal("did not exercise delayed inspection")
				}
				if got := managerStatus(t, m).Identity.Config; got != "B" {
					t.Fatalf("expected subsequent detection of B, got %s", got)
				}
				stop()
				dbCheck(t, m.db, 16, "SELECT sum(upload) FROM buckets")
				dbCheck(t, m.db, 0, "SELECT count(*) FROM buckets WHERE origin != ''")
				dbCheck(t, m.db, 0, "SELECT count(*) FROM labels WHERE provider != '' OR outbound != 'unknown'")
				dbCheck(t, m.db, 1, "SELECT count(*) FROM segments WHERE config = 'A'")
			})
		})
	}
}

func TestManagerResponseOvertakenByFrame(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c := newManagerTest(t)
		var calls atomic.Int32
		release := make(chan struct{})
		c.inspect = func(ctx context.Context, full bool) (ProxyView, RuleView, error) {
			id := "a"
			if calls.Add(1) > 1 {
				id = "b"
			}
			p, r, _ := runtimeFixture(id)
			return p, r, nil
		}
		m.lookup = func(id string) (identity.Output, error) {
			if id == "a" {
				<-release
			}
			_, _, out := runtimeFixture(id)
			return out, nil
		}
		managerRun(t, m)
		c.send(10)
		time.Sleep(2 * time.Second)
		c.send(12)
		close(release)
		synctest.Wait()
		if s := managerStatus(t, m); s.Identity.Config != "b" || calls.Load() != 2 {
			t.Fatalf("applied inspection older than the latest frame: %+v", s)
		}
	})
}

func TestManagerUrgentCheckExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c := newManagerTest(t)
		var fulls atomic.Int32
		c.inspect = func(_ context.Context, full bool) (ProxyView, RuleView, error) {
			p, r, _ := runtimeFixture("a")
			if full {
				fulls.Add(1)
			} else {
				r = RuleView{}
			}
			return p, r, nil
		}
		managerRun(t, m)
		c.send(10)
		time.Sleep(2 * time.Second)
		c.send(1)
		time.Sleep(5 * time.Minute)
		synctest.Wait()
		if fulls.Load() != 3 {
			t.Fatal("off-cycle rule check was not renewed within 5 minutes")
		}
	})
}

func TestManagerRestartAndIdleCoverage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c := newManagerTest(t)
		for _, n := range []int64{10, 10000} {
			stop := managerRun(t, m)
			c.send(n)
			time.Sleep(time.Second)
			c.send(n)
			stop()
			time.Sleep(time.Second)
		}
		dbCheck(t, m.db, 2, "SELECT count(*) FROM coverage")
		dbCheck(t, m.db, 0, "SELECT count(*) FROM buckets")
		dbCheck(t, m.db, 2, "SELECT sequence FROM instances")
	})
}

func TestManagerShortCheckBreaksEvidence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c := newManagerTest(t)
		a, rules, out := runtimeFixture("a")
		b, _, _ := runtimeFixture("b")
		m.lookup = lookupFixture(out)
		var fulls atomic.Int32
		c.inspect = func(_ context.Context, full bool) (ProxyView, RuleView, error) {
			if !full {
				return b, RuleView{}, nil
			}
			fulls.Add(1)
			return a, rules, nil
		}
		managerRun(t, m)
		c.send(0)
		key := ConnectionKey{ID: "new", Start: time.Now().UTC().Add(time.Second)}
		time.Sleep(2 * time.Second)
		bytes := Bytes{Upload: 7}
		c.frames <- Frame{At: time.Now().UTC(), total: bytes, connections: map[ConnectionKey]connection{
			key: {bytes: bytes, labels: chainLabels([]string{"shared", "manual", "视频"})},
		}}
		time.Sleep(18 * time.Second)
		synctest.Wait()
		if fulls.Load() != 2 || managerStatus(t, m).Identity.Config != "a" {
			t.Fatal("expected immediate full recheck returning A")
		}
		dbCheck(t, m.db, 7, "SELECT sum(upload) FROM buckets")
		dbCheck(t, m.db, 0, "SELECT count(*) FROM buckets WHERE origin != ''")
		dbCheck(t, m.db, 2, "SELECT count(*) FROM segments WHERE config = 'a'")
	})
}

func TestManagerIdentityResponseTooLarge(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c := newManagerTest(t)
		var calls atomic.Int32
		c.inspect = func(_ context.Context, full bool) (ProxyView, RuleView, error) {
			if calls.Add(1) == 1 {
				return ProxyView{}, RuleView{}, errors.Join(ErrTooLarge, errors.New("private body"))
			}
			if !full {
				t.Error("expected a full check after an oversized response")
			}
			p, r, _ := runtimeFixture("")
			return p, r, nil
		}
		check := func(wantWarning bool) {
			t.Helper()
			s := managerStatus(t, m)
			data := string(dbMust[[]byte](t)(json.Marshal(s.Identity)))
			if s.Status != "collecting" || s.Identity.State != "unknown" ||
				strings.Contains(data, "private") || strings.Contains(data, `"responseTooLarge":true`) != wantWarning {
				t.Fatalf("status=%s identity=%s, want warning=%t", s.Status, data, wantWarning)
			}
		}
		managerRun(t, m)
		c.send(10)
		time.Sleep(2 * time.Second)
		c.send(17)
		check(true)
		time.Sleep(18 * time.Second)
		synctest.Wait()
		check(false)
		dbCheck(t, m.db, 7, "SELECT sum(upload) FROM buckets")
	})
}
