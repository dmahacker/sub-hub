package routing

import (
	"errors"
	"strings"

	"subhub/internal/model"
	"subhub/internal/rules"
)

var errAnchor = errors.New("请为所有启用设备提供同一来源、同一规则段的显式线路或直连 DOMAIN-SUFFIX，覆盖指定父域")

func dynamicAnchor(s snapshot, p Pattern) (string, error) {
	for _, sec := range s.Sections {
		if sec.Origin == LayerID || !explicit(s.categories[sec.Category].Target) {
			continue
		}
		for _, r := range sec.Rules {
			if r.Type == "DOMAIN-SUFFIX" && r.Origin != LayerID && under(p.Domain, r.Value) {
				return sec.ID, nil
			}
		}
	}
	return "", errAnchor
}

func under(domain, parent string) bool {
	return domain == parent || strings.HasSuffix(domain, "."+parent)
}

// Section identity depends only on the scope. Bind the category to the
// anchor's origin as well: Before alone cannot detect a replaced source.
func (p Pattern) ids(origin string) (category, section string) {
	key := p.Match + "\x00" + p.Domain + "\x00" + p.Pattern
	return ref("AI", key) + "-" + ref("src", "\x00"+origin), ref("ai-rule", key)
}

func (e edit) rule() rules.Rule {
	if e.Match != "" {
		return e.pattern.Rule()
	}
	return rules.Rule{Type: "DOMAIN", Value: e.Domain}
}

// Restore from actual resolved content, then compare the entire stored
// operation. A third-party section with identical text grants no authority.
func (s snapshot) exception(op model.SectionOp) (edit, error) {
	at := s.index(op.ID)
	if at < 0 || op.Op != model.OpAdd || op.After != "" || op.URL != "" || len(op.Rules) != 1 || len(s.Sections[at].Rules) != 1 {
		return edit{}, errUnsafe
	}
	r := s.Sections[at].Rules[0]
	if op.Rules[0] != r.String() {
		return edit{}, errUnsafe
	}
	e := edit{layer: LayerID}
	if exactDomain(r) {
		e.Domain = r.Value
		e.category, e.section = ref("AI", r.Value), ref("ai-rule", r.Value)
	} else {
		p, err := patternFromRule(r)
		if err != nil {
			return edit{}, errUnsafe
		}
		anchor, err := dynamicAnchor(s, p)
		if err != nil || anchor != op.Before {
			return edit{}, errAnchor
		}
		end := s.index(anchor)
		if end <= at {
			return edit{}, errAnchor
		}
		// Other exceptions may share this anchor, but a later overlay must
		// not move a non-AI section into the gap we are about to override.
		for _, other := range s.Sections[at+1 : end] {
			if other.Origin != LayerID {
				return edit{}, errAnchor
			}
		}
		e.pattern, e.Domain, e.Match, e.Pattern = p, p.Domain, p.Match, p.Pattern
		e.category, e.section = p.ids(s.Sections[end].Origin)
	}
	if e.section != op.ID || e.category != op.Category || e.category == s.Final || !e.isolated(s, false) {
		return edit{}, errUnsafe
	}
	return e, nil
}

func (s *snapshot) checkExceptions(o model.Overlay) error {
	if len(o.Rules) != 0 || len(o.Categories) != len(o.Sections) {
		return errUnsafe
	}
	cats := make(map[string]bool)
	for _, op := range o.Categories {
		if op.Op != model.OpAdd || op.Target == nil || cats[op.Name] || *op.Target != s.categories[op.Name].Target {
			return errUnsafe
		}
		cats[op.Name] = true
	}
	for _, cat := range s.Categories {
		if (cat.Origin == LayerID || cat.TargetFrom == LayerID) && !cats[cat.Name] {
			return errUnsafe
		}
	}
	owned := 0
	for _, sec := range s.Sections {
		if sec.Origin == LayerID {
			owned++
		}
		for _, r := range sec.Rules {
			if r.Origin == LayerID {
				return errUnsafe
			}
		}
	}
	if owned != len(o.Sections) {
		return errUnsafe
	}
	var edits []edit
	lastAt := make(map[string]int)
	for _, op := range o.Sections {
		e, err := s.exception(op)
		if err != nil {
			return err
		}
		if !cats[e.category] {
			return errUnsafe
		}
		delete(cats, e.category)
		// Section additions before the same anchor retain overlay order,
		// including exact exceptions inserted ahead of a dynamic scope.
		at := s.index(op.ID)
		if previous, ok := lastAt[op.Before]; ok && at <= previous {
			return errUnsafe
		}
		lastAt[op.Before] = at
		if e.Match != "" {
			if s.patterns == nil {
				s.patterns = make(map[string]Pattern)
			}
			s.patterns[e.section] = e.pattern
		}
		edits = append(edits, e)
	}
	// Finish validating ownership before consulting any reconstructed matcher.
	for _, e := range edits {
		if err := e.below(model.Config{}, "", e.Domain, snapshot{}, *s, nil); err != nil {
			return err
		}
	}
	return nil
}

// intersects never extrapolates from sampled hosts. Only an exact host or
// two disjoint suffix trees can establish absence of overlap.
func (p Pattern) intersects(r rules.Rule) (hit, unknown bool) {
	switch r.Type {
	case "DOMAIN":
		// Subscriptions can render exact conditions outside Matches' DNS subset.
		if !validDomain(r.Value) {
			return false, true
		}
		return p.Matches(r.Value), false
	case "DOMAIN-SUFFIX":
		return under(p.Domain, r.Value) || under(r.Value, p.Domain), false
	default:
		return false, true
	}
}

type routeSnapshots struct{ before, after snapshot }

type dynamicPreview struct {
	pattern              Pattern
	section, defaultLine string
	remove               bool
	devices              map[string]routeSnapshots
}

// DynamicPattern identifies the single dynamic change, if present.
func (r Result) DynamicPattern() (Pattern, bool) {
	if r.dynamic == nil {
		return Pattern{}, false
	}
	return r.dynamic.pattern, true
}

// RouteFor simulates one in-scope observed host without retaining samples or
// exposing the resolved snapshots in the serialized preview.
func (r Result) RouteFor(device, domain string) (Route, bool) {
	d := r.dynamic
	if d == nil || !d.pattern.Matches(domain) {
		return Route{}, false
	}
	pair, ok := d.devices[device]
	if !ok {
		return Route{}, false
	}
	domain = strings.ToLower(domain)
	b, a := pair.before.match(domain), pair.after.match(domain)
	hit := a.section
	if d.remove {
		hit = b.section
	}
	cfg := model.Config{DefaultLine: d.defaultLine}
	return Route{
		Device: device, Domain: domain,
		Before:    destination(cfg, pair.before.categories[b.category].Target),
		After:     destination(cfg, pair.after.categories[a.category].Target),
		Uncertain: b.uncertain || a.uncertain, Shadowed: hit != d.section,
	}, true
}
