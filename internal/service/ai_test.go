package service

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"subhub/internal/model"
	"subhub/internal/routing"
	"subhub/internal/store"
)

func (e *env) publishAIException() {
	e.t.Helper()
	e.ready()
	e.ok(e.PrepareAILayer([]string{"d1"}))
	cfg, _, err := e.Draft()
	e.ok(err)
	cfg.Devices = append(cfg.Devices, model.Device{ID: "d2", Name: "手机", Format: FormatMihomo})
	e.publish(cfg)
	cfg, rev, err := e.Draft()
	e.ok(err)
	candidate, _, err := routing.Preview(cfg, []string{"d1"}, []routing.Change{{Action: "set", Domain: "download.ai.example", Line: "l2"}}, e.AIResolve)
	e.ok(err)
	_, err = e.PublishCandidate(e.t.Context(), candidate, 2, rev, store.PublishMeta{Source: "mcp"}, nil)
	e.ok(err)
	if out := e.output("d1"); out.Error != "" || !bytes.Contains(out.Content, []byte("DOMAIN,download.ai.example,")) {
		e.t.Fatalf("missing approved exception: %s", out.Error)
	}
}

func TestRefreshFeedProtectsAgainstAIBypass(t *testing.T) {
	e := setup(t)
	e.publishAIException()
	good := e.output("d1")
	base := e.config().Base.URL
	for _, ini := range []string{
		"ruleset=REJECT," + e.web.URL + "/ai.list\nruleset=Rest,[]FINAL",
		"ruleset=AI," + e.web.URL + "/ai.list\nruleset=REJECT,[]DOMAIN-KEYWORD,download\nruleset=Rest,[]FINAL",
		"ruleset=AI," + e.web.URL + "/ai.list\nruleset=REJECT,[]IP-CIDR,10.0.0.0/8\nruleset=Rest,[]FINAL",
		"ruleset=AI," + e.web.URL + "/ai.list\nruleset=REJECT,[]FINAL",
	} {
		e.now = e.now.Add(time.Minute)
		if strings.Contains(ini, "REJECT,[]FINAL") {
			e.web.set("/ai.list", "DOMAIN,other.example")
		}
		e.web.set("/base.ini", ini)
		e.ok(e.RefreshFeed(t.Context(), base))
		out := e.output("d1")
		if !strings.Contains(out.Error, "重新审核") || !good.At.Equal(out.At) || good.ETag != out.ETag || !bytes.Equal(good.Content, out.Content) {
			t.Errorf("unsafe exception did not fail closed for %s: %q, %s", ini, out.Error, out.ETag)
		}
		if other := e.output("d2"); other.Error != "" || !other.At.Equal(e.now) {
			t.Fatalf("device without AI did not refresh: %s", other.Error)
		}
	}
	e.web.set("/ai.list", "DOMAIN-SUFFIX,ai.example")
	e.web.set("/base.ini", "ruleset=AI,"+e.web.URL+"/ai.list\nruleset=REJECT,[]DOMAIN,other.example\nruleset=Rest,[]FINAL")
	e.ok(e.RefreshFeed(t.Context(), base))
	if out := e.output("d1"); out.Error != "" || !out.At.Equal(e.now) {
		t.Fatal("unrelated reject prevented recovery", out.Error)
	}
}

