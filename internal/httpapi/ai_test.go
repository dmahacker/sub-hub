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

	"subhub/internal/stats"
)

type aiMap = map[string]any

func aiPost(e *env, action string, data any) aiMap {
	e.t.Helper()
	return decode[aiMap](e.t, e.want(200, e.do("POST", "/api/ai/"+action, data)))
}
func aiGet(e *env) aiMap {
	e.t.Helper()
	w := e.want(200, e.do("GET", "/api/ai", nil))
	for _, secret := range []string{"private-model-key", "linksecret", "nodesecret"} {
		if strings.Contains(w.Body.String(), secret) {
			e.t.Fatal("secret in AI state")
		}
	}
	return decode[aiMap](e.t, w)
}
func aiSetup(t *testing.T) *env {
	t.Helper()
	e := setup(t)
	e.signIn()
	e.publish()
	aiPost(e, "layer", aiMap{"devices": []string{"d1"}})
	d := decode[draftReply](t, e.want(200, e.do("GET", "/api/draft", nil)))
	if aiGet(e)["version"] != float64(1) {
		t.Fatal("layer setup published without approval")
	}
	e.want(200, e.do("POST", "/api/publish", aiMap{"revision": d.Revision}))
	return e
}
func TestAIAccess(t *testing.T) {
	e := aiSetup(t)
	state := aiGet(e)
	if state["layer"] != true || state["dirty"] != false {
		t.Fatal(state)
	}
	scope := aiMap{"devices": []string{"d1"}, "days": 7}
	aiPost(e, "settings", aiMap{"mcpEnabled": true, "scope": scope})
	token := aiPost(e, "token", aiMap{"name": "Pi", "scope": scope, "write": false})["token"].(string)
	request := func(key string, secure bool, origin string) *httptest.ResponseRecorder {
		return e.do("POST", "/mcp", `{"jsonrpc":"2.0","method":"tools/list","id":2}`, func(r *http.Request) {
			r.Header.Del("Origin")
			if origin != "" {
				r.Header.Set("Origin", origin)
			}
			if secure {
				r.RemoteAddr = "127.0.0.1:1234"
				r.Host = "localhost"
			}
			r.Header.Set("Authorization", "Bearer "+key)
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Accept", "application/json, text/event-stream")
		})
	}
	e.want(403, request(token, false, ""))
	e.want(403, request(token, true, "https://other.test"))
	e.want(401, request("wrong", true, ""))
	body := e.want(200, request(token, true, "")).Body.String()
	if !strings.Contains(body, "query_traffic") || strings.Contains(body, "propose_changes") || strings.Contains(body, "approve") {
		t.Fatal(body)
	}
	id := aiGet(e)["tokens"].([]any)[0].(aiMap)["id"]
	aiPost(e, "revoke", aiMap{"id": id})
	e.want(401, request(token, true, ""))
	e.cookie = nil
	e.want(401, e.do("GET", "/api/ai", nil, func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) }))
}
func TestAIProposalFlow(t *testing.T) {
	e := aiSetup(t)
	var calls atomic.Int32
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer private-model-key" || strings.Contains(string(raw), "linksecret") {
			t.Error("bad model request")
		}
		msg := aiMap{"role": "assistant", "content": "已完成"}
		next := calls.Add(1)
		call := func(name, args string) {
			msg["tool_calls"] = []any{aiMap{"id": "call1", "type": "function", "function": aiMap{"name": name, "arguments": args}}}
		}
		switch next {
		case 1:
			call("suggest_policy", `{"global":"下载走直连","lines":{"l1":"主力"}}`)
		case 3:
			call("propose_changes", `{"title":"下载","risk":"低","reason":"策略确认","changes":[{"action":"set","domain":"download.example.org","line":"direct"}]}`)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(aiMap{"choices": []any{aiMap{"message": msg}}})
	}))
	defer llm.Close()
	aiPost(e, "settings", aiMap{"enabled": true, "model": "fake", "apiKey": "private-model-key", "baseUrl": llm.URL + "/v1", "scope": aiMap{"devices": []string{"d1"}, "days": 7}})
	run := func(kind, key string) aiMap {
		aiPost(e, "run", aiMap{"kind": kind, "prompt": "检查分流"})
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
			state := aiGet(e)
			rows, _ := state[key].([]any)
			if len(rows) > 0 && calls.Load()%2 == 0 {
				return rows[0].(aiMap)
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("no %s: %v", key, aiGet(e))
		return nil
	}
	draft := run("policy", "suggestions")
	aiPost(e, "policy", draft)
	p := run("analysis", "proposals")
	if p["status"] != "pending" || aiGet(e)["version"] != float64(2) {
		t.Fatal(p)
	}
	input := aiMap{"id": p["id"], "selected": []int{0}}
	preview := aiPost(e, "preview", input)
	if len(preview["diff"].([]any)) == 0 {
		t.Fatal(preview)
	}
	input["stamp"] = "forged"
	e.want(409, e.do("POST", "/api/ai/approve", input))
	input["stamp"] = preview["stamp"]
	if e.do("POST", "/api/ai/approve-manual", input).Code < 400 {
		t.Fatal("wrong approval kind")
	}
	for range 2 {
		if v := aiPost(e, "approve", input)["version"]; v != float64(3) {
			t.Fatal(v)
		}
	}
	if aiGet(e)["version"] != float64(3) {
		t.Fatal("published twice")
	}
	out, err := e.st.Output("d1")
	if err != nil || !strings.Contains(string(out.Content), "download.example.org") {
		t.Fatalf("not generated: %v", err)
	}
}

