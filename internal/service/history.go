package service

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"subhub/internal/model"
	"subhub/internal/rules"
	"subhub/internal/store"
)

var errStaleReview = errors.New("配置或生成输入已变化，请重新预览后再确认")

// All publication paths use the same transaction. Generation is deliberately
// outside the transaction: a failed device keeps its last good output.
func (s *Service) commitLocked(ctx context.Context, cfg model.Config, p store.Publication) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	version, err := s.st.CommitPublication(cfg, s.now(), p)
	if err != nil {
		return 0, err
	}
	s.log.Info("published", "version", version)
	if err := s.pruneDevices(); err != nil {
		s.log.Error("prune devices", "error", err)
	}
	if err := s.regenerateLocked(ctx); err != nil {
		s.log.Error("regenerate after publication", "version", version, "error", err)
	}
	return version, nil
}

func stampFor(values ...any) string {
	raw, _ := json.Marshal(values)
	hash := sha256.Sum256(raw)
	return hex.EncodeToString(hash[:])
}

func (s *Service) inputsLocked() (string, error) {
	if s.geoDirty {
		if err := s.reconcileGeo(); err != nil {
			return "", fmt.Errorf("地理数据尚未同步：%w", err)
		}
	}
	return s.st.InputsFingerprint()
}

type DraftReview struct {
	Revision int64           `json:"revision"`
	Stamp    string          `json:"stamp"`
	Devices  []DeviceSummary `json:"devices"`
}

func (s *Service) ReviewDraft() (DraftReview, error) {
	s.generate.Lock()
	defer s.generate.Unlock()
	var review DraftReview
	_, rev, err := s.Draft()
	if err != nil {
		return review, err
	}
	_, base, err := s.Published()
	if err != nil {
		return review, err
	}
	inputs, err := s.inputsLocked()
	if err != nil {
		return review, err
	}
	summary, err := s.Summary()
	if err != nil {
		return review, err
	}
	_, endRev, err := s.Draft()
	if err != nil {
		return review, err
	}
	endInputs, err := s.inputsLocked()
	if err != nil {
		return review, err
	}
	if rev != endRev || inputs != endInputs {
		return review, errStaleReview
	}
	return DraftReview{rev, stampFor("draft", base, rev, inputs), summary}, nil
}

// DiscardDraft can undo an unpublished AI layer creation without allowing the
// generic editor to supply a replacement layer or modify the live snapshot.
func (s *Service) DiscardDraft(revision int64) error {
	s.generate.Lock()
	defer s.generate.Unlock()
	live, version, err := s.Published()
	if err != nil {
		return err
	}
	if version == 0 {
		return store.ErrNotFound
	}
	_, err = s.st.SaveDraft(live, revision)
	return err
}

// Publish supports revision-only callers. The Web review also pins the input
// fingerprint, so even an independent subscription refresh expires it.
func (s *Service) Publish(ctx context.Context, revision int64) error {
	_, err := s.PublishReviewed(ctx, revision, "")
	return err
}

func (s *Service) PublishReviewed(ctx context.Context, revision int64, stamp string) (int64, error) {
	s.generate.Lock()
	defer s.generate.Unlock()
	if revision <= 0 {
		return 0, store.ErrConflict
	}
	if v, err := s.st.PublishedRequest(revision, 0, 0, stamp); v != 0 || err != nil {
		return v, err
	}
	draft, rev, err := s.Draft()
	if err != nil {
		return 0, err
	}
	if rev != revision {
		return 0, store.ErrConflict
	}
	if err := checkConfig(draft); err != nil {
		return 0, err
	}
	_, base, err := s.Published()
	if err != nil {
		return 0, err
	}
	if err := s.ensureFeeds(ctx, draft, true); err != nil {
		return 0, err
	}
	inputs, err := s.inputsLocked()
	if err != nil {
		return 0, err
	}
	if stamp != "" && stamp != stampFor("draft", base, rev, inputs) {
		return 0, errStaleReview
	}
	// Manual publication acknowledges newly discovered base categories.
	if ini, ok, err := s.baseDocument(draft); err != nil {
		return 0, err
	} else if ok {
		draft.KnownCategories = []string{}
		for _, c := range rules.Resolve(rules.Input{Base: ini}).Categories {
			draft.KnownCategories = append(draft.KnownCategories, c.Name)
		}
	}
	return s.commitLocked(ctx, draft, store.Publication{Base: base, Revision: rev, Inputs: inputs, Stamp: stamp})
}

