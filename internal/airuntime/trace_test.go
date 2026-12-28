package airuntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"subhub/internal/aitrace"
)

func tracedCall(name, id, args string) string {
	return fmt.Sprintf(`{"id":%q,"type":"function","function":{"name":%q,"arguments":%q}}`, id, name, args)
}

func tracedCallsResponse(w io.Writer, calls string) {
	fmt.Fprintf(w, `{"choices":[{"message":{"tool_calls":[%s]}}]}`, calls)
}

func tracedSteps(steps *[]aitrace.Step) func(aitrace.Step) error {
	return func(s aitrace.Step) error { *steps = append(*steps, s); return nil }
}

func TestChatTracedSummariesAndUsage(t *testing.T) {
	var requests atomic.Int32
	cfg := fakeModel(t, func(w http.ResponseWriter, r *http.Request) {
		switch requests.Add(1) {
		case 1:
			fmt.Fprintf(w, `{"choices":[{"message":{"reasoning_content":"private-reasoning","tool_calls":[%s]}}],"usage":{"prompt_tokens":10,"completion_tokens":4,"total_tokens":14,"provider_extra":"private-usage"}}`, tracedCall("query_traffic", "private-id", `{"groupBy":"domain","limit":8,"filters":{"private-dimension":["private-domain","private-domain-2"]},"instances":["private-device"]}`))
		case 2:
			io.WriteString(w, `{"choices":[{"message":{"content":"private-answer"}}],"usage":{"prompt_tokens":25,"completion_tokens":5,"total_tokens":30}}`)
		default:
			t.Error("unexpected model request")
		}
	})
	cfg.Model = "private-model"
	var steps []aitrace.Step
	tools := []Tool{{Name: "query_traffic"}}
	answer, err := ChatTraced(t.Context(), cfg, "private-system", "private-user", tools, func(context.Context, string, json.RawMessage) (any, error) {
		if len(steps) != 3 || steps[2].Status != "running" || steps[2].Name != "query_traffic" {
			t.Fatalf("tool dispatched before its running step: %+v", steps)
		}
		return map[string]any{"rows": []string{"private-row", "private-row2"}, "secret": "fake-secret"}, nil
	}, func(s aitrace.Step) error {
		if s.Kind == "model" && s.Status == "running" && int(requests.Load()) != (s.Index-1)/2 {
			t.Fatal("model dispatched before its running step")
		}
		return tracedSteps(&steps)(s)
	})
	if err != nil || answer != "private-answer" || len(steps) != 6 {
		t.Fatalf("answer=%q err=%v steps=%+v", answer, err, steps)
	}
	for i := 0; i < len(steps); i += 2 {
		running, done := steps[i], steps[i+1]
		if running.Status != "running" || running.Index != i/2+1 || running.Index != done.Index || running.Kind != done.Kind || running.Name != done.Name || running.Input == "" || running.Input != done.Input || running.At.IsZero() || running.At != done.At || running.Output != "" || done.Status != "completed" || done.Output == "" || done.DurationMs < 0 {
			t.Fatalf("invalid step pair: %+v %+v", running, done)
		}
	}
	if first, last := steps[1], steps[5]; first.Name != "model" || first.PromptTokens != 10 || first.CompletionTokens != 4 || first.TotalTokens != 14 || last.PromptTokens != 25 || last.CompletionTokens != 5 || last.TotalTokens != 30 {
		t.Fatalf("wrong provider usage: %+v %+v", first, last)
	}
	if !strings.Contains(steps[3].Input, "groupBy=domain") || !strings.Contains(steps[3].Input, "limit=8") || !strings.Contains(steps[3].Input, "筛选值 2") || !strings.Contains(steps[3].Output, "2 条") || !strings.Contains(steps[3].Output, "字节") {
		t.Fatalf("missing structural tool summary: %+v", steps[3])
	}
	encoded, _ := json.Marshal(steps)
	for _, forbidden := range []string{"private-", "fake-secret", "127.0.0.1"} {
		if strings.Contains(string(encoded), forbidden) {
			t.Fatalf("trace leaked %q: %s", forbidden, encoded)
		}
	}
}

