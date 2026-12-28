package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"subhub/internal/core"
	"subhub/internal/identity"
	"subhub/internal/lines"
	"subhub/internal/model"
	"subhub/internal/render"
	"subhub/internal/routing"
	"subhub/internal/rules"
	"subhub/internal/store"
)

var adapters = map[string]render.Adapter{FormatMihomo: render.Mihomo{}}

// nodeSet is the current content of all enabled sources.
type nodeSet struct {
	nodes map[string][]core.Node
	names map[string]string
	notes []string
}

func (s *Service) loadNodes() (nodeSet, error) {
	set := nodeSet{nodes: map[string][]core.Node{}, names: map[string]string{}}
	all, err := s.st.Sources()
	if err != nil {
		return set, err
	}
	for _, src := range all {
		set.names[src.ID] = src.Name
		if !src.Enabled {
			continue
		}
		p, err := s.sourceNodes(src)
		if err != nil { // only the lines that need this source are affected
			set.notes = append(set.notes, err.Error())
			continue
		}
		set.nodes[src.ID] = p.nodes
	}
	return set, nil
}

func (s *Service) baseDocument(cfg model.Config) (rules.INI, bool, error) {
	f, err := s.st.Feed(cfg.Base.URL)
	if errors.Is(err, store.ErrNotFound) || err == nil && f.Current == 0 {
		return rules.INI{}, false, nil
	}
	if err != nil {
		return rules.INI{}, false, err
	}
	ini, err := rules.ParseINI(f.Files[cfg.Base.URL])
	return ini, err == nil, err
}

// resolve stacks the chosen layers of a configuration using cached documents.
func (s *Service) resolve(cfg model.Config, layers []string) (rules.Resolved, error) {
	empty := func(message string) rules.Resolved {
		return rules.Resolved{Categories: []rules.Category{}, Sections: []rules.Section{}, Skipped: map[string]int{},
			Problems: []rules.Problem{{Object: "base", Message: message, Blocking: true}}}
	}
	if cfg.Base.URL == "" {
		return empty("还没有选择基础规则"), nil
	}
	ini, ok, err := s.baseDocument(cfg)
	if err != nil {
		return rules.Resolved{}, err
	}
	if !ok {
		return empty("基础规则还没有下载成功"), nil
	}

	in := rules.Input{Base: ini, Files: map[string]rules.List{}, Lines: cfg.Lines, DefaultLine: cfg.DefaultLine, Known: cfg.KnownCategories}
	var problems []rules.Problem
	load := func(link string) (store.Feed, bool, error) {
		f, err := s.st.Feed(link)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return f, false, err
		}
		for u, b := range f.Files {
			if _, seen := in.Files[u]; !seen {
				in.Files[u] = rules.ParseList(b)
			}
		}
		return f, f.Current != 0, nil
	}
	if _, _, err := load(cfg.Base.URL); err != nil {
		return rules.Resolved{}, err
	}
	for _, l := range cfg.Layers {
		if !slices.Contains(layers, l.ID) {
			continue
		}
		layer := rules.Layer{ID: l.ID, Name: l.Name, Overlay: l.Overlay}
		if l.Feed != nil {
			f, cached, err := load(l.Feed.URL)
			if err != nil {
				return rules.Resolved{}, err
			}
			if !cached {
				problems = append(problems, rules.Problem{Layer: l.ID, Object: l.Name, Message: "覆盖文件还没有下载成功", Blocking: true})
				continue
			}
			if layer.Overlay, err = rules.ParseOverlay(f.Files[l.Feed.URL]); err != nil {
				return rules.Resolved{}, err
			}
			layer.LineNames = true
		} else {
			for _, sec := range l.Overlay.Sections {
				if sec.Op == model.OpAdd && sec.URL != "" {
					if _, _, err := load(sec.URL); err != nil {
						return rules.Resolved{}, err
					}
				}
			}
		}
		in.Layers = append(in.Layers, layer)
	}
	r := rules.Resolve(in)
	r.Problems = append(problems, r.Problems...)
	return r, nil
}

