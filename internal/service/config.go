package service

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"subhub/internal/fetch"
	"subhub/internal/lines"
	"subhub/internal/model"
	"subhub/internal/render"
	"subhub/internal/rules"
	"subhub/internal/store"
)

const FormatMihomo = "mihomo"

// Draft returns the working configuration, with defaults on first use.
func (s *Service) Draft() (model.Config, int64, error) {
	cfg, rev, err := s.st.Draft()
	if rev == 0 {
		cfg.Base.IntervalHours = 24
		cfg.Test = model.TestOptions{URL: "http://www.gstatic.com/generate_204", Interval: 300, Tolerance: 50}
	}
	return withLists(cfg), rev, err
}

// Published returns the live configuration, version 0 when there is none.
func (s *Service) Published() (model.Config, int64, error) {
	cfg, version, err := s.st.Published()
	return withLists(cfg), version, err
}

// withLists avoids null in JSON, where the page expects lists.
func withLists(cfg model.Config) model.Config {
	if cfg.Lines == nil {
		cfg.Lines = []model.Line{}
	}
	if cfg.Layers == nil {
		cfg.Layers = []model.Layer{}
	}
	if cfg.Devices == nil {
		cfg.Devices = []model.Device{}
	}
	return cfg
}

// SaveDraft stores the draft unless it changed since the given revision.
func (s *Service) SaveDraft(ctx context.Context, cfg model.Config, revision int64) (int64, error) {
	old, rev, err := s.Draft()
	if err != nil {
		return 0, err
	}
	if rev != revision {
		return 0, store.ErrConflict
	}
	if !sameValue(reflect.ValueOf(reservedLayer(old)), reflect.ValueOf(reservedLayer(cfg))) {
		return 0, errors.New("AI 专用层只读，请在 AI 设置中启用或通过提案修改")
	}
	if err := checkLinesInUse(old, cfg); err != nil {
		return 0, err
	}
	if err := checkConfig(cfg); err != nil {
		return 0, err
	}
	if cfg.Base.URL != old.Base.URL {
		cfg.KnownCategories = nil
	}
	next, err := s.st.SaveDraft(cfg, revision)
	if err != nil {
		return 0, err
	}
	return next, s.ensureFeeds(ctx, cfg, false)
}

// checkLinesInUse gives a helpful message when a line in use was removed.
func checkLinesInUse(old, cfg model.Config) error {
	names := map[string]string{}
	for _, l := range old.Lines {
		names[l.ID] = l.Name
	}
	for _, l := range cfg.Lines {
		delete(names, l.ID)
	}
	for id, name := range names { // removed lines
		var users []string
		if cfg.DefaultLine == id {
			users = append(users, "默认线路")
		}
		for _, layer := range cfg.Layers {
			for _, c := range layer.Overlay.Categories {
				if layer.Feed == nil && c.Target != nil && c.Target.Kind == model.ToLine && c.Target.Line == id && !slices.Contains(users, c.Name) {
					users = append(users, c.Name)
				}
			}
		}
		if len(users) > 0 {
			return fmt.Errorf("线路“%s”正在使用，不能删除。使用它的有：%s", name, strings.Join(users, "、"))
		}
	}
	return nil
}

func checkConfig(cfg model.Config) error {
	if cfg.Base.URL != "" {
		if err := fetch.CheckURL(cfg.Base.URL); err != nil {
			return fmt.Errorf("base：%w", err)
		}
	}
	if cfg.Base.IntervalHours < 0 {
		return errors.New("base 的更新间隔无效")
	}
	unique := func(what string) func(string) error {
		seen := map[string]bool{"": true}
		return func(id string) error {
			if seen[id] {
				return fmt.Errorf("%s的标识为空或重复", what)
			}
			seen[id] = true
			return nil
		}
	}

	lineID, lineNames := unique("线路"), map[string]bool{}
	ids := map[string]bool{}
	for _, l := range cfg.Lines {
		if err := lineID(l.ID); err != nil {
			return err
		}
		ids[l.ID] = true
		if err := render.CheckName(l.Name); err != nil {
			return fmt.Errorf("线路“%s”：%w", l.Name, err)
		}
		if lineNames[l.Name] {
			return fmt.Errorf("有两条线路都叫“%s”", l.Name)
		}
		lineNames[l.Name] = true
		if l.Mode != model.ModeAuto && l.Mode != model.ModeFallback && l.Mode != model.ModeManual {
			return fmt.Errorf("线路“%s”的选择方式无效", l.Name)
		}
		if l.Health != nil {
			if err := checkLineHealth(*l.Health); err != nil {
				return fmt.Errorf("线路“%s”：%w", l.Name, err)
			}
		}
		if _, err := lines.Select(l, nil); err != nil {
			return fmt.Errorf("线路“%s”：%w", l.Name, err)
		}
	}
	if cfg.DefaultLine != "" && !ids[cfg.DefaultLine] {
		return errors.New("默认线路不存在")
	}

	layerID, layerIDs := unique("规则层"), map[string]bool{}
	for _, l := range cfg.Layers {
		if err := layerID(l.ID); err != nil {
			return err
		}
		layerIDs[l.ID] = true
		if strings.TrimSpace(l.Name) == "" {
			return errors.New("规则层需要名称")
		}
		if l.Feed != nil {
			if err := fetch.CheckURL(l.Feed.URL); err != nil {
				return fmt.Errorf("规则层“%s”：%w", l.Name, err)
			}
			if l.Feed.IntervalHours < 0 {
				return fmt.Errorf("规则层“%s”的更新间隔无效", l.Name)
			}
			continue
		}
		if err := rules.CheckOverlay(l.Overlay); err != nil {
			return fmt.Errorf("规则层“%s”：%w", l.Name, err)
		}
		if err := checkOwnRules(l.Overlay); err != nil {
			return err
		}
		for _, c := range l.Overlay.Categories {
			if c.Op == model.OpAdd {
				if err := render.CheckName(c.Name); err != nil {
					return fmt.Errorf("分类“%s”：%w", c.Name, err)
				}
			}
			if c.Target != nil && c.Target.Kind == model.ToLine && !ids[c.Target.Line] {
				return fmt.Errorf("分类“%s”指向的线路不存在", c.Name)
			}
		}
	}

	deviceID := unique("设备")
	for _, d := range cfg.Devices {
		if err := deviceID(d.ID); err != nil {
			return err
		}
		if strings.TrimSpace(d.Name) == "" {
			return errors.New("设备需要名称")
		}
		if adapters[d.Format] == nil {
			return fmt.Errorf("设备“%s”的输出格式不支持", d.Name)
		}
		for _, id := range d.Layers {
			if !layerIDs[id] {
				return fmt.Errorf("设备“%s”使用的规则层不存在", d.Name)
			}
		}
	}

	return checkTestOptions(cfg.Test)
}