func TestChatTracedIgnoresMalformedUsage(t *testing.T) {
	for _, tc := range []struct {
		usage                     string
		prompt, completion, total int64
	}{
		{``, 0, 0, 0},
		{`,"usage":null`, 0, 0, 0},
		{`,"usage":["private"]`, 0, 0, 0},
		{`,"usage":{"prompt_tokens":"5","completion_tokens":-1,"total_tokens":13}`, 0, 0, 13},
		{`,"usage":{"prompt_tokens":2,"completion_tokens":1.5,"total_tokens":9223372036854775808}`, 2, 0, 0},
		{`,"usage":{"prompt_tokens":2,"prompt_tokens":3}`, 0, 0, 0},
		{`,"usage":{"prompt_tokens":2},"usage":{"total_tokens":3}`, 0, 0, 0},
	} {
		t.Run(tc.usage, func(t *testing.T) {
			cfg := fakeModel(t, func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprintf(w, `{"choices":[{"message":{"content":"done"}}]%s}`, tc.usage)
			})
			var steps []aitrace.Step
			answer, err := ChatTraced(t.Context(), cfg, "", "", nil, nil, tracedSteps(&steps))
			if err != nil || answer != "done" || len(steps) != 2 {
				t.Fatalf("usage interrupted chat: answer=%q err=%v steps=%+v", answer, err, steps)
			}
			s := steps[1]
			if s.PromptTokens != tc.prompt || s.CompletionTokens != tc.completion || s.TotalTokens != tc.total {
				t.Fatalf("wrong usage: %+v", s)
			}
		})
	}
}

func TestChatTracedReportsSafeModelFailures(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     int
		body, hint string
	}{
		{"rate limit", 429, "private-upstream", "HTTP 429"},
		{"auth", 401, "private-upstream", "API 密钥"},
		{"oversized", 200, strings.Repeat(" ", maxResponse+1), "过大"},
		{"protocol", 200, `{"error":"private-upstream"}`, "格式"},
		{"duplicate choice field", 200, `{"choices":[{"message":{"content":"done","content":"private-upstream"}}]}`, "格式"},
		{"invalid tool in batch", 200, fmt.Sprintf(`{"choices":[{"message":{"tool_calls":[%s,%s]}}]}`, tracedCall("get_routing", "one", `{}`), tracedCall("private-tool", "two", `{}`)), "授权"},
		{"malformed tool arguments", 200, fmt.Sprintf(`{"choices":[{"message":{"tool_calls":[%s]}}]}`, tracedCall("get_routing", "one", `{"private-key":`)), "参数"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := fakeModel(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			})
			var steps []aitrace.Step
			answer, err := ChatTraced(t.Context(), cfg, "", "", []Tool{{Name: "get_routing"}, {Name: "private-tool"}}, func(context.Context, string, json.RawMessage) (any, error) {
				t.Fatal("invalid batch dispatched")
				return nil, nil
			}, tracedSteps(&steps))
			public := aitrace.Public(err)
			if answer != "" || !strings.Contains(public, tc.hint) || len(steps) != 2 || steps[1].Status != "failed" || steps[1].Error != public || strings.Contains(err.Error(), "private-") {
				t.Fatalf("answer=%q public=%q err=%v steps=%+v", answer, public, err, steps)
			}
		})
	}
}

