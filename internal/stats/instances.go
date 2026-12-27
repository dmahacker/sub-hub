package stats

import (
	"context"
	"crypto/rand"
	"database/sql"
	"time"
)

const (
	ModeNative   = "native"
	ModeSnapshot = "snapshot"
)

// Instance is safe for management responses. Only the collector reads Secret.
type Instance struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Address    string     `json:"address"`
	Mode       string     `json:"mode"`
	Enabled    bool       `json:"enabled"`
	HasSecret  bool       `json:"hasSecret"`
	Generation int64      `json:"-"`
	Sequence   int64      `json:"-"`
	LastCommit *time.Time `json:"lastCommit"`
}

const dbInstanceFields = `id,name,address,mode,enabled,secret<>'',generation,sequence,last_commit_ns`

func dbScanInstance(row interface{ Scan(...any) error }) (Instance, error) {
	var in Instance
	var at sql.NullInt64
	err := row.Scan(&in.ID, &in.Name, &in.Address, &in.Mode, &in.Enabled, &in.HasSecret, &in.Generation, &in.Sequence, &at)
	if at.Valid {
		t := time.Unix(0, at.Int64).UTC()
		in.LastCommit = &t
	}
	return in, err
}

// CreateInstance takes an address already normalized by the controller client.
func (db *DB) CreateInstance(ctx context.Context, name, address, secret string, enabled bool) (Instance, error) {
	return db.CreateInstanceMode(ctx, name, address, secret, enabled, ModeSnapshot)
}

func (db *DB) CreateInstanceMode(ctx context.Context, name, address, secret string, enabled bool, mode string) (Instance, error) {
	return db.createInstanceMode(ctx, name, address, secret, enabled, mode, nativeCursor{})
}

func (db *DB) createInstanceMode(ctx context.Context, name, address, secret string, enabled bool, mode string, baseline nativeCursor) (Instance, error) {
	if mode == "" {
		mode = ModeSnapshot
	}
	if mode != ModeSnapshot && mode != ModeNative {
		return Instance{}, ErrInvalidInstance
	}
	tx, err := db.db.BeginTx(ctx, nil)
	if err != nil {
		return Instance{}, err
	}
	defer tx.Rollback()
	in, err := dbScanInstance(tx.QueryRowContext(ctx, `INSERT INTO instances(id,name,address,secret,enabled,mode)
		VALUES(?,?,?,?,?,?) RETURNING `+dbInstanceFields, rand.Text(), name, address, secret, enabled, mode))
	if err != nil {
		return Instance{}, err
	}
	if mode == ModeNative {
		if err := dbResetNative(ctx, tx, in.ID, enabled, baseline, false); err != nil {
			return Instance{}, err
		}
	}
	return in, tx.Commit()
}

// UpdateInstance cannot move a credential to another address. A nil secret
// preserves the stored value; an explicit empty string clears it.
func (db *DB) UpdateInstance(ctx context.Context, id, name string, enabled bool, secret *string) (Instance, error) {
	return db.UpdateInstanceMode(ctx, id, name, enabled, secret, "")
}

// UpdateInstanceMode preserves the stored mode when omitted. Only a mode
// change or native activation transition invalidates the old worker generation.
func (db *DB) UpdateInstanceMode(ctx context.Context, id, name string, enabled bool, secret *string, mode string) (Instance, error) {
	return db.updateInstanceMode(ctx, id, name, enabled, secret, mode, nativeCursor{})
}

func (db *DB) updateInstanceMode(ctx context.Context, id, name string, enabled bool, secret *string, mode string, baseline nativeCursor) (Instance, error) {
	if mode != "" && mode != ModeSnapshot && mode != ModeNative {
		return Instance{}, ErrInvalidInstance
	}
	tx, err := db.db.BeginTx(ctx, nil)
	if err != nil {
		return Instance{}, err
	}
	defer tx.Rollback()
	// Take the writer lock before deriving the transition from the old settings.
	var oldMode string
	var wasEnabled bool
	if err := tx.QueryRowContext(ctx, `UPDATE instances SET name=?,secret=coalesce(?,secret)
		WHERE id=? RETURNING mode,enabled`, name, secret, id).Scan(&oldMode, &wasEnabled); err != nil {
		return Instance{}, err
	}
	if mode == "" {
		mode = oldMode
	}
	changed := mode != oldMode || (mode == ModeNative && enabled != wasEnabled)
	in, err := dbScanInstance(tx.QueryRowContext(ctx, `UPDATE instances SET mode=?,enabled=?,generation=generation+?
		WHERE id=? RETURNING `+dbInstanceFields, mode, enabled, changed, id))
	if err != nil {
		return Instance{}, err
	}
	switch {
	case mode == ModeSnapshot && oldMode == ModeNative:
		_, err = tx.ExecContext(ctx, `DELETE FROM native_state WHERE instance_id=?`, id)
	case mode == ModeNative && (oldMode != mode || (enabled && !wasEnabled)):
		err = dbResetNative(ctx, tx, id, enabled, baseline, false)
	}
	if err != nil {
		return Instance{}, err
	}
	return in, tx.Commit()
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
	_, err := db.clearInstance(ctx, id)
	return err
}

func (db *DB) clearInstance(ctx context.Context, id string) (Instance, error) {
	tx, err := db.db.BeginTx(ctx, nil)
	if err != nil {
		return Instance{}, err
	}
	defer tx.Rollback()
	in, err := dbScanInstance(tx.QueryRowContext(ctx, `UPDATE instances SET generation=generation+1,sequence=0,last_commit_ns=NULL WHERE id=? RETURNING `+dbInstanceFields, id))
	if err != nil {
		return Instance{}, err
	}
	if in.Mode == ModeNative {
		if err := dbResetNative(ctx, tx, id, true, nativeCursor{}, true); err != nil {
			return Instance{}, err
		}
	}
	for _, table := range []string{"buckets", "labels", "segments", "coverage", "conflicts"} {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE instance_id=?`, id); err != nil {
			return Instance{}, err
		}
	}
	return in, tx.Commit()
}
