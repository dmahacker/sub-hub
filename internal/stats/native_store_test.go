package stats

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"path/filepath"
	"testing"
	"time"
)

func TestNativeStoreUpgrade(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	old := dbMust[*sql.DB](t)(sql.Open("sqlite", filepath.Join(dir, "traffic.db")))
	_, err := old.Exec(`CREATE TABLE instances (
		id TEXT PRIMARY KEY, name TEXT NOT NULL, address TEXT NOT NULL, secret TEXT NOT NULL,
		enabled INTEGER NOT NULL, generation INTEGER NOT NULL DEFAULT 1,
		sequence INTEGER NOT NULL DEFAULT 0, last_commit_ns INTEGER
	) STRICT;
	INSERT INTO instances VALUES('old','home','ws://home:1','test',1,3,8,123);
	CREATE TABLE coverage (
		instance_id TEXT NOT NULL REFERENCES instances(id) ON DELETE CASCADE, minute INTEGER NOT NULL,
		from_ns INTEGER NOT NULL, to_ns INTEGER NOT NULL, PRIMARY KEY(instance_id,minute,from_ns)
	) STRICT;
	INSERT INTO coverage VALUES('old',0,10,30);`)
	if err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	db := openTestDB(t, dir)
	in := dbMust[[]Instance](t)(db.Instances(ctx))[0]
	if in.Mode != "snapshot" || !in.Enabled || !in.HasSecret || in.Generation != 3 || in.Sequence != 8 || in.LastCommit == nil || in.LastCommit.UnixNano() != 123 {
		t.Fatalf("migrated instance: %+v", in)
	}
	dbCheck(t, db, 20, `SELECT to_ns-from_ns FROM coverage WHERE instance_id='old'`)
	if err := db.Commit(ctx, Batch{InstanceID: in.ID, Generation: 3, Sequence: 9}); err != nil {
		t.Fatal(err)
	}
	created := dbMust[Instance](t)(db.CreateInstance(ctx, "other", "ws://other:1", "", false))
	if created.Mode != ModeSnapshot {
		t.Fatalf("legacy create: %+v", created)
	}
	if _, err := db.CreateInstanceMode(ctx, "bad", "ws://bad:1", "", true, "auto"); !errors.Is(err, ErrInvalidInstance) {
		t.Fatalf("invalid mode: %v", err)
	}
}

