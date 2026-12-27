package stats

import (
	"context"
	"database/sql"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"subhub/internal/identity"
)

func nativeManagerTest(t *testing.T) (*Manager, *managerController, Instance) {
	t.Helper()
	db := openTestDB(t, t.TempDir())
	// Keep startup purge and writes on one connection: SQLite's busy waits
	// would otherwise introduce extra timers on synctest's virtual clock.
	db.db.SetMaxOpenConns(1)
	in := dbMust[Instance](t)(db.CreateInstanceMode(t.Context(), "home", "ws://test.invalid:9090", "key", true, ModeNative))
	m := NewManager(db, nil)
	c := &managerController{frames: make(chan Frame)}
	m.controller = func(string, string) (controller, error) { return c, nil }
	return m, c, in
}

func collectorPage(seq uint64, from time.Time) nativePage {
	to := from.Add(time.Minute)
	return nativePage{
		Process: "p", Next: nativeCursor{Process: "p", After: seq, Latest: seq, To: to},
		Minutes: []nativeMinute{{Seq: seq, From: from, To: to, CoveredMs: 60000, Upload: 7,
			Rows: []nativeRow{{Reason: "overflow", Upload: 7}}}},
	}
}

func TestNativeCollectorCatchup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		time.Sleep(30 * time.Second)
		m, c, in := nativeManagerTest(t)
		start := time.Now().UTC().Truncate(time.Minute)
		time.Sleep(10 * time.Minute)
		var requests atomic.Int32
		c.minutes = func(_ context.Context, cur nativeCursor) (nativePage, error) {
			n := uint64(requests.Add(1))
			switch n {
			case 9:
				if cur.After != 8 {
					t.Error(cur)
				}
				return nativePage{Gap: "restart", Process: "q", Next: nativeCursor{Process: "q"}}, nil
			case 10:
				if cur.Process != "q" {
					t.Error(cur)
				}
				page := collectorPage(1, start.Add(11*time.Minute))
				page.Process, page.Next.Process = "q", "q"
				return page, nil
			}
			if cur.After != n-1 {
				t.Errorf("unexpected cursor %+v on request %d", cur, n)
			}
			page := collectorPage(n, start.Add(time.Duration(n-1)*time.Minute))
			page.More = n < 8
			page.Next.Latest = 8
			if n == 3 {
				page.Gap = "expired"
			}
			return page, nil
		}
		stop := managerRun(t, m)
		synctest.Wait()
		s := managerStatus(t, m)
		if requests.Load() != 6 || s.Status != "collecting" || s.LastGap != "expired" || s.LastGapAt == nil || s.LastSealedAt == nil || !s.LastSealedAt.Equal(start.Add(6*time.Minute)) {
			t.Fatal(s)
		}
		dbCheck(t, m.db, 35, "SELECT sum(upload) FROM buckets")
		dbCheck(t, m.db, 5, "SELECT count(*) FROM coverage")
		time.Sleep(time.Minute - time.Millisecond)
		synctest.Wait()
		if requests.Load() != 6 {
			t.Fatal("polled early")
		}
		stop()
		m = NewManager(m.db, nil)
		m.controller = func(string, string) (controller, error) { return c, nil }
		stop = managerRun(t, m)
		synctest.Wait()
		if requests.Load() != 8 || c.streams.Load() != 0 || managerStatus(t, m).LastGap != "expired" {
			t.Fatal(managerStatus(t, m))
		}
		dbCheck(t, m.db, 49, "SELECT sum(upload) FROM buckets")
		time.Sleep(time.Minute)
		synctest.Wait()
		if s := managerStatus(t, m); s.LastGap != "restart" || s.LastSealedAt != nil || s.Identity.State != "unknown" {
			t.Fatal(s)
		}
		if err := m.Update(ctx, in.ID, "off", false, nil); err != nil {
			t.Fatal(err)
		}
		if s := managerStatus(t, m); s.Enabled || s.Status != "disabled" || requests.Load() != 10 {
			t.Fatal(s)
		}
		dbCheck(t, m.db, 56, "SELECT sum(upload) FROM buckets")
		stop()
	})
}

