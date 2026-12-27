// Package store keeps all state in one SQLite database.
package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	_ "modernc.org/sqlite" // driver without cgo

	"subhub/internal/model"
)

const (
	FileName = "subhub.db"

	keepSnapshots = 5
	keepVersions  = 20
)

var (
	ErrNotFound  = errors.New("内容不存在")
	ErrConflict  = errors.New("草稿已在别处修改")
	ErrDuplicate = errors.New("前缀已被其他机场使用")
)

const schema = `
CREATE TABLE IF NOT EXISTS sources (
	id TEXT PRIMARY KEY, position INTEGER NOT NULL, prefix TEXT NOT NULL UNIQUE, settings TEXT NOT NULL,
	current INTEGER NOT NULL DEFAULT 0, pending INTEGER NOT NULL DEFAULT 0,
	last_success INTEGER NOT NULL DEFAULT 0, last_attempt INTEGER NOT NULL DEFAULT 0, last_error TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS source_snapshots (
	id INTEGER PRIMARY KEY AUTOINCREMENT, source TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
	at INTEGER NOT NULL, nodes INTEGER NOT NULL, userinfo TEXT NOT NULL, origin TEXT NOT NULL, raw BLOB NOT NULL
);
CREATE INDEX IF NOT EXISTS source_snapshots_source ON source_snapshots(source);
CREATE TABLE IF NOT EXISTS feeds (
	url TEXT PRIMARY KEY, current INTEGER NOT NULL DEFAULT 0,
	last_attempt INTEGER NOT NULL DEFAULT 0, last_error TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS feed_snapshots (
	id INTEGER PRIMARY KEY AUTOINCREMENT, url TEXT NOT NULL REFERENCES feeds(url) ON DELETE CASCADE,
	at INTEGER NOT NULL, files TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS feed_snapshots_url ON feed_snapshots(url);
CREATE TABLE IF NOT EXISTS draft (
	id INTEGER PRIMARY KEY CHECK (id = 1), revision INTEGER NOT NULL, config TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS versions (
	version INTEGER PRIMARY KEY AUTOINCREMENT, at INTEGER NOT NULL, config TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS devices (
	id TEXT PRIMARY KEY, token TEXT NOT NULL UNIQUE,
	content BLOB, etag TEXT NOT NULL DEFAULT '', config_version INTEGER NOT NULL DEFAULT 0,
	generated_at INTEGER NOT NULL DEFAULT 0, checked_at INTEGER NOT NULL DEFAULT 0,
	error TEXT NOT NULL DEFAULT '', notes TEXT NOT NULL DEFAULT '', fetched_at INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS output_identities (
	id TEXT PRIMARY KEY, device TEXT NOT NULL, content_key TEXT NOT NULL,
	generated_at INTEGER NOT NULL, replaced_at INTEGER, snapshot TEXT NOT NULL,
	UNIQUE (device, content_key)
);
CREATE UNIQUE INDEX IF NOT EXISTS current_identity ON output_identities(device) WHERE replaced_at IS NULL;
CREATE INDEX IF NOT EXISTS replaced_identity ON output_identities(replaced_at);
CREATE TABLE IF NOT EXISTS settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS sessions (hash TEXT PRIMARY KEY, expires INTEGER NOT NULL);
`

type Store struct{ db *sql.DB }