func TestNativeStoreAtomicPage(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db := openTestDB(t, dir)
	start := time.Now()
	in := dbMust[Instance](t)(db.CreateInstanceMode(ctx, "home", "ws://home:1", "key", true, ModeNative))
	var fields map[string]any
	if err := json.Unmarshal(dbMust[[]byte](t)(json.Marshal(in)), &fields); err != nil || fields["mode"] != "native" {
		t.Fatalf("mode in management response: %v, %v", fields["mode"], err)
	}
	prev := dbMust[nativeState](t)(db.NativeState(ctx, in.ID))
	if prev.Since.Before(start) || prev.Since.After(time.Now()) || prev != (nativeState{Since: prev.Since}) {
		t.Fatalf("initial state: %+v", prev)
	}
	from := prev.Since.Truncate(time.Minute).Add(time.Minute)
	to := from.Add(time.Minute)
	next := nativeState{Since: prev.Since, Gap: "window", GapAt: from,
		Cursor: nativeCursor{Process: "p", After: math.MaxUint64 - 1, Latest: math.MaxUint64, To: to}}
	seg := Segment{ID: "s", From: from, To: to}
	b := Batch{InstanceID: in.ID, Generation: in.Generation, Sequence: 1,
		Coverage: []CoverageSpan{{From: from, To: to}},
		Rows:     []BucketRow{{Minute: from, Observed: seg, Upload: 7}, {Minute: from, Observed: seg, Upload: -1}}}
	if err := db.CommitNative(ctx, b, prev, next); err == nil || errors.Is(err, DBErrStaleBatch) {
		t.Fatalf("expected late row failure: %v", err)
	}
	for _, table := range []string{"segments", "labels", "buckets", "coverage"} {
		dbCheck(t, db, 0, `SELECT count(*) FROM `+table)
	}
	if got := dbMust[nativeState](t)(db.NativeState(ctx, in.ID)); got != prev {
		t.Fatalf("failed page moved checkpoint: %+v", got)
	}
	dbCheck(t, db, 1, `SELECT sequence=0 AND last_commit_ns IS NULL FROM instances`)
	b.Rows = b.Rows[:1]
	if err := db.Commit(ctx, b); !errors.Is(err, DBErrStaleBatch) {
		t.Fatalf("snapshot write to native: %v", err)
	}
	if err := db.CommitNative(ctx, b, prev, next); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = openTestDB(t, dir)
	if got := dbMust[nativeState](t)(db.NativeState(ctx, in.ID)); got != next {
		t.Fatalf("restart: %+v", got)
	}
	b.Sequence++ // A new local sequence must not make an old page fresh.
	stale := next
	stale.Cursor.Latest--
	for _, state := range []nativeState{prev, stale} {
		if err := db.CommitNative(ctx, b, state, next); !errors.Is(err, DBErrStaleBatch) {
			t.Fatalf("replay: %v", err)
		}
	}
	dbCheck(t, db, 7, `SELECT sum(upload) FROM buckets`)
	dbCheck(t, db, int64(time.Minute), `SELECT sum(to_ns-from_ns) FROM coverage`)
	current := dbMust[Instance](t)(db.Instance(ctx, in.ID))
	if current.Sequence != 1 || current.LastCommit == nil || current.Mode != ModeNative {
		t.Fatalf("replay changed instance: %+v", current)
	}
	// An empty restart page may change process without any coverage or bytes.
	restart := next
	restart.Cursor = nativeCursor{Process: "q"}
	restart.Gap, restart.GapAt = "restart", to
	b.Rows, b.Coverage = nil, nil
	if err := db.CommitNative(ctx, b, next, restart); err != nil {
		t.Fatal(err)
	}
	if got := dbMust[nativeState](t)(db.NativeState(ctx, in.ID)); got != restart {
		t.Fatalf("empty page: %+v", got)
	}
	dbCheck(t, db, 2, `SELECT sequence FROM instances`)
}

func TestNativeStoreActivation(t *testing.T) {
	ctx := t.Context()
	db := openTestDB(t, t.TempDir())
	in := dbMust[Instance](t)(db.CreateInstanceMode(ctx, "home", "ws://home:1", "key", false, ModeNative))
	state := func() nativeState { return dbMust[nativeState](t)(db.NativeState(ctx, in.ID)) }
	if got := state(); got != (nativeState{}) {
		t.Fatalf("activated while disabled: %+v", got)
	}
	start := time.Now()
	active := dbMust[Instance](t)(db.UpdateInstance(ctx, in.ID, "home", true, nil))
	prev := state()
	if prev.Since.Before(start) || prev != (nativeState{Since: prev.Since}) || active.Generation <= in.Generation {
		t.Fatalf("activation: %+v, %+v", prev, active)
	}
	b := Batch{InstanceID: in.ID, Generation: active.Generation, Sequence: 1}
	next := prev
	next.Cursor = nativeCursor{Process: "p", After: 1, Latest: 2, To: start.Add(time.Minute).UTC()}
	next.Gap, next.GapAt = "clock", next.Cursor.To
	if err := db.CommitNative(ctx, b, prev, next); err != nil {
		t.Fatal(err)
	}
	key := "new"
	renamed := dbMust[Instance](t)(db.UpdateInstance(ctx, in.ID, "renamed", true, nil))
	updated := dbMust[Instance](t)(db.UpdateInstanceMode(ctx, in.ID, "renamed", true, &key, ModeNative))
	if renamed.Mode != ModeNative || updated.Generation != active.Generation || state() != next || dbMust[string](t)(db.Secret(ctx, in.ID)) != key {
		t.Fatal("rename or key rotation reset native state")
	}
	disabled := dbMust[Instance](t)(db.UpdateInstance(ctx, in.ID, "renamed", false, nil))
	if disabled.Generation <= active.Generation || disabled.Sequence != 1 || disabled.LastCommit == nil || state() != next {
		t.Fatalf("disable discarded last checkpoint: %+v", disabled)
	}
	b.Sequence++
	b.Generation = disabled.Generation
	if err := db.CommitNative(ctx, b, next, next); !errors.Is(err, DBErrStaleBatch) {
		t.Fatalf("disabled native write: %v", err)
	}
	start = time.Now()
	restarted := dbMust[Instance](t)(db.UpdateInstance(ctx, in.ID, "renamed", true, nil))
	want := nativeCursor{Process: "p", After: 2, Latest: 2}
	if got := state(); got.Since.Before(start) || got.Since.After(time.Now()) || got != (nativeState{Since: got.Since, Cursor: want}) || restarted.Generation <= disabled.Generation {
		t.Fatalf("reactivation: %+v, %+v", got, restarted)
	}
}

