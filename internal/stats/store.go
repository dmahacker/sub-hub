package stats

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// DBNotApplicable is distinct from missing (empty) and from any user label.
const DBNotApplicable = "\x00"

var DBErrStaleBatch = errors.New("stale traffic batch")

type Batch struct {
	InstanceID           string
	Generation, Sequence int64
	Segments             []Segment
	Rows                 []BucketRow
	Coverage             []CoverageSpan
}

// Segment bounds are the first and last known detection boundaries, not a
// claim about the precise instant of a switch. Metadata is historical.
type Segment struct {
	ID, State, Device, Config        string
	From, To                         time.Time
	GeneratedAt, LatestAt, CheckedAt time.Time
}

// BucketRow belongs to one observed segment. A zero Origin denotes bytes
// without a known connection origin, not the currently observed config.
type BucketRow struct {
	Minute                                                        time.Time
	Observed, Origin                                              Segment
	SourceIP, Domain, Rule, Category, Line, Provider, Node, Chain string
	Outbound, UnknownReason                                       string
	Upload, Download                                              int64
}

type CoverageSpan struct {
	From, To  time.Time
	Conflicts int64
}

type DB struct {
	db         *sql.DB
	path       string
	aiAliasKey []byte
}

const dbSchema = `
CREATE TABLE IF NOT EXISTS ai_alias_key (
	id INTEGER PRIMARY KEY CHECK(id=1), key BLOB NOT NULL CHECK(length(key)=32)
) STRICT;
CREATE TABLE IF NOT EXISTS instances (
	id TEXT PRIMARY KEY, name TEXT NOT NULL, address TEXT NOT NULL, secret TEXT NOT NULL,
	enabled INTEGER NOT NULL, generation INTEGER NOT NULL DEFAULT 1,
	sequence INTEGER NOT NULL DEFAULT 0, last_commit_ns INTEGER
) STRICT;
CREATE UNIQUE INDEX IF NOT EXISTS enabled_addresses ON instances(address) WHERE enabled=1;
CREATE TABLE IF NOT EXISTS native_state (
	instance_id TEXT PRIMARY KEY REFERENCES instances(id) ON DELETE CASCADE,
	since_ns INTEGER, process TEXT NOT NULL DEFAULT '',
	after_seq TEXT NOT NULL DEFAULT '0', latest_seq TEXT NOT NULL DEFAULT '0',
	to_ns INTEGER, gap TEXT NOT NULL DEFAULT '', gap_at_ns INTEGER
) STRICT;
CREATE TABLE IF NOT EXISTS segments (
	instance_id TEXT NOT NULL REFERENCES instances(id) ON DELETE CASCADE, id TEXT NOT NULL,
	from_ns INTEGER NOT NULL, to_ns INTEGER NOT NULL, state TEXT NOT NULL,
	device TEXT NOT NULL, config TEXT NOT NULL, generated_at_ns INTEGER, latest_at_ns INTEGER, checked_at_ns INTEGER,
	PRIMARY KEY(instance_id,id)
) STRICT;
CREATE INDEX IF NOT EXISTS segments_time ON segments(instance_id,to_ns);
CREATE TABLE IF NOT EXISTS labels (
	id INTEGER PRIMARY KEY, instance_id TEXT NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
	source_ip TEXT NOT NULL, domain TEXT NOT NULL, rule TEXT NOT NULL, category TEXT NOT NULL,
	line TEXT NOT NULL, provider TEXT NOT NULL, node TEXT NOT NULL, chain TEXT NOT NULL,
	outbound TEXT NOT NULL CHECK(outbound IN ('proxy','direct','unknown')), unknown_reason TEXT NOT NULL,
	last_minute INTEGER NOT NULL,
	UNIQUE(instance_id,source_ip,domain,rule,category,line,provider,node,chain,outbound,unknown_reason)
) STRICT;
CREATE INDEX IF NOT EXISTS labels_expiry ON labels(last_minute);
CREATE TABLE IF NOT EXISTS buckets (
	instance_id TEXT NOT NULL REFERENCES instances(id) ON DELETE CASCADE, minute INTEGER NOT NULL,
	observed TEXT NOT NULL, origin TEXT NOT NULL, label_id INTEGER NOT NULL REFERENCES labels(id),
	upload INTEGER NOT NULL CHECK(upload>=0), download INTEGER NOT NULL CHECK(download>=0),
	PRIMARY KEY(instance_id,minute,observed,origin,label_id)
) STRICT;
CREATE INDEX IF NOT EXISTS buckets_time ON buckets(minute);
CREATE INDEX IF NOT EXISTS buckets_label ON buckets(label_id);
CREATE INDEX IF NOT EXISTS buckets_observed ON buckets(instance_id,observed);
CREATE INDEX IF NOT EXISTS buckets_origin ON buckets(instance_id,origin);
CREATE TABLE IF NOT EXISTS coverage (
	instance_id TEXT NOT NULL REFERENCES instances(id) ON DELETE CASCADE, minute INTEGER NOT NULL,
	from_ns INTEGER NOT NULL, to_ns INTEGER NOT NULL, PRIMARY KEY(instance_id,minute,from_ns)
) STRICT;
CREATE INDEX IF NOT EXISTS coverage_time ON coverage(minute);
CREATE TABLE IF NOT EXISTS conflicts (
	instance_id TEXT NOT NULL REFERENCES instances(id) ON DELETE CASCADE, minute INTEGER NOT NULL,
	count INTEGER NOT NULL CHECK(count>=0), PRIMARY KEY(instance_id,minute)
) STRICT;
CREATE INDEX IF NOT EXISTS conflicts_time ON conflicts(minute);`

