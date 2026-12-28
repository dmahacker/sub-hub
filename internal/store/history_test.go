package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"subhub/internal/model"
)

func TestCatalogHistory(t *testing.T) {
	dir := t.TempDir()
	st := open(t, dir)
	cfg := model.Config{Layers: []model.Layer{{ID: "subhub-ai-v1", Overlay: model.Overlay{Categories: []model.CategoryOp{{Op: "add", Name: "cat", Target: &model.Target{Kind: "direct"}}}, Sections: []model.SectionOp{{Op: "add", ID: "a", Category: "cat", Rules: []string{"DOMAIN,x.test"}}}}}}}
	must[int64](t)(st.Publish(model.Config{}, time.Now()))
	must[int64](t)(st.Publish(cfg, time.Now()))
	must[int64](t)(st.Publish(cfg, time.Now()))
	must[sql.Result](t)(st.db.Exec(`UPDATE version_meta SET source='mcp:abc',proposal_id='one' WHERE version=2; DROP TABLE ai_rule_origins`))
	st = open(t, dir)
	check := func(v int64) {
		t.Helper()
		rows, err := st.PublishedRules(cfg, v)
		if err != nil || len(rows) != 1 || rows[0].ProposalID != "one" || rows[0].Version != 2 || rows[0].Domain != "x.test" {
			t.Fatal(rows, err)
		}
	}
	check(3)
	must[int64](t)(st.Publish(model.Config{}, time.Now()))
	_, rev, _ := st.Draft()
	fp := must[string](t)(st.InputsFingerprint())
	check(must[int64](t)(st.CommitPublication(cfg, time.Now(), Publication{Base: 4, Revision: rev, Inputs: fp, PublishMeta: PublishMeta{Rollback: 3}})))
	for range 22 {
		check(must[int64](t)(st.Publish(cfg, time.Now())))
	}
}

func TestCatalogUndoRollbackAndLegacyBoundary(t *testing.T) {
	dir := t.TempDir()
	st := open(t, dir)
	if err := st.InitAssistant(); err != nil {
		t.Fatal(err)
	}
	config := func(domains ...string) model.Config {
		l := model.Layer{ID: "subhub-ai-v1"}
		for _, d := range domains {
			l.Overlay.Categories = append(l.Overlay.Categories, model.CategoryOp{Op: "add", Name: d, Target: &model.Target{Kind: "direct"}})
			l.Overlay.Sections = append(l.Overlay.Sections, model.SectionOp{Op: "add", ID: d, Category: d, Rules: []string{`DOMAIN-REGEX,^(?:cdn[0-9]+)\.` + d + `\.test$`}})
		}
		return model.Config{Layers: []model.Layer{l}}
	}
	publish := func(cfg model.Config, m PublishMeta) int64 {
		t.Helper()
		_, base, _ := st.Published()
		_, rev, _ := st.Draft()
		fp := must[string](t)(st.InputsFingerprint())
		return must[int64](t)(st.CommitPublication(cfg, time.Now(), Publication{Base: base, Revision: rev, Inputs: fp, PublishMeta: m}))
	}
	x, xy := config("x"), config("x", "y")
	a := publish(x, PublishMeta{ProposalID: "A"})
	publish(config(), PublishMeta{ProposalID: "remove"})
	b := publish(xy, PublishMeta{ProposalID: "B", Source: "mcp:test"})
	rb := publish(x, PublishMeta{Rollback: a})
	undo := publish(xy, PublishMeta{Undo: rb})
	rows := must[[]PublishedRule](t)(st.PublishedRules(xy, undo))
	if len(rows) != 2 || rows[0].ProposalID != "B" || rows[1].ProposalID != "B" {
		t.Errorf("undo inherited old provenance: %+v", rows)
	}
	// Simulate pre-upgrade history where only x is proven by the retained record.
	must[sql.Result](t)(st.db.Exec(`DELETE FROM versions WHERE version<3; DROP TABLE ai_rule_origins;
 INSERT INTO ai_records(id,kind,at,body) VALUES('B','proposal',1,'{"id":"B","status":"published","version":3,"title":"private","changes":[{"action":"set","domain":"x.test","match":"regex","pattern":"cdn[0-9]+","line":"direct"}]}')`))
	st = open(t, dir)
	rows = must[[]PublishedRule](t)(st.PublishedRules(xy, b))
	if len(rows) != 2 || rows[0].ProposalID != "B" || rows[0].Name != "" || rows[1].ProposalID != "" {
		t.Errorf("unverified legacy origin: %+v", rows)
	}
}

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
