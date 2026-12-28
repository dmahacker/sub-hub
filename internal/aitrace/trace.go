// Package aitrace defines the public, redacted diagnostics for a built-in AI run.
package aitrace

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"
)

type Step struct {
	Index            int       `json:"index"`
	Kind             string    `json:"kind"`
	Name             string    `json:"name"`
	Status           string    `json:"status"`
	At               time.Time `json:"at"`
	DurationMs       int64     `json:"durationMs"`
	Input            string    `json:"input,omitempty"`
	Output           string    `json:"output,omitempty"`
	Error            string    `json:"error,omitempty"`
	PromptTokens     int64     `json:"promptTokens,omitempty"`
	CompletionTokens int64     `json:"completionTokens,omitempty"`
	TotalTokens      int64     `json:"totalTokens,omitempty"`
}

type failure struct {
	text        string
	recoverable bool
	cause       error
}

func (e failure) Error() string { return e.text }
func (e failure) Unwrap() error { return e.cause }

var failures = map[string]failure{
	"limit":      {text: "单次查询 limit 应为 1 到 100，请调整后重试", recoverable: true},
	"query":      {text: "查询条件无效，请核对分组、时间窗和筛选条件", recoverable: true},
	"params":     {text: "工具参数无效，请核对工具定义和输入格式", recoverable: true},
	"large":      {text: "工具结果过大，请缩小查询范围或减少返回条数", recoverable: true},
	"policy":     {text: "提交提案前，请在 AI 工作台确认分流策略并覆盖当前全部线路", recoverable: true},
	"ai_layer":   {text: "当前授权设备未启用 AI 专用层，请在 AI 工作台为目标设备启用并发布草稿"},
	"manual":     {text: "涉及人工规则，请将每项变更单独模拟、提交和审批"},
	"permission": {text: "工具未授权，请核对当前权限和授权范围"},
	"tool":       {text: "工具执行失败，请检查工具所需的数据和配置"},
	"storage":    {text: "AI 运行记录写入失败，请检查存储状态"},
	"busy":       {text: "AI 请求过多，请稍后重试"},
	"call_limit": {text: "工具调用总次数超限，请减少查询次数后重跑"},

	"dynamic_pattern":     {text: "请检查 set/remove 的父域和 match：suffix 不传 pattern，keyword 或 regex 需提供非空、受限的相对主机名 pattern", recoverable: true},
	"dynamic_batch":       {text: "动态规则须单独模拟、提交和审批，每次 changes 仅传一项"},
	"dynamic_unavailable": {text: "动态变更不可用，请核对共享授权、Mihomo 格式、线路及规则身份，确认各设备有同一来源和段的显式 DOMAIN-SUFFIX 覆盖父域，且不会绕过拦截"},

	"model_missing":   {text: "请先选择模型"},
	"model_address":   {text: "模型地址无效，请检查模型服务地址"},
	"model_transport": {text: "模型连接失败，请检查服务地址和网络连接"},
	"model_protocol":  {text: "模型响应格式无效，请检查模型是否兼容 Chat Completions 和工具调用"},
	"model_request":   {text: "模型请求无效或过大，请缩短提示或减少工具结果"},
	"model_large":     {text: "模型响应过大，请缩小分析范围"},
	"model_tool":      {text: "模型返回了无效的工具调用，请检查工具调用兼容性"},
	"model_timeout":   {text: "模型请求超时，请检查服务响应速度或缩小分析范围", cause: context.DeadlineExceeded},
	"tool_timeout":    {text: "工具执行超时，请缩小查询范围后重跑", cause: context.DeadlineExceeded},
	"run_timeout":     {text: "AI 运行超时，请缩小分析范围后重跑", cause: context.DeadlineExceeded},
	"cancelled":       {text: "AI 运行已取消", cause: context.Canceled},
	"tool_result":     {text: "工具结果格式无效，请检查工具状态"},
	"write_large":     {text: "写入工具的结果过大，运行已停止"},
}

// New uses a fixed diagnostic code, never caller-supplied error text.
func New(code string) error {
	if e, ok := failures[code]; ok {
		return e
	}
	return errors.New("未知 AI 错误")
}

// HTTPStatus exposes only the provider's status number and a fixed hint.
func HTTPStatus(status int) error {
	if status < 100 || status > 599 || status == http.StatusOK {
		return New("model_protocol")
	}
	hint := "请检查模型服务配置"
	switch {
	case status >= 300 && status < 400:
		hint = "请检查模型服务地址，运行时不会跟随重定向"
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		hint = "请核对 API 密钥和模型访问权限"
	case status == http.StatusNotFound:
		hint = "请检查模型服务地址、版本路径和模型名称"
	case status == http.StatusTooManyRequests:
		hint = "模型服务限流或额度不足，请检查用量或稍后重试"
	case status == http.StatusRequestTimeout || status == http.StatusGatewayTimeout:
		hint = "模型服务超时，请稍后重试或缩小分析范围"
	case status >= 500:
		hint = "模型服务暂不可用，请稍后重试"
	case status >= 400:
		hint = "请检查模型名称、请求限制和工具调用支持"
	}
	return failure{text: fmt.Sprintf("模型服务返回 HTTP %d：%s", status, hint)}
}

// Controlled strips wrapping text. Joined failures are ambiguous and are not
// classified, so one recoverable member cannot hide a terminal failure.
func Controlled(err error) error {
	for ; err != nil; err = errors.Unwrap(err) {
		if e, ok := err.(failure); ok {
			return e
		}
	}
	return nil
}

func Public(err error) string {
	if e := Controlled(err); e != nil {
		return e.Error()
	}
	return ""
}

func Recoverable(err error) bool {
	e, ok := Controlled(err).(failure)
	return ok && e.recoverable
}