func Open(dir string) (*DB, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "traffic.db")
	// SQLite derives the mode of new WAL and SHM files from the database.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := errors.Join(f.Chmod(0o600), f.Close()); err != nil {
		return nil, err
	}
	dsn := (&url.URL{Scheme: "file", Path: path, RawQuery: "_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)&_pragma=secure_delete(1)"}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	traffic := &DB{db: db, path: path}
	if err := traffic.init(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return traffic, nil
}

func (db *DB) init() error {
	tx, err := db.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(dbSchema); err != nil {
		return err
	}
	// The per-database key survives restarts but stays out of config backups.
	var key [32]byte
	rand.Read(key[:])
	if _, err := tx.Exec(`INSERT INTO ai_alias_key(id,key) VALUES(1,?) ON CONFLICT(id) DO NOTHING`, key[:]); err != nil {
		return err
	}
	if err := tx.QueryRow(`SELECT key FROM ai_alias_key WHERE id=1`).Scan(&db.aiAliasKey); err != nil {
		return err
	}
	var hasMode bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info('instances') WHERE name='mode')`).Scan(&hasMode); err != nil {
		return err
	}
	if !hasMode {
		if _, err := tx.Exec(`ALTER TABLE instances ADD COLUMN mode TEXT NOT NULL DEFAULT 'snapshot' CHECK(mode IN ('snapshot','native'))`); err != nil {
			return err
		}
	}
	var hasPending bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info('native_state') WHERE name='pending_baseline')`).Scan(&hasPending); err != nil {
		return err
	}
	if !hasPending {
		// Already-active instances must resume from their saved cursor.
		if _, err := tx.Exec(`ALTER TABLE native_state ADD COLUMN pending_baseline INTEGER NOT NULL DEFAULT 0 CHECK(pending_baseline IN (0,1))`); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (db *DB) Close() error { return db.db.Close() }

func (db *DB) SizeBytes() (int64, error) {
	var size int64
	for _, suffix := range []string{"", "-wal", "-shm"} {
		info, err := os.Stat(db.path + suffix)
		if suffix != "" && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return 0, err
		}
		size += info.Size()
	}
	return size, nil
}

// Commit claims the sequence in the first write, so clear/delete either see
// the whole batch or invalidate it before it can write any history.
func (db *DB) Commit(ctx context.Context, b Batch) error {
	return db.commit(ctx, b, ModeSnapshot, nil)
}

