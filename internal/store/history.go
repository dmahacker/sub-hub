package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"subhub/internal/model"
)

// Keep references as numbers, not foreign keys: expiring a parent must not
// delete its child. Old releases only pruned from the beginning of history.
const historySchema = `
CREATE TABLE IF NOT EXISTS version_meta (
 version INTEGER PRIMARY KEY REFERENCES versions(version) ON DELETE CASCADE,
 parent INTEGER NOT NULL, source TEXT NOT NULL, title TEXT NOT NULL,
 approver TEXT NOT NULL DEFAULT '', proposal_id TEXT NOT NULL DEFAULT '',
 undo INTEGER NOT NULL DEFAULT 0, rollback INTEGER NOT NULL DEFAULT 0,
 revision INTEGER NOT NULL DEFAULT 0, stamp TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS ai_rule_origins (
 version INTEGER PRIMARY KEY REFERENCES versions(version) ON DELETE CASCADE,
 origins TEXT NOT NULL
);
INSERT OR IGNORE INTO version_meta(version,parent,source,title)
 SELECT version,version-1,'unknown','旧版发布' FROM versions;
CREATE TABLE IF NOT EXISTS input_generation(id INTEGER PRIMARY KEY CHECK(id=1), generation INTEGER NOT NULL);
INSERT OR IGNORE INTO input_generation VALUES(1,0);
CREATE TRIGGER IF NOT EXISTS source_input_insert AFTER INSERT ON sources BEGIN
 UPDATE input_generation SET generation=generation+1; END;
CREATE TRIGGER IF NOT EXISTS source_input_update AFTER UPDATE OF settings,current,position ON sources
 WHEN NEW.settings<>OLD.settings OR NEW.current<>OLD.current OR NEW.position<>OLD.position BEGIN
 UPDATE input_generation SET generation=generation+1; END;
CREATE TRIGGER IF NOT EXISTS source_input_delete AFTER DELETE ON sources BEGIN
 UPDATE input_generation SET generation=generation+1; END;
CREATE TRIGGER IF NOT EXISTS feed_input_update AFTER UPDATE OF current ON feeds WHEN NEW.current<>OLD.current BEGIN
 UPDATE input_generation SET generation=generation+1; END;
`

type PublishMeta struct {
	Source     string `json:"source"`
	Title      string `json:"title"`
	ProposalID string `json:"proposalId,omitempty"`
	Undo       int64  `json:"undo,omitempty"`
	Rollback   int64  `json:"rollback,omitempty"`
}

type Version struct {
	Version  int64     `json:"version"`
	At       time.Time `json:"at"`
	Parent   int64     `json:"parent"`
	Approver string    `json:"approver"`
	PublishMeta
}