// Open creates the data directory and database when missing.
func Open(dir string) (*Store, error) {
	dir, err := filepath.Abs(dir) // a relative path is not valid in a file: URL
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, FileName)
	// SQLite gives its side files the mode of the main file.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	err = errors.Join(f.Chmod(0o600), f.Close())
	if err != nil {
		return nil, err
	}
	dsn := (&url.URL{Scheme: "file", Path: path, RawQuery: "_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)&_txlock=immediate"}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(schema+pruneIdentities, unix(time.Now().Add(-identityRetention))); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("打开数据库失败：%w", err)
	}
	return &Store{db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) tx(f func(*sql.Tx) error) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	if err := f(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

func unix(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func fromUnix(n int64) time.Time {
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(n, 0)
}

func notFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

func changed(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return errors.Join(err, ErrNotFound)
	}
	return nil
}

// KindNode marks a source that is one node of the user, not a provider.
const KindNode = "node"

// Source is a provider or a node of the user. The fields below Exclude are maintained by the cache
// methods and ignored by SaveSource.
type Source struct {
	ID            string   `json:"id"`
	Kind          string   `json:"kind,omitempty"`
	Name          string   `json:"name"`
	Prefix        string   `json:"prefix"`
	URL           string   `json:"url"`
	UserAgent     string   `json:"userAgent"`
	IntervalHours int      `json:"intervalHours"` // 0: manual only
	Enabled       bool     `json:"enabled"`
	UseProxy      bool     `json:"useProxy"`
	Exclude       []string `json:"exclude"`

	Current     int64     `json:"-"`
	Pending     int64     `json:"-"`
	LastSuccess time.Time `json:"-"`
	LastAttempt time.Time `json:"-"`
	LastError   string    `json:"-"`
}

const sourceColumns = `settings, current, pending, last_success, last_attempt, last_error`

func scanSource(row interface{ Scan(...any) error }) (Source, error) {
	var settings string
	var src Source
	var success, attempt int64
	if err := row.Scan(&settings, &src.Current, &src.Pending, &success, &attempt, &src.LastError); err != nil {
		return src, notFound(err)
	}
	src.LastSuccess, src.LastAttempt = fromUnix(success), fromUnix(attempt)
	return src, json.Unmarshal([]byte(settings), &src)
}

func (s *Store) Sources() ([]Source, error) {
	rows, err := s.db.Query(`SELECT ` + sourceColumns + ` FROM sources ORDER BY position`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Source{}
	for rows.Next() {
		src, err := scanSource(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, src)
	}
	return out, rows.Err()
}

func (s *Store) Source(id string) (Source, error) {
	return scanSource(s.db.QueryRow(`SELECT `+sourceColumns+` FROM sources WHERE id = ?`, id))
}

// SaveSource inserts a source or updates its settings.
func (s *Store) SaveSource(src Source) error {
	settings, err := json.Marshal(src)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO sources (id, position, prefix, settings)
		VALUES (?, (SELECT COALESCE(MAX(position), 0) + 1 FROM sources), ?, ?)
		ON CONFLICT(id) DO UPDATE SET prefix = excluded.prefix, settings = excluded.settings`, src.ID, src.Prefix, string(settings))
	if err != nil && strings.Contains(err.Error(), "sources.prefix") {
		return ErrDuplicate
	}
	return err
}

func (s *Store) DeleteSource(id string) error {
	return changed(s.db.Exec(`DELETE FROM sources WHERE id = ?`, id))
}

// SourceAttempted records an update that did not change the cache. The reason is
// empty when nothing went wrong.
func (s *Store) SourceAttempted(id, reason string, at time.Time) error {
	return changed(s.db.Exec(`UPDATE sources SET last_attempt = ?, last_error = ? WHERE id = ?`, unix(at), reason, id))
}

// SourceUnchanged records a download that equals the current snapshot.
func (s *Store) SourceUnchanged(id, userinfo string, at time.Time) error {
	return s.tx(func(tx *sql.Tx) error {
		if userinfo != "" {
			if _, err := tx.Exec(`UPDATE source_snapshots SET userinfo = ? WHERE id = (SELECT current FROM sources WHERE id = ?)`, userinfo, id); err != nil {
				return err
			}
		}
		return changed(tx.Exec(`UPDATE sources SET pending = 0, last_success = ?, last_attempt = ?, last_error = '' WHERE id = ?`, unix(at), unix(at), id))
	})
}

// Snapshot is one successful download. Raw is only filled when saving.
type Snapshot struct {
	ID       int64     `json:"id"`
	At       time.Time `json:"at"`
	Nodes    int       `json:"nodes"`
	UserInfo string    `json:"userInfo"`
	Origin   string    `json:"origin"` // fetch | import
	Raw      []byte    `json:"-"`
}

// AddSnapshot stores a download and either uses it or marks it as pending.
func (s *Store) AddSnapshot(source string, snap Snapshot, use bool) (int64, error) {
	var id int64
	err := s.tx(func(tx *sql.Tx) error {
		res, err := tx.Exec(`INSERT INTO source_snapshots (source, at, nodes, userinfo, origin, raw) VALUES (?, ?, ?, ?, ?, ?)`,
			source, unix(snap.At), snap.Nodes, snap.UserInfo, snap.Origin, snap.Raw)
		if err != nil {
			return err
		}
		if id, err = res.LastInsertId(); err != nil {
			return err
		}
		if use {
			err = changed(tx.Exec(`UPDATE sources SET current = ?, pending = 0, last_success = ?, last_attempt = ?, last_error = '' WHERE id = ?`, id, unix(snap.At), unix(snap.At), source))
		} else {
			err = changed(tx.Exec(`UPDATE sources SET pending = ?, last_attempt = ?, last_error = '' WHERE id = ?`, id, unix(snap.At), source))
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(`DELETE FROM source_snapshots WHERE source = ?1
			AND id NOT IN (SELECT id FROM source_snapshots WHERE source = ?1 ORDER BY id DESC LIMIT ?2)
			AND id NOT IN (SELECT current FROM sources WHERE id = ?1)`, source, keepSnapshots)
		return err
	})
	return id, err
}

// UseSnapshot switches to a stored download, confirming it when pending.
func (s *Store) UseSnapshot(source string, id int64) error {
	return changed(s.db.Exec(`UPDATE sources SET current = ?1, pending = 0, last_error = '',
		last_success = (SELECT at FROM source_snapshots WHERE id = ?1)
		WHERE id = ?2 AND EXISTS (SELECT 1 FROM source_snapshots WHERE id = ?1 AND source = ?2)`, id, source))
}

// DropPending discards a download that awaits confirmation.
func (s *Store) DropPending(source string) error {
	return s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM source_snapshots WHERE id = (SELECT pending FROM sources WHERE id = ?)`, source); err != nil {
			return err
		}
		return changed(tx.Exec(`UPDATE sources SET pending = 0 WHERE id = ?`, source))
	})
}

