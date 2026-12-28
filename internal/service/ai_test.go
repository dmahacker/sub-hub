package service

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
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

func TestSharedDynamicRefresh(t *testing.T) {
	for _, tc := range []struct {
		name, blocked string
		dynamic       bool
	}{
		{"dynamic", "rr99.ai.example", true},
		{"exact only", "download.ai.example", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := setup(t)
			cfg := e.publishSharedAI(tc.dynamic, 1)
			before := []store.Output{e.output("d1"), e.output("d2"), e.output("d3")}
			e.now = e.now.Add(time.Minute)
			e.web.set("/extra.list", "DOMAIN,"+tc.blocked)
			e.ok(e.RefreshFeed(t.Context(), cfg.Base.URL))
			for _, old := range before {
				retain := old.Device == "d2" || old.Device == "d1" && tc.dynamic
				e.checkSharedRefresh(old, retain)
			}
			e.now = e.now.Add(time.Minute)
			e.web.set("/extra.list", "DOMAIN,recovered.example")
			e.ok(e.RefreshFeed(t.Context(), cfg.Base.URL))
			for _, old := range before {
				if out := e.output(old.Device); out.Error != "" || !out.At.Equal(e.now) || !bytes.Contains(out.Content, []byte("recovered.example")) {
					t.Errorf("%s did not recover: %q", old.Device, out.Error)
				}
			}
		})
	}
}

func (e *env) checkSharedRefresh(old store.Output, retain bool) {
	e.t.Helper()
	if old.Error != "" || !bytes.Contains(old.Content, []byte("original.example")) {
		e.t.Fatal("invalid initial output", old.Device, old.Error)
	}
	out := e.output(old.Device)
	if retain {
		if !strings.Contains(out.Error, "重新审核") || !out.At.Equal(old.At) || out.ETag != old.ETag || !bytes.Equal(out.Content, old.Content) {
			e.t.Errorf("%s did not retain its last good output: %q", old.Device, out.Error)
		}
	} else if out.Error != "" || !out.At.Equal(e.now) || out.ETag == old.ETag {
		e.t.Errorf("independent device %s did not refresh: %q", old.Device, out.Error)
	}
}

func (e *env) publishSharedAI(dynamic bool, blockingDevice int) model.Config {
	e.t.Helper()
	e.web.set("/base.ini", "ruleset=AI,"+e.web.URL+"/ai.list\nruleset=Extra,"+e.web.URL+"/extra.list\nruleset=Rest,[]FINAL")
	e.web.set("/extra.list", "DOMAIN,original.example")
	if dynamic {
		e.publishDynamic()
	} else {
		e.publishAIException()
	}
	cfg, _, err := e.Draft()
	e.ok(err)
	// Only one of the two AI devices treats Extra as a block list.
	cfg.Layers = append(cfg.Layers, model.Layer{ID: "block", Name: "拦截", Overlay: model.Overlay{
		Categories: []model.CategoryOp{{Op: "set", Name: "Extra", Target: &model.Target{Kind: model.ToReject}}},
	}})
	cfg.Devices[1].Layers = []string{"mine", AILayerID}
	d := &cfg.Devices[blockingDevice]
	d.Layers = append(d.Layers, "block")
	cfg.Devices = append(cfg.Devices, model.Device{ID: "d3", Name: "电脑", Format: FormatMihomo})
	e.publish(cfg)
	return cfg
}

func TestSharedDynamicRefreshSwitchesInputsBetweenDevices(t *testing.T) {
	e := setup(t)
	cfg := e.publishSharedAI(true, 0)
	e.now = e.now.Add(time.Minute)
	first, second := e.output("d1"), e.output("d2")
	base := cfg.Base.URL
	feed, err := e.st.Feed(base)
	e.ok(err)
	// renderDevice timestamps the completed output. Swap the cache after d1
	// validates: only d1 blocks this match in the new subscription.
	e.Service.now = func() time.Time {
		e.Service.now = func() time.Time { return e.now }
		feed.Files[e.web.URL+"/extra.list"] = []byte("DOMAIN,rr99.ai.example")
		e.ok(e.st.SaveFeed(base, feed.Files, e.now))
		return e.now
	}
	e.ok(e.Regenerate(t.Context()))
	e.checkSharedRefresh(first, true)
	e.checkSharedRefresh(second, true)
	e.ok(e.RefreshFeed(t.Context(), base))
	for _, id := range []string{"d1", "d2"} {
		if out := e.output(id); out.Error != "" || !out.At.Equal(e.now) {
			t.Errorf("%s did not refresh on stable inputs: %s", id, out.Error)
		}
	}
}