func TestNativeStoreSwitch(t *testing.T) {
	ctx := t.Context()
	db := openTestDB(t, t.TempDir())
	in := dbMust[Instance](t)(db.CreateInstanceMode(ctx, "home", "ws://home:1", "key", true, ModeNative))
	prev := dbMust[nativeState](t)(db.NativeState(ctx, in.ID))
	next := prev
	next.Cursor.Process = "p"
	b := Batch{InstanceID: in.ID, Generation: in.Generation, Sequence: 1}
	if err := db.CommitNative(ctx, b, prev, next); err != nil {
		t.Fatal(err)
	}
	if _, err := db.UpdateInstanceMode(ctx, in.ID, "bad", false, nil, "bad"); !errors.Is(err, ErrInvalidInstance) {
		t.Fatalf("invalid update: %v", err)
	}
	// A failure after updating settings must roll back the key and mode too.
	dbMust[sql.Result](t)(db.db.Exec(`CREATE TRIGGER fail BEFORE DELETE ON native_state BEGIN SELECT RAISE(FAIL,'storage failure'); END`))
	key := "new"
	if _, err := db.UpdateInstanceMode(ctx, in.ID, "bad", true, &key, ModeSnapshot); err == nil {
		t.Fatal("expected failure removing checkpoint")
	}
	dbMust[sql.Result](t)(db.db.Exec(`DROP TRIGGER fail`))
	got := dbMust[Instance](t)(db.Instance(ctx, in.ID))
	if got.Mode != ModeNative || got.Generation != in.Generation || got.Name != in.Name || dbMust[string](t)(db.Secret(ctx, in.ID)) != "key" || dbMust[nativeState](t)(db.NativeState(ctx, in.ID)) != next {
		t.Fatal("failed switch changed settings or checkpoint")
	}
	snapshot := dbMust[Instance](t)(db.UpdateInstanceMode(ctx, in.ID, "home", true, nil, ModeSnapshot))
	if snapshot.Generation <= in.Generation || snapshot.Sequence != 1 || snapshot.LastCommit == nil || snapshot.Mode != ModeSnapshot {
		t.Fatalf("snapshot: %+v", snapshot)
	}
	if _, err := db.NativeState(ctx, in.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("snapshot has checkpoint: %v", err)
	}
	b.Generation, b.Sequence = snapshot.Generation, 2
	if err := db.Commit(ctx, b); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	active := dbMust[Instance](t)(db.UpdateInstanceMode(ctx, in.ID, "home", true, nil, ModeNative))
	s := dbMust[nativeState](t)(db.NativeState(ctx, in.ID))
	if s.Since.Before(start) || s != (nativeState{Since: s.Since}) || active.Generation <= snapshot.Generation || active.Sequence != 2 {
		t.Fatalf("switched back to native: %+v, %+v", s, active)
	}
}