func (db *DB) commit(ctx context.Context, b Batch, mode string, advance func(*sql.Tx) error) error {
	tx, err := db.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// A disabled snapshot collector may still be flushing a pending batch.
	res, err := tx.ExecContext(ctx, `UPDATE instances SET sequence=?,last_commit_ns=?
		WHERE id=? AND generation=? AND sequence<? AND mode=? AND (enabled=1 OR mode='snapshot')`,
		b.Sequence, time.Now().UnixNano(), b.InstanceID, b.Generation, b.Sequence, mode)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return DBErrStaleBatch
	}
	if advance != nil {
		if err := advance(tx); err != nil {
			return err
		}
	}
	for _, span := range b.Coverage {
		if err := dbCover(ctx, tx, b.InstanceID, span); err != nil {
			return err
		}
	}
	seen := make(map[Segment]bool)
	storeSegment := func(s Segment) error {
		if seen[s] {
			return nil
		}
		seen[s] = true
		if s.ID == "" || s.From.IsZero() || s.To.Before(s.From) {
			return errors.New("invalid traffic segment")
		}
		if s.State == "" {
			s.State = "unknown"
		}
		// A native epoch may first be seen through an older connection.
		// Only its first matching path promotes the observation. Unverified
		// sources have separate IDs and never receive this update.
		_, err := tx.ExecContext(ctx, `INSERT INTO segments(instance_id,id,from_ns,to_ns,state,device,config,generated_at_ns,latest_at_ns,checked_at_ns)
			VALUES(?,?,?,?,?,?,?,?,?,?) ON CONFLICT(instance_id,id) DO UPDATE SET
			from_ns=min(from_ns,excluded.from_ns), to_ns=max(to_ns,excluded.to_ns),
			state=CASE WHEN state='unknown' AND excluded.state='path' THEN excluded.state ELSE state END,
			device=CASE WHEN state='unknown' AND excluded.state='path' THEN excluded.device ELSE device END,
			config=CASE WHEN state='unknown' AND excluded.state='path' THEN excluded.config ELSE config END,
			generated_at_ns=CASE WHEN state='unknown' AND excluded.state='path' THEN excluded.generated_at_ns ELSE generated_at_ns END,
			latest_at_ns=CASE WHEN state='unknown' AND excluded.state='path' THEN excluded.latest_at_ns ELSE latest_at_ns END,
			checked_at_ns=CASE WHEN state='unknown' AND excluded.state='path' THEN excluded.checked_at_ns ELSE checked_at_ns END`,
			b.InstanceID, s.ID, s.From.UnixNano(), s.To.UnixNano(), s.State, s.Device, s.Config,
			dbNanos(s.GeneratedAt), dbNanos(s.LatestAt), dbNanos(s.CheckedAt))
		return err
	}
	for _, s := range b.Segments {
		if err := storeSegment(s); err != nil {
			return err
		}
	}
	for _, r := range b.Rows {
		if r.Upload == 0 && r.Download == 0 {
			continue
		}
		if err := storeSegment(r.Observed); err != nil {
			return err
		}
		if r.Origin.ID != "" {
			if err := storeSegment(r.Origin); err != nil {
				return err
			}
		}
		if err := dbBucket(ctx, tx, b.InstanceID, r); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func dbNanos(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UnixNano()
}

func dbBucket(ctx context.Context, tx *sql.Tx, id string, r BucketRow) error {
	if r.Minute.IsZero() {
		return errors.New("missing traffic minute")
	}
	for _, v := range []string{r.SourceIP, r.Domain, r.Rule, r.Category, r.Line, r.Provider, r.Node, r.Chain, r.UnknownReason} {
		if v != DBNotApplicable && strings.IndexByte(v, 0) >= 0 {
			return errors.New("invalid traffic label")
		}
	}
	if r.Outbound == "" {
		r.Outbound = "unknown"
	}
	minute := r.Minute.Truncate(time.Minute).Unix()
	var labelID int64
	err := tx.QueryRowContext(ctx, `INSERT INTO labels(instance_id,source_ip,domain,rule,category,line,provider,node,chain,outbound,unknown_reason,last_minute)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT DO UPDATE SET last_minute=max(last_minute,excluded.last_minute) RETURNING id`,
		id, r.SourceIP, r.Domain, r.Rule, r.Category, r.Line, r.Provider, r.Node, r.Chain, r.Outbound, r.UnknownReason, minute).Scan(&labelID)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO buckets(instance_id,minute,observed,origin,label_id,upload,download)
		VALUES(?,?,?,?,?,?,?) ON CONFLICT DO UPDATE SET upload=upload+excluded.upload, download=download+excluded.download`,
		id, minute, r.Observed.ID, r.Origin.ID, labelID, r.Upload, r.Download)
	return err
}

func dbCover(ctx context.Context, tx *sql.Tx, id string, span CoverageSpan) error {
	if span.From.IsZero() || !span.To.After(span.From) || span.Conflicts < 0 {
		return errors.New("invalid traffic coverage")
	}
	// Existing ranges are disjoint and never touch. Replacing all ranges
	// touching this one with their hull preserves that invariant.
	for start := span.From; start.Before(span.To); {
		minute := start.Truncate(time.Minute)
		end := minute.Add(time.Minute)
		if span.To.Before(end) {
			end = span.To
		}
		lo, hi := start.UnixNano(), end.UnixNano()
		rows, err := tx.QueryContext(ctx, `DELETE FROM coverage WHERE instance_id=? AND minute=? AND from_ns<=? AND to_ns>=? RETURNING from_ns,to_ns`, id, minute.Unix(), hi, lo)
		if err != nil {
			return err
		}
		for rows.Next() {
			var a, b int64
			if err := rows.Scan(&a, &b); err != nil {
				rows.Close()
				return err
			}
			lo, hi = min(lo, a), max(hi, b)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO coverage(instance_id,minute,from_ns,to_ns) VALUES(?,?,?,?)`, id, minute.Unix(), lo, hi); err != nil {
			return err
		}
		start = end
	}
	if span.Conflicts != 0 {
		_, err := tx.ExecContext(ctx, `INSERT INTO conflicts(instance_id,minute,count) VALUES(?,?,?) ON CONFLICT DO UPDATE SET count=count+excluded.count`,
			id, span.To.Truncate(time.Minute).Unix(), span.Conflicts)
		return err
	}
	return nil
}
