// Package routing compiles reviewed changes to local rule overlays. It never
// fetches rule sources, modifies a draft or publishes a configuration.
package routing

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"subhub/internal/model"
	"subhub/internal/rules"
)

const LayerID = "subhub-ai-v1"

type Resolve func(model.Config, []string) (rules.Resolved, error)

type Change struct {
	Action   string `json:"action"`
	Name     string `json:"name,omitempty"` // Display metadata only, never compiled into a rule.
	Domain   string `json:"domain,omitempty"`
	Match    string `json:"match,omitempty"`
	Pattern  string `json:"pattern,omitempty"`
	Line     string `json:"line,omitempty"`
	Layer    string `json:"layer,omitempty"`
	Section  string `json:"section,omitempty"`
	Category string `json:"category,omitempty"`
	Before   string `json:"before,omitempty"`
}

type Result struct {
	Manual    bool       `json:"manual"`
	Devices   []string   `json:"devices"`
	Diff      []string   `json:"diff"`
	Routes    []Route    `json:"routes"`
	Warnings  []string   `json:"warnings"`
	Conflicts []Conflict `json:"conflicts,omitempty"`
	dynamic   *dynamicPreview
}

type Conflict struct {
	Kind      string `json:"kind"`
	Device    string `json:"device"`
	Rule      string `json:"rule"`
	Line      string `json:"line"`
	Detail    string `json:"detail"`
	Uncertain bool   `json:"uncertain"`
}

type Route struct {
	Device    string `json:"device"`
	Domain    string `json:"domain"`
	Before    string `json:"before"`
	After     string `json:"after"`
	Uncertain bool   `json:"uncertain"`
	Shadowed  bool   `json:"shadowed"`
}

var (
	errChange = errors.New("仅支持定位明确的本地域名变更，请检查操作、引用和线路")
	errScope  = errors.New("没有可用的授权设备，或共享层超出授权范围，请使用单独的层或扩大授权")
	errRules  = errors.New("规则解析或引用校验失败，请先检查已发布配置")
	errUnsafe = errors.New("不能修改或绕过拦截、默认或兜底规则，或无法确认变更范围")

	ErrManualBatch     = errors.New("涉及人工规则的变更必须单独提出并审批")
	ErrAILayerDisabled = errors.New("授权设备未启用已发布的 AI 专用层")

	idPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
	hostLabel = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)
)

func validDomain(s string) bool {
	if len(s) > 253 || !strings.Contains(s, ".") {
		return false
	}
	for label := range strings.SplitSeq(s, ".") {
		if !hostLabel.MatchString(label) {
			return false
		}
	}
	// A numeric final label can denote an IP address rather than a name.
	return strings.Trim(s[strings.LastIndexByte(s, '.')+1:], "0123456789") != ""
}

func validLine(cfg model.Config, id string) bool {
	return idPattern.MatchString(id) && id != "default" && id != "direct" && id != "reject" &&
		slices.ContainsFunc(cfg.Lines, func(l model.Line) bool { return l.ID == id })
}

func target(line string) model.Target {
	if line == model.ToDirect {
		return model.Target{Kind: model.ToDirect}
	}
	return model.Target{Kind: model.ToLine, Line: line}
}

func destination(cfg model.Config, t model.Target) string {
	switch t.Kind {
	case model.ToDefault:
		return cfg.DefaultLine
	case model.ToLine:
		return t.Line
	default:
		return t.Kind
	}
}

