package evidence

import (
	"reflect"
	"testing"

	"subhub/internal/model"
)

func localConfig(target string, move bool) model.Config {
	o := model.Overlay{
		Categories: []model.CategoryOp{{Op: "add", Name: "media", Target: &model.Target{Kind: "line", Line: target}}},
		Sections: []model.SectionOp{
			{Op: "add", ID: "downloads", Category: "media", Rules: []string{"DOMAIN,One.example", "DOMAIN,two.example"}},
			{Op: "add", ID: "other", Category: "else", Rules: []string{"DOMAIN,unrelated.example"}},
		},
		Rules: []model.RuleOp{{Op: "add", Section: "downloads", Rule: "DOMAIN,three.example"}, {Op: "remove", Section: "downloads", Rule: "DOMAIN,two.example"}},
	}
	if move {
		o.Sections = append(o.Sections, model.SectionOp{Op: "move", ID: "downloads", After: "other"})
	}
	return model.Config{
		Layers:  []model.Layer{{ID: "local", Overlay: o}},
		Devices: []model.Device{{ID: "d", Layers: []string{"local"}}, {ID: "hidden", Layers: []string{"local"}}, {ID: "unrelated"}},
		Lines:   []model.Line{{ID: "slow", Name: "Slow"}, {ID: "fast", Name: "Fast"}},
	}
}

func TestEffectTargets(t *testing.T) {
	before := localConfig("fast", false)
	for _, tt := range []struct {
		name          string
		after         model.Config
		domains, want []string
	}{
		{"target", localConfig("slow", false), nil, []string{"one.example", "three.example"}},
		{"move", localConfig("fast", true), nil, []string{"one.example", "three.example"}},
		{"explicit", localConfig("slow", false), []string{"A.example", "a.example"}, []string{"a.example"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := effectTargets(before, tt.after, []string{"d", "unrelated"}, tt.domains)
			if !reflect.DeepEqual(got, map[string][]string{"d": tt.want}) {
				t.Fatalf("targets = %v", got)
			}
		})
	}
}

func TestEffectTargetsMoveUnderBaseCategory(t *testing.T) {
	before, after := localConfig("fast", false), localConfig("fast", true)
	// The local layer adds sections to categories supplied by the base or feed.
	before.Layers[0].Overlay.Categories = nil
	after.Layers[0].Overlay.Categories = nil
	after.Layers[0].Overlay.Sections[2] = model.SectionOp{Op: model.OpMove, ID: "downloads", Before: "base-section"}
	got := effectTargets(before, after, []string{"d"}, nil)
	if !reflect.DeepEqual(got, map[string][]string{"d": {"one.example", "three.example"}}) {
		t.Fatalf("moved section targets = %v", got)
	}
}
