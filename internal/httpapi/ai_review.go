package httpapi

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"subhub/internal/assistant"
	"subhub/internal/evidence"
	"subhub/internal/model"
	"subhub/internal/routing"
	"subhub/internal/store"
)

type approvalRequest struct {
	ID             string `json:"id"`
	Selected       []int  `json:"selected"`
	Stamp          string `json:"stamp"`
	ConfirmDynamic bool   `json:"confirmDynamic"`
}

// A confirmation must be unambiguous: reject duplicate keys and aliases
// such as ConfirmDynamic rather than merging them into the same bool.
func (in *approvalRequest) UnmarshalJSON(data []byte) error {
	type wire approvalRequest
	return jsonv2.Unmarshal(data, (*wire)(in), jsonv2.RejectUnknownMembers(true))
}

type reviewedChange struct {
	evidence.Report
	Stamp          string `json:"stamp"`
	cfg            model.Config
	base, revision int64
	inputs         string
}

var staleAI = httpError{409, "提案、策略或配置已变化，请重新预览或分析"}

func selectChanges(raw json.RawMessage, selected []int) ([]routing.Change, error) {
	var changes []routing.Change
	if json.Unmarshal(raw, &changes) != nil || len(selected) == 0 || len(selected) > len(changes) {
		return nil, staleAI
	}
	// A selection must not turn a mixed dynamic proposal into a partial approval.
	if len(changes) > 1 && hasDynamic(changes) {
		return nil, staleAI
	}
	group := make([]routing.Change, 0, len(selected))
	prev := -1
	for _, index := range selected {
		if index <= prev || index >= len(changes) {
			return nil, staleAI
		}
		group = append(group, changes[index])
		prev = index
	}
	return group, nil
}

// Use the same complete minutes during confirmation as the reviewer saw.
// Recompute, don't trust a candidate or a diff supplied by the browser.
func (s *server) previewAI(ctx context.Context, p assistant.Proposal, in approvalRequest, group []routing.Change, at time.Time) (reviewedChange, error) {
	var view reviewedChange
	if err := s.ai.Reviewable(p); err != nil {
		return view, staleAI
	}
	cfg, base, err := s.Service.Published()
	if err != nil {
		return view, err
	}
	if _, err = s.Store.ConfigVersion(p.Base); err != nil {
		return view, staleAI
	}
	policy, err := s.ai.Policy()
	if err != nil || policy.Version != p.PolicyVersion || policyCovers(cfg, policy) != nil {
		return view, staleAI
	}
	rev, dirty, err := s.Service.AIRevision()
	if err != nil {
		return view, err
	}
	fp, err := s.Store.InputsFingerprint()
	if err != nil {
		return view, err
	}
	candidate, result, err := routing.AdminPreview(cfg, p.Scope.Devices, group, s.Service.AIResolve)
	if err != nil || p.Manual != result.Manual {
		return view, staleAI
	}
	if err = s.Service.CheckAIOutput(ctx, candidate, result.Devices); err != nil {
		return view, err
	}
	report, err := evidence.Preview(ctx, s.StatsDB, s.Store, s.trafficScope(p.Scope, at), at, result)
	if err != nil {
		return view, err
	}
	if dirty {
		report.Warnings = append(report.Warnings, "存在未发布草稿，处理后请重新预览")
	}
	if base != p.Base || fp != p.Fingerprint {
		report.Warnings = append(report.Warnings, "配置或缓存已更新，已按当前配置重新模拟，请重新核对差异")
	}
	if !s.inputsUnchanged(base, fp) || s.ai.Reviewable(p) != nil {
		return view, staleAI
	}
	raw, err := json.Marshal([]any{p.ID, p.PolicyVersion, p.Scope, group, in.Selected, base, rev, fp, result.Manual, candidate, report, at.Unix()})
	if err != nil {
		return view, err
	}
	return reviewedChange{Report: report, Stamp: fmt.Sprintf("%d.%x", at.Unix(), sha256.Sum256(raw)), cfg: candidate, base: base, revision: rev, inputs: fp}, nil
}

func (s *server) review(ctx context.Context, action string, in approvalRequest) (any, error) {
	approve := action != "preview"
	manual := action == "approve-manual"
	receipt := func() (int64, error) { return s.ai.Receipt(in.ID, in.Selected, in.Stamp, manual) }
	at := s.Now().UTC().Truncate(time.Minute)
	if approve {
		if v, err := receipt(); err != nil {
			return nil, staleAI
		} else if v != 0 {
			return map[string]int64{"version": v}, nil
		}
		prefix, _, ok := strings.Cut(in.Stamp, ".")
		sec, err := strconv.ParseInt(prefix, 10, 64)
		if !ok || err != nil || sec%60 != 0 || sec > at.Unix() || sec < at.Add(-15*time.Minute).Unix() {
			return nil, staleAI
		}
		at = time.Unix(sec, 0).UTC()
	}
	p, err := s.ai.Proposal(in.ID)
	if err != nil {
		return nil, staleAI
	}
	if approve && manual != p.Manual {
		return nil, errors.New("请使用对应的独立审批入口")
	}
	group, err := selectChanges(p.Changes, in.Selected)
	if err != nil {
		return nil, err
	}
	if approve && hasDynamic(group) && (!manual || !in.ConfirmDynamic) {
		return nil, errors.New("请单独确认动态规则范围，包括未来匹配的主机")
	}
	preview, err := s.previewAI(ctx, p, in, group, at)
	if !approve {
		return preview, err
	}
	if err == nil && preview.Stamp != in.Stamp {
		err = staleAI
	}
	var version int64
	if err == nil {
		consume := s.ai.Guard(p, in.Selected, in.Stamp, manual)
		guard := func(tx *sql.Tx, v int64) error {
			fp, err := store.TxInputsFingerprint(tx)
			if err != nil || fp != preview.inputs {
				return staleAI
			}
			if err := consume(tx, v); err != nil {
				return err
			}
			var routes []routing.Route
			if !preview.Truncated {
				for _, row := range preview.Routes {
					routes = append(routes, row.Route)
				}
			}
			return store.LabelRules(tx, v, preview.cfg, group, routes)
		}
		meta := store.PublishMeta{Title: "AI 分流提案发布", Source: p.Source, ProposalID: p.ID}
		version, err = s.Service.PublishCandidate(ctx, preview.cfg, preview.base, preview.revision, meta, guard)
	}
	if err != nil {
		// A concurrent identical approval may have committed after our first read.
		if v, e := receipt(); e == nil && v != 0 {
			return map[string]int64{"version": v}, nil
		}
		return nil, err
	}
	return map[string]int64{"version": version}, nil
}

func (s *server) effect(ctx context.Context, id string) (any, error) {
	p, err := s.ai.Proposal(id)
	if err != nil || p.Version == 0 {
		return nil, errors.New("未找到已发布的提案")
	}
	var changes []routing.Change
	if err := json.Unmarshal(p.Changes, &changes); err != nil {
		return nil, staleAI
	}
	now := s.Now()
	scope := s.trafficScope(p.Scope, now)
	if hasDynamic(changes) {
		if len(changes) != 1 {
			return nil, staleAI
		}
		pattern, err := routing.ParsePattern(changes[0])
		if err != nil {
			return nil, staleAI
		}
		return evidence.EffectForPattern(ctx, s.StatsDB, s.Store, scope, now, p.Version, pattern)
	}
	var domains []string
	for _, c := range changes {
		if c.Domain != "" {
			domains = append(domains, c.Domain)
		}
	}
	return evidence.Effect(ctx, s.StatsDB, s.Store, scope, now, p.Version, domains)
}
