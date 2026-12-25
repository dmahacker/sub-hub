package rules

import (
	"fmt"
	"path"
	"slices"

	"subhub/internal/model"
)

type Layer struct {
	ID, Name  string
	Overlay   model.Overlay
	LineNames bool // targets name lines instead of using IDs
}

type Input struct {
	Base        INI
	Files       map[string]List // parsed .list files by URL
	Layers      []Layer         // bottom to top
	Lines       []model.Line
	DefaultLine string
	Known       []string // nil: do not flag new base categories
}

// Section is an ordered run of rules. Origin is the layer that added it, empty
// for the base.
type Section struct {
	ID        string   `json:"id"`
	Category  string   `json:"category"`
	URL       string   `json:"url,omitempty"`
	Rules     []Rule   `json:"rules"`
	Origin    string   `json:"origin,omitempty"`
	ChangedBy []string `json:"changedBy,omitempty"`
}

// Category is a group of sections with one target. ChangedBy lists the layers
// that really sent it elsewhere; TargetFrom is the last one that chose at all.
type Category struct {
	Name       string       `json:"name"`
	Target     model.Target `json:"target"`
	Origin     string       `json:"origin,omitempty"`
	TargetFrom string       `json:"targetFrom,omitempty"`
	ChangedBy  []string     `json:"changedBy,omitempty"`
	IsNew      bool         `json:"isNew,omitempty"`
}

// Problem is something the user should look at. Blocking ones stop publishing.
type Problem struct {
	Layer    string `json:"layer,omitempty"`
	Object   string `json:"object"`
	Message  string `json:"message"`
	Blocking bool   `json:"blocking"`

	Change *Change `json:"change,omitempty"` // the layer's change behind it
}

const (
	FixRemove = "remove" // drop the whole change
	FixPlace  = "place"  // forget the lost position
	FixRule   = "rule"   // drop one rule of an added section
)

// Change points at one entry of a layer's overlay and says how to resolve it.
type Change struct {
	List  string `json:"list"` // categories | sections | rules
	Index int    `json:"index"`
	Fix   string `json:"fix"`
	Rule  string `json:"rule,omitempty"`
}

type staleFunc func(c Change, object, format string, args ...any)

type Resolved struct {
	Categories []Category     `json:"categories"`
	Sections   []Section      `json:"sections"`
	Final      string         `json:"final"`
	Skipped    map[string]int `json:"skipped"`
	Problems   []Problem      `json:"problems"`
}

type resolver struct {
	Resolved
	in      Input
	missing map[string]string // category -> message about its missing line
}

// Resolve stacks the layers on the base, bottom to top. It never fails: changes
// that no longer apply are listed as problems. The input is not modified.
func Resolve(in Input) Resolved {
	r := &resolver{in: in, missing: map[string]string{}}
	r.Final = in.Base.Final
	r.Skipped = map[string]int{}
	for k, n := range in.Base.Skipped {
		r.Skipped[k] += n
	}
	for _, s := range in.Base.Sections {
		r.baseCategory(s.Category)
		sec := Section{ID: s.ID, Category: s.Category, URL: s.URL}
		if s.Inline != nil {
			sec.Rules = []Rule{*s.Inline}
		} else {
			sec.Rules = r.file("", s.ID, s.URL)
		}
		r.Sections = append(r.Sections, sec)
	}
	r.baseCategory(in.Base.Final)
	for _, l := range in.Layers {
		r.apply(l)
	}

	counted := map[string]bool{}
	for _, s := range r.Sections {
		if s.URL != "" && !counted[s.URL] {
			counted[s.URL] = true
			for k, n := range in.Files[s.URL].Skipped {
				r.Skipped[k] += n
			}
		}
	}
	r.checkTargets()
	return r.Resolved
}

func (r *resolver) baseCategory(name string) {
	if r.category(name) == nil {
		r.Categories = append(r.Categories, Category{
			Name: name, Target: r.in.Base.Defaults[name],
			IsNew: r.in.Known != nil && !slices.Contains(r.in.Known, name),
		})
	}
}

