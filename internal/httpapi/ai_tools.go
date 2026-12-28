package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"subhub/internal/aitext"

	"subhub/internal/airuntime"
	"subhub/internal/aitrace"
	"subhub/internal/assistant"
	"subhub/internal/evidence"
	"subhub/internal/model"
	"subhub/internal/routing"
	"subhub/internal/stats"
)

type schema = map[string]any

func aiTools(write bool) []airuntime.Tool {
	text := schema{"type": "string"}
	limit := schema{"type": "integer", "minimum": 1, "maximum": 100}
	list := schema{"type": "array", "items": text}
	object := func(props schema, required ...string) schema {
		o := schema{"type": "object", "properties": props, "additionalProperties": false}
		if len(required) > 0 {
			o["required"] = required
		}
		return o
	}
	changes := schema{"type": "array", "minItems": 1, "maxItems": 32,
		"description": "set/remove 省略 match 和 pattern 即精确域名。动态变更只能单条，须覆盖全部启用设备且有共同显式 DOMAIN-SUFFIX 段。set 指定 line（线路 ID 或 direct），remove 按原身份删除，不传 line。manual_* 不传 match、pattern。",
		"items": object(schema{
			"action":  schema{"type": "string", "enum": []string{"set", "remove", "manual_add", "manual_remove", "manual_target", "manual_move"}},
			"domain":  schema{"type": "string", "description": "完整 ASCII 域名，动态匹配时为指定父域（不可为公共后缀）"},
			"match":   schema{"type": "string", "enum": []string{"suffix", "keyword", "regex"}, "description": "suffix 含父域及任意深度子域，不传 pattern；keyword 和 regex 必须传 pattern，只匹配父域左侧的相对主机名，不含父域本身"},
			"pattern": schema{"type": "string", "minLength": 1, "maxLength": 128, "description": `keyword 为小写字母、数字、连字符组成的字面子串；regex 为受限全匹配，点写作 \.，不加锚点或父域`},
			"name":    schema{"type": "string", "minLength": 1, "maxLength": 40, "description": "set 请提供简短用途名，如 Google Play 下载。随已发布规则长期保留，不写流量证据、凭据或地址。"},
			"line":    text, "layer": text, "section": text, "before": text, "category": text,
		}, "action")}
	tools := []airuntime.Tool{
		{Name: "get_routing", Description: "读取已发布线路、授权设备规则和策略。routing.devices[].ai 表示设备是否启用 AI 专用层；policy.version=0 表示策略未确认。使用返回的引用，勿猜测标识。", InputSchema: object(schema{})},
		{Name: "query_traffic", Description: "按单一维度分组查询授权内统计。默认最近7天（授权不足7天则取授权范围），建议省略 from/to、instances 和 timezone；指定时用整分钟 RFC3339、授权实例 ID 和 IANA 时区。limit 默认30，最多100；filters 使用行 key 数组。", InputSchema: object(schema{"groupBy": schema{"type": "string", "enum": []string{"time", "device", "instance", "domain", "line", "category", "rule", "outbound", "node", "provider", "sourceIP", "config"}}, "instances": list, "from": text, "to": text, "timezone": text, "limit": limit, "offset": schema{"type": "integer", "minimum": 0}, "filters": schema{"type": "object", "additionalProperties": list}}, "groupBy")},
		{Name: "explain_route", Description: "解释指定订阅设备下完整域名的命中路径。", InputSchema: object(schema{"domain": text, "device": text}, "domain", "device")},
		{Name: "list_versions", Description: "查询授权时间窗内包含授权设备的发布版本编号与时间；不返回原始配置。", InputSchema: object(schema{})},
		{Name: "simulate_changes", Description: "仅模拟，不发布。先查 get_routing：set/remove 要求目标设备 ai=true，且授权覆盖该层全部设备。set: domain + line(线路ID或direct)，remove: domain。动态规则和涉及人工规则的变更（含 explain_route 返回 manual=true 的覆盖）须逐条模拟。manual_add/manual_remove 用 layer,section,domain；manual_target 用 layer=targetLayer,category,line；manual_move 用 layer,section,before。", InputSchema: object(schema{"changes": changes}, "changes")},
	}
	if write {
		tools = append(tools,
			airuntime.Tool{Name: "suggest_policy", Description: "提议全局策略和每条线路的用途（lines 为线路 ID 到说明的映射），不能自行确认。", InputSchema: object(schema{"global": text, "lines": schema{"type": "object", "additionalProperties": text}}, "global", "lines")},
			airuntime.Tool{Name: "propose_changes", Description: "提交已用 simulate_changes 模拟的待审变更，不发布。须先由用户确认覆盖当前全部线路的策略（get_routing 的 policy.version 非 0）。set/remove 要求目标设备 ai=true；动态规则和涉及人工规则的变更（含覆盖）须逐条提交。reason 写明时间窗、证据、策略依据及局限，risk 写明风险。", InputSchema: object(schema{"changes": changes, "title": text, "reason": text, "risk": text}, "changes", "title", "reason", "risk")})
	}
	return tools
}

