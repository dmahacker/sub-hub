package routing

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"subhub/internal/model"
	"subhub/internal/rules"
)

func dynamicConfig() model.Config {
	cfg := config()
	cfg.Devices[0].Format = "mihomo"
	return cfg
}

func TestDynamicLifecycle(t *testing.T) {
	resolve := base(inline("SECRET", "Sites", "DOMAIN-SUFFIX,example.org"))
	for _, c := range []Change{
		{Action: "set", Match: "suffix", Domain: "Example.org", Line: "bulk"},
		{Action: "set", Match: "keyword", Domain: "Example.org", Pattern: "down", Line: "bulk"},
		{Action: "set", Match: "regex", Domain: "Example.org", Pattern: "down[a-z]+", Line: "bulk"},
	} {
		t.Run(c.Match, func(t *testing.T) {
			cfg := dynamicConfig()
			p, err := ParsePattern(c)
			if err != nil {
				t.Fatal(err)
			}
			next, result := preview(t, cfg, resolve, c)
			sec := next.Layers[1].Overlay.Sections[0]
			if !result.Manual || len(result.Routes) != 0 || sec.Before != "SECRET" || sec.Rules[0] != p.Rule().String() || strings.Contains(encoded(t, result), "SECRET") {
				t.Fatalf("bad static preview: %+v %+v", sec, result)
			}
			_, admin, err := AdminPreview(cfg, []string{"d"}, []Change{c}, resolve)
			if err != nil || !strings.Contains(strings.Join(admin.Diff, " "), "第 1 段 "+p.Rule().String()+" → bulk") {
				t.Fatal(admin.Diff, err)
			}
			view, err := View(next, []string{"d"}, resolve)
			if err != nil {
				t.Fatal(err)
			}
			why, err := Explain(next, "d", host, resolve)
			if err != nil {
				t.Fatal(err)
			}
			for _, v := range []any{view, why} {
				data := encoded(t, v)
				if !strings.Contains(data, `"match":"`+c.Match+`"`) || !strings.Contains(data, `"line":"bulk"`) || strings.Contains(data, "SECRET") || strings.Contains(data, `"uncertain":true`) || c.Pattern != "" && !strings.Contains(data, c.Pattern) {
					t.Fatal(data)
				}
			}
			c.Domain = "example.org"
			deny(t, next, resolve, c)
			deny(t, cfg, resolve, set(host), c)
			deny(t, cfg, resolve, c, Change{Action: "set", Match: "suffix", Domain: "cdn.example.org", Line: "direct"})
			deny(t, cfg, resolve, c, Change{Action: "manual_remove", Domain: host})
			c.Line = "direct"
			updated, _ := preview(t, next, resolve, c)
			if !reflect.DeepEqual(updated.Layers[1].Overlay.Sections, next.Layers[1].Overlay.Sections) {
				t.Fatal("retarget moved scope")
			}
			exact, _ := preview(t, updated, resolve, set(host))
			if first := exact.Layers[1].Overlay.Sections[0]; first.ID != ref("ai-rule", host) || first.Category != ref("AI", host) || first.Before != "SECRET" {
				t.Fatalf("dependent exact: %+v", first)
			}
			c.Action, c.Line = "remove", ""
			removed, _ := preview(t, exact, resolve, c)
			only, _ := preview(t, cfg, resolve, set(host))
			if !reflect.DeepEqual(removed, only) {
				t.Fatal("removing dynamic touched legacy exact")
			}
			deny(t, removed, resolve, c)
		})
	}
}

