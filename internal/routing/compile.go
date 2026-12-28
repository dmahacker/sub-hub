package routing

import (
	"crypto/sha256"
	"fmt"
	"slices"

	"subhub/internal/model"
	"subhub/internal/rules"
)

// References are stable across device subsets and independent edits. Never
// accept the underlying ID (which may itself contain a subscription URL).
func ref(kind, value string) string {
	if value == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(kind + "\x00" + value))
	return fmt.Sprintf("%s-%x", kind, sum[:12])
}

type edit struct {
	Change
	pattern                  Pattern
	layer, section, category string
	categoryIndex            int
	localSections            map[string]bool
	diff                     []string
}

func compile(layer *model.Layer, c Change, before []snapshot) (edit, error) {
	e := edit{Change: c, layer: layer.ID}
	o := &layer.Overlay
	if layer.ID == LayerID {
		err := e.exception(o, before)
		return e, err
	}
	if c.Action == "manual_target" {
		at := -1
		for i, op := range o.Categories {
			if ref("category", op.Name) == c.Category {
				if at >= 0 || op.Op == model.OpDisable {
					return edit{}, errChange
				}
				at, e.category = i, op.Name
			}
		}
		if at < 0 {
			return edit{}, errChange
		}
		if !e.localExact(o) {
			return edit{}, errUnsafe
		}
		e.categoryIndex = at
		err := e.retarget(&o.Categories[at])
		return e, err
	}
	at := -1
	for i, op := range o.Sections {
		if op.Op == model.OpAdd && ref("section", op.ID) == c.Section {
			if at >= 0 || op.URL != "" {
				return edit{}, errChange
			}
			at, e.section, e.category = i, op.ID, op.Category
		}
	}
	if at < 0 {
		return edit{}, errChange
	}
	sec := &o.Sections[at]
	if c.Action == "manual_move" {
		if !e.localExact(o) {
			return edit{}, errUnsafe
		}
		for _, s := range before[0].Sections {
			if ref("section", s.ID) == c.Before && s.ID != e.section {
				o.Sections = append(o.Sections, model.SectionOp{Op: model.OpMove, ID: e.section, Before: s.ID})
				e.diff = []string{fmt.Sprintf("+ %s move %s before %s", c.Layer, c.Section, c.Before)}
				return e, nil
			}
		}
		return edit{}, errChange
	}
	idx := -1
	for i, text := range sec.Rules {
		r, err := rules.ParseRule(text)
		if err != nil {
			return edit{}, errChange
		}
		if r.Type == "DOMAIN" && r.Value == c.Domain {
			if idx >= 0 || r.NoResolve {
				return edit{}, errChange
			}
			idx = i
		}
	}
	text := "DOMAIN," + c.Domain
	switch {
	case c.Action == "manual_add" && idx < 0:
		sec.Rules = append(slices.Clone(sec.Rules), text)
		e.diff = []string{"+ " + c.Layer + " " + c.Section + " " + text}
	case c.Action == "manual_remove" && idx >= 0:
		e.diff = []string{"- " + c.Layer + " " + c.Section + " " + text}
		if len(sec.Rules) == 1 {
			e.diff = append(e.diff, "- "+c.Layer+" section "+c.Section+" → "+ref("category", sec.Category))
			o.Sections = slices.Delete(o.Sections, at, at+1)
		} else {
			sec.Rules = slices.Delete(slices.Clone(sec.Rules), idx, idx+1)
		}
	default:
		return edit{}, errChange
	}
	return e, nil
}

// Check the local definitions as well as the resolved rules in edit.domains:
// a later feed can temporarily remove a broad rule or a whole section.
func (e *edit) localExact(o *model.Overlay) bool {
	isExact := func(text string) bool {
		r, err := rules.ParseRule(text)
		return err == nil && exactDomain(r)
	}
	sections := make(map[string]bool)
	for _, sec := range o.Sections {
		if sec.Op != model.OpAdd || sec.Category != e.category || e.section != "" && sec.ID != e.section {
			continue
		}
		if sec.URL != "" {
			return false
		}
		sections[sec.ID] = true
		for _, text := range sec.Rules {
			if !isExact(text) {
				return false
			}
		}
	}
	for _, op := range o.Rules {
		if sections[op.Section] && op.Op == model.OpAdd && !isExact(op.Rule) {
			return false
		}
	}
	e.localSections = sections
	return len(sections) != 0
}