var errTool = errors.New("工具调用失败：请核对权限、已确认策略、设备、规则及参数")

func toolInput(raw json.RawMessage, v any) error {
	if len(raw) > 64<<10 || !bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) {
		return errTool
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(v) != nil || d.Decode(&struct{}{}) != io.EOF {
		return errTool
	}
	return nil
}

func hasDynamic(changes []routing.Change) bool {
	return slices.ContainsFunc(changes, func(c routing.Change) bool { return c.Match != "" || c.Pattern != "" })
}

type changeInput struct {
	Title   string           `json:"title"`
	Reason  string           `json:"reason"`
	Risk    string           `json:"risk"`
	Changes []routing.Change `json:"changes"`
}

func (in *changeInput) decode(args json.RawMessage, propose bool) error {
	// Omission means exact match. Never let null, empty or misspelled
	// match/pattern fields silently turn an operation into an exact one.
	var emptyField bool
	stringsOnly := jsonv2.UnmarshalFromFunc(func(d *jsontext.Decoder, s *string) error {
		token, err := d.ReadToken()
		if err != nil || token.Kind() != '"' {
			return errTool
		}
		*s = token.String()
		if *s == "" {
			switch d.StackPointer().LastToken() {
			case "match", "pattern", "title", "reason", "risk", "name":
				return errTool
			}
			emptyField = true // older exact changes may include unused empty fields
		}
		return nil
	})
	if len(args) > 64<<10 || jsonv2.Unmarshal(args, in, jsonv2.RejectUnknownMembers(true), jsonv2.WithUnmarshalers(stringsOnly)) != nil ||
		len(in.Changes) == 0 || len(in.Changes) > 32 || emptyField && hasDynamic(in.Changes) {
		return aitrace.New("params")
	}
	if propose {
		if strings.TrimSpace(in.Title) == "" || strings.TrimSpace(in.Reason) == "" || strings.TrimSpace(in.Risk) == "" {
			return aitrace.New("params")
		}
	} else if in.Title != "" || in.Reason != "" || in.Risk != "" {
		return aitrace.New("params")
	}
	for _, c := range in.Changes {
		if c.Name != "" && (c.Action != "set" || strings.TrimSpace(c.Name) != c.Name || utf8.RuneCountInString(c.Name) > 40 || strings.IndexFunc(c.Name, unicode.IsControl) >= 0 || aitext.Sensitive(c.Name)) {
			return aitrace.New("params")
		}
	}
	return nil
}

func (in *changeInput) normalizeDynamic() error {
	if !hasDynamic(in.Changes) {
		return nil
	}
	if len(in.Changes) != 1 {
		return aitrace.New("dynamic_batch")
	}
	c := &in.Changes[0]
	pattern, err := routing.ParsePattern(*c)
	if err != nil || (c.Action != "set" && c.Action != "remove") {
		return aitrace.New("dynamic_pattern")
	}
	c.Domain, c.Match, c.Pattern = pattern.Domain, pattern.Match, pattern.Pattern
	return nil
}

func (s *server) trafficScope(scope assistant.Scope, now time.Time) stats.AIScope {
	return stats.AIScope{Instances: scope.Instances, Devices: scope.Devices, Days: scope.Days, AllTraffic: scope.AllTraffic, Now: now, Lookup: s.Store.Identity}
}