func TestResetAILayerRepairsStaleAnchorThroughDraft(t *testing.T) {
	e := setup(t)
	e.publishAIException()
	e.web.set("/base.ini", "ruleset=AI,[]DOMAIN,new.example\nruleset=Rest,[]FINAL")
	e.ok(e.RefreshFeed(t.Context(), e.config().Base.URL))
	live, version, err := e.Published()
	e.ok(err)
	view, err := e.View(live.Devices[0].Layers)
	e.ok(err)
	if len(view.Problems) != 1 || view.Problems[0].Layer != AILayerID {
		t.Fatalf("expected stale AI anchor, got %+v", view.Problems)
	}
	cfg, rev, err := e.Draft()
	e.ok(err)
	reservedLayer(cfg).Overlay = model.Overlay{}
	if _, err := e.SaveDraft(t.Context(), cfg, rev); err == nil {
		t.Fatal("generic editor reset reserved layer")
	}
	if err := e.ResetAILayer(t.Context(), rev-1); err == nil {
		t.Fatal("stale reset confirmation accepted")
	}
	e.ok(e.ResetAILayer(t.Context(), rev))
	draft, next, err := e.Draft()
	e.ok(err)
	if next != rev+1 || len(historyDiff(cfg, draft)) != 0 || !bytes.Contains(e.output("d1").Content, []byte("download.ai.example")) {
		t.Fatal("reset changed more than the draft layer contents")
	}
	if err := e.ResetAILayer(t.Context(), next); err == nil {
		t.Fatal("reset on dirty draft")
	}
	review, err := e.ReviewDraft()
	e.ok(err)
	v, err := e.PublishReviewed(t.Context(), next, review.Stamp)
	e.ok(err)
	if out := e.output("d1"); v != version+1 || out.Error != "" || bytes.Contains(out.Content, []byte("download.ai.example")) {
		t.Fatal(v, out.Error)
	}
	_, _, err = routing.Preview(draft, []string{"d1"}, []routing.Change{{Action: "set", Domain: "new.example", Line: "l2"}}, e.AIResolve)
	e.ok(err)
}

func (e *env) publishDynamic() int64 {
	e.t.Helper()
	e.publishAIException()
	cfg, rev, err := e.Draft()
	e.ok(err)
	cfg.Layers[0].Overlay.Categories = []model.CategoryOp{{Op: "set", Name: "AI", Target: &model.Target{Kind: "line", Line: "l1"}}}
	e.publish(cfg)
	cfg, rev, err = e.Draft()
	e.ok(err)
	change := routing.Change{Action: "set", Match: "regex", Domain: "ai.example", Pattern: `rr[0-9]+`, Line: "direct"}
	next, _, err := routing.Preview(cfg, []string{"d1"}, []routing.Change{change}, e.AIResolve)
	e.ok(err)
	version, err := e.PublishCandidate(e.t.Context(), next, 4, rev, store.PublishMeta{Source: "mcp"}, nil)
	e.ok(err)
	return version
}

func TestDynamicRefresh(t *testing.T) {
	e := setup(t)
	e.publishDynamic()
	good := e.output("d1")
	if good.Error != "" || !bytes.Contains(good.Content, []byte("DOMAIN-REGEX,")) {
		t.Fatal(good.Error, string(good.Content))
	}
	for _, drift := range []string{"DOMAIN,unrelated.example", "DOMAIN-SUFFIX,ai.example"} {
		e.now = e.now.Add(time.Minute)
		e.web.set("/ai.list", drift)
		ini := "ruleset=AI," + e.web.URL + "/ai.list\n"
		if drift == "DOMAIN-SUFFIX,ai.example" {
			ini += "ruleset=REJECT,[]DOMAIN,rr99.ai.example\n"
		}
		e.web.set("/base.ini", ini+"ruleset=Rest,[]FINAL")
		e.ok(e.RefreshFeed(t.Context(), e.config().Base.URL))
		if out := e.output("d1"); !strings.Contains(out.Error, "重新审核") || !good.At.Equal(out.At) || !bytes.Equal(good.Content, out.Content) {
			t.Fatal("stale dynamic output", out.Error)
		}
	}
	_, rev, err := e.Draft()
	e.ok(err)
	e.ok(e.ResetAILayer(t.Context(), rev))
	review, err := e.ReviewDraft()
	e.ok(err)
	_, err = e.PublishReviewed(t.Context(), review.Revision, review.Stamp)
	e.ok(err)
	if out := e.output("d1"); out.Error != "" || bytes.Contains(out.Content, []byte("DOMAIN-REGEX,")) {
		t.Fatal("failed to reset", out.Error)
	}
}
