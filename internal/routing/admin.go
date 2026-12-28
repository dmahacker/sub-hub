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

func (out *previewResult) conflictRule(before snapshot, section string, index int, r rules.Rule, domain string, dynamic, unknown bool) (string, string) {
	if !out.admin {
		rule := safeRule(r)
		if dynamic && (r.Type == "DOMAIN" || r.Type == "DOMAIN-SUFFIX") {
			rule = r.Type + "," + ref("rule", r.String())
		}
		return rule, ref("section", section) + " " + rule
	}
	rule := adminRule(r, domain)
	if dynamic && (r.Type == "DOMAIN" || r.Type == "DOMAIN-SUFFIX") && validDomain(r.Value) {
		rule = r.String()
	}
	detail := fmt.Sprintf("原第 %d 段第 %d 条 %s", before.index(section)+1, index+1, rule)
	if unknown {
		detail += "（可能命中）"
	}
	return rule, detail
}

// Show the edited rule, not merely the first hit: earlier sections may mask
// the edit, and the effective target and section order can vary by device.
func (e edit) adminDiff(cfg model.Config, device string, domains []string, before, after snapshot) []string {
	var diff []string
	add := func(sign string, s snapshot, section int, domain string) {
		line := destination(cfg, s.categories[e.category].Target)
		rule := "DOMAIN," + domain
		if e.Match != "" {
			rule = e.pattern.Rule().String()
		}
		diff = append(diff, fmt.Sprintf("%s %s · 第 %d 段 %s → %s", sign, device, section+1, rule, line))
	}
	if e.Action == "manual_target" {
		// Routes count traffic once per domain, but a category retarget edits
		// every occurrence, including duplicates masked by earlier sections.
		for i, sec := range before.Sections {
			if sec.Category != e.category {
				continue
			}
			for _, r := range sec.Rules {
				add("-", before, i, r.Value)
				add("+", after, i, r.Value)
			}
		}
		return diff
	}
	bi, ai := before.index(e.section), after.index(e.section)
	for _, domain := range domains {
		if e.Action != "manual_add" && bi >= 0 {
			add("-", before, bi, domain)
		}
		if e.Action != "manual_remove" && ai >= 0 {
			add("+", after, ai, domain)
		}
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
