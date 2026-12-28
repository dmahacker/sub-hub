package airuntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

var readTools = []Tool{{Name: "lookup", Description: "Read evidence", InputSchema: map[string]any{"type": "object"}}}

func fakeModel(t *testing.T, handler http.HandlerFunc) Config {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return Config{BaseURL: srv.URL + "/gateway/v1/", APIKey: "fake-secret", Model: "model-a"}
}

func TestChatToolLoop(t *testing.T) {
	var requests atomic.Int32
	cfg := fakeModel(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/gateway/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer fake-secret" || r.Header.Get("Content-Type") != "application/json" {
			t.Error("incorrect chat request")
		}
		body, _ := io.ReadAll(r.Body)
		for _, s := range []string{`"model":"model-a"`, `"role":"system"`, `"content":"instructions"`, `"role":"user"`, `"content":"question"`, `"type":"function"`, `"name":"lookup"`, `"description":"Read evidence"`, `"parameters":{"type":"object"}`} {
			if !strings.Contains(string(body), s) {
				t.Errorf("missing %s in %s", s, body)
			}
		}
		if strings.Contains(string(body), "fake-secret") || strings.Contains(string(body), "private reasoning") {
			t.Error("leaked secret or internal reasoning")
		}
		switch requests.Add(1) {
		case 1:
			io.WriteString(w, `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","content":null,"reasoning_content":"private reasoning","tool_calls":[{"id":"one","type":"function","function":{"name":"lookup","arguments":"{\"row\":1}"}},{"id":"two","type":"function","function":{"name":"lookup","arguments":"{\"row\":2}"}}]}}]}`)
		case 2:
			var req struct {
				Messages []struct {
					Role, Content string
					Calls         []any  `json:"tool_calls"`
					ID            string `json:"tool_call_id"`
				}
			}
			if json.Unmarshal(body, &req) != nil || len(req.Messages) != 5 || req.Messages[2].Role != "assistant" || len(req.Messages[2].Calls) != 2 || req.Messages[3].Role != "tool" || req.Messages[3].ID != "one" || req.Messages[3].Content != `{"bytes":1}` || req.Messages[4].ID != "two" || req.Messages[4].Content != `{"bytes":2}` {
				t.Errorf("bad transcript: %s", body)
			}
			io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"done"}}]}`)
		default:
			t.Error("unexpected model request")
		}
	})
	calls := 0
	answer, err := Chat(t.Context(), cfg, "instructions", "question", readTools, func(ctx context.Context, name string, args json.RawMessage) (any, error) {
		calls++
		if _, ok := ctx.Deadline(); !ok || name != "lookup" || string(args) != fmt.Sprintf(`{"row":%d}`, calls) {
			t.Fatalf("bad call: %s %s", name, args)
		}
		return map[string]int{"bytes": calls}, nil
	})
	if err != nil || answer != "done" || calls != 2 || requests.Load() != 2 {
		t.Fatalf("answer=%q err=%v calls=%d requests=%d", answer, err, calls, requests.Load())
	}
}

func TestModelsAndTest(t *testing.T) {
	cfg := fakeModel(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fake-secret" {
			t.Error("missing authorization")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /gateway/v1/models":
			io.WriteString(w, `{"data":[{"id":"model-a"},{"id":"model-b"}]}`)
		case "POST /gateway/v1/chat/completions":
			body, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(body), `"model":"model-a"`) || strings.Contains(string(body), `"tools"`) {
				t.Errorf("invalid connection test: %s", body)
			}
			io.WriteString(w, `{"choices":[{"message":{"content":"ok"}}]}`)
		default:
			t.Error("unexpected request")
		}
	})
	withoutModel := cfg
	withoutModel.Model = ""
	if ids, err := Models(t.Context(), withoutModel); err != nil || !slices.Equal(ids, []string{"model-a", "model-b"}) {
		t.Fatal(ids, err)
	}
	if err := Test(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
}

const validCall = `{"id":"one","type":"function","function":{"name":"lookup","arguments":"{}"}}`

func TestChatRejectsInvalidCallsBeforeDispatch(t *testing.T) {
	for name, calls := range map[string]string{
		"unknown in batch":     validCall + `,{"id":"two","type":"function","function":{"name":"publish","arguments":"{}"}}`,
		"duplicate id":         validCall + "," + validCall,
		"missing id":           strings.Replace(validCall, "one", "", 1),
		"wrong type":           strings.Replace(validCall, "function", "other", 1),
		"malformed":            strings.Replace(validCall, "{}", "{", 1),
		"duplicate field":      strings.Replace(validCall, "{}", `{\"x\":1,\"x\":2}`, 1),
		"raw key":              strings.Replace(validCall, "{}", `{\"reason\":\"fake-secret\"}`, 1),
		"escaped key in value": strings.Replace(validCall, "{}", `{\"reason\":\"fake\\u002dsecret\"}`, 1),
		"escaped key in name":  strings.Replace(validCall, "{}", `{\"items\":[{\"prefix-fake\\u002dsecret\":true}]}`, 1),
		"escaped key in batch": validCall + `,{"id":"two","type":"function","function":{"name":"lookup","arguments":"{\"items\":[\"Bearer fake\\u002dsecret\"]}"}}`,
		"array":                strings.Replace(validCall, "{}", "[]", 1),
		"null":                 strings.Replace(validCall, "{}", "null", 1),
	} {
		t.Run(name, func(t *testing.T) {
			cfg := fakeModel(t, func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprintf(w, `{"choices":[{"message":{"tool_calls":[%s]}}]}`, calls)
			})
			answer, err := Chat(t.Context(), cfg, "", "", readTools, func(context.Context, string, json.RawMessage) (any, error) {
				t.Fatal("invalid batch dispatched")
				return nil, nil
			})
			if err == nil || answer != "" {
				t.Fatal(answer, err)
			}
		})
	}
}

