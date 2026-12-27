package stats

import (
	"bytes"
	"errors"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"subhub/internal/store"
)

func dbMust[T any](t *testing.T) func(T, error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func openTestDB(t *testing.T, dir string) *DB {
	t.Helper()
	db := dbMust[*DB](t)(Open(dir))
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func dbCheck(t *testing.T, db *DB, want int64, query string, args ...any) {
	t.Helper()
	var got int64
	if err := db.db.QueryRow(query, args...).Scan(&got); err != nil || got != want {
		t.Fatalf("%s: got %d, want %d, err %v", query, got, want, err)
	}
}

func TestTrafficStore(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "data #1")
	db := openTestDB(t, dir)
	in := dbMust[Instance](t)(db.CreateInstance(ctx, "home", "ws://router:9090", "sample-private-key", true))
	var size int64
	for _, name := range []string{"traffic.db", "traffic.db-wal", "traffic.db-shm"} {
		info := dbMust[os.FileInfo](t)(os.Stat(filepath.Join(dir, name)))
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("%s: permissions %v", name, info.Mode())
		}
		size += info.Size()
	}
	if got := dbMust[int64](t)(db.SizeBytes()); got != size || got == 0 {
		t.Fatalf("size %d, want %d", got, size)
	}
	dbCheck(t, db, 1, `SELECT journal_mode='wal' FROM pragma_journal_mode`)
	dbCheck(t, db, 0, `SELECT count(*) FROM sqlite_schema WHERE sql LIKE '%connection%' OR sql LIKE '%frame%' OR sql LIKE '%raw%'`)
	main := dbMust[*store.Store](t)(store.Open(dir))
	defer main.Close()
	backup := filepath.Join(dir, "backup.db")
	if err := main.Backup(backup); err != nil {
		t.Fatal(err)
	}
	data := dbMust[[]byte](t)(os.ReadFile(backup))
	if bytes.Contains(data, []byte("sample-private-key")) || bytes.Contains(data, []byte("CREATE TABLE instances")) {
		t.Fatal("traffic settings leaked into subscription backup")
	}

	at := time.Date(2026, 12, 27, 8, 0, 0, 0, time.FixedZone("local", 8*3600))
	a := Segment{ID: "a", From: at, To: at.Add(time.Second), State: "latest", Device: "initial", Config: "A", GeneratedAt: at.Add(-time.Hour), CheckedAt: at, LatestAt: at}
	b := Segment{ID: "b", From: a.To, To: at.Add(2 * time.Second), State: "old", Config: "B"}
	row := BucketRow{Minute: b.To, Observed: a, Origin: a, SourceIP: "::1", Domain: "example.org", Rule: "MATCH", Category: "video", Line: "L", Provider: "P", Node: "N", Chain: `["N","L"]`, Outbound: "proxy", Upload: 5}
	long := row
	long.Observed, long.Upload, long.Download = b, 0, 7
	batch := Batch{InstanceID: in.ID, Generation: in.Generation, Sequence: 1, Rows: []BucketRow{row, long, {Domain: "zero"}}, Coverage: []CoverageSpan{
		{From: at.Add(-1500 * time.Millisecond), To: at, Conflicts: 1},
		{From: at.Add(2 * time.Second), To: at.Add(4 * time.Second)},
		{From: at.Add(8 * time.Second), To: at.Add(10 * time.Second)},
	}}
	if err := db.Commit(ctx, batch); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = openTestDB(t, dir)
	if err := db.Commit(ctx, batch); !errors.Is(err, DBErrStaleBatch) {
		t.Fatalf("replay: %v", err)
	}
	dbCheck(t, db, 1, `SELECT count(*) FROM labels`)
	dbCheck(t, db, 1, `SELECT count(*) FROM labels WHERE source_ip='::1' AND domain='example.org' AND rule='MATCH' AND category='video' AND line='L' AND provider='P' AND node='N' AND chain=? AND outbound='proxy'`, row.Chain)
	dbCheck(t, db, 1, `SELECT count(*) FROM segments WHERE id='a' AND generated_at_ns=? AND checked_at_ns=? AND latest_at_ns=?`, a.GeneratedAt.UnixNano(), at.UnixNano(), at.UnixNano())
	long.Observed.To = at.Add(10 * time.Second)
	long.Observed.State = "latest"
	batch.Sequence++
	batch.Rows = []BucketRow{long, {Minute: at, Observed: b, Outbound: "unknown", UnknownReason: "gap", Line: DBNotApplicable, Download: 3}, {Minute: at, Observed: b, Outbound: "unknown", UnknownReason: "gap", Download: 1}}
	batch.Coverage = []CoverageSpan{{From: at.Add(-time.Second), To: at.Add(3 * time.Second)}, {From: at.Add(4 * time.Second), To: at.Add(9 * time.Second), Conflicts: 2}}
	if err := db.Commit(ctx, batch); err != nil {
		t.Fatal(err)
	}
	dbCheck(t, db, 4, `SELECT count(*) FROM buckets WHERE minute=?`, at.Unix())
	dbCheck(t, db, 14, `SELECT download FROM buckets WHERE observed='b' AND origin='a'`)
	dbCheck(t, db, 3, `SELECT download FROM buckets b JOIN labels l ON l.id=b.label_id WHERE origin='' AND unknown_reason='gap' AND line=?`, DBNotApplicable)
	dbCheck(t, db, 1, `SELECT count(*) FROM segments WHERE id='b' AND state='old' AND to_ns=?`, long.Observed.To.UnixNano())
	dbCheck(t, db, 2, `SELECT count(*) FROM coverage`)
	dbCheck(t, db, int64(10*time.Second), `SELECT to_ns-from_ns FROM coverage WHERE minute=?`, at.Unix())
	dbCheck(t, db, int64(1500*time.Millisecond), `SELECT to_ns-from_ns FROM coverage WHERE minute=?`, at.Add(-time.Minute).Unix())
	dbCheck(t, db, 3, `SELECT count FROM conflicts WHERE minute=?`, at.Unix())

	// Overflow on the last row must roll back earlier writes and the sequence guard.
	batch.Sequence++
	row.Upload = math.MaxInt64
	batch.Rows = []BucketRow{{Minute: at, Observed: a, Domain: "rollback", Upload: 1}, row}
	batch.Coverage = []CoverageSpan{{From: at, To: at.Add(time.Minute), Conflicts: 1}}
	if err := db.Commit(ctx, batch); err == nil {
		t.Fatal("accepted integer overflow")
	}
	dbCheck(t, db, 3, `SELECT count(*) FROM labels`)
	dbCheck(t, db, 5, `SELECT sum(upload) FROM buckets`)
	dbCheck(t, db, 3, `SELECT sum(count) FROM conflicts`)
	dbCheck(t, db, 2, `SELECT sequence FROM instances`)
	batch.Rows = nil
	if err := db.Commit(ctx, batch); err != nil {
		t.Fatal(err)
	}
	dbCheck(t, db, 4, `SELECT sum(count) FROM conflicts`)
	dbCheck(t, db, 1, `SELECT count FROM conflicts WHERE minute=?`, at.Add(time.Minute).Unix())
}
