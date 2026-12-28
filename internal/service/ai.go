package service

import (
	"context"
	"errors"
	"slices"

	"subhub/internal/model"
	"subhub/internal/routing"
	"subhub/internal/rules"
	"subhub/internal/store"
)

const AILayerID = routing.LayerID

// PrepareAILayer is a human-only operation. It never publishes a draft or
// accepts rules from the caller. Device opt-out uses the normal draft editor.
func (s *Service) PrepareAILayer(devices []string) error {
	return s.PrepareAILayerAt(devices, nil)
}

// PrepareAILayerAt also checks the revision displayed by the workspace, when supplied.
func (s *Service) PrepareAILayerAt(devices []string, expected *int64) error {
	cfg, rev, err := s.Draft()
	if err != nil {
		return err
	}
	pub, base, err := s.Published()
	if err != nil {
		return err
	}
	if base == 0 || (expected != nil && *expected != rev) || dirty(cfg, rev, pub, base) {
		return store.ErrConflict
	}
	if len(devices) == 0 {
		return errors.New("请选择使用 AI 规则的订阅设备")
	}
	if slices.ContainsFunc(cfg.Layers, func(l model.Layer) bool { return l.ID == AILayerID }) {
		return errors.New("AI 规则层已存在，请在设备页选择启用")
	}
	cfg.Layers = append(cfg.Layers, model.Layer{ID: AILayerID, Name: "AI 分流建议"})
	matched := 0
	for i, d := range cfg.Devices {
		if slices.Contains(devices, d.ID) {
			matched++
			cfg.Devices[i].Layers = append(d.Layers, AILayerID)
		}
	}
	if matched != len(devices) {
		return errors.New("设备无效或重复")
	}
	if err := checkConfig(cfg); err != nil {
		return err
	}
	_, err = s.st.SaveDraft(cfg, rev)
	return err
}

// ResetAILayer stages only an empty overlay. A stale anchor can make the
// published configuration impossible to preview, so validate the clean
// candidate, not the broken baseline. Publication still needs manual review.
func (s *Service) ResetAILayer(ctx context.Context, revision int64) error {
	s.generate.Lock()
	defer s.generate.Unlock()
	cfg, p, err := s.cleanBase()
	if err != nil {
		return err
	}
	if revision != p.Revision {
		return store.ErrConflict
	}
	layer := reservedLayer(cfg)
	if layer == nil || layer.Feed != nil || len(layer.Overlay.Sections) == 0 {
		return errors.New("没有可清空的 AI 规则")
	}
	layer.Overlay = model.Overlay{}
	if err := s.validateCandidate(ctx, cfg); err != nil {
		return err
	}
	_, err = s.st.SaveDraft(cfg, revision)
	return err
}

func (s *Service) AIResolve(cfg model.Config, layers []string) (rules.Resolved, error) {
	return s.resolve(cfg, layers)
}

// CheckAIOutput performs the same validation as subscription generation but
// never saves content, markers, tokens or failed-output status.
func (s *Service) CheckAIOutput(ctx context.Context, cfg model.Config, devices []string) error {
	if err := checkConfig(cfg); err != nil {
		return err
	}
	set, err := s.loadNodes()
	if err != nil {
		return err
	}
	for _, d := range cfg.Devices {
		if !slices.Contains(devices, d.ID) {
			continue
		}
		if _, _, err := s.renderDevice(ctx, cfg, d, set); err != nil {
			return errors.New("候选订阅无法生成，请检查规则和线路")
		}
	}
	return nil
}

func (s *Service) AIRevision() (revision int64, changed bool, err error) {
	draft, rev, err := s.Draft()
	if err != nil {
		return 0, false, err
	}
	cfg, base, err := s.Published()
	if err != nil {
		return 0, false, err
	}
	return rev, dirty(draft, rev, cfg, base), nil
}