// SubscribedOverlay returns the cached document of a layer that comes from a
// link, with lines given by ID where they exist, so that the page can show it.
func (s *Service) SubscribedOverlay(id string) (model.Overlay, error) {
	cfg, _, err := s.Draft()
	if err != nil {
		return model.Overlay{}, err
	}
	at := slices.IndexFunc(cfg.Layers, func(l model.Layer) bool { return l.ID == id && l.Feed != nil })
	if at < 0 {
		return model.Overlay{}, store.ErrNotFound
	}
	link := cfg.Layers[at].Feed.URL
	f, err := s.st.Feed(link)
	if err != nil {
		return model.Overlay{}, err
	}
	o, err := rules.ParseOverlay(f.Files[link])
	if err != nil {
		return model.Overlay{}, err
	}
	for _, c := range o.Categories {
		if c.Target == nil || c.Target.Kind != model.ToLine {
			continue
		}
		if i := slices.IndexFunc(cfg.Lines, func(l model.Line) bool { return l.Name == c.Target.Line }); i >= 0 {
			c.Target.Line = cfg.Lines[i].ID
		}
	}
	return o, nil
}

func (s *Service) build(cfg model.Config, layers []string, set nodeSet) (rules.Resolved, render.IR, []rules.Problem, error) {
	r, err := s.resolve(cfg, layers)
	if err != nil {
		return r, render.IR{}, nil, err
	}
	if layer := reservedLayer(cfg); layer != nil && slices.Contains(layers, AILayerID) {
		if routing.CheckExceptions(layer.Overlay, r) != nil {
			r.Problems = append(r.Problems, rules.Problem{Layer: AILayerID, Object: layer.Name, Blocking: true,
				Message: "AI 例外可能绕过拦截或已失效，请重新审核，必要时清空 AI 规则层"})
		}
	}
	for _, p := range r.Problems {
		if p.Blocking {
			return r, render.IR{}, r.Problems, nil
		}
	}
	ir, problems := render.Build(render.Input{Rules: r, Lines: cfg.Lines, DefaultLine: cfg.DefaultLine, Nodes: set.nodes, SourceNames: set.names, Test: cfg.Test})
	return r, ir, append(slices.Clone(r.Problems), problems...), nil
}

// Regenerate rebuilds every output from the caches and the published config.
func (s *Service) Regenerate(ctx context.Context) error {
	s.generate.Lock()
	defer s.generate.Unlock()
	return s.regenerateLocked(ctx)
}