// The runtime and MCP share exactly this allowlist. No wrapped error, raw
// configuration, credentials or arbitrary management response leaves here.
func (s *server) toolCaller(a assistant.Access) airuntime.Call {
	allowed := aiTools(a.Write)
	return func(ctx context.Context, name string, args json.RawMessage) (any, error) {
		if ctx.Err() != nil || s.ai.Check(a) != nil || !slices.ContainsFunc(allowed, func(t airuntime.Tool) bool { return t.Name == name }) {
			return nil, aitrace.New("permission")
		}
		value, err := s.callTool(ctx, a, name, args)
		if ctx.Err() != nil || s.ai.Check(a) != nil {
			return nil, aitrace.New("permission")
		}
		if err != nil {
			if aitrace.Public(err) != "" {
				return nil, err
			}
			return nil, aitrace.New("tool")
		}
		b, err := json.Marshal(value)
		if err != nil {
			return nil, aitrace.New("tool")
		}
		if len(b) > airuntime.MaxResultBytes {
			report, ok := value.(evidence.Report)
			if !ok || report.MatchedDomains == nil {
				return nil, aitrace.New("large")
			}
			limited, err := report.LimitSamples(airuntime.MaxResultBytes)
			if err != nil {
				return nil, aitrace.New("large")
			}
			return limited, nil
		}
		return value, nil
	}
}

