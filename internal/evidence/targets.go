package evidence

import (
	"maps"
	"reflect"
	"slices"
	"strings"

	"subhub/internal/model"
	"subhub/internal/rules"
)

// Effect is called for an approved routing change. Explicit DOMAIN changes
// already carry their targets. A manual retarget/move has no domain field;
// recover just its local exact rules, not unrelated rules in the same layer.
func effectTargets(before, after model.Config, devices, domains []string) map[string][]string {
	old := make(map[string]model.Overlay)
	for _, layer := range before.Layers {
		old[layer.ID] = layer.Overlay
	}
	changed, categories, sections := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, layer := range after.Layers {
		a, b := old[layer.ID], layer.Overlay
		if layer.Feed != nil || reflect.DeepEqual(a, b) {
			continue
		}
		changed[layer.ID] = true
		for i, op := range b.Categories {
			if i >= len(a.Categories) || !reflect.DeepEqual(op, a.Categories[i]) {
				categories[op.Name] = true
			}
		}
		for i, op := range b.Sections {
			if i >= len(a.Sections) || !reflect.DeepEqual(op, a.Sections[i]) {
				sections[op.ID] = true
			}
		}
	}
	targets := make(map[string][]string)
	for _, d := range after.Devices {
		if !slices.Contains(devices, d.ID) || !slices.ContainsFunc(d.Layers, func(id string) bool { return changed[id] }) {
			continue
		}
		hosts := map[string]bool{}
		for _, domain := range domains {
			if domain != "" {
				hosts[strings.ToLower(domain)] = true
			}
		}
		if len(hosts) == 0 {
			in := rules.Input{Lines: after.Lines, DefaultLine: after.DefaultLine}
			for _, layer := range after.Layers {
				if layer.Feed == nil && slices.Contains(d.Layers, layer.ID) {
					in.Layers = append(in.Layers, rules.Layer{ID: layer.ID, Overlay: layer.Overlay})
				}
			}
			for _, s := range rules.Resolve(in).Sections {
				if s.URL == "" && (categories[s.Category] || sections[s.ID]) {
					for _, rule := range s.Rules {
						if rule.Type == "DOMAIN" {
							hosts[rule.Value] = true
						}
					}
				}
			}
		}
		targets[d.ID] = slices.Sorted(maps.Keys(hosts))
	}
	return targets
}