func TestSharedDynamicRefreshRecoversGeoAfterHashWriteFailure(t *testing.T) {
	e := setup(t)
	cfg := e.publishSharedAI(true, 0)
	e.now = e.now.Add(time.Minute)

	db, err := sql.Open("sqlite", filepath.Join(e.data, store.FileName))
	e.ok(err)
	defer func() { e.ok(db.Close()) }()
	_, err = db.Exec(`CREATE TRIGGER fail_geo BEFORE INSERT ON settings WHEN NEW.key LIKE 'geo-input:%' AND NEW.value <> 'null' BEGIN SELECT RAISE(FAIL,'hash write failed'); END`)
	e.ok(err)
	e.web.set("/geo", "changed")
	g := GeoFile{Name: e.geo[0].Name, URL: e.web.URL + "/geo", Type: "DOMAIN", Probe: "example.org"}
	e.ok(os.MkdirAll(e.geoDir, 0700))
	if err := e.refreshGeoFile(t.Context(), g, ""); err == nil || !strings.Contains(err.Error(), "hash write failed") {
		t.Fatal("expected GEO hash write failure", err)
	}
	if _, err := e.st.InputsFingerprint(); err == nil || !e.geoDirty {
		t.Fatal("interrupted GEO update did not invalidate inputs")
	}

	_, err = db.Exec(`DROP TRIGGER fail_geo`)
	e.ok(err)
	e.ok(e.Regenerate(t.Context()))
	if _, err := e.st.InputsFingerprint(); err != nil || e.geoDirty {
		t.Fatal("regeneration did not reconcile GEO inputs", err)
	}
	for _, device := range cfg.Devices {
		if out := e.output(device.ID); out.Error != "" || !out.At.Equal(e.now) {
			t.Errorf("%s did not refresh after GEO recovery: %s", device.ID, out.Error)
		}
	}
}

func TestSharedDynamicExitRetriedAtomically(t *testing.T) {
	for _, exit := range []string{"remove", "reset", "rollback"} {
		t.Run(exit, func(t *testing.T) {
			e := setup(t)
			e.publishSharedAI(true, 0)
			e.now = e.now.Add(time.Minute)
			before := []store.Output{e.output("d1"), e.output("d2")}
			db, err := sql.Open("sqlite", filepath.Join(e.data, store.FileName))
			e.ok(err)
			defer db.Close()
			_, err = db.Exec(`CREATE TRIGGER fail_second BEFORE UPDATE OF content ON devices WHEN NEW.id='d2' BEGIN SELECT RAISE(FAIL,'write failed'); END`)
			e.ok(err)
			cfg, rev, err := e.Draft()
			e.ok(err)
			switch exit {
			case "remove":
				change := routing.Change{Action: "remove", Match: "regex", Domain: "ai.example", Pattern: `rr[0-9]+`}
				next, _, err := routing.Preview(cfg, []string{"d1", "d2"}, []routing.Change{change}, e.AIResolve)
				e.ok(err)
				_, err = e.PublishCandidate(t.Context(), next, before[0].ConfigVersion, rev, store.PublishMeta{Source: "mcp"}, nil)
				e.ok(err)
			case "reset":
				e.ok(e.ResetAILayer(t.Context(), rev))
				e.ok(e.Publish(t.Context(), rev+1))
			case "rollback":
				// Version 4 has only an exact exception and d2 is not opted in.
				e.ok(e.Rollback(t.Context(), 4))
			}
			for attempt := range 2 {
				for _, old := range before {
					out := e.output(old.Device)
					if out.ConfigVersion != old.ConfigVersion || !bytes.Equal(old.Content, out.Content) || !bytes.Contains(out.Content, []byte("DOMAIN-REGEX,")) {
						t.Errorf("attempt %d: %s partially exited at v%d", attempt, old.Device, out.ConfigVersion)
					}
				}
				if attempt == 0 && e.recoverPublication(t.Context()) == nil {
					t.Fatal("retry missed second write failure")
				}
			}
			_, err = db.Exec(`DROP TRIGGER fail_second`)
			e.ok(err)
			e.ok(e.recoverPublication(t.Context()))
			for _, old := range before {
				if out := e.output(old.Device); out.ConfigVersion != old.ConfigVersion+1 || bytes.Contains(out.Content, []byte("DOMAIN-REGEX,")) || out.Error != "" {
					t.Fatalf("%s failed to exit after recovery: v%d %s", old.Device, out.ConfigVersion, out.Error)
				}
			}
		})
	}
}
