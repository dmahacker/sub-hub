package evidence

import (
	"maps"
	"reflect"
	"slices"
	"strings"

	"subhub/internal/model"
	"subhub/internal/rules"
)

// Only devices in the grant using a changed local layer are affected.
func changedTargets(before, after model.Config, devices []string) (map[string][]string, map[string]bool, map[string]bool) {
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
		targets[d.ID] = nil
	}
	return targets, sections, categories
}

// Explicit DOMAIN changes already carry their targets. A manual retarget/move
// has no domain field; recover just its local exact rules, not unrelated rules
// in the same layer.
func effectTargets(before, after model.Config, devices, domains []string) map[string][]string {
	targets, sections, categories := changedTargets(before, after, devices)
	for _, d := range after.Devices {
		if _, affected := targets[d.ID]; !affected {
			continue
		}
		hosts := map[string]bool{}
		for _, domain := range domains {
			if domain != "" {
				hosts[strings.ToLower(domain)] = true
			}
		}
		if len(hosts) == 0 {
			for _, s := range localSections(after, d, sections, categories) {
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

// Dynamic changes get their hostnames from the two pattern-filtered windows,
// not from exact rules that happen to share the changed layer.
func addObservedTargets(targets map[string][]string, before, after samples) {
	for _, window := range []samples{before, after} {
		for _, row := range window.Rows {
			if _, affected := targets[row.Device]; affected && row.Domain != "" {
				targets[row.Device] = append(targets[row.Device], row.Domain)
			}
		}
	}
	for device, hosts := range targets {
		slices.Sort(hosts)
		targets[device] = slices.Compact(hosts)
	}
}

// Base and feed contents aren't available in config history. Seed just the
// category names needed by the affected local additions so the resolver can
// apply subsequent rule edits and disables without importing remote rules.
func localSections(cfg model.Config, device model.Device, sections, categories map[string]bool) []rules.Section {
	in := rules.Input{Lines: cfg.Lines, DefaultLine: cfg.DefaultLine, Layers: []rules.Layer{{}}}
	for _, layer := range cfg.Layers {
		if layer.Feed != nil || !slices.Contains(device.Layers, layer.ID) {
			continue
		}
		for _, op := range layer.Overlay.Sections {
			if op.Op == model.OpAdd && (sections[op.ID] || categories[op.Category]) {
				base := &in.Layers[0].Overlay
				base.Categories = append(base.Categories, model.CategoryOp{Op: model.OpAdd, Name: op.Category})
			}
		}
		in.Layers = append(in.Layers, rules.Layer{ID: layer.ID, Overlay: layer.Overlay})
	}
	return rules.Resolve(in).Sections
}