// A proposal can have independent AI exceptions, or a single manual change.
// Reject surplus fields as well: they must not survive as misleading evidence.
func checkChanges(cfg model.Config, changes []Change) (int, error) {
	if len(changes) == 0 || len(changes) > 100 {
		return -1, errChange
	}
	layer := LayerID
	seen := map[string]bool{}
	for _, c := range changes {
		if c.Match != "" || c.Pattern != "" {
			if c.Action != "set" && c.Action != "remove" {
				return -1, errChange
			}
			if len(changes) != 1 {
				return -1, ErrManualBatch
			}
			if _, err := ParsePattern(c); err != nil {
				return -1, err
			}
		}
		if strings.HasPrefix(c.Action, "manual_") {
			if len(changes) != 1 {
				return -1, ErrManualBatch
			}
			layer = ""
			for _, l := range cfg.Layers {
				if l.ID != LayerID && l.Feed == nil && ref("layer", l.ID) == c.Layer {
					layer = l.ID
				}
			}
		}
		withDomain := c.Action == "set" || c.Action == "remove" || c.Action == "manual_add" || c.Action == "manual_remove"
		withLine := c.Action == "set" || c.Action == "manual_target"
		withSection := c.Action == "manual_add" || c.Action == "manual_remove" || c.Action == "manual_move"
		if !withDomain && !withLine && !withSection || withDomain != (c.Domain != "") || withLine != (c.Line != "") ||
			withSection != (c.Section != "") || (c.Action == "manual_target") != (c.Category != "") ||
			(c.Action == "manual_move") != (c.Before != "") || (layer != LayerID) != (c.Layer != "") ||
			withLine && c.Line != "direct" && !validLine(cfg, c.Line) {
			return -1, errChange
		}
		if withDomain {
			if !validDomain(c.Domain) || seen[strings.ToLower(c.Domain)] {
				return -1, errChange
			}
			seen[strings.ToLower(c.Domain)] = true
		}
	}
	at := slices.IndexFunc(cfg.Layers, func(l model.Layer) bool { return layer != "" && l.ID == layer && l.Feed == nil })
	if at < 0 {
		if layer == LayerID {
			return -1, ErrAILayerDisabled
		}
		return -1, errChange
	}
	return at, nil
}

type snapshot struct {
	rules.Resolved
	categories map[string]rules.Category
	patterns   map[string]Pattern // only verified, isolated AI sections
}

func load(cfg model.Config, device model.Device, resolve Resolve) (snapshot, error) {
	r, err := resolve(cfg, device.Layers)
	if err != nil || len(r.Problems) != 0 || r.Final == "" {
		return snapshot{}, errRules
	}
	s, err := resolvedSnapshot(r)
	if err != nil {
		return snapshot{}, err
	}
	for _, c := range r.Categories {
		switch c.Target.Kind {
		case model.ToLine, model.ToDefault:
			if !validLine(cfg, destination(cfg, c.Target)) {
				return snapshot{}, errRules
			}
		case model.ToReject, model.ToDirect:
		default:
			return snapshot{}, errRules
		}
	}
	if slices.Contains(device.Layers, LayerID) {
		for _, layer := range cfg.Layers {
			if layer.ID != LayerID {
				continue
			}
			if layer.Feed != nil {
				return snapshot{}, errUnsafe
			}
			if err := s.checkExceptions(layer.Overlay); err != nil {
				return snapshot{}, err
			}
		}
	}
	return s, nil
}

func resolvedSnapshot(r rules.Resolved) (snapshot, error) {
	s := snapshot{Resolved: r, categories: make(map[string]rules.Category)}
	for _, c := range r.Categories {
		if c.Name == "" || s.categories[c.Name].Name != "" {
			return snapshot{}, errRules
		}
		s.categories[c.Name] = c
	}
	if s.categories[r.Final].Name == "" {
		return snapshot{}, errRules
	}
	seen := map[string]bool{}
	for _, sec := range r.Sections {
		if sec.ID == "" || seen[sec.ID] || s.categories[sec.Category].Name == "" {
			return snapshot{}, errRules
		}
		seen[sec.ID] = true
	}
	return s, nil
}

func (s snapshot) index(id string) int {
	return slices.IndexFunc(s.Sections, func(sec rules.Section) bool { return sec.ID == id })
}

// Preview requires complete authorization for the edited layer. Resolve must
// read the same cached inputs throughout; the caller validates generation and
// binds those inputs to the approval. No partial result is returned on failure.
func Preview(cfg model.Config, devices []string, changes []Change, resolve Resolve) (model.Config, Result, error) {
	return buildPreview(cfg, devices, changes, resolve, false)
}

