package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func traceRun(t *testing.T, e *env, model http.HandlerFunc, scope aiMap) {
	t.Helper()
	llm := httptest.NewServer(model)
	t.Cleanup(llm.Close)
	aiPost(e, "settings", aiMap{"enabled": true, "model": "fake", "baseUrl": llm.URL, "apiKey": "private-model-key", "scope": scope})
	aiPost(e, "run", aiMap{"kind": "analysis", "prompt": "analyze"})
}

func traceState(t *testing.T, e *env, accept func(aiMap) bool) aiMap {
	t.Helper()
	var run aiMap
	for deadline := time.Now().Add(4 * time.Second); time.Now().Before(deadline); {
		run = aiGet(e)["runs"].([]any)[0].(aiMap)
		if accept(run) {
			return run
		}
		if run["status"] != "running" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("unexpected trace: %+v", run)
	return nil
}

func traceCalls(w http.ResponseWriter, name, args string) {
	msg := aiMap{"role": "assistant", "tool_calls": []any{aiMap{"id": "a", "type": "function", "function": aiMap{"name": name, "arguments": args}}}}
	_ = json.NewEncoder(w).Encode(aiMap{"choices": []any{aiMap{"message": msg, "finish_reason": "tool_calls"}}, "usage": aiMap{"prompt_tokens": 12, "completion_tokens": 8, "total_tokens": 20}})
}

func TestAIProgressAndLimitCorrection(t *testing.T) {
	db := statsDB(t)
	e := aiSetup(t, func(o *Options) { o.StatsDB = db })
	instance, err := db.CreateInstance(t.Context(), "router", "ws://router:9090", "controller-private", false)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	release := make(chan struct{}, 1)
	defer close(release)
	traceRun(t, e, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch calls.Add(1) {
		case 1:
			traceCalls(w, "query_traffic", `{"groupBy":"domain","limit":201,"filters":{"domain":["private.example"]}}`)
		case 2:
			if !strings.Contains(string(body), "100") {
				t.Error("missing correction hint")
			}
			select {
			case <-release:
			case <-time.After(4 * time.Second):
			}
			http.Error(w, "secret-provider-detail", 429)
		default:
			t.Error("unexpected replay")
		}
	}, aiMap{"devices": []string{"d1"}, "instances": []string{instance.ID}, "days": 7, "allTraffic": true})
	run := traceState(t, e, func(r aiMap) bool {
		steps, _ := r["steps"].([]any)
		return len(steps) == 3 && steps[2].(aiMap)["status"] == "running"
	})
	steps := run["steps"].([]any)
	if steps[0].(aiMap)["totalTokens"] != float64(20) || steps[1].(aiMap)["status"] != "recoverable" {
		t.Fatal(steps)
	}
	release <- struct{}{}
	run = traceState(t, e, func(r aiMap) bool { return r["status"] == "failed" })
	b, _ := json.Marshal(run)
	if strings.Contains(string(b), "private.example") || strings.Contains(string(b), "secret-provider-detail") || !strings.Contains(run["error"].(string), "429") || run["steps"].([]any)[2].(aiMap)["status"] != "failed" || calls.Load() != 2 {
		t.Fatal(run)
	}
}

func TestAITraceScopeFailClosed(t *testing.T) {
	e := aiSetup(t)
	var calls atomic.Int32
	traceRun(t, e, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		traceCalls(w, "explain_route", `{"device":"other","domain":"private.example"}`)
	}, aiMap{"devices": []string{"d1"}, "days": 7})
	run := traceState(t, e, func(r aiMap) bool { return r["status"] == "failed" })
	b, _ := json.Marshal(run)
	if calls.Load() != 1 || run["error"] == "AI 运行失败" || strings.Contains(string(b), "private.example") || !strings.Contains(string(b), "explain_route") {
		t.Fatal(run)
	}
}