func TestChatTracedCorrectsOnlyTypedToolFailures(t *testing.T) {
	for _, tc := range []struct {
		name      string
		toolErr   error
		status    string
		continues bool
	}{
		{"wrapped params", fmt.Errorf("private-wrapper: %w", aitrace.New("params")), "recoverable", true},
		{"permission", aitrace.New("permission"), "failed", false},
		{"storage", aitrace.New("storage"), "failed", false},
		{"unknown", errors.New("private-tool-error"), "failed", false},
		{"message match", errors.New(aitrace.New("params").Error()), "failed", false},
		{"cancelled", context.Canceled, "failed", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			cfg := fakeModel(t, func(w http.ResponseWriter, r *http.Request) {
				switch requests.Add(1) {
				case 1:
					tracedCallsResponse(w, tracedCall("query_traffic", "one", `{"groupBy":"private-arg"}`))
				case 2:
					var req struct{ Messages []message }
					if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Messages) != 3 || req.Messages[2].Role != "tool" || req.Messages[2].CallID != "one" || !strings.Contains(req.Messages[2].Content, aitrace.Public(tc.toolErr)) || strings.Contains(req.Messages[2].Content, "private-") {
						t.Errorf("missing safe corrective feedback: %+v", req)
					}
					io.WriteString(w, `{"choices":[{"message":{"content":"done"}}]}`)
				default:
					t.Error("unexpected model request")
				}
			})
			var steps []aitrace.Step
			calls := 0
			answer, err := ChatTraced(t.Context(), cfg, "", "", []Tool{{Name: "query_traffic"}}, func(context.Context, string, json.RawMessage) (any, error) {
				calls++
				return nil, tc.toolErr
			}, tracedSteps(&steps))
			if calls != 1 || len(steps) < 4 || steps[3].Status != tc.status || steps[3].Error == "" || strings.Contains(fmt.Sprint(err, steps), "private-") {
				t.Fatalf("unsafe/wrong failure: answer=%q err=%v steps=%+v calls=%d", answer, err, steps, calls)
			}
			if tc.continues {
				if err != nil || answer != "done" || requests.Load() != 2 {
					t.Fatalf("safe correction was skipped: %q %v requests=%d", answer, err, requests.Load())
				}
			} else if aitrace.Public(err) == "" || requests.Load() != 1 || answer != "" {
				t.Fatalf("unsafe correction: %q %v requests=%d", answer, err, requests.Load())
			}
		})
	}
}

func TestChatTracedCapsToolsModelsAndRecoverableFeedback(t *testing.T) {
	for _, recoverable := range []bool{false, true} {
		t.Run(fmt.Sprint(recoverable), func(t *testing.T) {
			var requests atomic.Int32
			cfg := fakeModel(t, func(w http.ResponseWriter, _ *http.Request) {
				n := requests.Add(1)
				tracedCallsResponse(w, tracedCall("get_routing", fmt.Sprint(n), `{}`))
			})
			calls, feedback := 0, 0
			_, err := ChatTraced(t.Context(), cfg, "", "", []Tool{{Name: "get_routing"}}, func(context.Context, string, json.RawMessage) (any, error) {
				calls++
				if recoverable {
					return nil, aitrace.New("query")
				}
				return nil, nil
			}, func(s aitrace.Step) error {
				if s.Status == "recoverable" {
					feedback++
				}
				return nil
			})
			if aitrace.Public(err) == "" || (!recoverable && (requests.Load() != 25 || calls != 24 || feedback != 0)) || (recoverable && (requests.Load() != 4 || calls != 4 || feedback != 3)) {
				t.Fatalf("calls=%d requests=%d feedback=%d err=%v", calls, requests.Load(), feedback, err)
			}
		})
	}
}

func TestChatTracedStopsOnReportFailure(t *testing.T) {
	for _, failAt := range []string{"running", "completed"} {
		t.Run(failAt, func(t *testing.T) {
			var requests atomic.Int32
			cfg := fakeModel(t, func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				tracedCallsResponse(w, tracedCall("get_routing", "one", `{}`))
			})
			reports := 0
			_, err := ChatTraced(t.Context(), cfg, "", "", []Tool{{Name: "get_routing"}}, func(context.Context, string, json.RawMessage) (any, error) {
				t.Fatal("tool dispatched after failed report")
				return nil, nil
			}, func(s aitrace.Step) error {
				reports++
				if s.Status == failAt {
					return errors.New("private-storage")
				}
				return nil
			})
			if err == nil || aitrace.Public(err) != aitrace.Public(aitrace.New("storage")) || strings.Contains(err.Error(), "private-") || (failAt == "running" && (reports != 1 || requests.Load() != 0)) || (failAt == "completed" && (reports != 2 || requests.Load() != 1)) {
				t.Fatalf("err=%v reports=%d requests=%d", err, reports, requests.Load())
			}
		})
	}
}