func (r *resolver) category(name string) *Category {
	for i := range r.Categories {
		if r.Categories[i].Name == name {
			return &r.Categories[i]
		}
	}
	return nil
}

func (r *resolver) section(id string) int {
	return slices.IndexFunc(r.Sections, func(s Section) bool { return s.ID == id })
}

func (r *resolver) file(layer, id, url string) []Rule {
	f, ok := r.in.Files[url]
	if !ok {
		r.Problems = append(r.Problems, Problem{Layer: layer, Object: id, Message: fmt.Sprintf("规则文件 %s 还没有下载成功", path.Base(url)), Blocking: true})
	}
	return slices.Clone(f.Rules)
}

func (r *resolver) apply(l Layer) {
	stale := func(c Change, object, format string, args ...any) {
		r.Problems = append(r.Problems, Problem{Layer: l.ID, Object: object, Message: fmt.Sprintf(format, args...), Change: &c})
	}
	for i, op := range l.Overlay.Categories {
		c := r.category(op.Name)
		known := c != nil
		switch op.Op {
		case model.OpDisable: // applied last, so positions can still refer to it
			continue
		case model.OpAdd:
			if c == nil {
				r.Categories = append(r.Categories, Category{Name: op.Name, Origin: l.ID})
				c = &r.Categories[len(r.Categories)-1]
			}
		case model.OpSet:
			if c == nil {
				stale(Change{List: "categories", Index: i, Fix: FixRemove}, op.Name, "分类已不存在，改去向没有生效")
				continue
			}
		}
		t := r.target(l, op)
		if known && r.route(t) != r.route(c.Target) {
			c.ChangedBy = append(c.ChangedBy, l.ID)
		}
		c.Target, c.TargetFrom = t, l.ID
	}
	for i, op := range l.Overlay.Sections {
		if op.Op != model.OpDisable {
			r.applySection(l, i, op, stale)
		}
	}
	for i, op := range l.Overlay.Rules {
		r.applyRule(l, i, op, stale)
	}
	// Disabling comes last, so the layer's other changes to the same object stay
	// valid and take effect again once it is enabled.
	for i, op := range l.Overlay.Sections {
		if op.Op != model.OpDisable {
			continue
		}
		if at := r.section(op.ID); at >= 0 {
			r.Sections = slices.Delete(r.Sections, at, at+1)
		} else {
			stale(Change{List: "sections", Index: i, Fix: FixRemove}, op.ID, "规则段已不存在，不需要再停用")
		}
	}
	for i, op := range l.Overlay.Categories {
		if op.Op != model.OpDisable {
			continue
		}
		change := Change{List: "categories", Index: i, Fix: FixRemove}
		switch {
		case r.category(op.Name) == nil:
			stale(change, op.Name, "分类已不存在，不需要再停用")
		case op.Name == r.Final:
			stale(change, op.Name, "兜底分类不能停用，只能改去向")
		default:
			r.Categories = slices.DeleteFunc(r.Categories, func(c Category) bool { return c.Name == op.Name })
			r.Sections = slices.DeleteFunc(r.Sections, func(s Section) bool { return s.Category == op.Name })
		}
	}
}

// route makes targets comparable: following the default line is the same as
// choosing that line.
func (r *resolver) route(t model.Target) model.Target {
	if t.Kind == model.ToDefault {
		return model.Target{Kind: model.ToLine, Line: r.in.DefaultLine}
	}
	return t
}

func (r *resolver) target(l Layer, op model.CategoryOp) model.Target {
	delete(r.missing, op.Name)
	if op.Target == nil {
		return model.Target{Kind: model.ToDefault}
	}
	t := *op.Target
	if t.Kind != model.ToLine {
		return t
	}
	for _, line := range r.in.Lines {
		if l.LineNames && line.Name == t.Line || !l.LineNames && line.ID == t.Line {
			t.Line = line.ID
			return t
		}
	}
	r.missing[op.Name] = "指向的线路已不存在"
	if l.LineNames {
		r.missing[op.Name] = fmt.Sprintf("指向的线路“%s”不存在", t.Line)
	}
	return t
}