func TestDynamicSafety(t *testing.T) {
	c := Change{Action: "set", Match: "regex", Domain: "example.org", Pattern: `r[0-9]+`, Line: "bulk"}
	anchor := inline("source", "Sites", "DOMAIN-SUFFIX,example.org")
	cfg := dynamicConfig()
	deny(t, cfg, base(), c)
	deny(t, cfg, base(inline("source", "Rest", "DOMAIN-SUFFIX,example.org")), c)
	for _, text := range []string{"DOMAIN,r999.example.org", "DOMAIN-SUFFIX,node.example.org", "DOMAIN-SUFFIX,org", "DOMAIN-KEYWORD,foo", "DOMAIN-REGEX,^SECRET$", "GEOIP,CN"} {
		deny(t, cfg, base(anchor, inline("later", "Ads", text)), c)
	}
	preview(t, cfg, base(anchor, inline("other", "Ads", "DOMAIN,unmatched.example.org"), inline("similar", "Ads", "DOMAIN-SUFFIX,notexample.org")), c)
	// A stale legacy exact must still be checked, even outside the new pattern.
	legacy, _ := preview(t, cfg, base(anchor), set(host))
	deny(t, legacy, base(anchor, inline("later", "Ads", "DOMAIN,"+host)), c)
	cfg.Devices = append(cfg.Devices, model.Device{ID: "second", Format: "mihomo", Layers: []string{ai}})
	cfg.Layers[0].Overlay.Categories = []model.CategoryOp{{Op: "set", Name: "Sites", Target: &model.Target{Kind: "line", Line: "fast"}}}
	next, result, err := Preview(cfg, []string{"d"}, []Change{c}, nil)
	if err == nil || strings.Contains(err.Error(), "second") || !reflect.DeepEqual(next, model.Config{}) || !reflect.DeepEqual(result, Result{}) {
		t.Fatal("partial or leaking preview")
	}
	for _, sameID := range []bool{true, false} {
		deny(t, cfg, func(cfg model.Config, enabled []string) (rules.Resolved, error) {
			r, err := base(anchor)(cfg, enabled)
			if !slices.Contains(enabled, "mine") {
				if sameID {
					r.Sections[0].Origin = "different"
				} else {
					r.Sections[0].ID = "different"
				}
			}
			return r, err
		}, c)
	}
	preview(t, cfg, base(anchor), c)
	cfg.Devices[1].Format = "unsupported"
	deny(t, cfg, base(anchor), c)
}

func TestDynamicInvalidExactReject(t *testing.T) {
	cfg := dynamicConfig()
	change := Change{Action: "set", Match: "suffix", Domain: "example.org", Line: "bulk"}
	anchor := inline("source", "Sites", "DOMAIN-SUFFIX,example.org")
	withReject := base(anchor, inline("later", "Ads", "DOMAIN,_service.example.org"))
	next, _ := preview(t, cfg, base(anchor), change)
	resolved, err := withReject(next, next.Devices[0].Layers)
	if err != nil {
		t.Fatal(err)
	}
	if CheckExceptions(next.Layers[1].Overlay, resolved) == nil {
		t.Error("refresh treated a non-DNS exact condition as disjoint")
	}
	deny(t, cfg, withReject, change)
}

func TestDynamicRoutesAndConflicts(t *testing.T) {
	c := Change{Action: "set", Match: "regex", Domain: "example.org", Pattern: `r[0-9]+`, Line: "direct"}
	cfg := dynamicConfig()
	cfg.Devices = append(cfg.Devices, model.Device{ID: "second", Format: "mihomo", Layers: []string{ai}})
	cfg.Layers[0].Overlay.Categories = []model.CategoryOp{{Op: "set", Name: "Sites", Target: &model.Target{Kind: "line", Line: "fast"}}}
	cfg.Layers[0].Overlay.Rules = []model.RuleOp{{Op: "add", Section: "source", Rule: "DOMAIN,r2.example.org", Position: "start"}}
	p, _ := ParsePattern(c)
	resolve := base(inline("early", "Sites", "DOMAIN,r1.example.org"), inline("SECRET", "Sites", p.Rule().String()), inline("source", "Sites", "DOMAIN-SUFFIX,example.org"))
	next, got := preview(t, cfg, resolve, c)
	if scope, ok := got.DynamicPattern(); !ok || scope.Rule() != p.Rule() {
		t.Fatal(scope, ok)
	}
	for _, tc := range []Route{
		{Device: "d", Domain: "r1.example.org", Before: "fast", After: "fast", Shadowed: true},
		{Device: "d", Domain: "r2.example.org", Before: "fast", After: "direct", Uncertain: true},
		{Device: "second", Domain: "r2.example.org", Before: "direct", After: "direct", Uncertain: true},
	} {
		if route, ok := got.RouteFor(tc.Device, strings.ToUpper(tc.Domain)); !ok || route != tc {
			t.Fatal(route, ok)
		}
	}
	if _, ok := got.RouteFor("other", "r2.example.org"); ok {
		t.Fatal("exposed unrelated device")
	}
	if _, ok := got.RouteFor("d", "other.example.org"); ok {
		t.Fatal("out of scope")
	}
	if len(got.Conflicts) == 0 || strings.Contains(encoded(t, got), "SECRET") || !strings.Contains(encoded(t, got.Conflicts), "rule-") {
		t.Fatal(got.Conflicts)
	}
	_, admin, err := AdminPreview(cfg, []string{"d", "second"}, []Change{c}, resolve)
	if err != nil || !slices.ContainsFunc(admin.Conflicts, func(x Conflict) bool {
		return x.Kind != "" && x.Rule == "DOMAIN,r2.example.org" && x.Device == "d" && x.Line == "fast" && strings.Contains(x.Detail, "第 3 段第 1 条")
	}) {
		t.Fatal(admin.Conflicts, err)
	}
	c.Action, c.Line = "remove", ""
	_, removed := preview(t, next, resolve, c)
	if route, ok := removed.RouteFor("d", "r1.example.org"); !ok || !route.Shadowed {
		t.Fatal(route)
	}
	if route, ok := removed.RouteFor("d", "r2.example.org"); !ok || route.Shadowed || route.Before != "direct" || route.After != "fast" {
		t.Fatal(route)
	}
}