func (s *Store) Snapshots(source string) ([]Snapshot, error) {
	rows, err := s.db.Query(`SELECT id, at, nodes, userinfo, origin FROM source_snapshots WHERE source = ? ORDER BY id DESC`, source)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Snapshot{}
	for rows.Next() {
		var snap Snapshot
		var at int64
		if err := rows.Scan(&snap.ID, &at, &snap.Nodes, &snap.UserInfo, &snap.Origin); err != nil {
			return nil, err
		}
		snap.At = fromUnix(at)
		out = append(out, snap)
	}
	return out, rows.Err()
}

func (s *Store) SnapshotRaw(id int64) ([]byte, error) {
	var raw []byte
	err := s.db.QueryRow(`SELECT raw FROM source_snapshots WHERE id = ?`, id).Scan(&raw)
	return raw, notFound(err)
}

// Feed is a cached rule document with every file it refers to, by URL.
type Feed struct {
	URL         string
	Current     int64
	Files       map[string][]byte
	At          time.Time // of the current files
	LastAttempt time.Time
	LastError   string
}

type FeedVersion struct {
	ID int64     `json:"id"`
	At time.Time `json:"at"`
}

func (s *Store) Feed(link string) (Feed, error) {
	f := Feed{URL: link}
	var at, attempt int64
	var files string
	err := s.db.QueryRow(`SELECT f.current, f.last_attempt, f.last_error, COALESCE(v.at, 0), COALESCE(v.files, '{}')
		FROM feeds f LEFT JOIN feed_snapshots v ON v.id = f.current WHERE f.url = ?`, link).Scan(&f.Current, &attempt, &f.LastError, &at, &files)
	if err != nil {
		return f, notFound(err)
	}
	f.At, f.LastAttempt = fromUnix(at), fromUnix(attempt)
	return f, json.Unmarshal([]byte(files), &f.Files)
}

func (s *Store) SaveFeed(link string, files map[string][]byte, at time.Time) error {
	encoded, err := json.Marshal(files)
	if err != nil {
		return err
	}
	return s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO feeds (url) VALUES (?) ON CONFLICT DO NOTHING`, link); err != nil {
			return err
		}
		res, err := tx.Exec(`INSERT INTO feed_snapshots (url, at, files) VALUES (?, ?, ?)`, link, unix(at), string(encoded))
		if err != nil {
			return err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE feeds SET current = ?, last_attempt = ?, last_error = '' WHERE url = ?`, id, unix(at), link); err != nil {
			return err
		}
		_, err = tx.Exec(`DELETE FROM feed_snapshots WHERE url = ?1 AND id NOT IN
			(SELECT id FROM feed_snapshots WHERE url = ?1 ORDER BY id DESC LIMIT ?2)`, link, keepSnapshots)
		return err
	})
}

// FeedUnchanged records a download that equals the current files.
func (s *Store) FeedUnchanged(link string, at time.Time) error {
	return changed(s.db.Exec(`UPDATE feeds SET last_attempt = ?, last_error = '' WHERE url = ?`, unix(at), link))
}

