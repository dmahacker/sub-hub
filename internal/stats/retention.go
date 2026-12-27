package stats

import (
	"context"
	"time"
)

const DBRetentionDays = 35

// Purge retains the entire boundary minute. Each statement commits a bounded
// batch, releasing the writer between batches for active collectors.
func (db *DB) Purge(ctx context.Context, before time.Time) error {
	cut := before.Truncate(time.Minute)
	const batchSize = 1000
	for _, step := range []struct {
		table, where string
		cutoff       int64
	}{
		{"buckets", "minute<?", cut.Unix()},
		{"coverage", "minute<?", cut.Unix()},
		{"conflicts", "minute<?", cut.Unix()},
		{"labels", `last_minute<? AND NOT EXISTS (SELECT 1 FROM buckets WHERE label_id=labels.id)`, cut.Unix()},
		{"segments", `to_ns<?
			AND NOT EXISTS (SELECT 1 FROM buckets WHERE instance_id=segments.instance_id AND observed=segments.id)
			AND NOT EXISTS (SELECT 1 FROM buckets WHERE instance_id=segments.instance_id AND origin=segments.id)`, cut.UnixNano()},
	} {
		query := `DELETE FROM ` + step.table + ` WHERE rowid IN (SELECT rowid FROM ` + step.table + ` WHERE ` + step.where + ` LIMIT ?)`
		for {
			result, err := db.db.ExecContext(ctx, query, step.cutoff, batchSize)
			if err != nil {
				return err
			}
			n, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if n < batchSize {
				break
			}
		}
	}
	return nil
}