func TestNativeStoreClearDelete(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db := openTestDB(t, dir)
	in := dbMust[Instance](t)(db.CreateInstanceMode(ctx, "home", "ws://home:1", "key", true, ModeNative))
	prev := dbMust[nativeState](t)(db.NativeState(ctx, in.ID))
	next := prev
	// After a controller clock rollback, even an already stored minute can
	// start after the local clear time. The page also advertised a later seal.
	from := prev.Since.Truncate(time.Minute).Add(time.Hour)
	to := from.Add(time.Minute)
	next.Cursor = nativeCursor{Process: "p", After: 1, Latest: 2, To: to}
	next.Gap, next.GapAt = "clock", from
	b := Batch{InstanceID: in.ID, Generation: in.Generation, Sequence: 1,
		Coverage: []CoverageSpan{{From: from, To: to}},
		Rows:     []BucketRow{{Minute: from, Observed: Segment{ID: "s", From: from, To: to}, Upload: 7}}}
	if err := db.CommitNative(ctx, b, prev, next); err != nil {
		t.Fatal(err)
	}
	dbMust[sql.Result](t)(db.db.Exec(`CREATE TRIGGER fail BEFORE DELETE ON coverage BEGIN SELECT RAISE(FAIL,'storage failure'); END`))
	if err := db.Clear(ctx, in.ID); err == nil {
		t.Fatal("expected failure clearing coverage")
	}
	dbMust[sql.Result](t)(db.db.Exec(`DROP TRIGGER fail`))
	if got := dbMust[nativeState](t)(db.NativeState(ctx, in.ID)); got != next {
		t.Fatalf("failed clear changed checkpoint: %+v", got)
	}
	dbCheck(t, db, 7, `SELECT sum(upload) FROM buckets`)
	start := time.Now()
	if err := db.Clear(ctx, in.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = openTestDB(t, dir)
	cleared := dbMust[nativeState](t)(db.NativeState(ctx, in.ID))
	want := nativeCursor{Process: "p", After: 2, Latest: 2}
	if cleared.Since.Before(start) || cleared.Since.After(time.Now()) || cleared != (nativeState{Since: cleared.Since, Cursor: want, PendingBaseline: true}) {
		t.Fatalf("clear did not persist: %+v", cleared)
	}
	if err := db.CommitNative(ctx, b, cleared, cleared); !errors.Is(err, DBErrStaleBatch) {
		t.Fatalf("old generation: %v", err)
	}
	b.Generation++
	stale := cleared
	stale.PendingBaseline = false
	if err := db.CommitNative(ctx, b, stale, stale); !errors.Is(err, DBErrStaleBatch) {
		t.Fatalf("missing pending flag in CAS: %v", err)
	}
	if err := db.CommitNative(ctx, b, prev, next); !errors.Is(err, DBErrStaleBatch) {
		t.Fatalf("old activation: %v", err)
	}
	dbCheck(t, db, 0, `SELECT count(*) FROM coverage`)
	dbCheck(t, db, 0, `SELECT count(*) FROM buckets`)
	dbCheck(t, db, 1, `SELECT sequence=0 AND last_commit_ns IS NULL FROM instances`)
	if err := db.DeleteInstance(ctx, in.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.NativeState(ctx, in.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("deleted state: %v", err)
	}
	if err := db.CommitNative(ctx, b, cleared, cleared); !errors.Is(err, DBErrStaleBatch) {
		t.Fatalf("deleted write: %v", err)
	}
}

func TestManagerClearRollsBackUnreadableInstance(t *testing.T) {
	ctx := t.Context()
	db := openTestDB(t, t.TempDir())
	in := dbMust[Instance](t)(db.CreateInstance(ctx, "home", "ws://home:1", "", true))
	if err := db.Commit(ctx, Batch{InstanceID: in.ID, Generation: in.Generation, Sequence: 1}); err != nil {
		t.Fatal(err)
	}
	// A malformed boolean makes scanning the replacement worker fail. The
	// generation and the old worker's checkpoint must still agree afterwards.
	dbMust[sql.Result](t)(db.db.Exec(`UPDATE instances SET enabled=2`))
	if err := NewManager(db, nil).Clear(ctx, in.ID); err == nil {
		t.Fatal("unreadable instance accepted")
	}
	dbCheck(t, db, in.Generation, "SELECT generation FROM instances")
	dbCheck(t, db, 1, "SELECT sequence FROM instances")
}

func TestNativeStoreMigrateActiveCursor(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db := openTestDB(t, dir)
	in := dbMust[Instance](t)(db.CreateInstanceMode(ctx, "home", "ws://home:1", "key", true, ModeNative))
	dbMust[sql.Result](t)(db.db.Exec(`UPDATE native_state SET process='p',after_seq='4',latest_seq='6'`))
	want := dbMust[nativeState](t)(db.NativeState(ctx, in.ID))
	dbMust[sql.Result](t)(db.db.Exec(`ALTER TABLE native_state DROP COLUMN pending_baseline`))
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = openTestDB(t, dir)
	if got := dbMust[nativeState](t)(db.NativeState(ctx, in.ID)); got != want || got.PendingBaseline {
		t.Fatalf("migration lost restart checkpoint: %+v", got)
	}
}

func TestNativeStoreActivationRollback(t *testing.T) {
	ctx := t.Context()
	m, c, in := nativeManagerTest(t)
	c.minutes = func(context.Context, nativeCursor) (nativePage, error) {
		return collectorPage(4, time.Now().UTC()), nil
	}
	disabled := dbMust[Instance](t)(m.db.UpdateInstance(ctx, in.ID, "home", false, nil))
	before := dbMust[nativeState](t)(m.db.NativeState(ctx, in.ID))
	dbMust[sql.Result](t)(m.db.db.Exec(`CREATE TRIGGER fail BEFORE INSERT ON native_state BEGIN SELECT RAISE(FAIL,'storage failure'); END`))
	if err := m.Update(ctx, in.ID, "new", true, nil); err == nil {
		t.Fatal("expected failed baseline write")
	}
	if got := dbMust[Instance](t)(m.db.Instance(ctx, in.ID)); got != disabled {
		t.Fatal(got)
	}
	if got := dbMust[nativeState](t)(m.db.NativeState(ctx, in.ID)); got != before {
		t.Fatal(got)
	}
}

func TestNativeStoreReactivateRejectsRegressedLatest(t *testing.T) {
	ctx := t.Context()
	for _, after := range []uint64{20, 17} {
		m, c, in := nativeManagerTest(t)
		dbMust[sql.Result](t)(m.db.db.Exec(`UPDATE native_state SET process='p',after_seq=?,latest_seq='20' WHERE instance_id=?`, after, in.ID))
		disabled := dbMust[Instance](t)(m.db.UpdateInstance(ctx, in.ID, "home", false, nil))
		before := dbMust[nativeState](t)(m.db.NativeState(ctx, in.ID))
		page := collectorPage(18, time.Now().UTC())
		c.minutes = func(context.Context, nativeCursor) (nativePage, error) { return page, nil }
		key := "new-key"
		if err := m.Update(ctx, in.ID, "new", true, &key); !errors.Is(err, ErrInvalidPage) {
			t.Fatalf("after=%d: expected invalid page, got %v", after, err)
		}
		if got := dbMust[Instance](t)(m.db.Instance(ctx, in.ID)); got != disabled || dbMust[string](t)(m.db.Secret(ctx, in.ID)) != "key" {
			t.Fatalf("settings changed: %+v", got)
		}
		if got := dbMust[nativeState](t)(m.db.NativeState(ctx, in.ID)); got != before {
			t.Fatalf("checkpoint changed: %+v", got)
		}
		page.Process, page.Next.Process = "q", "q"
		if err := m.Update(ctx, in.ID, "new", true, nil); err != nil {
			t.Fatal(err)
		}
		if got := dbMust[nativeState](t)(m.db.NativeState(ctx, in.ID)); got.Cursor != (nativeCursor{Process: "q", After: 18, Latest: 18}) {
			t.Fatalf("wrong new-process baseline: %+v", got)
		}
	}
}
