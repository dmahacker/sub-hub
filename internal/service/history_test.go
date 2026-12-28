package service

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"subhub/internal/model"
	"subhub/internal/store"
)

func historyRules(rules ...string) model.Config {
	return model.Config{Layers: []model.Layer{{ID: "mine", Name: "我的规则", Overlay: model.Overlay{Sections: []model.SectionOp{{ID: "own:1", Op: "add", Category: "AI", Rules: rules}}}}}}
}

func TestHistoryDiff(t *testing.T) {
	a, b := historyRules("a", "a", "b", "c"), historyRules("b", "a", "c")
	a.Base.URL = "https://secret/base"
	b.Base.URL = "https://secret/new"
	b.Layers[0].Overlay.Rules = []model.RuleOp{{Op: "add", Section: "https://secret/file#1", Rule: "DOMAIN,ok.example"}}
	b.Test.Interval = 10
	b.KnownCategories = []string{"ignored"}
	b.Devices = []model.Device{}
	diff := historyDiff(a, b)
	raw, _ := json.Marshal(diff)
	for _, s := range []string{"move", "remove", "add", "modify", "ok.example"} {
		if !strings.Contains(string(raw), s) {
			t.Errorf("missing %q in %s", s, raw)
		}
	}
	for _, s := range []string{"secret", "ignored", "devices"} {
		if strings.Contains(string(raw), s) {
			t.Errorf("leaked %q in %s", s, raw)
		}
	}
	if dirty(model.Config{Lines: []model.Line{{Sources: nil}}}, 1, model.Config{Lines: []model.Line{{Sources: []string{}}}}, 1) {
		t.Error("empty and nil lists differ")
	}
}

func TestHistoryUndo(t *testing.T) {
	a, b, c := historyRules("a", "b"), historyRules("a2", "b"), historyRules("a2", "b2")
	a.Test.Interval = 100
	b.Test.Interval = 200
	c.Test.Interval = 200
	c.Test.Tolerance = 75
	got, err := undoConfig(a, b, c)
	if err != nil || !slices.Equal(got.Layers[0].Overlay.Sections[0].Rules, []string{"a", "b2"}) || got.Test.Interval != 100 || got.Test.Tolerance != 75 {
		t.Fatal(got, err)
	}
	c.Test.Interval = 250
	if _, err := undoConfig(a, b, c); err == nil {
		t.Error("same field overwritten")
	}
	for _, tc := range []struct{ a, b, c []string }{
		{[]string{"a"}, []string{"b"}, []string{"c"}},
		{[]string{"a"}, []string{"a", "a"}, []string{"a", "a", "c"}},
		{[]string{"x", "y", "z"}, []string{"y", "x", "z"}, []string{"y", "z", "x"}},
	} {
		if _, err := undoConfig(historyRules(tc.a...), historyRules(tc.b...), historyRules(tc.c...)); err == nil {
			t.Error("conflict missed", tc)
		}
	}
}

func TestHistoryPublishAndRetry(t *testing.T) {
	e := setup(t)
	e.ready()
	cfg := e.config()
	cfg.Layers = historyRules("DOMAIN,a.example").Layers
	e.publish(cfg)
	cfg.Layers = historyRules("DOMAIN,b.example").Layers
	e.publish(cfg)
	cfg.Layers = historyRules("DOMAIN,b.example", "DOMAIN,c.example").Layers
	e.publish(cfg)
	preview, err := e.HistoryPreview(t.Context(), "undo", 3)
	e.ok(err)
	if preview.Stamp == "" || len(preview.Diff) == 0 || preview.Base != 4 {
		t.Fatal(preview)
	}
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			v, err := e.ConfirmHistory(t.Context(), "undo", 3, preview.Stamp)
			if err != nil || v != 5 {
				t.Error(v, err)
			}
		})
	}
	wg.Wait()
	live, v, err := e.Published()
	e.ok(err)
	if v != 5 || !slices.Equal(live.Layers[0].Overlay.Sections[0].Rules, []string{"DOMAIN,a.example", "DOMAIN,c.example"}) {
		t.Fatal(live, v)
	}
	h, err := e.History()
	e.ok(err)
	if h[0].Undo != 3 || h[0].Parent != 4 || h[0].Approver == "" {
		t.Fatal(h)
	}
	p, err := e.HistoryPreview(t.Context(), "rollback", 1)
	e.ok(err)
	e.ok(e.st.SaveFeed("other", nil, e.now))
	if _, err := e.ConfirmHistory(t.Context(), "rollback", 1, p.Stamp); err == nil {
		t.Fatal("accepted stale cache")
	}
	p, err = e.HistoryPreview(t.Context(), "rollback", 1)
	e.ok(err)
	e.save(cfg)
	if _, err := e.ConfirmHistory(t.Context(), "rollback", 1, p.Stamp); err == nil {
		t.Fatal("discarded dirty draft")
	}
	if err := e.Rollback(t.Context(), 1); err == nil {
		t.Fatal("legacy rollback discarded draft")
	}
	if _, err := e.HistoryPreview(t.Context(), "undo", 2); err == nil {
		t.Error("dirty draft")
	}
}