func (s *Store) History() ([]Version, error) {
	rows, err := s.db.Query(`SELECT version,at,parent,source,title,approver,proposal_id,undo,rollback
 FROM versions JOIN version_meta USING(version) ORDER BY version DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Version{}
	for rows.Next() {
		var v Version
		var at int64
		if err := rows.Scan(&v.Version, &at, &v.Parent, &v.Source, &v.Title, &v.Approver, &v.ProposalID, &v.Undo, &v.Rollback); err != nil {
			return nil, err
		}
		v.At = fromUnix(at)
		out = append(out, v)
	}
	return out, rows.Err()
}

// Publication describes the exact state verified by the service. Draft writes
// always advance revision; cache writes do not, so both must be checked.
type Publication struct {
	PublishMeta
	Base, Revision int64
	Inputs, Stamp  string
	Guard          func(*sql.Tx, int64) error
}

// PublishedRequest checks for a lost reply before rejecting an old revision.
func (s *Store) PublishedRequest(revision, undo, rollback int64, stamp string) (int64, error) {
	var v int64
	err := s.db.QueryRow(`SELECT version FROM version_meta WHERE source='manual' AND undo=? AND rollback=?
 AND (?=0 OR revision=?) AND (?='' OR stamp=?)`, undo, rollback, revision, revision, stamp, stamp).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return v, err
}

// Publish is the original low-level snapshot API. Service writes use CommitPublication.
func (s *Store) Publish(cfg model.Config, at time.Time) (int64, error) {
	_, base, err := s.Published()
	if err != nil {
		return 0, err
	}
	_, rev, err := s.Draft()
	if err != nil {
		return 0, err
	}
	fp, err := s.InputsFingerprint()
	if err != nil {
		return 0, err
	}
	return s.CommitPublication(cfg, at, Publication{Base: base, Revision: rev, Inputs: fp})
}

func (s *Store) CommitPublication(cfg model.Config, at time.Time, p Publication) (int64, error) {
	raw, err := json.Marshal(cfg)
	if err != nil {
		return 0, err
	}
	if p.Source == "" {
		p.Source = "manual"
	}
	if p.Title == "" {
		p.Title = "配置发布"
	}
	var v int64
	err = s.tx(func(tx *sql.Tx) error {
		var base, rev int64
		if err := tx.QueryRow(`SELECT COALESCE(MAX(version),0),COALESCE((SELECT revision FROM draft),0) FROM versions`).Scan(&base, &rev); err != nil {
			return err
		}
		if base != p.Base || rev != p.Revision {
			return ErrConflict
		}
		fp, err := TxInputsFingerprint(tx)
		if err != nil {
			return err
		}
		if fp != p.Inputs {
			return errors.New("生成输入已变化，请重新预览")
		}
		res, err := tx.Exec(`INSERT INTO versions(at,config) VALUES(?,?)`, unix(at), string(raw))
		if err != nil {
			return err
		}
		if v, err = res.LastInsertId(); err != nil {
			return err
		}
		if _, err = tx.Exec(`INSERT INTO version_meta(version,parent,source,title,approver,proposal_id,undo,rollback,revision,stamp)
 VALUES(?,?,?,?,'admin',?,?,?,?,?)`, v, base, p.Source, p.Title, p.ProposalID, p.Undo, p.Rollback, rev, p.Stamp); err != nil {
			return err
		}
		if err := snapshotOrigins(tx, v, base, at, p.PublishMeta, cfg); err != nil {
			return err
		}
		if p.Guard != nil {
			if err := p.Guard(tx, v); err != nil {
				return err
			}
		}
		if _, err = tx.Exec(`INSERT INTO draft(id,revision,config) VALUES(1,?,?) ON CONFLICT(id) DO UPDATE SET revision=excluded.revision,config=excluded.config`, rev+1, string(raw)); err != nil {
			return err
		}
		_, err = tx.Exec(`DELETE FROM versions WHERE version NOT IN (SELECT version FROM versions ORDER BY version DESC LIMIT ?)`, keepVersions)
		return err
	})
	if err != nil {
		return 0, err
	}
	return v, nil
}

// Snapshot IDs are immutable. The generation also catches switches away and
// back during a multi-read preview, without invalidating it on fetch attempts.
func TxInputsFingerprint(tx *sql.Tx) (string, error) {
	rows, err := tx.Query(`SELECT 'source',id,settings,current,position FROM sources
 UNION ALL SELECT 'feed',url,'',current,0 FROM feeds WHERE current<>0
 UNION ALL SELECT 'geo',key,value,0,0 FROM settings WHERE key LIKE 'geo-input:%'
 UNION ALL SELECT 'generation','','',generation,0 FROM input_generation
 ORDER BY 1,2`)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	hash := sha256.New()
	enc := json.NewEncoder(hash)
	for rows.Next() {
		var kind, id, settings string
		var snapshot, pos int64
		if err := rows.Scan(&kind, &id, &settings, &snapshot, &pos); err != nil {
			return "", err
		}
		// A GEO refresh persists a null marker before replacing the file.
		// Never mint or accept a preview until its checksum is durable again.
		if kind == "geo" && settings == "null" {
			return "", errors.New("地理数据尚未同步，请稍后重试")
		}
		if err := enc.Encode([]any{kind, id, settings, snapshot, pos}); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(hash.Sum(nil)), rows.Err()
}

func (s *Store) InputsFingerprint() (string, error) {
	var fp string
	err := s.tx(func(tx *sql.Tx) error {
		var err error
		fp, err = TxInputsFingerprint(tx)
		return err
	})
	return fp, err
}