func (s *Store) FeedFailed(link, reason string, at time.Time) error {
	_, err := s.db.Exec(`INSERT INTO feeds (url, last_attempt, last_error) VALUES (?, ?, ?)
		ON CONFLICT(url) DO UPDATE SET last_attempt = excluded.last_attempt, last_error = excluded.last_error`, link, unix(at), reason)
	return err
}

func (s *Store) FeedHistory(link string) ([]FeedVersion, error) {
	rows, err := s.db.Query(`SELECT id, at FROM feed_snapshots WHERE url = ? ORDER BY id DESC`, link)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []FeedVersion{}
	for rows.Next() {
		var v FeedVersion
		var at int64
		if err := rows.Scan(&v.ID, &at); err != nil {
			return nil, err
		}
		v.At = fromUnix(at)
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Store) UseFeedVersion(link string, id int64) error {
	return changed(s.db.Exec(`UPDATE feeds SET current = ?1, last_error = ''
		WHERE url = ?2 AND EXISTS (SELECT 1 FROM feed_snapshots WHERE id = ?1 AND url = ?2)`, id, link))
}

// Draft returns the working configuration and its revision, 0 when new.
func (s *Store) Draft() (model.Config, int64, error) {
	var cfg model.Config
	var rev int64
	var raw string
	err := s.db.QueryRow(`SELECT revision, config FROM draft`).Scan(&rev, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return cfg, 0, nil
	}
	if err != nil {
		return cfg, 0, err
	}
	return cfg, rev, json.Unmarshal([]byte(raw), &cfg)
}

// SaveDraft replaces the draft if it is still at the given revision.
func (s *Store) SaveDraft(cfg model.Config, revision int64) (int64, error) {
	raw, err := json.Marshal(cfg)
	if err != nil {
		return 0, err
	}
	next := revision + 1
	var res sql.Result
	if revision == 0 {
		res, err = s.db.Exec(`INSERT INTO draft (id, revision, config) VALUES (1, ?, ?) ON CONFLICT DO NOTHING`, next, string(raw))
	} else {
		res, err = s.db.Exec(`UPDATE draft SET revision = ?, config = ? WHERE revision = ?`, next, string(raw), revision)
	}
	if err = changed(res, err); errors.Is(err, ErrNotFound) {
		return 0, ErrConflict
	}
	return next, err
}

type Version struct {
	Version int64     `json:"version"`
	At      time.Time `json:"at"`
}

// Published returns the newest published configuration, version 0 when none.
func (s *Store) Published() (model.Config, int64, error) {
	var cfg model.Config
	var v int64
	var raw string
	err := s.db.QueryRow(`SELECT version, config FROM versions ORDER BY version DESC LIMIT 1`).Scan(&v, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return cfg, 0, nil
	}
	if err != nil {
		return cfg, 0, err
	}
	return cfg, v, json.Unmarshal([]byte(raw), &cfg)
}

func (s *Store) Publish(cfg model.Config, at time.Time) (int64, error) {
	raw, err := json.Marshal(cfg)
	if err != nil {
		return 0, err
	}
	var v int64
	err = s.tx(func(tx *sql.Tx) error {
		res, err := tx.Exec(`INSERT INTO versions (at, config) VALUES (?, ?)`, unix(at), string(raw))
		if err != nil {
			return err
		}
		if v, err = res.LastInsertId(); err != nil {
			return err
		}
		_, err = tx.Exec(`DELETE FROM versions WHERE version NOT IN (SELECT version FROM versions ORDER BY version DESC LIMIT ?)`, keepVersions)
		return err
	})
	return v, err
}

func (s *Store) History() ([]Version, error) {
	rows, err := s.db.Query(`SELECT version, at FROM versions ORDER BY version DESC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Version{}
	for rows.Next() {
		var v Version
		var at int64
		if err := rows.Scan(&v.Version, &at); err != nil {
			return nil, err
		}
		v.At = fromUnix(at)
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Store) ConfigVersion(v int64) (model.Config, error) {
	var cfg model.Config
	var raw string
	if err := s.db.QueryRow(`SELECT config FROM versions WHERE version = ?`, v).Scan(&raw); err != nil {
		return cfg, notFound(err)
	}
	return cfg, json.Unmarshal([]byte(raw), &cfg)
}

// Output is what a device downloads. Error describes the latest failed attempt
// while Content still holds the last good one.
type Output struct {
	Device        string
	Content       []byte
	ETag          string
	ConfigVersion int64
	At            time.Time // when Content was generated
	CheckedAt     time.Time // latest attempt
	Error         string
	Notes         []string
	FetchedAt     time.Time
}

const outputColumns = `id, content, etag, config_version, generated_at, checked_at, error, notes, fetched_at`

func scanOutput(row interface{ Scan(...any) error }) (Output, error) {
	var o Output
	var at, checked, fetched int64
	var notes string
	if err := row.Scan(&o.Device, &o.Content, &o.ETag, &o.ConfigVersion, &at, &checked, &o.Error, &notes, &fetched); err != nil {
		return o, notFound(err)
	}
	o.At, o.CheckedAt, o.FetchedAt = fromUnix(at), fromUnix(checked), fromUnix(fetched)
	if notes != "" {
		return o, json.Unmarshal([]byte(notes), &o.Notes)
	}
	return o, nil
}

func newToken() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b) // never fails
	return base64.RawURLEncoding.EncodeToString(b)
}

// DeviceToken returns the device's link secret, creating it on first use.
func (s *Store) DeviceToken(id string) (string, error) {
	if _, err := s.db.Exec(`INSERT INTO devices (id, token) VALUES (?, ?) ON CONFLICT DO NOTHING`, id, newToken()); err != nil {
		return "", err
	}
	var token string
	err := s.db.QueryRow(`SELECT token FROM devices WHERE id = ?`, id).Scan(&token)
	return token, notFound(err)
}

func (s *Store) ResetDeviceToken(id string) (string, error) {
	token := newToken()
	return token, changed(s.db.Exec(`UPDATE devices SET token = ? WHERE id = ?`, token, id))
}

// PruneDevices removes devices that are not listed, so their links stop working.
func (s *Store) PruneDevices(keep []string) error {
	return s.tx(func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT id FROM devices`)
		if err != nil {
			return err
		}
		var gone []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return err
			}
			if !slices.Contains(keep, id) {
				gone = append(gone, id)
			}
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		for _, id := range gone {
			if _, err := tx.Exec(`UPDATE output_identities SET replaced_at = unixepoch() WHERE device = ? AND replaced_at IS NULL`, id); err != nil {
				return err
			}
			if _, err := tx.Exec(`DELETE FROM devices WHERE id = ?`, id); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) Output(device string) (Output, error) {
	return scanOutput(s.db.QueryRow(`SELECT `+outputColumns+` FROM devices WHERE id = ?`, device))
}

func (s *Store) OutputByToken(token string) (Output, error) {
	return scanOutput(s.db.QueryRow(`SELECT `+outputColumns+` FROM devices WHERE token = ?`, token))
}

// OutputFailed records a failure and leaves the published content alone.
func (s *Store) OutputFailed(device, reason string, at time.Time) error {
	if _, err := s.DeviceToken(device); err != nil {
		return err
	}
	return changed(s.db.Exec(`UPDATE devices SET checked_at = ?, error = ? WHERE id = ?`, unix(at), reason, device))
}

func (s *Store) MarkFetched(device string, at time.Time) error {
	return changed(s.db.Exec(`UPDATE devices SET fetched_at = ? WHERE id = ?`, unix(at), device))
}

// Setting decodes a stored value into v and reports whether it exists.
func (s *Store) Setting(key string, v any) (bool, error) {
	var raw string
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal([]byte(raw), v)
}

func (s *Store) SetSetting(key string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, string(raw))
	return err
}

func (s *Store) AddSession(hash string, expires time.Time) error {
	_, err := s.db.Exec(`INSERT INTO sessions (hash, expires) VALUES (?, ?)`, hash, unix(expires))
	return err
}

func (s *Store) SessionValid(hash string, now time.Time) (bool, error) {
	if _, err := s.db.Exec(`DELETE FROM sessions WHERE expires <= ?`, unix(now)); err != nil {
		return false, err
	}
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM sessions WHERE hash = ?`, hash).Scan(&n)
	return n > 0, err
}

func (s *Store) DeleteSession(hash string) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE hash = ?`, hash)
	return err
}

// DeleteOtherSessions signs out everyone except the given session.
func (s *Store) DeleteOtherSessions(keep string) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE hash <> ?`, keep)
	return err
}

// Backup writes a consistent copy to a new file.
func (s *Store) Backup(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	_, err = s.db.Exec(`VACUUM INTO ?`, path) // accepts an existing empty file
	return err
}
