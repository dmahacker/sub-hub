// Package render turns resolved rules, lines and nodes into client configs.
package render

import (
	"fmt"
	"slices"
	"strings"

	"subhub/internal/core"
	"subhub/internal/identity"
	"subhub/internal/lines"
	"subhub/internal/model"
	"subhub/internal/rules"
)

// DefaultSuffix names the hidden group that always follows the server. Clients
// remember a manual choice by name, so the visible group must offer an entry
// whose name does not change when the category is redirected.
const DefaultSuffix = " · 默认"

type Input struct {
	Rules       rules.Resolved
	Lines       []model.Line
	DefaultLine string
	Nodes       map[string][]core.Node // renamed nodes by source ID
	SourceNames map[string]string
	Test        model.TestOptions
}

// IR is the client independent result handed to an Adapter.
type IR struct {
	Proxies []core.Node
	Nodes   map[string]identity.Node
	Groups  []Group
	Rules   []Rule
	Final   string
	Test    model.TestOptions
}

const (
	KindSelect   = "select"
	KindFastest  = "url-test"
	KindFallback = "fallback"

	Direct = "DIRECT"
	Reject = "REJECT"
)

type Group struct {
	Name, Kind string
	Role       string
	Members    []string
	Hidden     bool
	Health     *model.LineHealth
}

type Rule struct {
	rules.Rule
	Group string
}

// Adapter writes one client format.
type Adapter interface {
	Render(IR) ([]byte, error)
}

// Without returns a copy that lacks the given rule types.
func (ir IR) Without(types ...string) IR {
	ir.Rules = slices.DeleteFunc(slices.Clone(ir.Rules), func(r Rule) bool { return slices.Contains(types, r.Type) })
	return ir
}

// CheckName reports why a name cannot be used for a line or category.
func CheckName(name string) error {
	switch {
	case strings.TrimSpace(name) == "":
		return fmt.Errorf("名称不能为空")
	case strings.TrimSpace(name) != name:
		return fmt.Errorf("名称首尾不能有空格")
	case strings.ContainsAny(name, ",\r\n"):
		return fmt.Errorf("名称不能包含英文逗号或换行")
	case strings.HasPrefix(name, identity.MarkerPrefix):
		return fmt.Errorf("名称不能以保留前缀 %s 开头", identity.MarkerPrefix)
	case strings.HasSuffix(name, DefaultSuffix):
		return fmt.Errorf("名称不能以“%s”结尾", strings.TrimSpace(DefaultSuffix))
	case slices.Contains([]string{"DIRECT", "REJECT", "REJECT-DROP", "PASS", "PASS-RULE", "COMPATIBLE", "GLOBAL"}, strings.ToUpper(name)):
		return fmt.Errorf("“%s”是保留名称", name)
	}
	return nil
}