func TestNativeCollectorRetryAndClear(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c, in := nativeManagerTest(t)
		from := time.Now().UTC()
		time.Sleep(2 * time.Minute)
		var calls atomic.Int32
		c.minutes = func(_ context.Context, cur nativeCursor) (nativePage, error) {
			n := calls.Add(1)
			if n == 5 {
				if cur != (nativeCursor{Process: "p", After: 1, Latest: 1}) {
					t.Errorf("lost sequence floor on clear: %+v", cur)
				}
				// The next bucket also predates the clear. Keep the clock
				// warning and advance without restoring any history.
				page := collectorPage(2, from.Add(time.Minute))
				page.Gap, page.Minutes[0].Gap = "clock", "clock"
				return page, nil
			}
			if cur != (nativeCursor{}) {
				t.Error(cur)
			}
			switch n {
			case 1:
				return nativePage{}, ErrOffline
			case 2:
				return nativePage{}, ErrInvalidPage
			}
			return collectorPage(1, from), nil
		}
		managerRun(t, m)
		check := func(want string) {
			t.Helper()
			synctest.Wait()
			if got := managerStatus(t, m); got.Status != want {
				t.Fatalf("want %s: %+v", want, got)
			}
		}
		check("offline")
		time.Sleep(2 * time.Second)
		check("invalid_page")
		dbMust[sql.Result](t)(m.db.db.Exec(`CREATE TRIGGER fail BEFORE INSERT ON buckets BEGIN SELECT RAISE(FAIL,'storage failure'); END`))
		time.Sleep(4 * time.Second)
		check("storage_error")
		dbCheck(t, m.db, 0, "SELECT sequence FROM instances")
		dbMust[sql.Result](t)(m.db.db.Exec(`DROP TRIGGER fail`))
		time.Sleep(8 * time.Second)
		check("collecting")
		dbCheck(t, m.db, 7, "SELECT sum(upload) FROM buckets")
		if err := m.Clear(t.Context(), in.ID); err != nil {
			t.Fatal(err)
		}
		check("collecting")
		if s := managerStatus(t, m); s.LastGap != "clock" || s.LastGapAt == nil {
			t.Fatal(s)
		}
		dbCheck(t, m.db, 0, "SELECT count(*) FROM coverage")
		dbCheck(t, m.db, 0, "SELECT count(*) FROM buckets")
		if state := dbMust[nativeState](t)(m.db.NativeState(t.Context(), in.ID)); state.Cursor.After != 2 {
			t.Fatal(state)
		}
		if calls.Load() != 5 {
			t.Fatal(calls.Load())
		}
	})
}

func TestNativeCollectorReactivate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		m, c, in := nativeManagerTest(t)
		start := time.Now().UTC()
		time.Sleep(time.Minute)
		var calls atomic.Int32
		c.minutes = func(_ context.Context, cur nativeCursor) (nativePage, error) {
			switch calls.Add(1) {
			case 1:
				return collectorPage(1, start), nil
			case 2: // disabling while offline is still possible
				return nativePage{}, ErrOffline
			case 3: // preflight sees the oldest page of a new ten-minute window
				page := collectorPage(11, start.Add(10*time.Minute))
				page.Next.Latest, page.More = 20, true
				return page, nil
			case 4:
				if cur != (nativeCursor{Process: "p", After: 20, Latest: 20}) {
					t.Errorf("preflight did not skip disabled interval: %+v", cur)
				}
				return nativePage{Process: "p", Next: cur}, nil
			case 5:
				return collectorPage(21, start.Add(20*time.Minute)), nil
			default:
				t.Error("unexpected poll")
				return nativePage{}, ErrOffline
			}
		}
		managerRun(t, m)
		synctest.Wait()
		if err := m.Update(ctx, in.ID, "home", false, nil); err != nil {
			t.Fatal(err)
		}
		time.Sleep(19 * time.Minute)
		synctest.Wait()
		if s := managerStatus(t, m); s.Status != "disabled" || calls.Load() != 2 {
			t.Fatal(s)
		}
		if err := m.Update(ctx, in.ID, "home", true, nil); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		dbCheck(t, m.db, 7, "SELECT sum(upload) FROM buckets")
		if s := managerStatus(t, m); s.LastGap != "" || s.LastSealedAt != nil {
			t.Fatal(s)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		dbCheck(t, m.db, 14, "SELECT sum(upload) FROM buckets")
		dbCheck(t, m.db, 2, "SELECT count(*) FROM coverage")
	})
}

