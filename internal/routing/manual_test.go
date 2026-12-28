package routing

import (
	"slices"
	"strings"
	"testing"

	"subhub/internal/model"
	"subhub/internal/rules"
)

func manual() model.Config {
	cfg := config()
	cfg.Layers[0].Overlay = model.Overlay{
		Categories: []model.CategoryOp{{Op: "add", Name: "local", Target: &model.Target{Kind: "direct"}}},
		Sections: []model.SectionOp{
			{Op: "add", ID: "own:one", Category: "local", Rules: []string{"DOMAIN," + host}},
			{Op: "add", ID: "own:two", Category: "local", Rules: []string{"DOMAIN,two.test"}},
		},
	}
	return cfg
}

func TestPreviewManualOperations(t *testing.T) {
	cfg := manual()
	layer, section := ref("layer", "mine"), ref("section", "own:one")
	c := Change{Action: "manual_add", Layer: layer, Section: section, Domain: "extra.test"}
	next, got := preview(t, cfg, base(), c)
	if !got.Manual || got.Routes[0].After != "direct" || !slices.Equal(next.Layers[0].Overlay.Sections[0].Rules, []string{"DOMAIN," + host, "DOMAIN,extra.test"}) {
		t.Fatal(got)
	}
	deny(t, next, base(), c)
	deny(t, cfg, base(), c, set("other.test"))
	c.Action = "manual_remove"
	removed, got := preview(t, next, base(), c)
	if !got.Manual || got.Routes[0].After != "fast" || encoded(t, removed) != encoded(t, cfg) {
		t.Fatal(got)
	}
	c.Domain = host
	removed, got = preview(t, cfg, base(), c)
	if !got.Manual || len(removed.Layers[0].Overlay.Sections) != 1 {
		t.Fatal(got)
	}
	target := Change{Action: "manual_target", Layer: layer, Category: ref("category", "local"), Line: "bulk"}
	_, got = preview(t, next, base(), target)
	if !got.Manual || len(got.Routes) != 3 || got.Routes[2].After != "bulk" || len(got.Diff) != 2 {
		t.Fatal(got)
	}
	move := Change{Action: "manual_move", Layer: layer, Section: section, Before: ref("section", "first")}
	resolve := base(inline("first", "Rest", "DOMAIN-SUFFIX,example.org"))
	_, got = preview(t, cfg, resolve, move)
	if !got.Manual || len(got.Routes) != 1 || got.Routes[0].Before != "fast" || got.Routes[0].After != "direct" || !strings.Contains(got.Diff[0], "before") {
		t.Fatal(got)
	}
	deny(t, cfg, base(inline("first", "Sites", "DOMAIN,"+host), inline("block", "Ads", "DOMAIN,"+host)), move)
	deny(t, cfg, base(inline("first", "Ads", "DST-PORT,443")), move)
	cfg.Layers[0].Overlay.Sections[0].Rules = append(cfg.Layers[0].Overlay.Sections[0].Rules, "DOMAIN-SUFFIX,example.org")
	deny(t, cfg, resolve, move)
	deny(t, cfg, resolve, target)
}

func TestPreviewManualCannotTouchRemoteDefaultFinalOrReject(t *testing.T) {
	layer, section := ref("layer", "mine"), ref("section", "own:one")
	change := Change{Action: "manual_target", Layer: layer, Category: ref("category", "local"), Line: "fast"}
	remove := Change{Action: "manual_remove", Layer: layer, Section: section, Domain: host}
	for _, kind := range []string{"default", "reject"} {
		cfg := manual()
		cfg.Layers[0].Overlay.Categories[0].Target.Kind = kind
		deny(t, cfg, base(), change)
		deny(t, cfg, base(), remove)
	}
	cfg := manual()
	cfg.Layers[0].Overlay.Sections[0].URL = "https://SECRET.test"
	deny(t, cfg, base(), change)
	deny(t, cfg, base(), remove)
	cfg = manual()
	cfg.Layers[0].Feed = &model.Feed{URL: "https://SECRET.test"}
	deny(t, cfg, base(), change)
	deny(t, cfg, base(), remove)
	cfg = manual()
	deny(t, cfg, base(inline("base", "local", "DOMAIN,external.test")), change)
	cfg.Layers[0].Overlay.Categories = []model.CategoryOp{{Op: "set", Name: "Rest", Target: &model.Target{Kind: "direct"}}}
	for i := range cfg.Layers[0].Overlay.Sections {
		cfg.Layers[0].Overlay.Sections[i].Category = "Rest"
	}
	change.Category = ref("category", "Rest")
	deny(t, cfg, base(), change)
	deny(t, cfg, base(), remove)
}

