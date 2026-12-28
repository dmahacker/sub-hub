package airuntime

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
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
	maxCalls    = 12
	maxRequest  = 2 << 20
	maxResponse = 1 << 20
	maxAnswer   = 64 << 10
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
func modelRequest(ctx context.Context, cfg Config, endpoint string, body []byte, out any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	u, err := url.Parse(strings.TrimSpace(cfg.BaseURL))
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("模型地址无效")
	}
	select {
	case modelSlots <- struct{}{}:
		defer func() { <-modelSlots }()
	default:
		return errBusy
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, u.JoinPath(endpoint).String(), bytes.NewReader(body))
	if err != nil {
		return errors.New("模型地址无效")
	}
	if cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := modelClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("模型连接失败")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("模型服务返回 HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil || len(data) > maxResponse || json.Unmarshal(data, out) != nil {
		return errModelResponse
	}
	return ctx.Err()
}

func Models(ctx context.Context, cfg Config) ([]string, error) {
	var res struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := modelRequest(ctx, cfg, "models", nil, &res); err != nil {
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

func (req *completion) next(ctx context.Context, cfg Config) (message, error) {
	body, err := json.Marshal(req)
	if err != nil || len(body) > maxRequest {
		return message{}, errors.New("模型请求无效或过大")
	}
	var res struct {
		Choices []struct {
			Message message `json:"message"`
			Finish  string  `json:"finish_reason"`
		} `json:"choices"`
	}
	if err := modelRequest(ctx, cfg, "chat/completions", body, &res); err != nil {
		return message{}, err
	}
	if len(res.Choices) != 1 {
		return message{}, errModelResponse
	}
	choice := res.Choices[0]
	if !choice.Message.validAssistant(cfg, choice.Finish) {
		return message{}, errModelResponse
	}
	choice.Message.Role = "assistant"
	return choice.Message, nil
}

func (msg message) validAssistant(cfg Config, finish string) bool {
	if (msg.Role != "" && msg.Role != "assistant") || msg.CallID != "" || len(msg.Content) > maxAnswer || cfg.echoesKey(msg.Content) {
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
func validateCalls(calls []toolCall, cfg Config, tools []Tool, seen map[string]bool) error {
	if len(seen)+len(calls) > maxCalls {
		return errors.New("工具调用次数超限")
	}
	for _, c := range calls {
		if c.Type != "function" || strings.TrimSpace(c.ID) == "" || seen[c.ID] ||
			!validCallArgs(tools, c.Function.Name, jsontext.Value(c.Function.Arguments)) || !cfg.safeArguments(c.Function.Arguments) {
			return errInvalidCall
		}
		seen[c.ID] = true
	}
	return nil
}

// Chat executes tool calls serially. Only a complete final answer is returned;
// the caller must not commit pending changes if a subsequent turn fails.
func Chat(ctx context.Context, cfg Config, system, user string, tools []Tool, call Call) (string, error) {
	if strings.TrimSpace(cfg.Model) == "" {
		return "", errors.New("请先选择模型")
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
	for {
		msg, err := req.next(ctx, cfg)
		if err != nil {
			return "", err
		}
		if len(msg.Calls) == 0 {
			return msg.Content, nil
		}
		if err := validateCalls(msg.Calls, cfg, tools, seen); err != nil {
			return "", err
		}
		req.Messages = append(req.Messages, msg)
		for _, c := range msg.Calls {
			result, err := invoke(ctx, call, c.Function.Name, []byte(c.Function.Arguments))
			if err != nil {
				return "", err
			}
			req.Messages = append(req.Messages, message{Role: "tool", Content: result, CallID: c.ID})
		}
	}
}
