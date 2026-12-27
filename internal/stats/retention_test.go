package stats

import (
	"database/sql"
	"errors"
	"testing"
	"time"
)

func TestRetention(t *testing.T) {
	ctx := t.Context()
	db := openTestDB(t, t.TempDir())
	in := dbMust[Instance](t)(db.CreateInstance(ctx, "one", "ws://one:1", "secret", true))
	other := dbMust[Instance](t)(db.CreateInstance(ctx, "two", "ws://two:2", "", true))
	now := time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)
	cut := now.Add(-35 * 24 * time.Hour)
	old := Segment{ID: "old", Config: "A", From: cut.Add(-time.Hour), To: cut.Add(-time.Minute)}
	cur := Segment{ID: "cur", Config: "B", From: cut, To: now}
	batch := Batch{InstanceID: in.ID, Generation: in.Generation, Sequence: 1,
		Segments: []Segment{{ID: "obsolete", From: old.From, To: old.To}},
		Rows: []BucketRow{
			{Minute: old.To, Observed: old, Domain: "expired", Upload: 1},
			{Minute: cut, Observed: cur, Origin: old, Domain: "kept", Download: 7},
		},
		Coverage: []CoverageSpan{{From: old.To, To: old.To.Add(time.Second), Conflicts: 1}, {From: cut.Add(-time.Second), To: cut.Add(time.Second), Conflicts: 2}},
	}
	if err := db.Commit(ctx, batch); err != nil {
		t.Fatal(err)
	}
	if err := db.Purge(ctx, now.Add(-DBRetentionDays*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	dbCheck(t, db, 7, `SELECT download FROM buckets WHERE origin='old' AND minute=?`, cut.Unix())
	dbCheck(t, db, 1, `SELECT count(*) FROM labels`)
	dbCheck(t, db, 1, `SELECT count(*) FROM segments WHERE id='old' AND config='A'`)
	dbCheck(t, db, 2, `SELECT count(*) FROM segments`)
	dbCheck(t, db, 1, `SELECT count(*) FROM buckets`)
	dbCheck(t, db, 2, `SELECT sum(count) FROM conflicts`)
	dbCheck(t, db, int64(time.Second), `SELECT sum(to_ns-from_ns) FROM coverage`)

	batch.InstanceID = other.ID
	if err := db.Commit(ctx, batch); err != nil {
		t.Fatal(err)
	}
	if err := db.Clear(ctx, in.ID); err != nil {
		t.Fatal(err)
	}
	after := dbMust[Instance](t)(db.Instance(ctx, in.ID))
	if !after.Enabled || !after.HasSecret || after.Generation != in.Generation+1 || after.Sequence != 0 || after.LastCommit != nil {
		t.Fatalf("after clear: %+v", after)
	}
	batch.InstanceID, batch.Sequence = in.ID, 2
	if err := db.Commit(ctx, batch); !errors.Is(err, DBErrStaleBatch) {
		t.Fatalf("stale commit: %v", err)
	}
	for _, table := range []string{"buckets", "labels", "segments", "coverage", "conflicts"} {
		dbCheck(t, db, 0, `SELECT count(*) FROM `+table+` WHERE instance_id=?`, in.ID)
		dbCheck(t, db, 1, `SELECT EXISTS(SELECT 1 FROM `+table+` WHERE instance_id=?)`, other.ID)
	}
	batch.Generation, batch.Sequence = after.Generation, 1
	if err := db.Commit(ctx, batch); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteInstance(ctx, in.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Secret(ctx, in.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("deleted secret: %v", err)
	}
	batch.Sequence++
	if err := db.Commit(ctx, batch); !errors.Is(err, DBErrStaleBatch) {
		t.Fatalf("deleted instance: %v", err)
	}
	dbCheck(t, db, 0, `SELECT count(*) FROM labels WHERE instance_id=?`, in.ID)
	if err := db.Purge(ctx, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	dbCheck(t, db, 0, `SELECT count(*) FROM segments`)
}

func TestRetentionConcurrentClear(t *testing.T) {
	ctx := t.Context()
	db := openTestDB(t, t.TempDir())
	in := dbMust[Instance](t)(db.CreateInstance(ctx, "home", "ws://router:9090", "", true))
	at := time.Now().UTC()
	batch := Batch{InstanceID: in.ID, Generation: in.Generation, Sequence: 1,
		Coverage: []CoverageSpan{{From: at, To: at.Add(time.Second), Conflicts: 1}},
		Rows:     []BucketRow{{Minute: at, Observed: Segment{ID: "a", From: at, To: at.Add(time.Second)}, Upload: 1}},
	}
	start := make(chan struct{})
	done := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			done <- db.Commit(ctx, batch)
		}()
	}
	close(start)
	if err := db.Clear(ctx, in.ID); err != nil {
		t.Fatal(err)
	}
	success := 0
	for range 2 {
		if err := <-done; err == nil {
			success++
		} else if !errors.Is(err, DBErrStaleBatch) {
			t.Fatal(err)
		}
	}
	if success > 1 {
		t.Fatal("duplicate batch accepted")
	}
	dbCheck(t, db, 0, `SELECT count(*) FROM coverage`)
	dbCheck(t, db, 0, `SELECT count(*) FROM conflicts`)
	dbCheck(t, db, 0, `SELECT count(*) FROM buckets`)
}

func TestRetentionMultipleBatches(t *testing.T) {
	ctx := t.Context()
	db := openTestDB(t, t.TempDir())
	in := dbMust[Instance](t)(db.CreateInstance(ctx, "home", "ws://router:9090", "", true))
	at := time.Now().UTC().Truncate(time.Minute)
	span := CoverageSpan{From: at.Add(-1001 * time.Minute), To: at.Add(time.Minute)}
	if err := db.Commit(ctx, Batch{InstanceID: in.ID, Generation: in.Generation, Sequence: 1, Coverage: []CoverageSpan{span}}); err != nil {
		t.Fatal(err)
	}
	dbCheck(t, db, 1002, `SELECT count(*) FROM coverage`)
	dbCheck(t, db, 0, `SELECT count(*) FROM labels`)
	if err := db.Purge(ctx, at.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	dbCheck(t, db, 1, `SELECT count(*) FROM coverage`)
	dbCheck(t, db, at.Unix(), `SELECT minute FROM coverage`)
}