func TestChatAllowsUnrelatedEscapes(t *testing.T) {
	cfg := Config{APIKey: "fake-secret"}
	if !cfg.safeArguments(`{"items":[{"name":"fake\u002dpublic"}]}`) {
		t.Fatal("rejected an unrelated escaped string")
	}
}

func TestChatLimitsAndToolErrors(t *testing.T) {
	for _, mode := range []string{"loop", "oversized result", "error", "canceled"} {
		t.Run(mode, func(t *testing.T) {
			var n atomic.Int32
			cfg := fakeModel(t, func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprintf(w, `{"choices":[{"message":{"tool_calls":[%s]}}]}`, strings.Replace(validCall, "one", fmt.Sprint(n.Add(1)), 1))
			})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls := 0
			_, err := Chat(ctx, cfg, "", "", readTools, func(context.Context, string, json.RawMessage) (any, error) {
				calls++
				switch mode {
				case "error":
					return nil, errors.New("private tool failure")
				case "oversized result":
					return strings.Repeat("x", 1<<20), nil
				case "canceled":
					cancel()
				}
				return nil, nil
			})
			if err == nil || strings.Contains(err.Error(), "private") || calls == 0 || calls > 12 || mode != "loop" && (n.Load() != 1 || calls != 1) || mode == "canceled" && !errors.Is(err, context.Canceled) {
				t.Fatalf("err=%v calls=%d requests=%d", err, calls, n.Load())
			}
		})
	}
}

func TestChatRejectsUnsafeResponses(t *testing.T) {
	for _, response := range []string{`{}`, `{"choices":[{"finish_reason":"length","message":{"content":"partial"}}]}`, `{"choices":[{"message":{"content":"done"}}]} {}`, `{"choices":[{"message":{"content":"done"}}]}` + strings.Repeat(" ", 1<<20)} {
		cfg := fakeModel(t, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, response) })
		if err := Test(t.Context(), cfg); err == nil {
			t.Fatal("invalid model response accepted")
		}
	}
}

func TestModelNoRedirectOrRawErrors(t *testing.T) {
	away := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("followed redirect") }))
	defer away.Close()
	for _, status := range []int{307, 401} {
		cfg := fakeModel(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", away.URL+"/private")
			w.WriteHeader(status)
			io.WriteString(w, "fake-secret private")
		})
		_, err := Models(t.Context(), cfg)
		for _, err := range []error{err, Test(t.Context(), cfg)} {
			if err == nil || strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), "fake-secret") || strings.Contains(err.Error(), "127.0.0.1") {
				t.Fatal("unsafe HTTP error", err)
			}
		}
	}
}

func TestModelCredentialsStayServerSide(t *testing.T) {
	cfg := fakeModel(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			io.WriteString(w, `{"data":[{"id":"Bearer fake-secret"}]}`)
			return
		}
		io.WriteString(w, `{"choices":[{"message":{"content":"Bearer fake\u002dsecret"}}]}`)
	})
	if ids, err := Models(t.Context(), cfg); err == nil || ids != nil {
		t.Error("credential echoed through model list")
	}
	if answer, err := Chat(t.Context(), cfg, "", "", nil, nil); err == nil || answer != "" {
		t.Error("credential echoed through chat")
	}
	if data, err := json.Marshal(cfg); err != nil || strings.Contains(string(data), cfg.APIKey) {
		t.Error("credentials serialized")
	}
}

func TestChatTimeout(t *testing.T) {
	cfg := fakeModel(t, func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
			t.Error("request was not canceled")
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if err := Test(ctx, cfg); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}
