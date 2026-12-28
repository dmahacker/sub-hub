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

// GenerationVersion returns zero for missing, pre-migration or ambiguous
// origins. A content marker may be reused by more than one publication.
func (s *Store) GenerationVersion(marker string, at time.Time) (int64, error) {
	var version int64
	err := s.db.QueryRow(`SELECT config_version FROM output_generations WHERE marker=? AND generated_at=?`, marker, unix(at)).Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return version, err
}

// SaveOutput publishes the bytes and their attribution snapshot atomically.
func (s *Store) SaveOutput(o Output, meta identity.Output) error {
	return s.tx(func(tx *sql.Tx) error { return saveOutput(tx, o, meta) })
}

type OutputUpdate struct {
	Output   Output
	Identity identity.Output
}

// OutputVersions reads last successful publications without loading subscription bodies.
func (s *Store) OutputVersions() (map[string]int64, error) {
	rows, err := s.db.Query(`SELECT id, config_version FROM devices WHERE config_version > 0`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	versions := map[string]int64{}
	for rows.Next() {
		var id string
		var version int64
		if err := rows.Scan(&id, &version); err != nil {
			return nil, err
		}
		versions[id] = version
	}
	return versions, rows.Err()
}

var ErrInputsChanged = errors.New("生成输入已变化，请重试")

// SaveOutputs commits the whole group's content, markers and generations together.
func (s *Store) SaveOutputs(inputs string, updates ...OutputUpdate) error {
	return s.tx(func(tx *sql.Tx) error {
		current, err := TxInputsFingerprint(tx)
		if err != nil {
			return err
		}
		if current != inputs {
			return ErrInputsChanged
		}
		for _, update := range updates {
			if err := saveOutput(tx, update.Output, update.Identity); err != nil {
				return err
			}
		}
		return nil
	})
}

func saveOutput(tx *sql.Tx, o Output, meta identity.Output) error {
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
	if err := changed(tx.Exec(`INSERT INTO output_identities (id, device, content_key, generated_at, snapshot) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET replaced_at = NULL, generated_at = excluded.generated_at, snapshot = excluded.snapshot
			WHERE device = excluded.device AND content_key = excluded.content_key`, meta.ID, o.Device, meta.ContentKey, unix(o.At), string(snapshot))); err != nil {
		return err
	}
	// Origins have second precision. Never choose a winner if the same
	// marker was generated for two versions during that second.
	if _, err := tx.Exec(`INSERT INTO output_generations(marker,generated_at,config_version) VALUES(?,?,?)
			ON CONFLICT(marker,generated_at) DO UPDATE SET config_version=0
			WHERE config_version<>excluded.config_version`, meta.ID, unix(o.At), o.ConfigVersion); err != nil {
		return err
	}
	// A long-lived marker may still be in use. Keep its last generation
	// until the identity itself expires, even if it is older than 35 days.
	_, err = tx.Exec(`DELETE FROM output_generations WHERE generated_at < ? AND generated_at <
			(SELECT generated_at FROM output_identities WHERE id=marker)`, unix(o.At.Add(-identityRetention)))
	return err
}
