package airuntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"subhub/internal/aitrace"
)

func mcpRequest(t *testing.T, body string, call Call) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/mcp", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json; charset=utf-8")
	r.Header.Set("Accept", "application/json, text/event-stream")
	w := httptest.NewRecorder()
	MCP(w, r, readTools, call)
	return w
}

const lookupRequest = `{"jsonrpc":"2.0","id":9007199254740993,"method":"tools/call","params":{"name":"lookup","arguments":{"row":1}}}`

func TestMCPStatelessJSON(t *testing.T) {
	calls := 0
	call := func(ctx context.Context, name string, args json.RawMessage) (any, error) {
		calls++
		if _, ok := ctx.Deadline(); !ok || name != "lookup" || string(args) != `{"row":1}` {
			t.Fatal(name, string(args))
		}
		return map[string]int{"bytes": 42}, nil
	}
	for _, tc := range []struct {
		body string
		want []string
	}{
		{`{"jsonrpc":"2.0","id":"a","method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"client","version":"1"}}}`, []string{`"id":"a"`, `"protocolVersion":"2025-06-18"`, `"capabilities":{"tools":`, `"serverInfo":`}},
		{`{"jsonrpc":"2.0","id":0,"method":"ping"}`, []string{`"id":0`, `"result":{}`}},
		{`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, []string{`"tools":[`, `"name":"lookup"`, `"inputSchema":{"type":"object"}`}},
		{lookupRequest, []string{`"id":9007199254740993`, `"content":[`, `"type":"text"`, `"text":"{\"bytes\":42}"`}},
	} {
		w := mcpRequest(t, tc.body, call)
		if w.Code != 200 || !json.Valid(w.Body.Bytes()) || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") || w.Header().Get("Mcp-Session-Id") != "" {
			t.Fatalf("bad response: %d %v %s", w.Code, w.Header(), w.Body)
		}
		for _, want := range append(tc.want, `"jsonrpc":"2.0"`, `"result":`) {
			if !strings.Contains(w.Body.String(), want) {
				t.Errorf("missing %s in %s", want, w.Body)
			}
		}
	}
	w := mcpRequest(t, `{"jsonrpc":"2.0","method":"notifications/initialized"}`, call)
	if w.Code != 202 || w.Body.Len() != 0 || calls != 1 {
		t.Fatal(w.Code, w.Body, calls)
	}
}

func TestMCPAcceptsResponsesWithoutDispatch(t *testing.T) {
	for _, body := range []string{`{"jsonrpc":"2.0","id":1,"result":{}}`, `{"jsonrpc":"2.0","id":1,"error":{"code":-32603,"message":"failed"}}`} {
		w := mcpRequest(t, body, nil)
		if w.Code != 202 || w.Body.Len() != 0 {
			t.Error(w.Code, w.Body)
		}
	}
}

func TestMCPRejectsInvalidRequests(t *testing.T) {
	never := func(context.Context, string, json.RawMessage) (any, error) {
		t.Fatal("untrusted request dispatched")
		return nil, nil
	}
	for _, tc := range []struct{ body, code string }{
		{lookupRequest + `{}`, "-32700"},
		{`[` + lookupRequest + `]`, "-32600"},
		{strings.Replace(lookupRequest, "2.0", "1.0", 1), "-32600"},
		{strings.Replace(lookupRequest, "9007199254740993", "null", 1), "-32600"},
		{strings.Replace(lookupRequest, `"method"`, `"result":{},"method"`, 1), "-32600"},
		{strings.Replace(lookupRequest, "tools/call", "admin/publish", 1), "-32601"},
		{strings.Replace(lookupRequest, "lookup", "publish", 1), "-32602"},
		{strings.Replace(lookupRequest, `{"row":1}`, "[]", 1), "-32602"},
		{strings.Replace(lookupRequest, `{"row":1}`, "null", 1), "-32602"},
	} {
		w := mcpRequest(t, tc.body, never)
		if !strings.Contains(w.Body.String(), `"code":`+tc.code) || strings.Contains(w.Body.String(), "publish") {
			t.Errorf("%s: got %s", tc.body, w.Body)
		}
	}
	w := mcpRequest(t, strings.Replace(lookupRequest, `"id":9007199254740993,`, "", 1), never)
	if w.Code != 202 || w.Body.Len() != 0 {
		t.Fatal("unexpected notification response", w.Code, w.Body)
	}
	if w := mcpRequest(t, lookupRequest+strings.Repeat(" ", 1<<20), never); w.Code != 413 {
		t.Fatal("accepted oversized request", w.Code)
	}
	for _, tc := range []struct {
		method, contentType, version string
		status                       int
	}{
		{"GET", "", "", 405}, {"POST", "text/plain", "", 415}, {"POST", "application/json", "invalid", 400},
	} {
		r := httptest.NewRequest(tc.method, "/mcp", strings.NewReader(lookupRequest))
		r.Header.Set("Content-Type", tc.contentType)
		r.Header.Set("MCP-Protocol-Version", tc.version)
		w := httptest.NewRecorder()
		MCP(w, r, readTools, never)
		if w.Code != tc.status {
			t.Error(tc, w.Code)
		}
	}
}

func TestMCPRedactsToolErrors(t *testing.T) {
	w := mcpRequest(t, lookupRequest, func(context.Context, string, json.RawMessage) (any, error) {
		return "private result", errors.New("private failure")
	})
	if w.Code != 200 || strings.Contains(w.Body.String(), "private") || !strings.Contains(w.Body.String(), `"isError":true`) {
		t.Fatal(w.Code, w.Body)
	}
}

func TestMCPOnlyForwardsControlledDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{fmt.Errorf("private: %w", aitrace.New("policy")), "POLICY_NOT_CONFIRMED:"},
		{errors.Join(errors.New("private"), aitrace.New("policy")), "工具调用失败"},
		{errors.New("POLICY_NOT_CONFIRMED: private"), "工具调用失败"},
	} {
		w := mcpRequest(t, lookupRequest, func(context.Context, string, json.RawMessage) (any, error) {
			return "private result", tc.err
		})
		body := w.Body.String()
		if !strings.Contains(body, `"isError":true`) || !strings.Contains(body, tc.want) || strings.Contains(body, "private") {
			t.Errorf("expected %s without private data: %s", tc.want, body)
		}
	}
}

func TestMCPCanceledAndBusy(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	never := func(context.Context, string, json.RawMessage) (any, error) {
		t.Fatal("canceled or busy request dispatched")
		return nil, nil
	}
	r := httptest.NewRequestWithContext(ctx, "POST", "/mcp", strings.NewReader(lookupRequest))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	MCP(w, r, readTools, never)
	if !strings.Contains(w.Body.String(), `"isError":true`) {
		t.Fatal(w.Body)
	}
	for range cap(toolSlots) {
		toolSlots <- struct{}{}
		defer func() { <-toolSlots }()
	}
	if w := mcpRequest(t, lookupRequest, never); !strings.Contains(w.Body.String(), `"isError":true`) {
		t.Fatal(w.Body)
	}
}