func TestPublishCandidateGuard(t *testing.T) {
	e := setup(t)
	e.ready()
	cfg, rev, err := e.Draft()
	e.ok(err)
	cfg.Test.Interval++
	meta := store.PublishMeta{Source: "mcp", Title: "更改", ProposalID: "p"}
	failure := errors.New("guard failed")
	_, err = e.PublishCandidate(t.Context(), cfg, 1, rev, meta, func(tx *sql.Tx, v int64) error {
		if _, err := tx.Exec(`INSERT INTO settings VALUES('guard','true')`); err != nil {
			return err
		}
		return failure
	})
	if !errors.Is(err, failure) {
		t.Fatal(err)
	}
	var b bool
	if ok, _ := e.st.Setting("guard", &b); ok {
		t.Fatal("guard leaked")
	}
	if st, _ := e.Status(); st.Revision != rev || st.Version != 1 || st.Dirty {
		t.Fatal(st)
	}
	v, err := e.PublishCandidate(t.Context(), cfg, 1, rev, meta, nil)
	e.ok(err)
	if v != 2 {
		t.Fatal(v)
	}
	h, err := e.History()
	e.ok(err)
	if h[0].ProposalID != "p" || h[0].Source != "mcp" {
		t.Fatal(h)
	}
	cfg.Test.Interval++
	e.save(cfg)
	_, rev, err = e.Draft()
	e.ok(err)
	if _, err := e.PublishCandidate(t.Context(), e.config(), 2, rev, meta, nil); err == nil {
		t.Fatal("published dirty draft")
	}
}

func TestHistoryProtectAILayer(t *testing.T) {
	e := setup(t)
	e.ready()
	cfg, rev, err := e.Draft()
	e.ok(err)
	cfg.Layers = append(cfg.Layers, model.Layer{ID: "subhub-ai-v1", Name: "AI"})
	if _, err = e.SaveDraft(t.Context(), cfg, rev); err == nil {
		t.Fatal("forged AI layer")
	}
	rev, err = e.st.SaveDraft(cfg, rev)
	e.ok(err)
	cfg.Devices[0].Layers = append(cfg.Devices[0].Layers, "subhub-ai-v1")
	rev, err = e.SaveDraft(t.Context(), cfg, rev)
	e.ok(err)
	cfg.Layers[1].Name = "mine"
	if _, err = e.SaveDraft(t.Context(), cfg, rev); err == nil {
		t.Fatal("edited AI layer")
	}
	cfg.Layers = cfg.Layers[:1]
	cfg.Devices[0].Layers = nil
	if _, err = e.SaveDraft(t.Context(), cfg, rev); err == nil {
		t.Fatal("deleted AI layer")
	}
	if err := e.DiscardDraft(rev - 1); !errors.Is(err, store.ErrConflict) {
		t.Fatal(err)
	}
	e.ok(e.DiscardDraft(rev))
	if status, err := e.Status(); err != nil || status.Dirty || status.Version != 1 || status.Revision != rev+1 {
		t.Fatal(status, err)
	}
}

func TestHistoryManualReview(t *testing.T) {
	e := setup(t)
	e.ready()
	cfg := e.config()
	cfg.Test.Interval++
	e.save(cfg)
	review, err := e.ReviewDraft()
	e.ok(err)
	e.ok(e.st.SaveFeed("other", nil, e.now))
	if _, err := e.PublishReviewed(t.Context(), review.Revision, review.Stamp); err == nil {
		t.Fatal("stale inputs")
	}
	review, err = e.ReviewDraft()
	e.ok(err)
	for range 2 {
		v, err := e.PublishReviewed(t.Context(), review.Revision, review.Stamp)
		e.ok(err)
		if v != 2 {
			t.Fatal(v)
		}
	}
	if err := e.Publish(t.Context(), review.Revision); err != nil {
		t.Fatal(err)
	}
	if st, _ := e.Status(); st.Version != 2 || st.Dirty {
		t.Fatal(st)
	}
}

