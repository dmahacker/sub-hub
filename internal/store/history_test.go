package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"subhub/internal/model"
)

func TestHistoryLegacyDatabase(t *testing.T) {
	dir := t.TempDir()
	db := must[*sql.DB](t)(sql.Open("sqlite", filepath.Join(dir, FileName)))
	must[sql.Result](t)(db.Exec(`CREATE TABLE versions(version INTEGER PRIMARY KEY AUTOINCREMENT,at INTEGER NOT NULL,config TEXT NOT NULL);
 INSERT INTO versions VALUES(28,10,'{}'),(29,11,'{}');
 CREATE TABLE draft(id INTEGER PRIMARY KEY,revision INTEGER NOT NULL,config TEXT NOT NULL);
 INSERT INTO draft VALUES(1,77,'{}');
 CREATE TABLE devices(id TEXT PRIMARY KEY,token TEXT NOT NULL UNIQUE);
 INSERT INTO devices VALUES('d','unchanged');`))
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	s := open(t, dir)
	h := must[[]Version](t)(s.History())
	if len(h) != 2 || h[0].Version != 29 || h[0].Source != "unknown" || h[0].Parent != 28 || h[1].Parent != 27 {
		t.Fatal(h)
	}
	if _, rev, err := s.Draft(); rev != 77 || err != nil || must[string](t)(s.DeviceToken("d")) != "unchanged" {
		t.Fatal(rev, err)
	}
	for range 19 {
		must[int64](t)(s.Publish(model.Config{}, time.Now()))
	}
	h = must[[]Version](t)(s.History())
	if len(h) != 20 || h[19].Version != 29 || h[19].Parent != 28 || h[0].Parent != 47 || h[0].Source != "manual" {
		t.Fatal(h)
	}
	if _, err := s.ConfigVersion(28); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

func TestInputsFingerprint(t *testing.T) {
	s := open(t, t.TempDir())
	last := must[string](t)(s.InputsFingerprint())
	changed := func() {
		t.Helper()
		next := must[string](t)(s.InputsFingerprint())
		if next == last || next == "" {
			t.Fatal("unchanged fingerprint")
		}
		last = next
	}
	addSource(t, s, "a", "A")
	changed()
	must[int64](t)(s.AddSnapshot("a", Snapshot{Raw: []byte("abc")}, true))
	changed()
	if err := s.SaveFeed("url", map[string][]byte{"file": {1}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	changed()
	if err := s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`CREATE TABLE ai_unrelated(id INTEGER)`); err != nil {
			return err
		}
		fp, err := TxInputsFingerprint(tx)
		if fp != last {
			t.Error("AI data invalidated preview")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestCommitPublicationChecksDraftAndInputs(t *testing.T) {
	s := open(t, t.TempDir())
	cfg := model.Config{DefaultLine: "draft"}
	rev := must[int64](t)(s.SaveDraft(cfg, 0))
	p := Publication{Revision: rev, Inputs: must[string](t)(s.InputsFingerprint())}
	// Simulate a second writer saving while the service validates a candidate.
	cfg.DefaultLine = "later"
	next := must[int64](t)(s.SaveDraft(cfg, rev))
	if _, err := s.CommitPublication(model.Config{}, time.Now(), p); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	p.Revision = next
	addSource(t, s, "new", "new")
	if _, err := s.CommitPublication(model.Config{}, time.Now(), p); err == nil {
		t.Error("accepted stale inputs")
	}
	if h := must[[]Version](t)(s.History()); len(h) != 0 {
		t.Fatal(h)
	}
	if got, r, err := s.Draft(); err != nil || r != next || got.DefaultLine != "later" {
		t.Fatal(got, r, err)
	}
}