// A crash may leave a committed version without some or all device outputs.
// Retry on startup without publishing another version or rotating any links.
func (s *Service) recoverPublication(ctx context.Context) error {
	s.generate.Lock()
	defer s.generate.Unlock()
	cfg, version, err := s.st.Published()
	if err != nil || version == 0 {
		return err
	}
	for _, device := range cfg.Devices {
		out, err := s.st.Output(device.ID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if out.ConfigVersion != version {
			return s.regenerateLocked(ctx)
		}
	}
	return nil
}

// Publication is serialized, but a concurrent fetch can still switch caches.
func (s *Service) regenerateLocked(ctx context.Context) error {
	ctx = context.WithoutCancel(ctx) // finish even when the browser goes away
	cfg, version, err := s.st.Published()
	if err != nil || version == 0 {
		return err
	}
	group, err := s.dynamicOutputGroup(cfg, version)
	if err != nil {
		return err
	}
	err = s.generateOutputs(ctx, cfg, version, group, false)
	if errors.Is(err, store.ErrInputsChanged) {
		// Re-read all inputs once, without regenerating independent devices.
		return s.generateOutputs(ctx, cfg, version, group, true)
	}
	return err
}

func (s *Service) generateOutputs(ctx context.Context, cfg model.Config, version int64, group map[string]bool, retry bool) error {
	var inputs string
	if len(group) > 1 {
		var err error
		inputs, err = s.st.InputsFingerprint()
		if err != nil {
			return err
		}
	}
	set, err := s.loadNodes()
	if err != nil {
		return err
	}
	var pending []store.OutputUpdate
	for _, d := range cfg.Devices {
		if retry && !group[d.ID] {
			continue
		}
		out, meta, err := s.renderDevice(ctx, cfg, d, set)
		if err != nil {
			s.log.Warn("output not updated", "device", d.ID, "reason", err)
			if err := s.st.OutputFailed(d.ID, err.Error(), s.now()); err != nil {
				return err
			}
			continue
		}
		out.ConfigVersion = version
		if len(group) > 1 && group[d.ID] {
			pending = append(pending, store.OutputUpdate{Output: out, Identity: meta})
			continue
		}
		if err := s.st.SaveOutput(out, meta); err != nil {
			return err
		}
	}
	// Never publish a partial refresh of a shared dynamic exception, even
	// when the last device is the only one whose subscription drifted.
	if len(group) > 1 && len(pending) == len(group) {
		return s.st.SaveOutputs(inputs, pending...)
	}
	for _, update := range pending {
		if err := s.st.OutputFailed(update.Output.Device, "共享 AI 规则层的其他设备生成失败，本次未更新，请重新审核", s.now()); err != nil {
			return err
		}
	}
	return nil
}

// Use the last delivered version, not the publication parent: after a failed
// removal or rollback the old dynamic rules still run, even across restarts.
func (s *Service) dynamicOutputGroup(cfg model.Config, version int64) (map[string]bool, error) {
	versions, err := s.st.OutputVersions()
	if err != nil {
		return nil, err
	}
	group := dynamicDevices(cfg)
	previous := map[int64]map[string]bool{}
	for _, d := range cfg.Devices {
		v := versions[d.ID]
		if group[d.ID] || v == 0 || v == version {
			continue
		}
		if _, loaded := previous[v]; !loaded {
			old, err := s.st.ConfigVersion(v)
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				return nil, err
			}
			// A pruned publication cannot prove that its outputs are independent.
			if err == nil {
				previous[v] = dynamicDevices(old)
			} else {
				previous[v] = nil
			}
		}
		if previous[v] == nil || previous[v][d.ID] {
			group[d.ID] = true
		}
	}
	return group, nil
}

func dynamicDevices(cfg model.Config) map[string]bool {
	group := map[string]bool{}
	layer := reservedLayer(cfg)
	if layer == nil || !slices.ContainsFunc(layer.Overlay.Sections, func(sec model.SectionOp) bool {
		return slices.ContainsFunc(sec.Rules, func(rule string) bool {
			return strings.HasPrefix(rule, "DOMAIN-SUFFIX,") || strings.HasPrefix(rule, "DOMAIN-REGEX,")
		})
	}) {
		return group
	}
	for _, device := range cfg.Devices {
		if slices.Contains(device.Layers, AILayerID) {
			group[device.ID] = true
		}
	}
	return group
}

func (s *Service) renderDevice(ctx context.Context, cfg model.Config, d model.Device, set nodeSet) (out store.Output, meta identity.Output, err error) {
	_, ir, problems, err := s.build(cfg, d.Layers, set)
	if err != nil {
		return out, meta, err
	}
	notes := slices.Clone(set.notes)
	var blocking []string
	for _, p := range problems {
		if text := problemText(cfg, p); p.Blocking {
			blocking = append(blocking, text)
		} else {
			notes = append(notes, text)
		}
	}
	if len(blocking) > 0 {
		return out, meta, errors.New(strings.Join(blocking, "；"))
	}
	adapter := adapters[d.Format]
	if adapter == nil {
		return out, meta, errors.New("输出格式不支持")
	}
	unmarked, err := adapter.Render(ir)
	if err != nil {
		return out, meta, err
	}
	key := sha256.Sum256(unmarked)
	meta = ir.Identity()
	meta.Device, meta.DeviceName, meta.ContentKey = d.ID, d.Name, hex.EncodeToString(key[:])
	previous, err := s.st.IdentityByContent(d.ID, meta.ContentKey)
	switch {
	case errors.Is(err, store.ErrNotFound):
		var id [16]byte
		_, _ = rand.Read(id[:])
		meta.ID = hex.EncodeToString(id[:])
	case err != nil:
		return out, meta, err
	default:
		meta.ID = previous.ID
	}
	ir = ir.WithMarker(meta.ID)
	content, err := adapter.Render(ir)
	if err != nil {
		return out, meta, err
	}

	// Rules whose data file is missing cannot be checked here, but clients
	// bring their own data, so they stay in the real output.
	check := content
	if missing := s.missingGeo(ir); len(missing) > 0 {
		notes = append(notes, fmt.Sprintf("缺少 GEO 数据文件，%s 规则没有经过校验", strings.Join(missing, "、")))
		if check, err = adapter.Render(ir.Without(missing...)); err != nil {
			return out, meta, err
		}
	}
	if err := core.Validate(ctx, s.exe, s.geoDir, check); err != nil {
		return out, meta, fmt.Errorf("生成的配置没有通过校验：%w", err)
	}
	sum := sha256.Sum256(content)
	out = store.Output{Device: d.ID, Content: content, ETag: hex.EncodeToString(sum[:16]), At: s.now(), Notes: notes}
	return out, meta, nil
}