func TestHistoryDependencyAndRecovery(t *testing.T) {
	e := setup(t)
	e.ready()
	before := e.output("d1")
	cfg := e.config()
	cfg.DefaultLine = "l2"
	version, err := e.st.Publish(cfg, e.now)
	e.ok(err)
	status, err := e.Status()
	e.ok(err)
	if status.Devices[0].Error == "" || !status.Devices[0].Ready {
		t.Fatal(status)
	}
	e.ok(e.recoverPublication(t.Context()))
	if out := e.output("d1"); out.ConfigVersion != version || out.ETag == before.ETag {
		t.Fatal(out.ConfigVersion)
	}
	if _, err := e.HistoryPreview(t.Context(), "rollback", version); err == nil {
		t.Error("no-op rollback")
	}
	e.ok(e.st.DeleteSource("a"))
	if _, err := e.HistoryPreview(t.Context(), "rollback", 1); err == nil || !strings.Contains(err.Error(), "机场") {
		t.Fatal(err)
	}
	if diff, err := e.CompareHistory(1, version); err != nil || len(diff) == 0 {
		t.Fatal(diff, err)
	}
	for range 19 {
		_, err := e.st.Publish(cfg, e.now)
		e.ok(err)
	}
	if _, err := e.HistoryPreview(t.Context(), "undo", 2); err == nil || !strings.Contains(err.Error(), "父版本") {
		t.Fatal(err)
	}
	if diff, err := e.CompareHistory(0, 2); err != nil || len(diff) == 0 {
		t.Fatal(diff, err)
	}
}

func TestUndoRuleContext(t *testing.T) {
	a, b, c := historyRules("a", "other"), historyRules("b", "other"), historyRules("b", "other", "a")
	if _, err := undoConfig(a, b, c); err == nil {
		t.Fatal("reintroduced a duplicate")
	}
	a, b, c = historyRules("x", "z"), historyRules("x", "y", "z"), historyRules("y", "x", "z")
	if _, err := undoConfig(a, b, c); err == nil {
		t.Fatal("discarded a later move")
	}
	a, b, c = historyRules("x", "y", "z"), historyRules("y", "x", "z"), historyRules("y", "x", "z", "w")
	got, err := undoConfig(a, b, c)
	if err != nil || !slices.Equal(got.Layers[0].Overlay.Sections[0].Rules, []string{"x", "y", "z", "w"}) {
		t.Fatal(got, err)
	}
}

func TestHistoryLaterEditBackToTargetIsStillAConflict(t *testing.T) {
	e := setup(t)
	e.ready()
	cfg := e.config()
	for _, interval := range []int{400, 500, 400} {
		cfg.Test.Interval = interval
		e.publish(cfg)
	}
	if _, err := e.HistoryPreview(t.Context(), "undo", 2); err == nil || !strings.Contains(err.Error(), "冲突") {
		t.Fatal(err)
	}
}

func TestHistorySectionMoveAndCategoryTarget(t *testing.T) {
	a, b, c := historyRules("a"), historyRules("a"), historyRules("a")
	for _, cfg := range []*model.Config{&a, &b, &c} {
		cfg.Layers[0].Overlay.Categories = []model.CategoryOp{{Op: "set", Name: "AI", Target: &model.Target{Kind: "line", Line: "l2"}}}
	}
	a.Layers[0].Overlay.Categories[0].Target.Line = "l1"
	b.Layers[0].Overlay.Sections[0].Before = "own:other"
	c.Layers[0].Overlay.Sections[0].Before = "own:other"
	c.Layers[0].Name = "renamed"
	diff := historyDiff(a, b)
	if !slices.ContainsFunc(diff, func(row HistoryChange) bool { return row.Kind == "move" }) {
		t.Fatal(diff)
	}
	got, err := undoConfig(a, b, c)
	if err != nil || got.Layers[0].Name != "renamed" || got.Layers[0].Overlay.Categories[0].Target.Line != "l1" || got.Layers[0].Overlay.Sections[0].Before != "" {
		t.Fatal(got, err)
	}
	c.Layers[0].Overlay.Categories[0].Target.Line = "l3"
	if _, err := undoConfig(a, b, c); err == nil {
		t.Error("overwrote a later category target")
	}
}
