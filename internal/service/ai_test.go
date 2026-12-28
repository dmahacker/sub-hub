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