func TestNativeCollectorSwitch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		m, c := newManagerTest(t)
		id := managerStatus(t, m).ID
		managerRun(t, m)
		c.send(1)
		time.Sleep(time.Second)
		c.send(8)
		key := "key"
		var calls atomic.Int32
		c.minutes = func(ctx context.Context, cur nativeCursor) (nativePage, error) {
			switch calls.Add(1) {
			case 1, 2: // target preflights
			case 3:
				if c.active.Load() != 0 {
					t.Error("overlapping collectors")
				}
			case 4:
				if _, err := m.List(ctx); err != nil {
					t.Error(err)
				}
				<-ctx.Done()
				return nativePage{}, ErrOffline
			default:
				t.Error("unexpected poll")
			}
			return nativePage{Process: "p", Next: nativeCursor{Process: "p"}}, nil
		}
		dbMust[sql.Result](t)(m.db.db.Exec(`CREATE TRIGGER fail BEFORE INSERT ON buckets BEGIN SELECT RAISE(FAIL,'storage failure'); END`))
		if err := m.UpdateMode(ctx, id, "home", true, &key, ModeNative); err == nil || managerStatus(t, m).Mode != ModeSnapshot {
			t.Fatal("lost pending snapshot batch")
		}
		dbMust[sql.Result](t)(m.db.db.Exec(`DROP TRIGGER fail`))
		if err := m.UpdateMode(ctx, id, "home", true, &key, ModeNative); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		dbCheck(t, m.db, 7, "SELECT sum(upload) FROM buckets")
		if s := managerStatus(t, m); s.Mode != ModeNative || s.Status != "collecting" || s.Identity.State != "unknown" || calls.Load() != 3 {
			t.Fatal(s)
		}
		start := time.Now()
		if err := m.UpdateMode(ctx, id, "home", true, nil, ModeSnapshot); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if time.Since(start) != 5*time.Second || c.active.Load() != 1 || calls.Load() != 4 {
			t.Fatal("final poll was not bounded or worker not replaced")
		}
		if s := managerStatus(t, m); s.LastSample != nil || s.LastGap != "" || s.LastSealedAt != nil {
			t.Fatal(s)
		}
		if _, err := m.db.NativeState(ctx, id); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(err)
		}
	})
}

func TestNativeCollectorActivationFloor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		db := openTestDB(t, t.TempDir())
		db.db.SetMaxOpenConns(1)
		m := NewManager(db, nil)
		fast := time.Now().UTC().Add(time.Hour)
		var latest atomic.Uint64
		latest.Store(3)
		c := &managerController{frames: make(chan Frame)}
		c.minutes = func(_ context.Context, cur nativeCursor) (nativePage, error) {
			if cur.After == latest.Load() {
				return nativePage{Process: "p", Next: cur}, nil
			}
			page := collectorPage(cur.After+1, fast.Add(time.Duration(cur.After)*time.Minute))
			// The clock rolls back during snapshot collection. Re-entry must
			// skip both the future-dated seal 4 and the clock fragment 5.
			switch cur.After {
			case 4:
				page.Gap, page.Minutes[0].Gap = "clock", "clock"
			case 5:
				page = collectorPage(6, fast.Add(-time.Hour))
			}
			page.Next.Latest = latest.Load()
			page.More = page.Next.After < page.Next.Latest
			return page, nil
		}
		m.controller = func(string, string) (controller, error) { return c, nil }
		if err := m.CreateMode(ctx, "home", "ws://test.invalid:9090", "key", true, ModeNative); err != nil {
			t.Fatal(err)
		}
		id := managerStatus(t, m).ID
		check := func(after uint64) {
			t.Helper()
			if state := dbMust[nativeState](t)(db.NativeState(ctx, id)); state.Cursor != (nativeCursor{Process: "p", After: after, Latest: after}) {
				t.Errorf("wrong activation floor: %+v", state)
			}
		}
		check(3)
		latest.Store(4)
		managerRun(t, m)
		synctest.Wait()
		dbCheck(t, db, 7, "SELECT sum(upload) FROM buckets")
		if err := m.UpdateMode(ctx, id, "home", true, nil, ModeSnapshot); err != nil {
			t.Fatal(err)
		}
		latest.Store(5)
		if err := m.UpdateMode(ctx, id, "home", true, nil, ModeNative); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		check(5)
		dbCheck(t, db, 7, "SELECT sum(upload) FROM buckets")
		latest.Store(6)
		time.Sleep(time.Minute)
		synctest.Wait()
		dbCheck(t, db, 14, "SELECT sum(upload) FROM buckets")
		dbCheck(t, db, 7, "SELECT sum(upload) FROM buckets WHERE minute=?", fast.Add(-time.Hour).Unix())
	})
}

