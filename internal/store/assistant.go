package store

import "database/sql"

// InitAssistant is separate from configuration snapshots: restoring a version
// must never restore credentials, old grants, or a previous policy.
func (s *Store) InitAssistant() error {
	_, err := s.db.Exec(`
 CREATE TABLE IF NOT EXISTS ai_control (
  id INTEGER PRIMARY KEY CHECK(id=1), settings TEXT NOT NULL DEFAULT '{}',
  policy TEXT NOT NULL DEFAULT '{}', last_day TEXT NOT NULL DEFAULT ''
 );
 INSERT OR IGNORE INTO ai_control(id) VALUES(1);
 CREATE TABLE IF NOT EXISTS ai_tokens (
  id TEXT PRIMARY KEY, digest BLOB NOT NULL UNIQUE, body TEXT NOT NULL, generation INTEGER NOT NULL DEFAULT 0
 );
 CREATE TABLE IF NOT EXISTS ai_records (
  id TEXT PRIMARY KEY, kind TEXT NOT NULL, at INTEGER NOT NULL, body TEXT NOT NULL,
  staged TEXT NOT NULL DEFAULT '', dedupe TEXT UNIQUE
 );
 CREATE INDEX IF NOT EXISTS ai_records_at ON ai_records(at);
 CREATE INDEX IF NOT EXISTS ai_records_staged ON ai_records(staged);
 CREATE TABLE IF NOT EXISTS ai_receipts (
  id TEXT PRIMARY KEY, confirmation TEXT NOT NULL, version INTEGER NOT NULL
 );`)
	return err
}

// AssistantTx serializes grant checks and writes with guarded publication.
func (s *Store) AssistantTx(f func(*sql.Tx) error) error { return s.tx(f) }