func explicit(t model.Target) bool {
	return t.Kind == model.ToDirect || t.Kind == model.ToLine && idPattern.MatchString(t.Line)
}

func (e *edit) retarget(op *model.CategoryOp) error {
	t := target(e.Line)
	if op.Target == nil || !explicit(*op.Target) || *op.Target == t {
		return errChange
	}
	name := ref("layer", e.layer) + " " + ref("category", e.category) + " → "
	e.diff = []string{"- " + name + destination(model.Config{}, *op.Target), "+ " + name + e.Line}
	op.Target = &t
	return nil
}

// Each exception owns exactly one category and section. No other exception
// depends on either, so publishing a subset doesn't invalidate the remainder.
func (e *edit) exception(o *model.Overlay, before []snapshot) error {
	anchor := ""
	if e.Match != "" {
		p, err := ParsePattern(e.Change)
		if err != nil {
			return err
		}
		e.pattern = p
		for _, s := range before {
			id, err := dynamicAnchor(s, p)
			if err != nil {
				return err
			}
			category, section := p.ids(s.Sections[s.index(id)].Origin)
			if anchor != "" && (anchor != id || category != e.category) {
				return errAnchor
			}
			e.category, e.section, anchor = category, section, id
		}
	} else {
		e.category, e.section = ref("AI", e.Domain), ref("ai-rule", e.Domain)
	}
	ci := slices.IndexFunc(o.Categories, func(c model.CategoryOp) bool { return c.Name == e.category })
	si := slices.IndexFunc(o.Sections, func(s model.SectionOp) bool { return s.ID == e.section })
	text := e.rule().String()
	label := ref("category", e.category)
	section := "section " + ref("section", e.section) + " " + safeRule(e.rule()) + " → " + label
	if ci >= 0 || si >= 0 {
		if ci < 0 || si < 0 {
			return errChange
		}
		cat, sec := o.Categories[ci], o.Sections[si]
		if cat.Op != model.OpAdd || cat.Target == nil || !explicit(*cat.Target) || sec.Op != model.OpAdd || sec.Category != e.category || sec.URL != "" || !slices.Equal(sec.Rules, []string{text}) {
			return errChange
		}
		if e.Action == "set" {
			return e.retarget(&o.Categories[ci])
		}
		e.diff = []string{"- " + section, "- " + label + " → " + destination(model.Config{}, *cat.Target)}
		o.Sections = slices.Delete(o.Sections, si, si+1)
		o.Categories = slices.Delete(o.Categories, ci, ci+1)
		return nil
	}
	if e.Action != "set" {
		return errChange
	}
	position := len(o.Sections)
	for _, s := range before {
		if s.categories[e.category].Name != "" || s.index(e.section) >= 0 {
			return errChange
		}
		if e.Match != "" {
			continue
		}
		m := s.match(e.Domain)
		if m.section != "" {
			id := m.section
			if _, dynamic := s.patterns[id]; dynamic {
				// Share its non-AI anchor; deleting the dynamic rule must not
				// invalidate the higher-priority exact exception.
				i := slices.IndexFunc(o.Sections, func(op model.SectionOp) bool { return op.ID == id })
				if i < 0 {
					return errUnsafe
				}
				position = min(position, i)
				id = o.Sections[i].Before
			}
			if anchor != "" && anchor != id {
				return errUnsafe
			}
			anchor = id
		}
	}
	t := target(e.Line)
	o.Categories = append(o.Categories, model.CategoryOp{Op: model.OpAdd, Name: e.category, Target: &t})
	o.Sections = slices.Insert(o.Sections, position, model.SectionOp{Op: model.OpAdd, Category: e.category, ID: e.section, Rules: []string{text}, Before: anchor})
	if anchor != "" {
		section += " before " + ref("section", anchor)
	}
	e.diff = []string{"+ " + label + " → " + e.Line, "+ " + section}
	return nil
}