// Build puts everything together. Any returned problem is blocking. Lines that
// no category uses are neither checked nor included.
func Build(in Input) (IR, []rules.Problem) {
	ir := IR{Final: in.Rules.Final, Test: in.Test}
	var problems []rules.Problem
	fail := func(object, format string, args ...any) {
		problems = append(problems, rules.Problem{Object: object, Message: fmt.Sprintf(format, args...), Blocking: true})
	}

	active := map[string]bool{in.Rules.Final: true}
	for _, s := range in.Rules.Sections {
		if len(s.Rules) > 0 {
			active[s.Category] = true
		}
	}
	lineByID := map[string]model.Line{}
	for _, l := range in.Lines {
		lineByID[l.ID] = l
	}

	type destination struct{ category, target, line string }
	var categories []destination
	usedLines := map[string]bool{}
	for _, c := range in.Rules.Categories {
		if !active[c.Name] {
			continue
		}
		d := destination{category: c.Name}
		switch c.Target.Kind {
		case model.ToDirect:
			d.target = Direct
		case model.ToReject:
			d.target = Reject
		default:
			id := c.Target.Line
			if c.Target.Kind == model.ToDefault {
				id = in.DefaultLine
			}
			l, ok := lineByID[id]
			if !ok {
				fail(c.Name, "指向的线路不存在")
				continue
			}
			usedLines[id] = true
			d.target, d.line = l.Name, id
		}
		categories = append(categories, d)
	}

	var shown, hidden []Group
	selected := map[string]bool{}
	for _, l := range in.Lines {
		if !usedLines[l.ID] {
			continue
		}
		object := l.Name
		if strings.TrimSpace(object) == "" {
			object = "未命名的线路"
		}
		if err := CheckName(l.Name); err != nil {
			fail(object, "%s", err)
			continue
		}
		groups, err := lines.Select(l, in.Nodes)
		if err != nil {
			fail(object, "%s", err)
			continue
		}
		if len(groups) == 0 {
			var from []string
			for _, id := range l.Sources {
				if name := in.SourceNames[id]; name != "" {
					from = append(from, name)
				}
			}
			if len(from) == 0 {
				fail(object, "这条线路没有可用节点：还没有选择机场或节点")
			} else {
				fail(object, "这条线路没有可用节点，请检查 %s，以及线路的筛选条件", strings.Join(from, "、"))
			}
			continue
		}
		g := Group{Name: l.Name, Kind: KindFastest, Role: identity.RoleLine, Health: l.Health}
		if l.Mode == model.ModeManual {
			g.Kind = KindSelect
		}
		for _, part := range groups {
			for _, n := range part.Nodes {
				selected[n] = true
			}
			if l.Mode != model.ModeFallback {
				g.Members = append(g.Members, part.Nodes...)
				continue
			}
			g.Kind = KindFallback
			if len(part.Nodes) == 1 && lines.Own(part.Nodes[0]) {
				g.Members = append(g.Members, part.Nodes[0])
				continue
			}
			sub := Group{Name: l.Name + " · " + in.SourceNames[part.Source], Role: identity.RoleFallback, Kind: KindFastest, Members: part.Nodes, Hidden: true}
			sub.Health = l.Health
			hidden = append(hidden, sub)
			g.Members = append(g.Members, sub.Name)
		}
		shown = append(shown, g)
	}

	for _, d := range categories {
		if err := CheckName(d.category); err != nil {
			fail(d.category, "%s", err)
			continue
		}
		def := Group{Name: d.category + DefaultSuffix, Role: identity.RoleDefault, Kind: KindSelect, Members: []string{d.target}, Hidden: true}
		g := Group{Name: d.category, Role: identity.RoleCategory, Kind: KindSelect, Members: []string{def.Name}}
		if d.target != Reject {
			for _, l := range in.Lines {
				if usedLines[l.ID] && l.ID != d.line {
					g.Members = append(g.Members, l.Name)
				}
			}
		}
		g.Members = append(g.Members, Direct)
		shown, hidden = append(shown, g), append(hidden, def)
	}
	ir.Groups = append(shown, hidden...)
	ir.Proxies, ir.Nodes = pickNodes(in, selected)

	names := map[string]bool{}
	for _, p := range ir.Proxies {
		if strings.HasPrefix(p.Name, identity.MarkerPrefix) {
			fail(p.Name, "节点名称不能以保留前缀 %s 开头", identity.MarkerPrefix)
		}
		names[p.Name] = true
	}
	for _, g := range ir.Groups {
		if names[g.Name] {
			fail(g.Name, "名称重复：线路、分类和节点不能同名")
		}
		names[g.Name] = true
	}
	for _, s := range in.Rules.Sections {
		for _, r := range s.Rules {
			ir.Rules = append(ir.Rules, Rule{Rule: r, Group: s.Category})
		}
	}
	return ir, problems
}

// pickNodes returns the selected nodes and the nodes they dial through.
func pickNodes(in Input, selected map[string]bool) ([]core.Node, map[string]identity.Node) {
	type sourced struct {
		core.Node
		source string
	}
	byName := map[string]sourced{}
	for source, nodes := range in.Nodes {
		for _, n := range nodes {
			byName[n.Name] = sourced{n, source}
		}
	}
	var out []core.Node
	labels := map[string]identity.Node{}
	add := func(name string) {
		for {
			n, ok := byName[name]
			if _, added := labels[name]; !ok || added {
				return
			}
			label := identity.Node{Name: lines.Original(name), Source: n.source, SourceName: in.SourceNames[n.source], Own: lines.Own(name)}
			if v := core.MapGet(n.Raw, "type"); v != nil {
				label.Type = identity.NodeType(v.Value)
			}
			labels[name] = label
			out = append(out, n.Node)
			if v := core.MapGet(n.Raw, "dialer-proxy"); v != nil {
				name = v.Value
			} else {
				return
			}
		}
	}
	for _, l := range in.Lines {
		for _, src := range l.Sources {
			for _, n := range in.Nodes[src] {
				if selected[n.Name] {
					add(n.Name)
				}
			}
		}
	}
	return out, labels
}
