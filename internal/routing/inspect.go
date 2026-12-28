package routing

import (
	"fmt"
	"slices"
	"strings"

	"subhub/internal/model"
	"subhub/internal/rules"
)

// A first-hit lookup alone cannot tell whether an exception jumps over a
// subsequent block or a conditional/manual rule. Scan the same resolved order
// for both the simulated hit and the safety check, without DNS or process data.
func condition(r rules.Rule, domain string) (hit, unknown bool) {
	switch r.Type {
	case "DOMAIN":
		return domain == r.Value, false
	case "DOMAIN-SUFFIX":
		return under(domain, r.Value), false
	case "DOMAIN-KEYWORD":
		return strings.Contains(domain, r.Value), false
	case "DOMAIN-REGEX":
		// Mihomo trims fields even around commas inside regex quantifiers
		// and uses regexp2. Neither hits nor misses from Go's regexp are
		// authoritative; never execute untrusted backtracking expressions.
		return false, true
	}
	return false, true
}

func (s snapshot) condition(section string, r rules.Rule, domain string) (bool, bool) {
	if p, ok := s.patterns[section]; ok {
		return p.Matches(domain), false
	}
	return condition(r, domain)
}

type hit struct {
	section, category string
	rule              rules.Rule
	uncertain         bool
}

func (s snapshot) match(domain string) hit {
	m := hit{category: s.Final, rule: rules.Rule{Type: "FINAL"}}
	for _, sec := range s.Sections {
		for _, r := range sec.Rules {
			matched, unknown := s.condition(sec.ID, r, domain)
			m.uncertain = m.uncertain || unknown
			if matched {
				m.section, m.category, m.rule = sec.ID, sec.Category, r
				return m
			}
		}
	}
	return m
}

type layers []model.Layer

func (ls layers) manual(ids ...string) bool {
	for _, id := range ids {
		if id != "" && id != LayerID && slices.ContainsFunc(ls, func(l model.Layer) bool { return l.ID == id && l.Feed == nil }) {
			return true
		}
	}
	return false
}

func (ls layers) protected(sec rules.Section, c rules.Category, r rules.Rule) bool {
	return ls.manual(r.Origin, sec.Origin, c.Origin, c.TargetFrom) || ls.manual(sec.ChangedBy...) || ls.manual(c.ChangedBy...)
}

// CheckExceptions checks the resolved input to the renderer, not a second
// read of the feeds. A refresh can change an anchor's target without changing
// its ID, or introduce a conditional block even below the original first hit.
func CheckExceptions(overlay model.Overlay, resolved rules.Resolved) error {
	for _, problem := range resolved.Problems {
		if problem.Layer == LayerID {
			return errUnsafe
		}
	}
	s, err := resolvedSnapshot(resolved)
	if err != nil {
		return err
	}
	return s.checkExceptions(overlay)
}

// Check every possible match below the edited rule, including rules
// hidden behind the first hit. Conditional blocks ahead of the exception stay
// ahead of it and are represented as uncertainty in the route instead.
func (e edit) below(cfg model.Config, device, domain string, before, s snapshot, out *previewResult) error {
	at := s.index(e.section)
	if at < 0 {
		return nil
	}
	fallthroughToFinal := true
	anchor := ""
	if e.Match != "" && out != nil {
		var err error
		anchor, err = dynamicAnchor(s, e.pattern)
		if err != nil {
			return err
		}
	}
	for _, sec := range s.Sections[at+1:] {
		cat := s.categories[sec.Category]
		for i, r := range sec.Rules {
			var matches, unknown bool
			if e.Match != "" {
				matches, unknown = e.pattern.intersects(r)
			} else {
				matches, unknown = s.condition(sec.ID, r, domain)
			}
			if !matches && !unknown {
				continue
			}
			if matches {
				fallthroughToFinal = false
			}
			if cat.Target.Kind == model.ToReject {
				return errUnsafe
			}
			if out == nil {
				continue
			}
			manual := layers(cfg.Layers).protected(sec, cat, r)
			// Inserting before a section can mask more than its covering
			// suffix, including exact exceptions in a subscribed list.
			sameSection := sec.ID == anchor && !(r.Type == "DOMAIN-SUFFIX" && under(e.Domain, r.Value))
			if !manual && !sameSection {
				continue
			}
			if len(out.Warnings) >= 256 {
				return errUnsafe
			}
			out.Manual = true
			line := destination(cfg, before.categories[sec.Category].Target)
			rule, detail := out.conflictRule(before, sec.ID, i, r, domain, e.Match != "", unknown)
			kind, message := "priority", "涉及人工规则优先级"
			if !manual {
				kind, message = "anchor", "涉及同段规则优先级"
			}
			out.warn(kind, device, domain, rule, line, fmt.Sprintf("%s：%s → %s", message, detail, line), unknown)
		}
	}
	final := s.categories[s.Final]
	if fallthroughToFinal && final.Target.Kind == model.ToReject {
		return errUnsafe
	}
	if out != nil && fallthroughToFinal && layers(cfg.Layers).protected(rules.Section{}, final, rules.Rule{}) {
		out.Manual = true
		line := destination(cfg, final.Target)
		out.warn("priority", device, domain, "FINAL", line, "涉及人工规则优先级：FINAL → "+line, false)
	}
	return nil
}