func TestDynamicExternalAnchorConflicts(t *testing.T) {
	c := Change{Action: "set", Match: "suffix", Domain: "example.org", Line: "bulk"}
	resolve := func(cfg model.Config, enabled []string) (rules.Resolved, error) {
		r, err := base(inline("source", "Sites", "DOMAIN-SUFFIX,example.org"))(cfg, enabled)
		anchor := &r.Sections[len(r.Sections)-1]
		anchor.Rules = append(anchor.Rules, rules.Rule{Type: "DOMAIN", Value: host}, rules.Rule{Type: "DOMAIN-SUFFIX", Value: "sub.example.org"}, rules.Rule{Type: "DOMAIN-REGEX", Value: "^SECRET$"}, rules.Rule{Type: "DOMAIN", Value: "elsewhere.test"})
		return r, err
	}
	_, result := preview(t, dynamicConfig(), resolve, c)
	if len(result.Conflicts) != 3 || len(result.Warnings) != 3 || strings.Contains(encoded(t, result), "SECRET") || strings.Contains(encoded(t, result), host) {
		t.Fatal(result)
	}
	for i, conflict := range result.Conflicts {
		if conflict.Uncertain != (i == 2) {
			t.Errorf("incorrect uncertainty for %s", conflict.Rule)
		}
		if conflict.Detail != result.Warnings[i] {
			t.Fatal("inconsistent conflict detail")
		}
	}
}

func TestDynamicDifferentIdentitiesCoexist(t *testing.T) {
	resolve := base(inline("anchor", "Sites", "DOMAIN-SUFFIX,example.org"))
	first := Change{Action: "set", Match: "regex", Domain: "example.org", Pattern: "down", Line: "bulk"}
	second := first
	second.Match = "keyword"
	cfg, _ := preview(t, dynamicConfig(), resolve, first)
	both, _ := preview(t, cfg, resolve, second)
	r, err := resolve(both, both.Devices[0].Layers)
	if err != nil {
		t.Fatal(err)
	}
	r.Sections[0], r.Sections[1] = r.Sections[1], r.Sections[0]
	if CheckExceptions(both.Layers[1].Overlay, r) == nil {
		t.Error("accepted reordered rules at shared anchor")
	}
	second.Action, second.Line = "remove", ""
	again, _ := preview(t, both, resolve, second)
	if !reflect.DeepEqual(again, cfg) {
		t.Fatal("deleted unrelated identity")
	}
}