func problemText(cfg model.Config, p rules.Problem) string {
	object := p.Object
	if link, _, ok := strings.Cut(object, "#"); ok && strings.Contains(link, "://") {
		object = shortLink(link)
	} else if strings.HasPrefix(object, "own:") {
		object = "自己添加的规则"
	}
	for _, l := range cfg.Layers {
		if l.ID == p.Layer && l.Name != object {
			return fmt.Sprintf("%s（%s）：%s", object, l.Name, p.Message)
		}
	}
	return object + "：" + p.Message
}

// Serve returns the output for a link secret without any outgoing request.
func (s *Service) Serve(token string) (store.Output, error) {
	out, err := s.st.OutputByToken(token)
	if err != nil {
		return out, err
	}
	cfg, version, err := s.st.Published()
	if err != nil {
		return out, err
	}
	if version != 0 && !slices.ContainsFunc(cfg.Devices, func(d model.Device) bool { return d.ID == out.Device }) {
		return store.Output{}, store.ErrNotFound // removed, but still in the history
	}
	return out, nil
}

// View resolves the draft with the given layers.
func (s *Service) View(layers []string) (rules.Resolved, error) {
	cfg, _, err := s.Draft()
	if err != nil {
		return rules.Resolved{}, err
	}
	return s.resolve(cfg, layers)
}

// PreviewLine lists the nodes a line would contain right now.
func (s *Service) PreviewLine(l model.Line) ([]lines.Group, error) {
	set, err := s.loadNodes()
	if err != nil {
		return nil, err
	}
	groups, err := lines.Select(l, set.nodes)
	if groups == nil {
		groups = []lines.Group{}
	}
	return groups, err
}

type TargetChange struct {
	Category string `json:"category"`
	From     string `json:"from"` // empty: new category
	To       string `json:"to"`   // empty: removed category
}

// DeviceSummary compares the draft with what is published, on current caches.
type DeviceSummary struct {
	Device       string          `json:"device"`
	Name         string          `json:"name"`
	New          bool            `json:"new"`
	Targets      []TargetChange  `json:"targets"`
	RulesAdded   int             `json:"rulesAdded"`
	RulesRemoved int             `json:"rulesRemoved"`
	Reordered    bool            `json:"reordered"`
	NodesAdded   int             `json:"nodesAdded"`
	NodesRemoved int             `json:"nodesRemoved"`
	Problems     []rules.Problem `json:"problems"`
}

