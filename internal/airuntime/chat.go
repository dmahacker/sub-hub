package airuntime

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"subhub/internal/aitrace"
)

// BaseURL is the API prefix, including any version path (e.g. /v1).
type Config struct {
	BaseURL string `json:"baseUrl"`
	APIKey  string `json:"-"`
	Model   string `json:"model"`
}

// A provider can reflect Authorization in an otherwise successful response.
func (cfg Config) echoesKey(s string) bool {
	return cfg.APIKey != "" && strings.Contains(s, cfg.APIKey)
}

const (
	maxCalls       = 12
	maxTracedCalls = 24
	maxCorrections = 3
	maxRequest     = 2 << 20
	maxResponse    = 1 << 20
	maxAnswer      = 64 << 10
)

var (
	modelSlots       = make(chan struct{}, 4)
	errModelResponse = errors.New("模型响应无效或过大")
	modelClient      = &http.Client{
		Transport:     &http.Transport{ForceAttemptHTTP2: true, IdleConnTimeout: 90 * time.Second},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
)

// Never return URL-bearing transport errors, provider bodies or decoder errors.
func modelRequest(ctx context.Context, cfg Config, endpoint string, body []byte, decode func([]byte) error, traced bool) error {
	if err := ctx.Err(); err != nil {
		return chooseFailure(traced, err, runContextCode(err))
	}
	u, err := url.Parse(strings.TrimSpace(cfg.BaseURL))
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return chooseFailure(traced, errors.New("模型地址无效"), "model_address")
	}
	select {
	case modelSlots <- struct{}{}:
		defer func() { <-modelSlots }()
	default:
		return chooseFailure(traced, errBusy, "busy")
	}
	requestCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	contextFailure := func(err error) error {
		if ctx.Err() != nil {
			return chooseFailure(traced, ctx.Err(), runContextCode(ctx.Err()))
		}
		if requestCtx.Err() != nil {
			return chooseFailure(traced, requestCtx.Err(), "model_timeout")
		}
		var netErr net.Error
		if traced && errors.As(err, &netErr) && netErr.Timeout() {
			return aitrace.New("model_timeout")
		}
		return nil
	}
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(requestCtx, method, u.JoinPath(endpoint).String(), bytes.NewReader(body))
	if err != nil {
		return chooseFailure(traced, errors.New("模型地址无效"), "model_address")
	}
	if cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := modelClient.Do(req)
	if err != nil {
		if failure := contextFailure(err); failure != nil {
			return failure
		}
		return chooseFailure(traced, errors.New("模型连接失败"), "model_transport")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if traced {
			return aitrace.HTTPStatus(resp.StatusCode)
		}
		return fmt.Errorf("模型服务返回 HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if failure := contextFailure(err); failure != nil {
		return failure
	}
	if err != nil {
		return chooseFailure(traced, errModelResponse, "model_transport")
	}
	if len(data) > maxResponse {
		return chooseFailure(traced, errModelResponse, "model_large")
	}
	if decode(data) != nil {
		return chooseFailure(traced, errModelResponse, "model_protocol")
	}
	return contextFailure(nil)
}

func Models(ctx context.Context, cfg Config) ([]string, error) {
	var res struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := modelRequest(ctx, cfg, "models", nil, func(data []byte) error { return json.Unmarshal(data, &res) }, false); err != nil {
		return nil, err
	}
	if res.Data == nil {
		return nil, errModelResponse
	}
	ids := make([]string, 0, len(res.Data))
	for _, model := range res.Data {
		if strings.TrimSpace(model.ID) == "" || cfg.echoesKey(model.ID) {
			return nil, errModelResponse
		}
		ids = append(ids, model.ID)
	}
	return ids, nil
}

func Test(ctx context.Context, cfg Config) error {
	_, err := Chat(ctx, cfg, "", "Reply with OK.", nil, nil)
	return err
}

type toolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type message struct {
	Role    string     `json:"role"`
	Content string     `json:"content"`
	Calls   []toolCall `json:"tool_calls,omitempty"`
	CallID  string     `json:"tool_call_id,omitempty"`
}

type completion struct {
	Model    string           `json:"model"`
	Messages []message        `json:"messages"`
	Tools    []map[string]any `json:"tools,omitempty"`
}

type completionResponse struct {
	Choices []struct {
		Message message `json:"message"`
		Finish  string  `json:"finish_reason"`
	} `json:"choices"`
}

func (req *completion) next(ctx context.Context, cfg Config, traced bool) (message, providerUsage, error) {
	var usage providerUsage
	body, err := json.Marshal(req)
	if err != nil || len(body) > maxRequest {
		return message{}, usage, chooseFailure(traced, errors.New("模型请求无效或过大"), "model_request")
	}
	var res completionResponse
	decode := func(data []byte) error { return json.Unmarshal(data, &res) }
	if traced {
		decode = func(data []byte) error { return decodeTracedCompletion(data, &res, &usage) }
	}
	if err := modelRequest(ctx, cfg, "chat/completions", body, decode, traced); err != nil {
		return message{}, usage, err
	}
	if len(res.Choices) != 1 {
		return message{}, usage, chooseFailure(traced, errModelResponse, "model_protocol")
	}
	choice := res.Choices[0]
	if len(choice.Message.Content) > maxAnswer {
		return message{}, usage, chooseFailure(traced, errModelResponse, "model_large")
	}
	if !choice.Message.validAssistant(cfg, choice.Finish) {
		return message{}, usage, chooseFailure(traced, errModelResponse, "model_protocol")
	}
	choice.Message.Role = "assistant"
	return choice.Message, usage, nil
}

func (msg message) validAssistant(cfg Config, finish string) bool {
	if (msg.Role != "" && msg.Role != "assistant") || msg.CallID != "" || cfg.echoesKey(msg.Content) {
		return false
	}
	if len(msg.Calls) > 0 {
		return finish == "" || finish == "tool_calls"
	}
	return strings.TrimSpace(msg.Content) != "" && (finish == "" || finish == "stop")
}

// Function arguments are JSON embedded in a string. Escapes can hide a
// credential in either an object name or a string value at any depth.
func (cfg Config) safeArguments(args string) bool {
	if cfg.APIKey == "" {
		return true
	}
	if cfg.echoesKey(args) {
		return false
	}
	if !strings.Contains(args, `\`) {
		return true
	}
	dec := jsontext.NewDecoder(strings.NewReader(args))
	for {
		token, err := dec.ReadToken()
		if err != nil {
			return err == io.EOF
		}
		if token.Kind() == '"' && cfg.echoesKey(token.String()) {
			return false
		}
	}
}

// Reject the whole batch before dispatching even its first call.
func validateCalls(calls []toolCall, cfg Config, tools []Tool, seen map[string]bool, traced bool) error {
	limit := maxCalls
	if traced {
		limit = maxTracedCalls
	}
	if len(seen)+len(calls) > limit {
		return chooseFailure(traced, errors.New("工具调用次数超限"), "call_limit")
	}
	for _, c := range calls {
		if c.Type != "function" || strings.TrimSpace(c.ID) == "" || seen[c.ID] {
			return chooseFailure(traced, errInvalidCall, "model_tool")
		}
		if !allowsTool(tools, c.Function.Name) || (traced && !tracedTool(c.Function.Name)) {
			return chooseFailure(traced, errInvalidCall, "permission")
		}
		if !validArguments(jsontext.Value(c.Function.Arguments)) || !cfg.safeArguments(c.Function.Arguments) {
			return chooseFailure(traced, errInvalidCall, "params")
		}
		seen[c.ID] = true
	}
	return nil
}

// Chat executes tool calls serially. Only a complete final answer is returned;
// the caller must not commit pending changes if a subsequent turn fails.
func Chat(ctx context.Context, cfg Config, system, user string, tools []Tool, call Call) (string, error) {
	return chat(ctx, cfg, system, user, tools, call, nil, false)
}

// ChatTraced reports each started step before execution and again on completion.
// For correction, Call may return a recoverable error only before committing
// any side effects. The runtime never retries a call itself.
func ChatTraced(ctx context.Context, cfg Config, system, user string, tools []Tool, call Call, report func(aitrace.Step) error) (string, error) {
	return chat(ctx, cfg, system, user, tools, call, report, true)
}

func chat(ctx context.Context, cfg Config, system, user string, tools []Tool, call Call, report func(aitrace.Step) error, traced bool) (string, error) {
	if strings.TrimSpace(cfg.Model) == "" {
		return "", chooseFailure(traced, errors.New("请先选择模型"), "model_missing")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	req := completion{Model: cfg.Model}
	if system != "" {
		req.Messages = append(req.Messages, message{Role: "system", Content: system})
	}
	req.Messages = append(req.Messages, message{Role: "user", Content: user})
	for _, t := range tools {
		req.Tools = append(req.Tools, map[string]any{"type": "function", "function": map[string]any{
			"name": t.Name, "description": t.Description, "parameters": t.InputSchema,
		}})
	}
	seen := make(map[string]bool)
	trace := stepReporter{report: report}
	corrections := 0
	for {
		if err := ctx.Err(); err != nil {
			return "", chooseFailure(traced, err, runContextCode(err))
		}
		var input string
		if report != nil {
			input = modelInput(req.Messages)
		}
		step, started, err := trace.start("model", "model", input)
		if err != nil {
			return "", err
		}
		msg, usage, err := req.next(ctx, cfg, traced)
		if err == nil {
			// Reject the whole batch before reporting success or dispatching tools.
			err = validateCalls(msg.Calls, cfg, tools, seen, traced)
		}
		step.PromptTokens, step.CompletionTokens, step.TotalTokens = usage.prompt, usage.completion, usage.total
		if report != nil && err == nil {
			step.Output = modelOutput(msg)
		}
		if reportErr := trace.finish(step, started, err, false); reportErr != nil {
			return "", reportErr
		}
		if err != nil {
			return "", err
		}
		if err := ctx.Err(); err != nil {
			return "", chooseFailure(traced, err, runContextCode(err))
		}
		if len(msg.Calls) == 0 {
			return msg.Content, nil
		}
		req.Messages = append(req.Messages, msg)
		for _, c := range msg.Calls {
			if err := ctx.Err(); err != nil {
				return "", chooseFailure(traced, err, runContextCode(err))
			}
			name, args := c.Function.Name, c.Function.Arguments
			var input string
			if report != nil {
				input = toolInputSummary(name, args)
			}
			step, started, err := trace.start("tool", name, input)
			if err != nil {
				return "", err
			}
			result, err := invokeTool(ctx, call, name, []byte(args), traced)
			if report != nil && err == nil {
				step.Output = toolOutputSummary(name, result)
			}
			recoverable := traced && aitrace.Recoverable(err) && corrections < maxCorrections
			if reportErr := trace.finish(step, started, err, recoverable); reportErr != nil {
				return "", reportErr
			}
			if err != nil {
				if !recoverable {
					return "", err
				}
				corrections++
				// Fixed diagnostics are the only errors sent back to the model.
				feedback, _ := json.Marshal(struct {
					Error string `json:"error"`
				}{aitrace.Public(err)})
				result = string(feedback)
			}
			req.Messages = append(req.Messages, message{Role: "tool", Content: result, CallID: c.ID})
		}
	}
}
