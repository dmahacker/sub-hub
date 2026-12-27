package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"subhub/internal/identity"
)

const identityRetention = 35 * 24 * time.Hour

const pruneIdentities = `DELETE FROM output_identities WHERE replaced_at < ?`

// A NULL replacement time is the current pointer (unique per device). Resolve
// it in the same read as the snapshot, even when looking up an older marker.
const identityQuery = `SELECT i.snapshot, COALESCE(c.id, ''), COALESCE(c.generated_at, 0)
	FROM output_identities i LEFT JOIN output_identities c ON c.device = i.device AND c.replaced_at IS NULL
	WHERE (i.replaced_at IS NULL OR i.replaced_at >= ?) AND `

func scanIdentity(row *sql.Row) (identity.Output, error) {
	var out identity.Output
	var snapshot []byte
	var latest int64
	if err := row.Scan(&snapshot, &out.LatestID, &latest); err != nil {
		return out, notFound(err)
	}
	out.LatestGeneratedAt = fromUnix(latest)
	err := json.Unmarshal(snapshot, &out)
	return out, err
}

func (s *Store) Identity(id string) (identity.Output, error) {
	return scanIdentity(s.db.QueryRow(identityQuery+`i.id = ?`, unix(time.Now().Add(-identityRetention)), id))
}

func (s *Store) IdentityByContent(device, key string) (identity.Output, error) {
	return scanIdentity(s.db.QueryRow(identityQuery+`i.device = ? AND i.content_key = ?`, unix(time.Now().Add(-identityRetention)), device, key))
}

// SaveOutput publishes the bytes and their attribution snapshot atomically.
func (s *Store) SaveOutput(o Output, meta identity.Output) error {
	if meta.ID == "" || meta.ContentKey == "" || meta.Device != o.Device {
		return errors.New("成品标识无效")
	}
	meta.GeneratedAt = o.At.Truncate(time.Second)
	snapshot, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	notes, err := json.Marshal(o.Notes)
	if err != nil {
		return err
	}
	return s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO devices (id, token) VALUES (?, ?) ON CONFLICT(id) DO NOTHING`, o.Device, newToken()); err != nil {
			return err
		}
		if err := changed(tx.Exec(`UPDATE devices SET content = ?, etag = ?, config_version = ?, generated_at = ?, checked_at = ?, error = '', notes = ? WHERE id = ?`,
			o.Content, o.ETag, o.ConfigVersion, unix(o.At), unix(o.At), string(notes), o.Device)); err != nil {
			return err
		}
		if _, err := tx.Exec(pruneIdentities, unix(o.At.Add(-identityRetention))); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE output_identities SET replaced_at = ? WHERE device = ? AND replaced_at IS NULL AND id != ?`, unix(o.At), o.Device, meta.ID); err != nil {
			return err
		}
		// A reused ID must still refer to the same device and unmarked bytes.
		return changed(tx.Exec(`INSERT INTO output_identities (id, device, content_key, generated_at, snapshot) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET replaced_at = NULL, generated_at = excluded.generated_at, snapshot = excluded.snapshot
			WHERE device = excluded.device AND content_key = excluded.content_key`, meta.ID, o.Device, meta.ContentKey, unix(o.At), string(snapshot)))
	})
}