func TestChatTracedDistinguishesRunTimeoutCancelAndToolTimeout(t *testing.T) {
	cfg := fakeModel(t, func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
			t.Error("request did not stop")
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	var steps []aitrace.Step
	_, timedOut := ChatTraced(ctx, cfg, "", "", nil, nil, tracedSteps(&steps))
	if !errors.Is(timedOut, context.DeadlineExceeded) || len(steps) != 2 || steps[1].Status != "failed" || steps[1].Error != aitrace.Public(timedOut) {
		t.Fatalf("run timeout: %v steps=%+v", timedOut, steps)
	}
	ctx, cancel = context.WithCancel(t.Context())
	cancel()
	_, canceled := ChatTraced(ctx, cfg, "", "", nil, nil, nil)
	if !errors.Is(canceled, context.Canceled) || aitrace.Public(canceled) == "" || aitrace.Public(canceled) == aitrace.Public(timedOut) {
		t.Fatalf("cancel was not distinguishable: %v / %v", canceled, timedOut)
	}
	cfg = fakeModel(t, func(w http.ResponseWriter, _ *http.Request) {
		tracedCallsResponse(w, tracedCall("get_routing", "one", `{}`))
	})
	_, toolTimeout := ChatTraced(t.Context(), cfg, "", "", []Tool{{Name: "get_routing"}}, func(context.Context, string, json.RawMessage) (any, error) {
		return nil, fmt.Errorf("private-timeout: %w", context.DeadlineExceeded)
	}, nil)
	if !errors.Is(toolTimeout, context.DeadlineExceeded) || aitrace.Public(toolTimeout) == "" || aitrace.Public(toolTimeout) == aitrace.Public(timedOut) || strings.Contains(toolTimeout.Error(), "private-") {
		t.Fatalf("tool timeout not distinguishable: %v / %v", toolTimeout, timedOut)
	}
}

type tracedRoundTripper func(*http.Request) (*http.Response, error)

func (f tracedRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestChatTracedModelTransportAndOwnDeadline(t *testing.T) {
	for _, tc := range []struct {
		name      string
		transport tracedRoundTripper
		code      string
	}{
		{"transport", func(*http.Request) (*http.Response, error) {
			return nil, errors.New("private-host: connection refused")
		}, "model_transport"},
		{"model deadline", func(r *http.Request) (*http.Response, error) {
			<-r.Context().Done()
			return nil, r.Context().Err()
		}, "model_timeout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old := modelClient
			modelClient = &http.Client{Transport: tc.transport}
			defer func() { modelClient = old }()
			synctest.Test(t, func(t *testing.T) {
				var steps []aitrace.Step
				_, err := ChatTraced(t.Context(), Config{BaseURL: "http://private-host", Model: "private-model"}, "", "", nil, nil, tracedSteps(&steps))
				if err != aitrace.New(tc.code) || len(steps) != 2 || steps[1].Error != aitrace.Public(err) || strings.Contains(fmt.Sprint(err, steps), "private-") {
					t.Fatalf("err=%v steps=%+v", err, steps)
				}
				if tc.code == "model_timeout" && (steps[1].DurationMs < 90_000 || !errors.Is(err, context.DeadlineExceeded)) {
					t.Fatalf("deadline was not the model deadline: %v, %+v", err, steps[1])
				}
			})
		})
	}
}

func TestInvokeToolTracedResultLimits(t *testing.T) {
	for _, tc := range []struct {
		name, tool, code string
		result           any
	}{
		{"read too large", "query_traffic", "large", strings.Repeat("x", MaxResultBytes)},
		{"write too large", "propose_changes", "write_large", strings.Repeat("x", MaxResultBytes)},
		{"unserializable", "query_traffic", "tool_result", make(chan int)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := invokeTool(t.Context(), func(context.Context, string, json.RawMessage) (any, error) {
				return tc.result, nil
			}, tc.tool, json.RawMessage(`{}`), true)
			if result != "" || err != aitrace.New(tc.code) || aitrace.Recoverable(err) != (tc.code == "large") {
				t.Fatalf("wrong result classification: %q %v", result, err)
			}
		})
	}
}

func TestToolOutputSummaryCountsOnlyKnownStructures(t *testing.T) {
	for _, tc := range []struct{ name, result, counts string }{
		{"list_versions", `[{"version":"private-version"}]`, "1 个版本"},
		{"get_routing", `{"routing":{"lines":["private-line"],"devices":["private-device"]}}`, "1 台设备、1 条线路"},
		{"simulate_changes", `{"diff":["private-diff"],"routes":[]}`, "1 项差异、0 条路由样本"},
		{"propose_changes", `{"id":"private-proposal"}`, "字节"},
	} {
		if summary := toolOutputSummary(tc.name, tc.result); !strings.Contains(summary, tc.counts) || strings.Contains(summary, "private-") {
			t.Errorf("unsafe/incomplete %s summary: %s", tc.name, summary)
		}
	}
}