// Later layers may add rules that disappear from the final snapshot after
// another removal or disable. Resolve cannot expose a feed's raw operations.
func (e edit) checkOtherLayers(cfg model.Config, enabled []string, before snapshot) error {
	if e.Action != "manual_target" && e.Action != "manual_move" {
		return nil
	}
	var changedBy []string
	if e.Action == "manual_move" {
		i := before.index(e.section)
		if i < 0 {
			return errUnsafe
		}
		changedBy = before.Sections[i].ChangedBy
	}
	above := false
	for _, layer := range cfg.Layers {
		if !slices.Contains(enabled, layer.ID) {
			continue
		}
		if layer.ID == e.layer {
			above = true
			continue
		}
		if layer.Feed != nil {
			if above && (e.Action == "manual_target" || slices.Contains(changedBy, layer.ID)) {
				return errUnsafe
			}
			continue
		}
		for _, sec := range layer.Overlay.Sections {
			if e.Action == "manual_target" && sec.Op == model.OpAdd && sec.Category == e.category {
				return errUnsafe
			}
		}
		for _, op := range layer.Overlay.Rules {
			if op.Op == model.OpAdd && e.localSections[op.Section] {
				return errUnsafe
			}
		}
	}
	return nil
}

func (e edit) inspect(cfg model.Config, device string, before, after snapshot, out *previewResult) error {
	domains, err := e.domains(before, after)
	if err != nil {
		return err
	}
	if out.admin {
		out.Diff = append(out.Diff, e.adminDiff(cfg, device, domains, before, after)...)
	}
	if e.Match != "" {
		checked := after
		if e.Action == "remove" {
			checked = before
		}
		out.dynamic.devices[device] = routeSnapshots{before: before, after: after}
		return e.below(cfg, device, e.Domain, before, checked, out)
	}
	for _, domain := range domains {
		b, a := before.match(domain), after.match(domain)
		from, to := before.categories[b.category].Target, after.categories[a.category].Target
		if from.Kind == model.ToReject || to.Kind == model.ToReject {
			return errUnsafe
		}
		if e.Action == "set" && (a.section != e.section || to != target(e.Line)) {
			return errUnsafe
		}
		checked := after
		switch e.Action {
		case "manual_target":
			// Locate the earliest affected exact section for this domain,
			// not just the first hit (which can belong to another category).
			e.section = after.exactSection(e.category, domain)
			if e.section == "" {
				return errUnsafe
			}
			line := destination(cfg, before.categories[e.category].Target)
			out.warn("manual_target", device, domain, "DOMAIN,"+domain, line, fmt.Sprintf("原规则：%s DOMAIN,%s → %s", out.sectionLabel(before, e.section), domain, line), false)
		case "manual_move":
			bi, ai := before.index(e.section), after.index(e.section)
			out.warn("manual_move", device, domain, "DOMAIN,"+domain, destination(cfg, before.categories[e.category].Target), fmt.Sprintf("原规则：%s DOMAIN,%s，段顺序 %d → %d", out.sectionLabel(before, e.section), domain, bi+1, ai+1), false)
			if bi < ai {
				checked = before
			}
		case "remove", "manual_remove":
			checked = before
		}
		if err := e.below(cfg, device, domain, before, checked, out); err != nil {
			return err
		}
		if len(out.Warnings) > 256 {
			return errUnsafe
		}
		out.Routes = append(out.Routes, Route{Device: device, Domain: domain, Before: destination(cfg, from), After: destination(cfg, to), Uncertain: b.uncertain || a.uncertain})
	}
	return nil
}

func (s snapshot) exactSection(category, domain string) string {
	for _, sec := range s.Sections {
		if sec.Category == category && slices.ContainsFunc(sec.Rules, func(r rules.Rule) bool { return r.Type == "DOMAIN" && r.Value == domain }) {
			return sec.ID
		}
	}
	return ""
}