func (r *resolver) applySection(l Layer, i int, op model.SectionOp, stale staleFunc) {
	change := Change{List: "sections", Index: i, Fix: FixRemove}
	at := r.section(op.ID)
	if op.Op == model.OpAdd {
		switch {
		case at >= 0:
			stale(change, op.ID, "已有相同标识的规则段，新增没有生效")
			return
		case r.category(op.Category) == nil:
			stale(change, op.ID, "分类“%s”已不存在，新增的规则段没有生效", op.Category)
			return
		}
		s := Section{ID: op.ID, Category: op.Category, URL: op.URL, Origin: l.ID}
		if op.URL != "" {
			s.Rules = r.file(l.ID, op.ID, op.URL)
		}
		for _, text := range op.Rules {
			rule, err := ParseRule(text)
			if err != nil {
				stale(Change{List: "sections", Index: i, Fix: FixRule, Rule: text}, op.ID, "规则“%s”没有生效：%s", text, err)
				continue
			}
			s.Rules = append(s.Rules, rule)
		}
		pos := len(r.Sections)
		if ref := op.Before + op.After; ref != "" {
			if p, ok := r.position(op); ok {
				pos = p
			} else {
				stale(Change{List: "sections", Index: i, Fix: FixPlace}, op.ID, "原来的参照位置已不存在，已放到兜底规则之前")
			}
		}
		r.Sections = slices.Insert(r.Sections, pos, s)
		return
	}

	if at < 0 {
		stale(change, op.ID, "规则段已不存在，改动没有生效")
		return
	}
	if op.Before+op.After == op.ID {
		return
	}
	if _, ok := r.position(op); !ok {
		stale(change, op.ID, "要移动到的位置已不存在，保持在原位置")
		return
	}
	s := r.Sections[at]
	s.ChangedBy = addOnce(s.ChangedBy, l.ID)
	r.Sections = slices.Delete(r.Sections, at, at+1)
	pos, _ := r.position(op)
	r.Sections = slices.Insert(r.Sections, pos, s)
}

func (r *resolver) position(op model.SectionOp) (int, bool) {
	if op.Before != "" {
		at := r.section(op.Before)
		return at, at >= 0
	}
	at := r.section(op.After)
	return at + 1, at >= 0
}

func (r *resolver) applyRule(l Layer, i int, op model.RuleOp, stale staleFunc) {
	change := Change{List: "rules", Index: i, Fix: FixRemove}
	at := r.section(op.Section)
	if at < 0 {
		stale(change, op.Section, "规则段已不存在，规则“%s”的改动没有生效", op.Rule)
		return
	}
	s := &r.Sections[at]
	rule, err := ParseRule(op.Rule)
	if err != nil {
		stale(change, op.Section, "规则“%s”没有生效：%s", op.Rule, err)
		return
	}
	if op.Op == model.OpRemove {
		before := len(s.Rules)
		s.Rules = slices.DeleteFunc(s.Rules, func(x Rule) bool { return x.Type == rule.Type && x.Value == rule.Value })
		if len(s.Rules) == before {
			stale(change, op.Section, "规则“%s”已不存在，不需要再删除", op.Rule)
			return
		}
	} else {
		rule.Origin = l.ID
		pos := len(s.Rules)
		if op.Position == "start" {
			pos = 0
		}
		s.Rules = slices.Insert(s.Rules, pos, rule)
	}
	s.ChangedBy = addOnce(s.ChangedBy, l.ID)
}

func addOnce(list []string, s string) []string {
	if slices.Contains(list, s) {
		return list
	}
	return append(slices.Clone(list), s)
}

func (r *resolver) checkTargets() {
	needDefault := false
	for _, c := range r.Categories {
		if msg := r.missing[c.Name]; msg != "" {
			r.Problems = append(r.Problems, Problem{Layer: c.TargetFrom, Object: c.Name, Message: msg, Blocking: true})
		}
		needDefault = needDefault || c.Target.Kind == model.ToDefault
	}
	if needDefault && !slices.ContainsFunc(r.in.Lines, func(l model.Line) bool { return l.ID == r.in.DefaultLine }) {
		r.Problems = append(r.Problems, Problem{Object: "默认线路", Message: "还没有线路，请先新建一条", Blocking: true})
	}
}