// AdminPreview performs exactly the same checks as Preview but describes
// edited rules and covered manual rules for the authenticated approval UI.
func AdminPreview(cfg model.Config, devices []string, changes []Change, resolve Resolve) (model.Config, Result, error) {
	return buildPreview(cfg, devices, changes, resolve, true)
}

type previewResult struct {
	Result
	admin bool
}

func buildPreview(cfg model.Config, devices []string, changes []Change, resolve Resolve, admin bool) (model.Config, Result, error) {
	at, err := checkChanges(cfg, changes)
	if err != nil {
		return model.Config{}, Result{}, err
	}
	var affected []model.Device
	outsideScope := false
	for _, d := range cfg.Devices {
		if slices.Contains(d.Layers, cfg.Layers[at].ID) {
			if !idPattern.MatchString(d.ID) || !slices.Contains(devices, d.ID) {
				outsideScope = true
				continue
			}
			affected = append(affected, d)
		}
	}
	// Do not reveal whether devices outside the grant have enabled this layer.
	if len(affected) == 0 && cfg.Layers[at].ID == LayerID {
		return model.Config{}, Result{}, ErrAILayerDisabled
	}
	if len(affected) == 0 || outsideScope {
		return model.Config{}, Result{}, errScope
	}
	var before []snapshot
	for _, d := range affected {
		if changes[0].Match != "" && d.Format != "mihomo" {
			return model.Config{}, Result{}, errors.New("动态规则仅支持 Mihomo 输出")
		}
		s, err := load(cfg, d, resolve)
		if err != nil {
			return model.Config{}, Result{}, err
		}
		before = append(before, s)
	}
	next := cfg
	next.Layers = slices.Clone(cfg.Layers)
	layer := &next.Layers[at]
	layer.Overlay.Categories = slices.Clone(layer.Overlay.Categories)
	layer.Overlay.Sections = slices.Clone(layer.Overlay.Sections)
	result := previewResult{Result: Result{Manual: layer.ID != LayerID}, admin: admin}
	var edits []edit
	for _, c := range changes {
		c.Domain = strings.ToLower(c.Domain)
		e, err := compile(layer, c, before)
		if err != nil {
			return model.Config{}, Result{}, err
		}
		edits = append(edits, e)
		if e.Match != "" {
			result.Manual = true
			result.dynamic = &dynamicPreview{pattern: e.pattern, section: e.section, remove: e.Action == "remove", defaultLine: cfg.DefaultLine, devices: make(map[string]routeSnapshots)}
		}
		if !admin {
			result.Diff = append(result.Diff, e.diff...)
		} else if e.Action == "manual_target" {
			// Keep the actual overlay edit even when a section is disabled.
			name := fmt.Sprintf("第 %d 层 · 第 %d 项分类去向 → ", at+1, e.categoryIndex+1)
			old := cfg.Layers[at].Overlay.Categories[e.categoryIndex].Target
			result.Diff = append(result.Diff, "- "+name+destination(cfg, *old), "+ "+name+e.Line)
		}
	}
	if rules.CheckOverlay(layer.Overlay) != nil {
		return model.Config{}, Result{}, errChange
	}
	for i, d := range affected {
		after, err := load(next, d, resolve)
		if err != nil {
			return model.Config{}, Result{}, err
		}
		result.Devices = append(result.Devices, d.ID)
		for _, e := range edits {
			if err := e.checkOtherLayers(cfg, d.Layers, before[i]); err != nil {
				return model.Config{}, Result{}, err
			}
			if err := e.inspect(cfg, d.ID, before[i], after, &result); err != nil {
				return model.Config{}, Result{}, err
			}
		}
	}
	if result.Manual && len(changes) != 1 {
		return model.Config{}, Result{}, ErrManualBatch
	}
	return next, result.Result, nil
}

func (r *Result) warn(kind, device, domain, rule, line, message string, uncertain bool) {
	detail := fmt.Sprintf("%s · %s：%s", device, domain, message)
	r.Warnings = append(r.Warnings, detail)
	r.Conflicts = append(r.Conflicts, Conflict{Kind: kind, Device: device, Rule: rule, Line: line, Detail: detail, Uncertain: uncertain})
}