func TestNativeCollectorOfflineClear(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		m, c, in := nativeManagerTest(t)
		fast := time.Now().UTC().Add(time.Hour)
		var calls atomic.Int32
		c.minutes = func(_ context.Context, cur nativeCursor) (nativePage, error) {
			switch calls.Add(1) {
			case 1:
				return collectorPage(1, fast), nil
			case 2:
				return nativePage{}, ErrOffline
			case 3:
				if cur.Process != "p" || cur.After != 1 {
					t.Error(cur)
				}
				page := collectorPage(2, fast.Add(time.Minute))
				page.Next.Latest, page.More = 7, true
				return page, nil
			default:
				if cur != (nativeCursor{Process: "p", After: 7, Latest: 7}) {
					t.Error(cur)
				}
				return collectorPage(8, fast.Add(7*time.Minute)), nil
			}
		}
		stop := managerRun(t, m)
		synctest.Wait()
		if err := m.Clear(ctx, in.ID); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		stop()
		if s := managerStatus(t, m); s.Status != "offline" || s.LastGap != "boundary" || s.LastGapAt == nil {
			t.Errorf("missing clear gap: %+v", s)
		}
		m = NewManager(m.db, nil)
		m.controller = func(string, string) (controller, error) { return c, nil }
		managerRun(t, m)
		synctest.Wait()
		if s := managerStatus(t, m); s.LastSealedAt != nil || s.LastGap != "boundary" || calls.Load() != 3 {
			t.Errorf("replayed clear boundary: %+v", s)
		}
		dbCheck(t, m.db, 0, "SELECT count(*) FROM buckets")
		dbCheck(t, m.db, 0, "SELECT count(*) FROM coverage")
		time.Sleep(time.Minute)
		synctest.Wait()
		dbCheck(t, m.db, 7, "SELECT sum(upload) FROM buckets")
	})
}

func TestNativeCollectorSaturatedLookups(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		m, c, _ := nativeManagerTest(t)
		start := time.Now().UTC()
		release := make(chan struct{})
		defer close(release)
		var lookups atomic.Int32
		m.lookup = func(marker string) (identity.Output, error) {
			lookups.Add(1)
			<-release
			return identity.Output{ID: marker}, nil
		}
		c.minutes = func(_ context.Context, cur nativeCursor) (nativePage, error) {
			page := collectorPage(cur.After+1, start.Add(time.Duration(cur.After)*time.Minute))
			page.Minutes[0].Rows = []nativeRow{{Observed: 1, Upload: 7, Labels: nativeLabels{Origin: 1, Marker: "marker", Chain: []string{"DIRECT"}, TerminalType: "Direct"}}}
			return page, nil
		}
		other := &managerController{minutes: func(_ context.Context, cur nativeCursor) (nativePage, error) {
			if cur.Process == "" {
				return nativePage{Process: "q", Next: nativeCursor{Process: "q"}}, nil
			}
			page := collectorPage(cur.After+1, start.Add(time.Duration(4+cur.After)*time.Minute))
			page.Process, page.Next.Process = "q", "q"
			if cur.After == 0 {
				page.Minutes[0].Rows = nil
				page.Minutes[0].Upload = 0
				page.More = true
				page.Next.Latest = 2
			}
			return page, nil
		}}
		m.controller = func(address, _ string) (controller, error) {
			if address == "ws://other.invalid:9090" {
				return other, nil
			}
			return c, nil
		}
		managerRun(t, m)
		time.Sleep(3*time.Minute + 15*time.Second)
		synctest.Wait()
		if lookups.Load() != 4 {
			t.Fatalf("want four blocked lookups, got %d", lookups.Load())
		}
		dbCheck(t, m.db, 28, "SELECT sum(upload) FROM buckets")
		if err := m.CreateMode(ctx, "other", "ws://other.invalid:9090", "key", true, ModeNative); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		dbCheck(t, m.db, 2, `SELECT count(*) FROM coverage JOIN instances ON id=instance_id WHERE name='other'`)
		dbCheck(t, m.db, 2, `SELECT after_seq FROM native_state JOIN instances ON id=instance_id WHERE name='other'`)
		dbCheck(t, m.db, 35, "SELECT sum(upload) FROM buckets")
		for range 4 {
			release <- struct{}{}
		}
		synctest.Wait()
		dbCheck(t, m.db, 0, `SELECT count(*) FROM segments WHERE state='path'`)
		dbCheck(t, m.db, 35, "SELECT sum(upload) FROM buckets")
	})
}
