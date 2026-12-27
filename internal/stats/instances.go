package stats

import (
	"context"
	"crypto/rand"
	"database/sql"
	"time"
)

// Instance is safe for management responses. Only the collector reads Secret.
type Instance struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Address    string     `json:"address"`
	Enabled    bool       `json:"enabled"`
	HasSecret  bool       `json:"hasSecret"`
	Generation int64      `json:"-"`
	Sequence   int64      `json:"-"`
	LastCommit *time.Time `json:"lastCommit"`
}

const dbInstanceFields = `id,name,address,enabled,secret<>'',generation,sequence,last_commit_ns`

func dbScanInstance(row interface{ Scan(...any) error }) (Instance, error) {
	var in Instance
	var at sql.NullInt64
	err := row.Scan(&in.ID, &in.Name, &in.Address, &in.Enabled, &in.HasSecret, &in.Generation, &in.Sequence, &at)
	if at.Valid {
		t := time.Unix(0, at.Int64).UTC()
		in.LastCommit = &t
	}
	return in, err
}

// CreateInstance takes an address already normalized by the controller client.
func (db *DB) CreateInstance(ctx context.Context, name, address, secret string, enabled bool) (Instance, error) {
	return dbScanInstance(db.db.QueryRowContext(ctx, `INSERT INTO instances(id,name,address,secret,enabled)
		VALUES(?,?,?,?,?) RETURNING `+dbInstanceFields, rand.Text(), name, address, secret, enabled))
}

// UpdateInstance cannot move a credential to another address. A nil secret
// preserves the stored value; an explicit empty string clears it.
func (db *DB) UpdateInstance(ctx context.Context, id, name string, enabled bool, secret *string) (Instance, error) {
	return dbScanInstance(db.db.QueryRowContext(ctx, `UPDATE instances SET name=?,enabled=?,secret=coalesce(?,secret)
		WHERE id=? RETURNING `+dbInstanceFields, name, enabled, secret, id))
}

func (db *DB) Instances(ctx context.Context) ([]Instance, error) {
	rows, err := db.db.QueryContext(ctx, `SELECT `+dbInstanceFields+` FROM instances ORDER BY rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Instance{}
	for rows.Next() {
		in, err := dbScanInstance(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, in)
	}
	return out, rows.Err()
}

func (db *DB) Instance(ctx context.Context, id string) (Instance, error) {
	return dbScanInstance(db.db.QueryRowContext(ctx, `SELECT `+dbInstanceFields+` FROM instances WHERE id=?`, id))
}

func (db *DB) Secret(ctx context.Context, id string) (string, error) {
	var secret string
	err := db.db.QueryRowContext(ctx, `SELECT secret FROM instances WHERE id=?`, id).Scan(&secret)
	return secret, err
}

func (db *DB) DeleteInstance(ctx context.Context, id string) error {
	return db.db.QueryRowContext(ctx, `DELETE FROM instances WHERE id=? RETURNING id`, id).Scan(&id)
}

func (db *DB) Clear(ctx context.Context, id string) error {
	tx, err := db.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := tx.QueryRowContext(ctx, `UPDATE instances SET generation=generation+1,sequence=0,last_commit_ns=NULL WHERE id=? RETURNING id`, id).Scan(&id); err != nil {
		return err
	}
	for _, table := range []string{"buckets", "labels", "segments", "coverage", "conflicts"} {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE instance_id=?`, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}
