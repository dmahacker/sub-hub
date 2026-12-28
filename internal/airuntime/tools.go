// Package airuntime adapts an authorized tool set to OpenAI Chat Completions
// and stateless MCP. It has no access to configuration, storage or approval APIs.
package airuntime

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"time"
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
	maxArguments = 64 << 10
	maxResult    = 256 << 10
)

var (
	toolSlots      = make(chan struct{}, 4)
	errBusy        = errors.New("AI 请求过多，请稍后重试")
	errInvalidCall = errors.New("工具调用无效或未授权")
)

func validCallArgs(tools []Tool, name string, args jsontext.Value) bool {
	if name == "" || len(args) > maxArguments || args.Kind() != '{' || !args.IsValid() {
		return false
	}
	for _, tool := range tools {
		if name == tool.Name {
			return true
		}
	}
	return false
}

// Both transports validate the name and arguments before calling invoke.
func invoke(ctx context.Context, call Call, name string, args json.RawMessage) (string, error) {
	if call == nil {
		return "", errInvalidCall
	}
	select {
	case toolSlots <- struct{}{}:
		defer func() { <-toolSlots }()
	default:
		return "", errBusy
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	result, err := call(ctx, name, args)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		return "", errors.New("工具调用失败")
	}
	data, err := json.Marshal(result)
	if err != nil || len(data) > maxResult {
		return "", errors.New("工具结果无效或过大，请缩小查询范围")
	}
	return string(data), nil
}