// PublishCandidate is the approval boundary. Guard must use only tx for store
// access and check the preview's inputs, authorizations and proposal state.
func (s *Service) PublishCandidate(ctx context.Context, cfg model.Config, base, revision int64, meta store.PublishMeta, guard func(*sql.Tx, int64) error) (int64, error) {
	s.generate.Lock()
	defer s.generate.Unlock()
	current, p, err := s.cleanBase()
	if err != nil {
		return 0, err
	}
	if base != p.Base || revision != p.Revision {
		return 0, store.ErrConflict
	}
	if !dirty(cfg, revision, current, base) {
		return 0, errors.New("配置没有变化")
	}
	if err := s.validateCandidate(ctx, cfg); err != nil {
		return 0, err
	}
	p.PublishMeta, p.Guard = meta, guard
	return s.commitLocked(ctx, cfg, p)
}

func (s *Service) cleanBase() (model.Config, store.Publication, error) {
	var p store.Publication
	current, base, err := s.Published()
	if err != nil {
		return current, p, err
	}
	if base == 0 {
		return current, p, errors.New("请先发布配置")
	}
	draft, rev, err := s.Draft()
	if err != nil {
		return current, p, err
	}
	if dirty(draft, rev, current, base) {
		return current, p, errors.New("请先发布或放弃未发布的草稿")
	}
	p.Base, p.Revision = base, rev
	p.Inputs, err = s.inputsLocked()
	return current, p, err
}

// Validate exclusively against cached inputs. Neither preview nor confirmation
// downloads old links, creates device tokens, or writes any generated output.
func (s *Service) validateCandidate(ctx context.Context, cfg model.Config) error {
	if err := checkConfig(cfg); err != nil {
		return err
	}
	for _, ref := range feedRefs(cfg) {
		feed, err := s.st.Feed(ref.URL)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if feed.Current == 0 {
			return fmt.Errorf("%s 缺少当前规则缓存", safeHistoryText(ref.name))
		}
	}
	set, err := s.loadNodes()
	if err != nil {
		return err
	}
	for _, line := range cfg.Lines {
		for _, source := range line.Sources {
			if _, ok := set.names[source]; !ok {
				return fmt.Errorf("线路 %s 引用的机场已不存在", safeHistoryText(line.Name))
			}
		}
	}
	for _, d := range cfg.Devices {
		resolved, err := s.resolve(cfg, d.Layers)
		if err != nil {
			return err
		}
		for _, problem := range resolved.Problems {
			if problem.Blocking || problem.Change != nil {
				return fmt.Errorf("设备 %s：%s", safeHistoryText(d.Name), safeHistoryText(problemText(cfg, problem)))
			}
		}
		if _, _, err := s.renderDevice(ctx, cfg, d, set); err != nil {
			return fmt.Errorf("设备 %s：%s", safeHistoryText(d.Name), safeHistoryText(err.Error()))
		}
	}
	return nil
}

func (s *Service) CompareHistory(from, to int64) ([]HistoryChange, error) {
	var before model.Config
	var err error
	if from != 0 {
		before, err = s.st.ConfigVersion(from)
		if err != nil {
			return nil, err
		}
	}
	after, err := s.st.ConfigVersion(to)
	if err != nil {
		return nil, err
	}
	return historyDiff(before, after), nil
}

type HistoryReview struct {
	Base  int64           `json:"base"`
	Stamp string          `json:"stamp"`
	Diff  []HistoryChange `json:"diff"`
}

