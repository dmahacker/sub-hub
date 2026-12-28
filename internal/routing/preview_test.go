package routing

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"subhub/internal/model"
	"subhub/internal/rules"
)

const ai = "subhub-ai-v1"
const host = "download.example.org"

func config() model.Config {
	return model.Config{
		Lines: []model.Line{{ID: "fast", Name: "优质线路"}, {ID: "bulk", Name: "经济线路"}}, DefaultLine: "fast",
		Layers:  []model.Layer{{ID: "mine", Name: ai}, {ID: ai, Name: "other"}},
		Devices: []model.Device{{ID: "d", Layers: []string{ai, "mine"}}},
	}
}

func base(sections ...rules.INISection) Resolve {
	return func(cfg model.Config, enabled []string) (rules.Resolved, error) {
		ini := rules.INI{Final: "Rest", Sections: sections, Defaults: map[string]model.Target{
			"Rest": {Kind: "default"}, "Ads": {Kind: "reject"}, "Sites": {Kind: "direct"},
		}}
		in := rules.Input{Base: ini, DefaultLine: cfg.DefaultLine, Lines: cfg.Lines}
		for _, layer := range cfg.Layers {
			if slices.Contains(enabled, layer.ID) {
				in.Layers = append(in.Layers, rules.Layer{ID: layer.ID, Overlay: layer.Overlay})
			}
		}
		return rules.Resolve(in), nil
	}
}

func inline(id, category, text string) rules.INISection {
	r, err := rules.ParseRule(text)
	if err != nil {
		panic(err)
	}
	return rules.INISection{ID: id, Category: category, Inline: &r}
}

func set(domain string) Change { return Change{Action: "set", Domain: domain, Line: "bulk"} }