func (s *server) callTool(ctx context.Context, a assistant.Access, name string, args json.RawMessage) (any, error) {
	now := s.Now()
	scope := s.trafficScope(a.Scope, now)
	switch name {
	case "query_traffic":
		var q stats.Query
		if s.StatsDB == nil || len(scope.Instances) == 0 {
			return schema{"available": false, "message": "无可用统计，仅可静态分析"}, nil
		}
		if !scope.Allows(q, now) {
			return nil, aitrace.New("permission")
		}
		if toolInput(args, &q) != nil || q.GroupBy == "" {
			return nil, aitrace.New("query")
		}
		if !scope.Allows(q, now) {
			return nil, aitrace.New("permission")
		}
		if q.Limit < 0 || q.Limit > 100 {
			return nil, aitrace.New("limit")
		}
		if q.Timezone == "" {
			q.Timezone = "UTC"
		}
		if q.Limit == 0 {
			q.Limit = 30
		}
		scope.BeforeRead = func(from time.Time) error {
			if err := s.ai.NoteEvidence(a, from); err != nil {
				return aitrace.New("permission")
			}
			return nil
		}
		result, err := s.StatsDB.AIQuery(ctx, scope, now, q)
		if errors.Is(err, stats.ErrInvalidQuery) {
			return nil, aitrace.New("query")
		}
		return result, err
	case "list_versions":
		if len(scope.Devices) == 0 {
			return nil, aitrace.New("permission")
		}
		if toolInput(args, &struct{}{}) != nil {
			return nil, aitrace.New("params")
		}
		return s.aiVersions(a, now)
	}
	cfg, base, err := s.Service.Published()
	if err != nil || base == 0 || len(a.Scope.Devices) == 0 {
		return nil, errTool
	}
	// A token may outlive its devices. Check the published inventory before
	// revealing any policy, line or layer diagnostics.
	if !slices.ContainsFunc(cfg.Devices, func(d model.Device) bool {
		return slices.Contains(a.Scope.Devices, d.ID)
	}) {
		return nil, aitrace.New("permission")
	}
	policy, err := s.ai.Policy()
	if err != nil {
		return nil, err
	}
	switch name {
	case "get_routing":
		if toolInput(args, &struct{}{}) != nil {
			return nil, aitrace.New("params")
		}
		view, err := routing.View(cfg, a.Scope.Devices, s.Service.AIResolve)
		if err != nil {
			return nil, err
		}
		return schema{"version": base, "routing": view, "policy": toolPolicy(cfg, policy), "days": scope.Days, "instances": scope.Instances, "now": now.Truncate(time.Minute)}, nil
	case "explain_route":
		var q struct{ Domain, Device string }
		if toolInput(args, &q) != nil || q.Device == "" || q.Domain == "" {
			return nil, aitrace.New("params")
		}
		if !slices.Contains(a.Scope.Devices, q.Device) {
			return nil, aitrace.New("permission")
		}
		return routing.Explain(cfg, q.Device, q.Domain, s.Service.AIResolve)
	case "suggest_policy":
		var in struct {
			Global string
			Lines  map[string]string
		}
		if !a.Write {
			return nil, aitrace.New("permission")
		}
		if toolInput(args, &in) != nil || strings.TrimSpace(in.Global) == "" {
			return nil, aitrace.New("params")
		}
		p := assistant.Policy{Global: in.Global, Lines: in.Lines, Version: policy.Version}
		if err := policyCovers(cfg, p); err != nil {
			return nil, aitrace.New("params")
		}
		return schema{"pending": true}, s.ai.Suggest(a, p)
	case "simulate_changes", "propose_changes":
		propose := name == "propose_changes"
		if propose && !a.Write {
			return nil, aitrace.New("permission")
		}
		var in changeInput
		if err := in.decode(args, propose); err != nil {
			return nil, err
		}
		if propose && (policy.Version == 0 || policyCovers(cfg, policy) != nil) {
			return nil, aitrace.New("policy")
		}
		if err := in.normalizeDynamic(); err != nil {
			return nil, err
		}
		fp, err := s.Store.InputsFingerprint()
		if err != nil {
			return nil, err
		}
		next, res, err := routing.Preview(cfg, a.Scope.Devices, in.Changes, s.Service.AIResolve)
		if err != nil {
			switch err {
			case routing.ErrAILayerDisabled:
				return nil, aitrace.New("ai_layer")
			case routing.ErrManualBatch:
				return nil, aitrace.New("manual")
			}
			if hasDynamic(in.Changes) {
				return nil, aitrace.New("dynamic_unavailable")
			}
			return nil, err
		}
		if !propose {
			if s.StatsDB != nil && len(scope.Instances) > 0 {
				from := now.Truncate(time.Minute).Add(-time.Duration(scope.Days) * 24 * time.Hour)
				if err := s.ai.NoteEvidence(a, from); err != nil {
					return nil, err
				}
			}
			report, err := evidence.Preview(ctx, s.StatsDB, s.Store, scope, now, res)
			if err != nil || !s.inputsUnchanged(base, fp) {
				return nil, errTool
			}
			return report, nil
		}
		if err = s.Service.CheckAIOutput(ctx, next, res.Devices); err != nil {
			return nil, err
		}
		if !s.inputsUnchanged(base, fp) {
			return nil, errTool
		}
		raw, err := json.Marshal(in.Changes)
		if err != nil {
			return nil, err
		}
		id, err := s.ai.Submit(a, assistant.Proposal{Base: base, PolicyVersion: policy.Version, Title: in.Title, Reason: in.Reason, Risk: in.Risk, Manual: res.Manual, Changes: raw, Fingerprint: fp})
		return schema{"pending": true, "id": id, "manual": res.Manual}, err
	}
	return nil, errTool
}

func (s *server) aiVersions(a assistant.Access, now time.Time) ([]schema, error) {
	versions, err := s.Service.History()
	if err != nil {
		return nil, err
	}
	from := now.Add(-time.Duration(a.Scope.Days) * 24 * time.Hour)
	var oldest time.Time
	rows := []schema{}
	for _, v := range versions {
		if v.At.Before(from) || v.At.After(now) {
			continue
		}
		cfg, err := s.Store.ConfigVersion(v.Version)
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(cfg.Devices, func(d model.Device) bool { return slices.Contains(a.Scope.Devices, d.ID) }) {
			continue
		}
		rows = append(rows, schema{"version": v.Version, "at": v.At})
		if oldest.IsZero() || v.At.Before(oldest) {
			oldest = v.At
		}
	}
	if !oldest.IsZero() {
		if err := s.ai.NoteEvidence(a, oldest); err != nil {
			return nil, err
		}
	}
	return rows, nil
}

func (s *server) inputsUnchanged(base int64, fp string) bool {
	_, v, err := s.Service.Published()
	if err != nil || v != base {
		return false
	}
	current, err := s.Store.InputsFingerprint()
	return err == nil && current == fp
}
