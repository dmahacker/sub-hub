package routing

import (
	"fmt"
	"regexp"
	"strings"

	"subhub/internal/model"
	"subhub/internal/rules"
)

func (out *previewResult) sectionLabel(s snapshot, id string) string {
	if out.admin {
		return fmt.Sprintf("第 %d 段", s.index(id)+1)
	}
	return ref("section", id)
}

// Show the edited rule, not merely the first hit: earlier sections may mask
// the edit, and the effective target and section order can vary by device.
func (e edit) adminDiff(cfg model.Config, device, domain string, before, after snapshot) []string {
	var diff []string
	add := func(sign string, s snapshot) {
		line := destination(cfg, s.categories[e.category].Target)
		diff = append(diff, fmt.Sprintf("%s %s · 第 %d 段 DOMAIN,%s → %s", sign, device, s.index(e.section)+1, domain, line))
	}
	if e.Action != "manual_add" && before.index(e.section) >= 0 {
		add("-", before)
	}
	if e.Action != "manual_remove" && after.index(e.section) >= 0 {
		add("+", after)
	}
	return diff
}

// Only display a small subset of regex syntax with literals already present
// in the reviewed domain. These patterns validate display text, not matches.
var (
	displayPattern = regexp.MustCompile(`^([a-zA-Z0-9.^$*+?()|-]|\\\.|\{[0-9]{1,3}(,[0-9]{0,3})?\})+$`)
	displayParts   = regexp.MustCompile(`\{[^}]+\}|[a-zA-Z0-9-]+`)
)

func adminRule(r rules.Rule, domain string) string {
	switch r.Type {
	case "DOMAIN", "DOMAIN-SUFFIX", "DOMAIN-KEYWORD":
		if r.Value != "" && strings.Contains(domain, r.Value) {
			return r.String()
		}
	case "DOMAIN-REGEX":
		if len(r.Value) > 256 {
			break
		}
		fields := strings.Split(r.Value, ",")
		for i, field := range fields {
			fields[i] = strings.TrimSpace(field)
		}
		r.Value = strings.Join(fields, ",")
		if !displayPattern.MatchString(r.Value) {
			break
		}
		for _, part := range displayParts.FindAllString(r.Value, -1) {
			if part[0] != '{' && !strings.Contains(domain, strings.ToLower(part)) {
				return r.Type
			}
		}
		return r.String()
	default:
		// Never display arbitrary process names, URLs or unrecognized types.
		kind, _, _ := strings.Cut(safeRule(r), ",")
		return kind
	}
	return r.Type
}