func encoded(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func preview(t *testing.T, cfg model.Config, resolve Resolve, changes ...Change) (model.Config, Result) {
	t.Helper()
	input := encoded(t, cfg)
	next, result, err := Preview(cfg, []string{"d", "second"}, changes, resolve)
	if err != nil {
		t.Fatal(err)
	}
	if input != encoded(t, cfg) {
		t.Fatal("mutated input")
	}
	for _, layer := range next.Layers {
		if err := rules.CheckOverlay(layer.Overlay); err != nil {
			t.Fatal(err)
		}
	}
	return next, result
}

func deny(t *testing.T, cfg model.Config, resolve Resolve, changes ...Change) {
	t.Helper()
	input := encoded(t, cfg)
	if _, got, err := Preview(cfg, []string{"d", "second"}, changes, resolve); err == nil || strings.Contains(err.Error(), "SECRET") || !reflect.DeepEqual(got, Result{}) {
		t.Fatalf("unsafe preview: %+v, %v", got, err)
	}
	if input != encoded(t, cfg) {
		t.Fatal("failed preview mutated input")
	}
}

func TestPreviewSetRetargetAndRemoveAreLocalAndIndependent(t *testing.T) {
	cfg := config()
	resolve := base(inline("b", "Sites", "DOMAIN-SUFFIX,example.org"))
	next, got := preview(t, cfg, resolve, set("Download.Example.org"), set("another.test"))
	if got.Manual || !slices.Equal(got.Devices, []string{"d"}) || len(got.Routes) != 2 || got.Routes[0] != (Route{Device: "d", Domain: host, Before: "direct", After: "bulk"}) || got.Routes[1].Before != "fast" {
		t.Fatalf("routes %+v", got)
	}
	if !reflect.DeepEqual(next.Layers[0], cfg.Layers[0]) || !reflect.DeepEqual(next.Devices, cfg.Devices) || len(next.Layers[1].Overlay.Sections) != 2 {
		t.Fatal("edited outside AI layer or missing groups")
	}
	for _, d := range got.Diff {
		if !strings.HasPrefix(d, "+") {
			t.Fatalf("set invented deletion: %s", d)
		}
	}
	if !strings.Contains(strings.Join(got.Diff, " "), "DOMAIN,"+host) {
		t.Fatalf("missing actual diff: %v", got.Diff)
	}
	r, _ := resolve(next, cfg.Devices[0].Layers)
	if rules.Match(r, "sub."+host).Target.Kind != "direct" {
		t.Fatal("not exact")
	}
	changed, result := preview(t, next, resolve, Change{Action: "set", Domain: host, Line: "direct"})
	if result.Routes[0].Before != "bulk" || result.Routes[0].After != "direct" || len(changed.Layers[1].Overlay.Categories) != 2 {
		t.Fatal(result)
	}
	removed, result := preview(t, changed, resolve, Change{Action: "remove", Domain: host})
	only, _ := preview(t, cfg, resolve, set("another.test"))
	if !reflect.DeepEqual(removed, only) || result.Manual || !strings.Contains(strings.Join(result.Diff, " "), "DOMAIN,"+host) {
		t.Fatal("dependent operations not removed together", result)
	}
	deny(t, cfg, resolve, Change{Action: "remove", Domain: host})
	deny(t, next, resolve, set(host))
}

func TestPreviewRejectsInvalidChanges(t *testing.T) {
	cfg := config()
	for _, domain := range []string{"", "*", "*.example.org", "example.org,no-resolve", ".test", "bad..test", "-bad.test", "https://example.org", "127.0.0.1", "::1", "foo\n.test", strings.Repeat("x", 64) + ".test"} {
		deny(t, cfg, base(), set(domain))
	}
	for _, line := range []string{"", "unknown", "default", "reject"} {
		deny(t, cfg, base(), Change{Action: "set", Domain: host, Line: line})
	}
	deny(t, cfg, base())
	deny(t, cfg, base(), set(host), set(strings.ToUpper(host)))
	deny(t, cfg, base(), Change{Action: "set", Domain: host, Line: "bulk", Before: "arbitrary"})
	deny(t, cfg, base(), Change{Action: "overlay", Domain: host, Line: "bulk"})
	cfg.Layers[1].Feed = &model.Feed{URL: "SECRET"}
	deny(t, cfg, base(), set(host))
	cfg.Layers = cfg.Layers[:1]
	deny(t, cfg, base(), set(host))
}

func TestPreviewChecksSharedDeviceCoverageBeforeResolving(t *testing.T) {
	cfg := config()
	cfg.Devices = append(cfg.Devices, model.Device{ID: "second", Name: "SECRET", Layers: []string{ai}}, model.Device{ID: "unrelated"})
	for _, allowed := range [][]string{nil, {}, {"d"}} {
		_, _, err := Preview(cfg, allowed, []Change{set(host)}, func(model.Config, []string) (rules.Resolved, error) {
			t.Fatal("called resolver outside permitted scope")
			return rules.Resolved{}, nil
		})
		if err == nil || strings.Contains(err.Error(), "second") || strings.Contains(err.Error(), "SECRET") {
			t.Fatalf("unsafe scope error: %v", err)
		}
	}
	cfg.Layers[0].Overlay.Categories = []model.CategoryOp{{Op: "set", Name: "Rest", Target: &model.Target{Kind: "direct"}}}
	_, got := preview(t, cfg, base(), set(host))
	if !got.Manual || !strings.Contains(strings.Join(got.Warnings, " "), "FINAL") || !slices.Equal(got.Devices, []string{"d", "second"}) || len(got.Routes) != 2 || got.Routes[0].Before != "direct" || got.Routes[1].Before != "fast" {
		t.Fatalf("per-device routes: %+v", got)
	}
	deny(t, cfg, func(c model.Config, enabled []string) (rules.Resolved, error) {
		if !slices.Contains(enabled, "mine") && len(c.Layers[1].Overlay.Sections) != 0 {
			return rules.Resolved{}, errors.New("SECRET")
		}
		return base()(c, enabled)
	}, set(host))
}

func TestPreviewProtectsManualOriginTargetOrderAndLaterMatches(t *testing.T) {
	resolve := base(inline("first", "Sites", "DOMAIN-SUFFIX,example.org"), inline("other", "Sites", "DOMAIN,other.test"))
	for _, o := range []model.Overlay{
		{Categories: []model.CategoryOp{{Op: "set", Name: "Sites", Target: &model.Target{Kind: "line", Line: "fast"}}}},
		{Sections: []model.SectionOp{{Op: "move", ID: "first", After: "other"}}},
		{Sections: []model.SectionOp{{Op: "add", ID: "manual", Category: "Sites", Rules: []string{"DOMAIN," + host}}}},
		{Rules: []model.RuleOp{{Op: "add", Section: "first", Rule: "DOMAIN," + host, Position: "start"}}},
	} {
		cfg := config()
		cfg.Layers[0].Overlay = o
		next, got := preview(t, cfg, resolve, set(host))
		if !got.Manual || !reflect.DeepEqual(next.Layers[0], cfg.Layers[0]) || !strings.Contains(strings.Join(got.Warnings, " "), "DOMAIN") {
			t.Fatalf("manual precedence not disclosed %+v", got)
		}
		deny(t, cfg, resolve, set(host), set("other.example.net"))
	}
}

func TestPreviewRejectsBypassAndMarksUncertainPrefixes(t *testing.T) {
	for _, text := range []string{"IP-CIDR,192.0.2.0/24,no-resolve", "SRC-IP-CIDR,10.0.0.0/8", "GEOIP,CN", "GEOSITE,cn", "PROCESS-NAME,SECRET", `DOMAIN-REGEX,^unrelated$`, `DOMAIN-REGEX,^d{1, 2}ownload\.`, "DST-PORT,443", "SRC-PORT,443", "IP-ASN,1"} {
		before := inline("ip", "Sites", text)
		_, result := preview(t, config(), base(before, inline("match", "Sites", "DOMAIN,"+host)), set(host))
		if !result.Routes[0].Uncertain || strings.Contains(encoded(t, result), "SECRET") {
			t.Fatalf("prefix %s: %+v", text, result)
		}
		before.Category = "Ads"
		deny(t, config(), base(inline("earlier", "Sites", "DOMAIN,"+host), before), set(host))
	}
	for _, text := range []string{"DOMAIN," + host, "DOMAIN-SUFFIX,example.org", "DOMAIN-KEYWORD,down"} {
		deny(t, config(), base(inline("b", "Ads", text)), set(host))
		deny(t, config(), base(inline("earlier", "Sites", "DOMAIN,"+host), inline("b", "Ads", text)), set(host))
	}
	cfg := config()
	cfg.Layers[0].Overlay.Categories = []model.CategoryOp{{Op: "set", Name: "Rest", Target: &model.Target{Kind: "reject"}}}
	deny(t, cfg, base(), set(host))
}

func TestPreviewRegexIsNeverADefiniteHitOrMiss(t *testing.T) {
	// Mihomo trims each comma-delimited field (including inside a quantifier)
	// and uses regexp2. Successful Go regexp compilation cannot prove a miss.
	for _, text := range []string{`DOMAIN-REGEX,^d{1, 2}ownload\.`, `DOMAIN-REGEX,^download\.`, `DOMAIN-REGEX,^(?=download)`} {
		t.Run(text, func(t *testing.T) {
			block := inline("regex", "Ads", text)
			first := inline("first", "Sites", "DOMAIN,"+host)
			deny(t, config(), base(first, block), set(host))
			resolve := base(block, first)
			next, got := preview(t, config(), resolve, set(host))
			r, err := resolve(next, next.Devices[0].Layers)
			if err != nil || r.Sections[0].ID != "regex" || !got.Routes[0].Uncertain {
				t.Fatalf("regex prefix must retain precedence and uncertainty: %+v %v", got, err)
			}
		})
	}
}

func TestPreviewAfterPartialAcceptance(t *testing.T) {
	resolve := base(inline("base", "Sites", "DOMAIN-SUFFIX,example.org"))
	first, second := set(host), set("next.example.org")
	all, _ := preview(t, config(), resolve, first, second)
	part, _ := preview(t, config(), resolve, first)
	remaining, _ := preview(t, part, resolve, second)
	if !reflect.DeepEqual(all, remaining) {
		t.Fatal("remaining change depended on published group")
	}
	cfg := config()
	cfg.Layers[0].Overlay.Categories = []model.CategoryOp{{Op: "set", Name: "Rest", Target: &model.Target{Kind: "direct"}}}
	next, got := preview(t, cfg, base(), first)
	if !got.Manual {
		t.Fatal("bypassed manual FINAL")
	}
	_, got = preview(t, next, base(), Change{Action: "remove", Domain: host})
	if !got.Manual {
		t.Fatal("manual FINAL restored without approval")
	}
	deny(t, cfg, base(), first, second)
}
