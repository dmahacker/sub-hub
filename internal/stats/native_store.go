package stats

import (
	"context"
	"database/sql"
	"strconv"
	"time"
)

type nativeState struct {
	Cursor          nativeCursor
	Since           time.Time
	Gap             string
	GapAt           time.Time
	PendingBaseline bool
}

func dbResetNative(ctx context.Context, tx *sql.Tx, id string, start bool, baseline nativeCursor, pending bool) error {
	var since time.Time
	if start {
		since = time.Now()
	}
	// Preflight validates one page, but the entire advertised window predates
	// activation. Do not use that page's partial cursor or end timestamp.
	if baseline.Process != "" {
		// An empty-cursor preflight cannot detect a stale same-process response.
		var previous uint64
		err := tx.QueryRowContext(ctx, `SELECT latest_seq FROM native_state WHERE instance_id=? AND process=?`, id, baseline.Process).Scan(&previous)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		if baseline.Latest < previous {
			return ErrInvalidPage
		}
		latest := strconv.FormatUint(baseline.Latest, 10)
		_, err = tx.ExecContext(ctx, `INSERT OR REPLACE INTO native_state(instance_id,since_ns,process,after_seq,latest_seq) VALUES(?,?,?,?,?)`, id, dbNanos(since), baseline.Process, latest, latest)
		return err
	}
	// After a clock rollback, Since alone can admit old buckets. On clear or
	// reactivation, skip all known seals, including those not yet paged in.
	_, err := tx.ExecContext(ctx, `INSERT INTO native_state(instance_id,since_ns,pending_baseline) VALUES(?,?,?)
		ON CONFLICT(instance_id) DO UPDATE SET since_ns=excluded.since_ns,
		after_seq=latest_seq,to_ns=NULL,gap='',gap_at_ns=NULL,pending_baseline=excluded.pending_baseline`, id, dbNanos(since), pending)
	return err
}

// NativeState returns sql.ErrNoRows for snapshot and deleted instances.
func (db *DB) NativeState(ctx context.Context, id string) (nativeState, error) {
	var state nativeState
	var since, to, gapAt sql.NullInt64
	c := &state.Cursor
	err := db.db.QueryRowContext(ctx, `SELECT since_ns,process,after_seq,latest_seq,to_ns,gap,gap_at_ns,pending_baseline
		FROM native_state WHERE instance_id=?`, id).Scan(&since, &c.Process, &c.After, &c.Latest, &to, &state.Gap, &gapAt, &state.PendingBaseline)
	if err != nil {
		return nativeState{}, err
	}
	if since.Valid {
		state.Since = time.Unix(0, since.Int64).UTC()
	}
	if to.Valid {
		c.To = time.Unix(0, to.Int64).UTC()
	}
	if gapAt.Valid {
		state.GapAt = time.Unix(0, gapAt.Int64).UTC()
	}
	return state, nil
}

// CommitNative advances the persisted page checkpoint even for an empty batch.
// Since belongs to the activation, not the page; only settings and Clear reset it.
func (db *DB) CommitNative(ctx context.Context, b Batch, previous, next nativeState) error {
	if !next.Since.Equal(previous.Since) {
		return DBErrStaleBatch
	}
	return db.commit(ctx, b, ModeNative, func(tx *sql.Tx) error {
		// SQLite INTEGER is signed. Store both protocol uint64s as decimal text.
		old, cur := previous.Cursor, next.Cursor
		res, err := tx.ExecContext(ctx, `UPDATE native_state SET process=?,after_seq=?,latest_seq=?,to_ns=?,gap=?,gap_at_ns=?,pending_baseline=?
			WHERE instance_id=? AND since_ns IS ? AND process=? AND after_seq=? AND latest_seq=? AND to_ns IS ? AND gap=? AND gap_at_ns IS ? AND pending_baseline=?`,
			cur.Process, strconv.FormatUint(cur.After, 10), strconv.FormatUint(cur.Latest, 10), dbNanos(cur.To), next.Gap, dbNanos(next.GapAt), next.PendingBaseline,
			b.InstanceID, dbNanos(previous.Since), old.Process, strconv.FormatUint(old.After, 10), strconv.FormatUint(old.Latest, 10),
			dbNanos(old.To), previous.Gap, dbNanos(previous.GapAt), previous.PendingBaseline)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			return DBErrStaleBatch
		}
		return nil
	})
}
