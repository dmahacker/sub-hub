package airuntime

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"time"

	"subhub/internal/aitrace"
)

func chooseFailure(traced bool, legacy error, code string) error {
	if traced {
		return aitrace.New(code)
	}
	return legacy
}

func runContextCode(err error) string {
	if errors.Is(err, context.Canceled) {
		return "cancelled"
	}
	return "run_timeout"
}

type stepReporter struct {
	report func(aitrace.Step) error
	index  int
}

func (r *stepReporter) emit(step aitrace.Step) error {
	if err := r.report(step); err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return aitrace.New(runContextCode(err))
		}
		if safe := aitrace.Controlled(err); safe == aitrace.New("permission") {
			return safe
		}
		return aitrace.New("storage")
	}
	return nil
}

func (r *stepReporter) start(kind, name, input string) (aitrace.Step, time.Time, error) {
	if r.report == nil {
		return aitrace.Step{}, time.Time{}, nil
	}
	r.index++
	step := aitrace.Step{Index: r.index, Kind: kind, Name: name, Input: input, At: time.Now().UTC(), Status: "running"}
	err := r.emit(step)
	return step, time.Now(), err
}

func (r *stepReporter) finish(step aitrace.Step, start time.Time, err error, recoverable bool) error {
	if r.report == nil {
		return nil
	}
	step.DurationMs = time.Since(start).Milliseconds()
	step.Status = "completed"
	if err != nil {
		step.Status = "failed"
		if recoverable {
			step.Status = "recoverable"
		}
		step.Error = aitrace.Public(err)
	}
	return r.emit(step)
}

func modelInput(messages []message) string {
	var size int
	for _, msg := range messages {
		size += len(msg.Content)
		for _, call := range msg.Calls {
			size += len(call.Function.Arguments)
		}
	}
	return fmt.Sprintf("%d 条消息，内容 %d 字节", len(messages), size)
}

func modelOutput(msg message) string {
	if len(msg.Calls) != 0 {
		return fmt.Sprintf("%d 个工具调用，文本 %d 字节", len(msg.Calls), len(msg.Content))
	}
	return fmt.Sprintf("回答 %d 字节", len(msg.Content))
}

func tracedTool(name string) bool {
	switch name {
	case "get_routing", "query_traffic", "explain_route", "list_versions", "simulate_changes", "suggest_policy", "propose_changes":
		return true
	}
	return false
}

func writeTool(name string) bool {
	return name == "suggest_policy" || name == "propose_changes"
}

func toolInputSummary(name, args string) string {
	summary := fmt.Sprintf("参数 %d 字节", len(args))
	switch name {
	case "query_traffic":
		var fields map[string]jsontext.Value
		if json.Unmarshal([]byte(args), &fields) != nil {
			return summary
		}
		var group string
		if json.Unmarshal(fields["groupBy"], &group) == nil {
			switch group {
			case "time", "device", "instance", "domain", "line", "category", "rule", "outbound", "node", "provider", "sourceIP", "config":
				summary += "，groupBy=" + group
			}
		}
		var limit int
		if json.Unmarshal(fields["limit"], &limit) == nil && limit >= 1 && limit <= 100 {
			summary += fmt.Sprintf("，limit=%d", limit)
		}
		var filters map[string][]jsontext.Value
		if json.Unmarshal(fields["filters"], &filters) == nil && filters != nil {
			var count int
			for _, values := range filters {
				count += len(values)
			}
			summary += fmt.Sprintf("，筛选值 %d", count)
		}
	case "simulate_changes", "propose_changes":
		var input struct {
			Changes []jsontext.Value `json:"changes"`
		}
		if json.Unmarshal([]byte(args), &input) == nil && input.Changes != nil {
			summary += fmt.Sprintf("，变更 %d 项", len(input.Changes))
		}
	}
	return summary
}

func toolOutputSummary(name, result string) string {
	summary := fmt.Sprintf("结果 %d 字节", len(result))
	switch name {
	case "list_versions":
		var versions []jsontext.Value
		if json.Unmarshal([]byte(result), &versions) == nil && versions != nil {
			summary += fmt.Sprintf("，%d 个版本", len(versions))
		}
	case "query_traffic":
		var output struct {
			Rows []jsontext.Value `json:"rows"`
		}
		if json.Unmarshal([]byte(result), &output) == nil && output.Rows != nil {
			summary += fmt.Sprintf("，返回 %d 条", len(output.Rows))
		}
	case "get_routing":
		var output struct {
			Routing struct {
				Lines   []jsontext.Value `json:"lines"`
				Devices []jsontext.Value `json:"devices"`
			} `json:"routing"`
		}
		if json.Unmarshal([]byte(result), &output) == nil && output.Routing.Devices != nil {
			summary += fmt.Sprintf("，%d 台设备、%d 条线路", len(output.Routing.Devices), len(output.Routing.Lines))
		}
	case "simulate_changes":
		var output struct {
			Diff   []jsontext.Value `json:"diff"`
			Routes []jsontext.Value `json:"routes"`
		}
		if json.Unmarshal([]byte(result), &output) == nil && output.Diff != nil {
			summary += fmt.Sprintf("，%d 项差异、%d 条路由样本", len(output.Diff), len(output.Routes))
		}
	}
	return summary
}

type providerUsage struct {
	prompt, completion, total int64
}

func parseProviderUsage(raw jsontext.Value) providerUsage {
	var fields struct {
		Prompt     jsontext.Value `json:"prompt_tokens"`
		Completion jsontext.Value `json:"completion_tokens"`
		Total      jsontext.Value `json:"total_tokens"`
	}
	if json.Unmarshal(raw, &fields) != nil {
		return providerUsage{}
	}
	// Read each reported count independently; do not estimate missing counts.
	count := func(raw jsontext.Value) int64 {
		var n int64
		if json.Unmarshal(raw, &n) != nil || n < 0 {
			return 0
		}
		return n
	}
	return providerUsage{count(fields.Prompt), count(fields.Completion), count(fields.Total)}
}

// Optional usage metadata cannot invalidate choices. Allow duplicates only
// while splitting the envelope; all other fields retain strict validation.
func decodeTracedCompletion(data []byte, out *completionResponse, usage *providerUsage) error {
	dec := jsontext.NewDecoder(bytes.NewReader(data), jsontext.AllowDuplicateNames(true))
	if dec.PeekKind() != '{' {
		return errModelResponse
	}
	if _, err := dec.ReadToken(); err != nil {
		return err
	}
	seen := make(map[string]bool)
	for dec.PeekKind() != '}' {
		key, err := dec.ReadToken()
		if err != nil {
			return err
		}
		name := key.String()
		raw, err := dec.ReadValue()
		if err != nil {
			return err
		}
		if name == "usage" {
			if seen[name] {
				*usage = providerUsage{}
			} else {
				*usage = parseProviderUsage(raw)
			}
		} else if seen[name] {
			return errModelResponse
		} else if name == "choices" {
			if err := json.Unmarshal(raw, &out.Choices); err != nil {
				return err
			}
		} else if !raw.IsValid() {
			return errModelResponse
		}
		seen[name] = true
	}
	if _, err := dec.ReadToken(); err != nil {
		return err
	}
	if _, err := dec.ReadToken(); err != io.EOF {
		return errModelResponse
	}
	return nil
}