func (s *Service) Summary() ([]DeviceSummary, error) {
	draft, _, err := s.Draft()
	if err != nil {
		return nil, err
	}
	published, _, err := s.st.Published()
	if err != nil {
		return nil, err
	}
	set, err := s.loadNodes()
	if err != nil {
		return nil, err
	}
	out := []DeviceSummary{}
	for _, d := range draft.Devices {
		sum := DeviceSummary{Device: d.ID, Name: d.Name, New: true, Targets: []TargetChange{}, Problems: []rules.Problem{}}
		now, ir, problems, err := s.build(draft, d.Layers, set)
		if err != nil {
			return nil, err
		}
		sum.Problems = append(sum.Problems, problems...)
		var before rules.Resolved
		var beforeIR render.IR
		for _, old := range published.Devices {
			if old.ID == d.ID {
				sum.New = false
				if before, beforeIR, _, err = s.build(published, old.Layers, set); err != nil {
					return nil, err
				}
			}
		}
		sum.Targets = append(sum.Targets, compareTargets(before, published, now, draft)...)
		oldRules, newRules := ruleKeys(before), ruleKeys(now)
		sum.RulesAdded, sum.RulesRemoved = diffCount(oldRules, newRules)
		sum.Reordered = sum.RulesAdded+sum.RulesRemoved == 0 && !slices.Equal(oldRules, newRules)
		if !slices.ContainsFunc(problems, func(p rules.Problem) bool { return p.Blocking }) {
			sum.NodesAdded, sum.NodesRemoved = diffCount(nodeKeys(beforeIR), nodeKeys(ir))
		}
		out = append(out, sum)
	}
	return out, nil
}

func targetName(t model.Target, cfg model.Config) string {
	switch t.Kind {
	case model.ToDirect:
		return "直连"
	case model.ToReject:
		return "拦截"
	case model.ToDefault:
		t.Line = cfg.DefaultLine
	}
	for _, l := range cfg.Lines {
		if l.ID == t.Line {
			return l.Name
		}
	}
	return "未设置"
}

func compareTargets(old rules.Resolved, oldCfg model.Config, now rules.Resolved, cfg model.Config) []TargetChange {
	before := map[string]string{}
	for _, c := range old.Categories {
		before[c.Name] = targetName(c.Target, oldCfg)
	}
	var out []TargetChange
	for _, c := range now.Categories {
		to := targetName(c.Target, cfg)
		if before[c.Name] != to {
			out = append(out, TargetChange{Category: c.Name, From: before[c.Name], To: to})
		}
		delete(before, c.Name)
	}
	for _, c := range old.Categories {
		if from, gone := before[c.Name]; gone {
			out = append(out, TargetChange{Category: c.Name, From: from})
		}
	}
	return out
}

func ruleKeys(r rules.Resolved) []string {
	var out []string
	for _, sec := range r.Sections {
		for _, rule := range sec.Rules {
			out = append(out, rule.String()+"\x00"+sec.Category)
		}
	}
	return out
}

func nodeKeys(ir render.IR) []string {
	var out []string
	for _, n := range ir.Proxies {
		out = append(out, n.Name)
	}
	return out
}

func diffCount(old, now []string) (added, removed int) {
	count := map[string]int{}
	for _, k := range old {
		count[k]--
	}
	for _, k := range now {
		count[k]++
	}
	for _, n := range count {
		if n > 0 {
			added += n
		} else {
			removed -= n
		}
	}
	return added, removed
}

type DeviceStatus struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Ready     bool      `json:"ready"` // has content to serve
	Error     string    `json:"error"`
	Notes     []string  `json:"notes"`
	At        time.Time `json:"at"`
	FetchedAt time.Time `json:"fetchedAt"`
}

type Status struct {
	Dirty    bool           `json:"dirty"`
	Revision int64          `json:"revision"`
	Version  int64          `json:"version"`
	Devices  []DeviceStatus `json:"devices"`
}

func (s *Service) Status() (Status, error) {
	st := Status{Devices: []DeviceStatus{}}
	draft, rev, err := s.st.Draft()
	if err != nil {
		return st, err
	}
	published, version, err := s.st.Published()
	if err != nil {
		return st, err
	}
	st.Revision, st.Version, st.Dirty = rev, version, dirty(draft, rev, published, version)
	for _, d := range published.Devices {
		ds := DeviceStatus{ID: d.ID, Name: d.Name, Notes: []string{}}
		out, err := s.st.Output(d.ID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return st, err
		}
		ds.Ready, ds.Error, ds.At, ds.FetchedAt = out.Content != nil, out.Error, out.At, out.FetchedAt
		if ds.Error == "" && out.ConfigVersion != version {
			ds.Error = "当前版本尚未生成，可在设置中重试"
		}
		ds.Notes = append(ds.Notes, out.Notes...)
		st.Devices = append(st.Devices, ds)
	}
	return st, nil
}