func TestPreviewDetectsIndirectEditsInOtherLayers(t *testing.T) {
	cfg := manual()
	move := Change{Action: "manual_move", Layer: ref("layer", "mine"), Section: ref("section", "own:two"), Before: ref("section", "own:one")}
	cfg.Layers = append(cfg.Layers, model.Layer{ID: "later", Overlay: model.Overlay{Sections: []model.SectionOp{
		{Op: "add", ID: "other", Category: "local", Rules: []string{"DOMAIN-SUFFIX,example.org"}, After: "own:two"},
	}}})
	cfg.Devices[0].Layers = append(cfg.Devices[0].Layers, "later")
	deny(t, cfg, base(), move)
	cfg, _ = preview(t, config(), base(), set(host))
	cfg.Layers = append(cfg.Layers, model.Layer{ID: "later", Overlay: model.Overlay{Sections: []model.SectionOp{
		{Op: "add", ID: "other", Category: cfg.Layers[1].Overlay.Categories[0].Name, Rules: []string{"DOMAIN-SUFFIX,example.org"}},
	}}})
	cfg.Devices[0].Layers = append(cfg.Devices[0].Layers, "later")
	deny(t, cfg, base(), Change{Action: "set", Domain: host, Line: "direct"})
	deny(t, cfg, base(), Change{Action: "remove", Domain: host})
}

func TestPreviewRejectsResolverProblems(t *testing.T) {
	deny(t, config(), func(c model.Config, layers []string) (rules.Resolved, error) {
		r, _ := base()(c, layers)
		r.Problems = append(r.Problems, rules.Problem{Message: "SECRET", Blocking: true})
		return r, nil
	}, set(host))
}

func TestPreviewChecksAllRetargetedDomainsAndSectionOrder(t *testing.T) {
	cfg := manual()
	cfg.Layers[0].Overlay.Sections[1].Before = "later"
	change := Change{Action: "manual_target", Layer: ref("layer", "mine"), Category: ref("category", "local"), Line: "bulk"}
	deny(t, cfg, base(inline("later", "Ads", "DOMAIN,two.test")), change)

	// A higher layer can move unrelated broad rules together with an exact
	// section while leaving it immediately before its requested anchor.
	cfg = manual()
	cfg.Layers = append(cfg.Layers, model.Layer{ID: "later", Overlay: model.Overlay{Sections: []model.SectionOp{
		{Op: "add", ID: "other", Category: "local", Rules: []string{"DOMAIN-SUFFIX,example.org"}, Before: "own:two"},
	}}})
	cfg.Devices[0].Layers = append(cfg.Devices[0].Layers, "later")
	move := Change{Action: "manual_move", Layer: ref("layer", "mine"), Section: ref("section", "own:two"), Before: ref("section", "own:one")}
	deny(t, cfg, base(), move)
}

func TestPreviewManualOrderShowsOriginalAndNewPosition(t *testing.T) {
	cfg := manual()
	move := Change{Action: "manual_move", Layer: ref("layer", "mine"), Section: ref("section", "own:two"), Before: ref("section", "own:one")}
	_, got := preview(t, cfg, base(), move)
	if len(got.Diff) == 0 || !strings.Contains(strings.Join(got.Warnings, " "), "DOMAIN,two.test") || !strings.Contains(strings.Join(got.Warnings, " "), "2 → 1") {
		t.Fatalf("original rule and order missing: %+v", got)
	}
}

func TestPreviewRejectsMixedLocalRulesHiddenByFeed(t *testing.T) {
	for _, source := range []string{"inline", "rule op", "other section"} {
		t.Run(source, func(t *testing.T) {
			cfg := manual()
			o := &cfg.Layers[0].Overlay
			const broad = "DOMAIN-SUFFIX,example.org"
			id := "own:two"
			switch source {
			case "inline":
				o.Sections[1].Rules = append(o.Sections[1].Rules, broad)
			case "rule op":
				o.Rules = []model.RuleOp{{Op: "add", Section: id, Rule: broad}}
			case "other section":
				id = "own:one"
				o.Sections[0].Rules = append(o.Sections[0].Rules, broad)
			}
			cfg.Layers = append(cfg.Layers, model.Layer{ID: "later", Feed: &model.Feed{URL: "https://SECRET.test"}})
			cfg.Devices[0].Layers = append(cfg.Devices[0].Layers, "later")
			resolve := func(c model.Config, enabled []string) (rules.Resolved, error) {
				c.Layers = slices.Clone(c.Layers)
				c.Layers[2].Overlay.Rules = []model.RuleOp{{Op: "remove", Section: id, Rule: broad}}
				return base()(c, enabled)
			}
			s, err := load(cfg, cfg.Devices[0], resolve)
			if err != nil || len(s.Sections) != 2 || len(s.Sections[s.index(id)].Rules) != 1 {
				t.Fatalf("expected only exact domains after feed: %+v %v", s, err)
			}
			layer := ref("layer", "mine")
			deny(t, cfg, resolve, Change{Action: "manual_target", Layer: layer, Category: ref("category", "local"), Line: "bulk"})
			move := Change{Action: "manual_move", Layer: layer, Section: ref("section", "own:two"), Before: ref("section", "own:one")}
			if source == "other section" {
				preview(t, cfg, resolve, move)
			} else {
				deny(t, cfg, resolve, move)
			}
		})
	}
}