func historyMeta(action string, version int64) (store.PublishMeta, error) {
	meta := store.PublishMeta{Source: "manual"}
	if version <= 0 {
		return meta, store.ErrNotFound
	}
	switch action {
	case "undo":
		meta.Title = "撤销一次发布"
		meta.Undo = version
	case "rollback":
		meta.Title = "整版回滚"
		meta.Rollback = version
	default:
		return meta, errors.New("无效的历史操作")
	}
	return meta, nil
}

func (s *Service) HistoryPreview(ctx context.Context, action string, version int64) (HistoryReview, error) {
	s.generate.Lock()
	defer s.generate.Unlock()
	meta, err := historyMeta(action, version)
	if err != nil {
		return HistoryReview{}, err
	}
	review, _, _, err := s.restoreLocked(ctx, meta, version)
	return review, err
}

func (s *Service) restoreLocked(ctx context.Context, meta store.PublishMeta, version int64) (HistoryReview, model.Config, store.Publication, error) {
	var review HistoryReview
	current, p, err := s.cleanBase()
	if err != nil {
		return review, current, p, err
	}
	cfg, err := s.st.ConfigVersion(version)
	if err != nil {
		return review, cfg, p, err
	}
	if meta.Undo != 0 {
		cfg, err = s.undo(version, cfg, current)
		if err != nil {
			return review, cfg, p, err
		}
	}
	review.Diff = historyDiff(current, cfg)
	if len(review.Diff) == 0 {
		return review, cfg, p, errors.New("配置没有变化，无需发布")
	}
	if err := s.validateCandidate(ctx, cfg); err != nil {
		return review, cfg, p, fmt.Errorf("无法恢复配置：%s", safeHistoryText(err.Error()))
	}
	end, err := s.inputsLocked()
	if err != nil {
		return review, cfg, p, err
	}
	if end != p.Inputs {
		return review, cfg, p, errStaleReview
	}
	p.PublishMeta = meta
	p.Stamp = stampFor(meta, p.Base, p.Revision, p.Inputs, cfg)
	review.Base, review.Stamp = p.Base, p.Stamp
	return review, cfg, p, nil
}

func (s *Service) undo(version int64, target, current model.Config) (model.Config, error) {
	history, err := s.History()
	if err != nil {
		return current, err
	}
	i := slices.IndexFunc(history, func(v store.Version) bool { return v.Version == version })
	if i < 0 || i+1 >= len(history) || history[i+1].Version != history[i].Parent {
		return current, errors.New("父版本不存在或已过期，不能单独撤销")
	}
	parent, err := s.st.ConfigVersion(history[i].Parent)
	if err != nil {
		return current, err
	}
	// A later edit and reversion of the same field must not look like an
	// untouched field. The complete intervening chain fits in the 20 snapshots.
	for j := i - 1; j > 0; j-- {
		intermediate, err := s.st.ConfigVersion(history[j].Version)
		if err != nil {
			return current, err
		}
		if _, err := s.undoSnapshot(parent, target, intermediate); err != nil {
			return current, err
		}
	}
	return s.undoSnapshot(parent, target, current)
}

func (s *Service) ConfirmHistory(ctx context.Context, action string, version int64, stamp string) (int64, error) {
	if stamp == "" {
		return 0, errStaleReview
	}
	meta, err := historyMeta(action, version)
	if err != nil {
		return 0, err
	}
	s.generate.Lock()
	defer s.generate.Unlock()
	if v, err := s.st.PublishedRequest(0, meta.Undo, meta.Rollback, stamp); v != 0 || err != nil {
		return v, err
	}
	_, cfg, p, err := s.restoreLocked(ctx, meta, version)
	if err != nil {
		return 0, err
	}
	if stamp != p.Stamp {
		return 0, errStaleReview
	}
	return s.commitLocked(ctx, cfg, p)
}

// Rollback is the legacy in-process entry point. Web clients must explicitly
// present the review stamp through ConfirmHistory instead.
func (s *Service) Rollback(ctx context.Context, version int64) error {
	review, err := s.HistoryPreview(ctx, "rollback", version)
	if err != nil {
		return err
	}
	_, err = s.ConfirmHistory(ctx, "rollback", version, review.Stamp)
	return err
}