func TestAIHistoryRequiresPreview(t *testing.T) {
	e := aiSetup(t)
	e.want(404, e.do("POST", "/api/history/1", nil))
	item := aiMap{"action": "undo", "version": 2}
	preview := decode[aiMap](t, e.want(200, e.do("POST", "/api/history/preview", item)))
	item["stamp"] = preview["stamp"]
	e.want(200, e.do("POST", "/api/history/confirm", item))
	if aiGet(e)["layer"] != false {
		t.Fatal("AI layer still enabled")
	}
	aiPost(e, "layer", aiMap{"devices": []string{"d1"}})
	draft := decode[draftReply](t, e.want(200, e.do("GET", "/api/draft", nil)))
	e.want(200, e.do("POST", "/api/draft/discard", aiMap{"revision": draft.Revision}))
	if aiGet(e)["dirty"] != false {
		t.Fatal("unable to discard")
	}
}

func TestAIAnalysisEvidenceWindow(t *testing.T) {
	db := statsDB(t)
	e := setup(t, func(o *Options) { o.StatsDB = db; o.StatsManager = &fakeStatsManager{} })
	e.signIn()
	e.publish()
	ctx := t.Context()
	instance, err := db.CreateInstance(ctx, "router", "ws://router:9090", "controller-private", false)
	if err != nil {
		t.Fatal(err)
	}
	start := e.now.Truncate(time.Minute).Add(-2 * time.Minute)
	segment := stats.Segment{ID: "unknown", From: start, To: start.Add(time.Minute)}
	if err := db.Commit(ctx, stats.Batch{InstanceID: instance.ID, Generation: instance.Generation, Sequence: 1, Rows: []stats.BucketRow{{Minute: start, Observed: segment, Outbound: "direct", Domain: "sample.example", Download: 1024}}}); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		msg := aiMap{"role": "assistant", "content": "已分析"}
		if calls.Add(1) == 1 {
			msg["tool_calls"] = []any{aiMap{"id": "query", "type": "function", "function": aiMap{"name": "query_traffic", "arguments": `{"groupBy":"domain"}`}}}
		} else if !strings.Contains(string(body), "sample.example") || strings.Contains(string(body), "controller-private") {
			t.Error("expected scoped domain without controller secret")
		}
		_ = json.NewEncoder(w).Encode(aiMap{"choices": []any{aiMap{"message": msg}}})
	}))
	defer llm.Close()
	aiPost(e, "settings", aiMap{"enabled": true, "model": "fake", "baseUrl": llm.URL, "scope": aiMap{"instances": []string{instance.ID}, "devices": []string{"d1"}, "allTraffic": true, "days": 3}})
	id := aiPost(e, "run", aiMap{"kind": "analysis"})["id"]
	for deadline := time.Now().Add(4 * time.Second); time.Now().Before(deadline); {
		r := aiGet(e)["runs"].([]any)[0].(aiMap)
		if r["status"] == "completed" {
			e.now = e.now.Add(2 * time.Minute)
			if e.do("POST", "/api/ai/run", aiMap{"kind": "chat", "previous": id, "prompt": "继续"}).Code < 400 {
				t.Fatal("expired evidence copied into next run")
			}
			e.want(204, e.do("POST", instancesPath+"/"+instance.ID+"/clear", nil))
			if runs, _ := aiGet(e)["runs"].([]any); len(runs) != 0 {
				t.Fatal("run kept after clear")
			}
			return
		}
		if r["status"] == "failed" {
			t.Fatal(r)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("analysis timed out")
}

func TestAIStateWithoutCollector(t *testing.T) {
	db := statsDB(t)
	e := setup(t, func(o *Options) { o.StatsDB = db; o.StatsManager = (*fakeStatsManager)(nil) })
	e.signIn()
	if instances := aiGet(e)["instances"].([]any); len(instances) != 0 {
		t.Fatal(instances)
	}
}

func TestAISharedToolsAndStaleApproval(t *testing.T) {
	e := aiSetup(t)
	scope := aiMap{"devices": []string{"d1"}, "days": 7}
	aiPost(e, "settings", aiMap{"mcpEnabled": true, "scope": scope})
	key := aiPost(e, "token", aiMap{"name": "MCP", "scope": scope, "write": true})["token"].(string)
	call := func(name string, args aiMap) string {
		t.Helper()
		w := e.do("POST", "/mcp", aiMap{"jsonrpc": "2.0", "method": "tools/call", "id": 1, "params": aiMap{"name": name, "arguments": args}}, func(r *http.Request) {
			r.RemoteAddr = "127.0.0.1:12"
			r.Host = "localhost"
			r.Header.Del("Origin")
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Accept", "application/json, text/event-stream")
			r.Header.Set("Authorization", "Bearer "+key)
		})
		data := e.want(200, w).Body.String()
		for _, bad := range []string{"linksecret", "nodesecret", e.upstream.URL, key} {
			if strings.Contains(data, bad) {
				t.Fatal("credential in MCP response")
			}
		}
		return data
	}
	for _, name := range []string{"approve", "publish", "rollback", "confirm_policy"} {
		if r := call(name, aiMap{}); !strings.Contains(r, "error") && !strings.Contains(r, `"isError":true`) {
			t.Fatal(r)
		}
	}
	if r := call("get_routing", aiMap{}); !strings.Contains(r, "l1") {
		t.Fatal(r)
	}
	if r := call("query_traffic", aiMap{"groupBy": "domain"}); !strings.Contains(r, "无可用统计") {
		t.Fatal(r)
	}
	params := aiMap{"title": "下载分流", "reason": "已确认用途", "risk": "可能无法直连", "changes": []aiMap{{"action": "set", "domain": "example.org", "line": "direct"}, {"action": "set", "domain": "download.example.com", "line": "direct"}}}
	call("propose_changes", params)
	if rows, _ := aiGet(e)["proposals"].([]any); len(rows) != 0 {
		t.Fatal("unconfirmed policy allowed changes")
	}
	aiPost(e, "policy", aiMap{"version": 0, "global": "下载直连", "lines": aiMap{"l1": "主力"}})
	if r := call("propose_changes", params); !strings.Contains(r, "pending") {
		t.Fatal(r)
	}
	proposal := aiGet(e)["proposals"].([]any)[0].(aiMap)
	req := aiMap{"id": proposal["id"], "selected": []int{0}}
	req["stamp"] = aiPost(e, "preview", req)["stamp"]
	d := decode[draftReply](t, e.want(200, e.do("GET", "/api/draft", nil)))
	e.want(200, e.do("PUT", "/api/draft", d))
	e.want(409, e.do("POST", "/api/ai/approve", req))
	delete(req, "stamp")
	req["stamp"] = aiPost(e, "preview", req)["stamp"]
	req["selected"] = []int{1}
	e.want(409, e.do("POST", "/api/ai/approve", req))
	req["selected"] = []int{0}
	aiPost(e, "approve", req)
	out, err := e.st.Output("d1")
	if err != nil || !strings.Contains(string(out.Content), "example.org") || strings.Contains(string(out.Content), "download.example.com") {
		t.Fatal("wrong partial approval")
	}
	rows := aiGet(e)["proposals"].([]any)
	if len(rows) != 2 {
		t.Fatal(rows)
	}
	for _, raw := range rows {
		p := raw.(aiMap)
		if p["status"] == "pending" {
			aiPost(e, "preview", aiMap{"id": p["id"], "selected": []int{0}})
		}
	}
}