func TestPreviewRejectsRetargetAcrossMaskedLayers(t *testing.T) {
	change := Change{Action: "manual_target", Layer: ref("layer", "mine"), Category: ref("category", "local"), Line: "bulk"}
	for _, source := range []string{"another owner", "added section", "added rule", "unverifiable feed"} {
		t.Run(source, func(t *testing.T) {
			cfg := manual()
			const broad = "DOMAIN-SUFFIX,example.org"
			other := model.Layer{ID: "other"}
			mask := model.Layer{ID: "mask"}
			switch source {
			case "another owner":
				other.Overlay.Categories = []model.CategoryOp{{Op: "add", Name: "local", Target: &model.Target{Kind: "line", Line: "fast"}}}
				cfg.Layers[0].Overlay.Categories[0].Op = "set"
				mask.Feed = &model.Feed{URL: "https://SECRET.test"}
				fallthrough
			case "added section":
				other.Overlay.Sections = []model.SectionOp{{Op: "add", ID: "broad", Category: "local", Rules: []string{broad}}}
				mask.Overlay.Sections = []model.SectionOp{{Op: "disable", ID: "broad"}}
			case "added rule":
				other.Overlay.Rules = []model.RuleOp{{Op: "add", Section: "own:two", Rule: broad}}
				mask.Overlay.Rules = []model.RuleOp{{Op: "remove", Section: "own:two", Rule: broad}}
			case "unverifiable feed":
				mask.Feed = &model.Feed{URL: "https://SECRET.test"}
			}
			if source == "another owner" {
				cfg.Layers = slices.Insert(cfg.Layers, 0, other)
			} else {
				cfg.Layers = append(cfg.Layers, other)
				// Layers not selected by a device must not affect its checks.
				preview(t, cfg, base(), change)
			}
			cfg.Layers = append(cfg.Layers, mask)
			cfg.Devices[0].Layers = append(cfg.Devices[0].Layers, "other", "mask")
			s, err := load(cfg, cfg.Devices[0], base())
			if err != nil || len(s.Sections) != 2 || len(s.Sections[1].Rules) != 1 {
				t.Fatalf("expected only local exact domains after masking: %+v %v", s, err)
			}
			deny(t, cfg, base(), change)
		})
	}
}

func TestPreviewChecksCategoryOwnershipEvenWithOnlyLocalSectionsVisible(t *testing.T) {
	cfg := manual()
	change := Change{Action: "manual_target", Layer: ref("layer", "mine"), Category: ref("category", "local"), Line: "bulk"}
	// A lower feed with no contribution to this category is allowed.
	feed := model.Layer{ID: "lower", Feed: &model.Feed{URL: "https://SECRET.test"}}
	cfg.Layers = slices.Insert(cfg.Layers, 0, feed)
	cfg.Devices[0].Layers = append(cfg.Devices[0].Layers, feed.ID)
	preview(t, cfg, base(), change)
	// The resolver merges an "add" into an existing category. Even if all
	// visible sections are local, the lower feed still owns the category.
	cfg.Layers[0].Overlay.Categories = []model.CategoryOp{{Op: "add", Name: "local", Target: &model.Target{Kind: "direct"}}}
	deny(t, cfg, base(), change)
}

func TestPreviewMoveRejectsMaskedCrossLayerAdditions(t *testing.T) {
	move := Change{Action: "manual_move", Layer: ref("layer", "mine"), Section: ref("section", "own:two"), Before: ref("section", "own:one")}
	for _, source := range []string{"local", "feed"} {
		t.Run(source, func(t *testing.T) {
			cfg := manual()
			const broad = "DOMAIN-SUFFIX,example.org"
			other := model.Layer{ID: "other", Overlay: model.Overlay{Rules: []model.RuleOp{{Op: "add", Section: "own:two", Rule: broad}}}}
			if source == "feed" {
				other.Feed = &model.Feed{URL: "https://SECRET.test"}
			}
			mask := model.Layer{ID: "mask", Overlay: model.Overlay{Rules: []model.RuleOp{{Op: "remove", Section: "own:two", Rule: broad}}}}
			cfg.Layers = append(cfg.Layers, other, mask)
			cfg.Devices[0].Layers = append(cfg.Devices[0].Layers, "other", "mask")
			deny(t, cfg, base(), move)
		})
	}
}