// Later overlays may position other sections relative to a moved section.
// Those moves could affect arbitrary domains, not just the proposed ones.
func sameOrderExcept(before, after snapshot, moved string) bool {
	var ids []string
	for _, sec := range before.Sections {
		if sec.ID != moved {
			ids = append(ids, sec.ID)
		}
	}
	for _, sec := range after.Sections {
		if sec.ID != moved {
			if len(ids) == 0 || ids[0] != sec.ID {
				return false
			}
			ids = ids[1:]
		}
	}
	return len(ids) == 0
}

func (e edit) domains(before, after snapshot) ([]string, error) {
	if before.Final != after.Final || e.category == before.Final {
		return nil, errUnsafe
	}
	if e.layer == LayerID {
		if !e.isolated(before, e.Action == "set") || !e.isolated(after, e.Action == "remove") || e.Action == "remove" && after.index(e.section) >= 0 {
			return nil, errUnsafe
		}
		return []string{e.Domain}, nil
	}
	old, now := before.categories[e.category], after.categories[e.category]
	if !explicit(old.Target) || !explicit(now.Target) || old.Origin == LayerID || now.Origin == LayerID {
		return nil, errUnsafe
	}
	if e.Action == "manual_target" {
		if old.Origin != e.layer || now.Origin != e.layer || old.TargetFrom != e.layer || now.TargetFrom != e.layer || old.Target == now.Target || now.Target != target(e.Line) {
			return nil, errUnsafe
		}
		var sections []rules.Section
		for _, sec := range before.Sections {
			if sec.Category == e.category {
				sections = append(sections, sec)
			}
		}
		return exactDomains(e.layer, sections)
	}
	bi, ai := before.index(e.section), after.index(e.section)
	if bi < 0 || !e.owns(before.Sections[bi]) || old.Target != now.Target {
		return nil, errUnsafe
	}
	if ai < 0 {
		if e.Action != "manual_remove" || len(before.Sections[bi].Rules) != 1 {
			return nil, errUnsafe
		}
	} else if !e.owns(after.Sections[ai]) {
		return nil, errUnsafe
	}
	if e.Action == "manual_move" {
		if ai == bi || ai+1 >= len(after.Sections) || ref("section", after.Sections[ai+1].ID) != e.Before || !sameOrderExcept(before, after, e.section) {
			return nil, errUnsafe
		}
		return exactDomains(e.layer, []rules.Section{before.Sections[bi]})
	}
	count := func(s rules.Section) int {
		n := 0
		for _, r := range s.Rules {
			if r.Type == "DOMAIN" && r.Value == e.Domain {
				n++
			}
		}
		return n
	}
	a, b := 0, count(before.Sections[bi])
	if ai >= 0 {
		a = count(after.Sections[ai])
	}
	if e.Action == "manual_add" && (a != 1 || b != 0) || e.Action == "manual_remove" && (b != 1 || a != 0) {
		return nil, errUnsafe
	}
	return []string{e.Domain}, nil
}

func (e edit) owns(sec rules.Section) bool {
	return sec.Origin == e.layer && sec.Category == e.category && sec.URL == ""
}

// An AI category must not have captured an existing category, or acquired
// extra rules through another overlay. Check the resolved content on each side.
func (e edit) isolated(s snapshot, mayBeAbsent bool) bool {
	cat, exists := s.categories[e.category]
	if !exists {
		return mayBeAbsent && s.index(e.section) == -1
	}
	if cat.Origin != LayerID || cat.TargetFrom != LayerID || !explicit(cat.Target) || len(cat.ChangedBy) != 0 {
		return false
	}
	found := false
	for _, sec := range s.Sections {
		if sec.Category != e.category {
			continue
		}
		if sec.ID != e.section || !e.owns(sec) || len(sec.ChangedBy) != 0 || len(sec.Rules) != 1 || sec.Rules[0] != e.rule() {
			return false
		}
		found = true
	}
	return found
}

func exactDomain(r rules.Rule) bool {
	return r.Type == "DOMAIN" && validDomain(r.Value) && !r.NoResolve
}

func exactDomains(layer string, sections []rules.Section) ([]string, error) {
	var domains []string
	for _, sec := range sections {
		if sec.Origin != layer || sec.URL != "" {
			return nil, errUnsafe
		}
		for _, r := range sec.Rules {
			if !exactDomain(r) || r.Origin != "" && r.Origin != layer || len(domains) >= 100 {
				return nil, errUnsafe
			}
			if !slices.Contains(domains, r.Value) {
				domains = append(domains, r.Value)
			}
		}
	}
	if len(domains) == 0 {
		return nil, errUnsafe
	}
	return domains, nil
}
