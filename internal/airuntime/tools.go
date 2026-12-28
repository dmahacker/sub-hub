// Package airuntime adapts an authorized tool set to OpenAI Chat Completions
// and stateless MCP. It has no access to configuration, storage or approval APIs.
package airuntime

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"time"

	"subhub/internal/aitrace"
)

type Tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

// Call must validate tool-specific arguments and permissions, honor ctx and
// return only data safe for the caller. InputSchema is advertised, not trusted.
type Call func(context.Context, string, json.RawMessage) (any, error)

const (
	maxArguments   = 64 << 10
	MaxResultBytes = 256 << 10
)

var (
	toolSlots      = make(chan struct{}, 4)
	errBusy        = errors.New("AI 请求过多，请稍后重试")
	errInvalidCall = errors.New("工具调用无效或未授权")
)

func validCallArgs(tools []Tool, name string, args jsontext.Value) bool {
	return validArguments(args) && allowsTool(tools, name)
}

func validArguments(args jsontext.Value) bool {
	return len(args) <= maxArguments && args.Kind() == '{' && args.IsValid()
}

func allowsTool(tools []Tool, name string) bool {
	if name == "" {
		return false
	}
	for _, tool := range tools {
		if name == tool.Name {
			return true
		}
	}
	return false
}

// MCP exposes only allowlisted diagnostics, never the tool's error or wrapper text.
func invoke(ctx context.Context, call Call, name string, args json.RawMessage) (string, error) {
	result, err := invokeTool(ctx, call, name, args, true)
	if err == nil {
		return result, nil
	}
	safe := aitrace.Controlled(err)
	var code string
	switch safe {
	case aitrace.New("policy"):
		code = "POLICY_NOT_CONFIRMED"
	case aitrace.New("ai_layer"):
		code = "AI_LAYER_DISABLED"
	case aitrace.New("manual"):
		code = "MANUAL_CHANGE_REQUIRES_SINGLE"
	case aitrace.New("dynamic_pattern"):
		code = "INVALID_DYNAMIC_PATTERN"
	case aitrace.New("dynamic_batch"):
		code = "DYNAMIC_CHANGE_REQUIRES_SINGLE"
	case aitrace.New("dynamic_unavailable"):
		code = "DYNAMIC_CHANGE_UNAVAILABLE"
	case nil, aitrace.New("tool"):
		return "", errors.New("工具调用失败")
	default:
		return "", safe
	}
	return "", errors.New(code + ": " + safe.Error())
}

func invokeTool(ctx context.Context, call Call, name string, args json.RawMessage, traced bool) (string, error) {
	if call == nil {
		return "", chooseFailure(traced, errInvalidCall, "permission")
	}
	select {
	case toolSlots <- struct{}{}:
		defer func() { <-toolSlots }()
	default:
		return "", chooseFailure(traced, errBusy, "busy")
	}
	toolCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	contextFailure := func(err error) error {
		if ctx.Err() != nil {
			return chooseFailure(traced, ctx.Err(), runContextCode(ctx.Err()))
		}
		if toolCtx.Err() != nil {
			return chooseFailure(traced, toolCtx.Err(), "tool_timeout")
		}
		if traced {
			switch {
			case errors.Is(err, context.Canceled):
				return aitrace.New("cancelled")
			case errors.Is(err, context.DeadlineExceeded):
				return aitrace.New("tool_timeout")
			}
		}
		return nil
	}
	if failure := contextFailure(nil); failure != nil {
		return "", failure
	}
	result, err := call(toolCtx, name, args)
	if failure := contextFailure(err); failure != nil {
		return "", failure
	}
	if err != nil {
		if traced {
			if safe := aitrace.Controlled(err); safe != nil {
				return "", safe
			}
		}
		return "", chooseFailure(traced, errors.New("工具调用失败"), "tool")
	}
	data, err := json.Marshal(result)
	if traced {
		if failure := contextFailure(nil); failure != nil {
			return "", failure
		}
		switch {
		case err != nil:
			return "", aitrace.New("tool_result")
		case len(data) > MaxResultBytes && writeTool(name):
			return "", aitrace.New("write_large")
		case len(data) > MaxResultBytes:
			return "", aitrace.New("large")
		}
	}
	if err != nil || len(data) > MaxResultBytes {
		return "", errors.New("工具结果无效或过大，请缩小查询范围")
	}
	return string(data), nil
}