func TestDynamicConflictLimit(t *testing.T) {
	cfg := dynamicConfig()
	resolve := base(inline("source", "Sites", "DOMAIN-SUFFIX,example.org"))
	change := Change{Action: "set", Match: "suffix", Domain: "example.org", Line: "bulk"}
	for range 255 {
		cfg.Layers[0].Overlay.Rules = append(cfg.Layers[0].Overlay.Rules, model.RuleOp{Op: "add", Section: "source", Rule: "DOMAIN," + host})
	}
	_, result := preview(t, cfg, resolve, change)
	if len(result.Conflicts) != 256 {
		t.Fatal(len(result.Conflicts))
	}
	cfg.Layers[0].Overlay.Rules = append(cfg.Layers[0].Overlay.Rules, cfg.Layers[0].Overlay.Rules[0])
	deny(t, cfg, resolve, change)
}

func TestDynamicRefreshIsolation(t *testing.T) {
	resolve := base(inline("anchor", "Sites", "DOMAIN-SUFFIX,example.org"))
	change := Change{Action: "set", Match: "keyword", Pattern: "down", Domain: "example.org", Line: "bulk"}
	for i, mutate := range []func(*model.Overlay, *rules.Resolved){
		func(o *model.Overlay, r *rules.Resolved) { r.Sections[1].Origin = "swapped" },
		func(o *model.Overlay, r *rules.Resolved) { *o = model.Overlay{} },
		func(o *model.Overlay, r *rules.Resolved) {
			r.Problems = append(r.Problems, rules.Problem{Layer: LayerID, Object: o.Sections[0].ID})
		},
		func(o *model.Overlay, r *rules.Resolved) {
			r.Sections = append(r.Sections, rules.Section{ID: "extra", Origin: LayerID, Category: "Sites", Rules: []rules.Rule{{Type: "DOMAIN-REGEX", Value: ".*"}}})
		},
		func(o *model.Overlay, r *rules.Resolved) { r.Sections = append(r.Sections, r.Sections[1]) },
		func(o *model.Overlay, r *rules.Resolved) { r.Categories = append(r.Categories, r.Categories[0]) },
		func(o *model.Overlay, r *rules.Resolved) {
			r.Categories = append(r.Categories, rules.Category{Name: "extra", Origin: LayerID, Target: model.Target{Kind: "direct"}})
		},
		func(o *model.Overlay, r *rules.Resolved) { r.Sections[1].Rules[0].Origin = LayerID },
		func(o *model.Overlay, r *rules.Resolved) {
			r.Sections[1].Rules = append(r.Sections[1].Rules, rules.Rule{Type: "DOMAIN", Value: host, Origin: LayerID})
		},
		func(o *model.Overlay, r *rules.Resolved) { r.Sections[1].Category = "missing" },
		func(o *model.Overlay, r *rules.Resolved) { r.Sections[1].Rules[0].Value = "elsewhere.org" },
		func(o *model.Overlay, r *rules.Resolved) { r.Sections[0], r.Sections[1] = r.Sections[1], r.Sections[0] },
		func(o *model.Overlay, r *rules.Resolved) { r.Sections[0].ID = "fake"; o.Sections[0].ID = "fake" },
		func(o *model.Overlay, r *rules.Resolved) {
			r.Sections[0].Rules[0].Value = "^.*$"
			o.Sections[0].Rules[0] = "DOMAIN-REGEX,^.*$"
		},
		func(o *model.Overlay, r *rules.Resolved) { r.Sections[0].ChangedBy = []string{"foreign"} },
		func(o *model.Overlay, r *rules.Resolved) { o.Categories[0].Target = &model.Target{Kind: "direct"} },
		func(o *model.Overlay, r *rules.Resolved) { o.Sections[0].Before = "elsewhere" },
		func(o *model.Overlay, r *rules.Resolved) {
			o.Rules = []model.RuleOp{{Op: "add", Section: "anchor", Rule: "DOMAIN,x.org"}}
		},
	} {
		next, _ := preview(t, dynamicConfig(), resolve, change)
		r, _ := resolve(next, next.Devices[0].Layers)
		o := &next.Layers[1].Overlay
		if err := CheckExceptions(*o, r); err != nil {
			t.Fatal(err)
		}
		mutate(o, &r)
		if CheckExceptions(*o, r) == nil {
			t.Errorf("forged exceptions accepted at %d", i)
		}
	}
}