func checkLineHealth(h model.LineHealth) error {
	if h.Timeout < 1000 || h.Timeout > 60000 {
		return errors.New("测速超时应为 1000 到 60000 毫秒")
	}
	if h.MaxFailedTimes < 2 || h.MaxFailedTimes > 100 {
		return errors.New("触发复测的失败次数应为 2 到 100 次")
	}
	if h.ExpectedStatus != "*" {
		code, err := strconv.Atoi(h.ExpectedStatus)
		if err != nil || len(h.ExpectedStatus) != 3 || code < 100 || code > 599 {
			return errors.New("预期状态码应为 100 到 599 或 *")
		}
	}
	if err := checkTestOptions(h.TestOptions); err != nil {
		return err
	}
	// CheckURL checks scheme and host, but a host can be just a port.
	u, err := url.Parse(h.URL)
	if err != nil || u.Hostname() == "" {
		return errors.New("测速地址缺少主机名")
	}
	if u.Port() != "" || strings.HasSuffix(u.Host, ":") {
		port, err := strconv.ParseUint(u.Port(), 10, 16)
		if err != nil || port == 0 {
			return errors.New("测速端口应为 1 到 65535")
		}
	}
	return nil
}

func checkTestOptions(test model.TestOptions) error {
	if err := fetch.CheckURL(test.URL); err != nil {
		return fmt.Errorf("测速地址：%w", err)
	}
	if test.Interval < 10 || test.Interval > 86400 || test.Tolerance < 0 || test.Tolerance > 10000 {
		return errors.New("测速间隔应为 10 到 86400 秒，容差应为 0 到 10000 毫秒")
	}
	return nil
}

// checkOwnRules rejects rules typed on the page that could never take effect.
func checkOwnRules(o model.Overlay) error {
	var all []string
	for _, r := range o.Rules {
		if r.Op == model.OpAdd {
			all = append(all, r.Rule)
		}
	}
	for _, s := range o.Sections {
		all = append(all, s.Rules...)
	}
	for _, text := range all {
		if _, err := rules.ParseRule(text); err != nil {
			return fmt.Errorf("规则“%s”无法使用：%w", text, err)
		}
	}
	return nil
}

func reservedLayer(cfg model.Config) *model.Layer {
	for i := range cfg.Layers {
		if cfg.Layers[i].ID == AILayerID {
			return &cfg.Layers[i]
		}
	}
	return nil
}

// pruneDevices forgets devices that no kept version or draft mentions. Until
// then a rollback brings a removed device back with its original link.
func (s *Service) pruneDevices() error {
	draft, _, err := s.st.Draft()
	if err != nil {
		return err
	}
	all := draft.Devices
	history, err := s.st.History()
	if err != nil {
		return err
	}
	for _, v := range history {
		cfg, err := s.st.ConfigVersion(v.Version)
		if err != nil {
			return err
		}
		all = append(all, cfg.Devices...)
	}
	var keep []string
	for _, d := range all {
		keep = append(keep, d.ID)
	}
	return s.st.PruneDevices(keep)
}

func (s *Service) History() ([]store.Version, error) { return s.st.History() }

// dirty reports whether the draft differs from what is published.
func dirty(draft model.Config, rev int64, published model.Config, version int64) bool {
	if version == 0 {
		return rev != 0
	}
	draft.KnownCategories, published.KnownCategories = nil, nil
	return !sameValue(reflect.ValueOf(draft), reflect.ValueOf(published))
}