func TestAITraceRoutingFailuresRemainTerminal(t *testing.T) {
	for _, tc := range []struct{ name, args string }{
		{"disabled", `{"changes":[{"action":"set","domain":"test.example","line":"direct"}]}`},
		{"manual batch", `{"changes":[{"action":"manual_add"},{"action":"manual_add"}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := setup(t)
			e.signIn()
			e.publish()
			var calls atomic.Int32
			traceRun(t, e, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				traceCalls(w, "simulate_changes", tc.args)
			}, aiMap{"devices": []string{"d1"}, "days": 7})
			run := traceState(t, e, func(r aiMap) bool { return r["status"] == "failed" })
			if calls.Load() != 1 || run["steps"].([]any)[1].(aiMap)["status"] != "failed" {
				t.Errorf("unexpected model continuation after routing failure: %d calls", calls.Load())
			}
		})
	}
}

func TestAITraceUnconfirmedPolicy(t *testing.T) {
	e := aiSetup(t)
	var calls atomic.Int32
	traceRun(t, e, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			traceCalls(w, "propose_changes", `{"changes":[{"action":"set","domain":"test.example","line":"direct"}],"title":"t","reason":"r","risk":"k"}`)
			return
		}
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), "确认分流策略") {
			t.Error("no policy hint")
		}
		_ = json.NewEncoder(w).Encode(aiMap{"choices": []any{aiMap{"message": aiMap{"role": "assistant", "content": "只读诊断"}}}})
	}, aiMap{"devices": []string{"d1"}, "days": 7})
	run := traceState(t, e, func(r aiMap) bool { return r["status"] == "completed" })
	if calls.Load() != 2 || run["answer"] != "只读诊断" || run["steps"].([]any)[1].(aiMap)["status"] != "recoverable" {
		t.Fatal(run)
	}
	if proposals, _ := aiGet(e)["proposals"].([]any); len(proposals) != 0 {
		t.Fatal("unconfirmed proposal staged")
	}
}

func TestAITraceGrantAndCorrection(t *testing.T) {
	for _, tc := range []struct {
		name, tool, args string
		deny             bool
	}{
		{"no devices", "query_traffic", `{"groupBy":"domain"}`, true},
		{"invalid group", "query_traffic", `{"groupBy":"not-supported"}`, false},
		{"bad filter", "query_traffic", `{"groupBy":"domain","filters":{"unknown":["x"]}}`, false},
		{"versions", "list_versions", `{"extra":1}`, false},
		{"policy", "suggest_policy", `{"lines":[]}`, false},
		{"proposal", "propose_changes", `{"changes":[{"action":"set","domain":"test.example","line":"direct"}]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := statsDB(t)
			e := aiSetup(t, func(o *Options) { o.StatsDB = db })
			scope := aiMap{"instances": []string{"i"}, "days": 7}
			if !tc.deny {
				scope["devices"] = []string{"d1"}
			}
			var calls atomic.Int32
			traceRun(t, e, func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 {
					traceCalls(w, tc.tool, tc.args)
					return
				}
				_ = json.NewEncoder(w).Encode(aiMap{"choices": []any{aiMap{"message": aiMap{"role": "assistant", "content": "OK"}}}})
			}, scope)
			run := traceState(t, e, func(r aiMap) bool { return r["status"] != "running" })
			if tc.deny {
				if run["status"] != "failed" || calls.Load() != 1 {
					t.Fatal(run)
				}
				return
			}
			if run["status"] != "completed" || run["at"] != run["evidenceFrom"] || !strings.Contains(run["steps"].([]any)[1].(aiMap)["error"].(string), map[bool]string{true: "查询", false: "参数"}[tc.tool == "query_traffic"]) {
				t.Fatal(run)
			}
			e.now = e.now.Add(time.Minute)
			aiPost(e, "run", aiMap{"kind": "chat", "previous": run["id"], "prompt": "follow up"})
			traceState(t, e, func(r aiMap) bool { return r["status"] == "completed" })
		})
	}
}
