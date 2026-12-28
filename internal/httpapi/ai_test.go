package httpapi

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"subhub/internal/model"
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
func aiSetup(t *testing.T, change ...func(*Options)) *env {
	t.Helper()
	e := setup(t, change...)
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

func TestAIStatePublishedMembership(t *testing.T) {
	e := setup(t)
	e.signIn()
	e.publish()
	check := func(enabled, dirty bool) {
		t.Helper()
		state := aiGet(e)
		device := state["devices"].([]any)[0].(aiMap)
		if device["id"] != "d1" || device["ai"] != enabled || state["dirty"] != dirty {
			t.Fatalf("wrong published device: %v, dirty: %v", device, state["dirty"])
		}
		if _, ok := state["lines"].([]any)[0].(aiMap)["ai"]; ok {
			t.Fatal("device membership leaked into line options")
		}
	}
	check(false, false)
	draft := func() draftReply { return decode[draftReply](t, e.want(200, e.do("GET", "/api/draft", nil))) }
	rev := draft().Revision
	if aiGet(e)["revision"] != float64(rev) {
		t.Fatal("workspace is missing the draft revision")
	}
	e.want(409, e.do("POST", "/api/ai/layer", aiMap{"devices": []string{"d1"}, "revision": rev - 1}))
	check(false, false)
	aiPost(e, "layer", aiMap{"devices": []string{"d1"}, "revision": rev})
	check(false, true)
	e.want(200, e.do("POST", "/api/publish", aiMap{"revision": draft().Revision}))
	check(true, false)
	d := draft()
	d.Config["devices"].([]any)[0].(aiMap)["layers"] = []string{}
	saved := decode[draftReply](t, e.want(200, e.do("PUT", "/api/draft", d)))
	check(true, true)
	e.want(200, e.do("POST", "/api/publish", aiMap{"revision": saved.Revision}))
	check(false, false)
	if aiGet(e)["layer"] != true {
		t.Fatal("disabling the binding removed the layer")
	}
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
	e.want(401, e.do("POST", "/api/ai/reset-layer", aiMap{"revision": 1, "confirm": true}, func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) }))
}
func TestAIProposalFlow(t *testing.T) {
	e := aiSetup(t)
	published := e.now
	e.now = e.now.Add(6 * 24 * time.Hour)
	var calls atomic.Int32
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer private-model-key" || strings.Contains(string(raw), "linksecret") {
			t.Error("bad model request")
		}
		msg := aiMap{"role": "assistant", "content": "已完成"}
		next := calls.Add(1)
		call := func(name, args string) {
			msg["tool_calls"] = []any{aiMap{"id": name, "type": "function", "function": aiMap{"name": name, "arguments": args}}}
		}
		switch next {
		case 1:
			call("suggest_policy", `{"global":"下载走直连","lines":{"l1":"主力"}}`)
		case 3:
			call("list_versions", `{}`)
		case 4:
			call("propose_changes", `{"title":"private-traffic.example 下载 1234 GiB","risk":"低","reason":"策略确认","changes":[{"action":"set","domain":"download.example.org","line":"direct"}]}`)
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
			if len(rows) > 0 {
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
	if p["evidenceFrom"] != published.UTC().Format(time.RFC3339) {
		t.Errorf("history lookback not tracked: %v", p["evidenceFrom"])
	}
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
	aiPost(e, "clear", aiMap{})
	history, err := e.st.History()
	if err != nil || len(history) != 3 || history[0].Source != "builtin:fake" || history[0].ProposalID != p["id"] || history[0].Title == "" || strings.Contains(history[0].Title, "private-traffic") {
		t.Fatalf("published metadata after clear: %+v, %v", history, err)
	}
	d := decode[draftReply](t, e.want(200, e.do("GET", "/api/draft", nil)))
	e.want(400, e.do("POST", "/api/ai/reset-layer", aiMap{"revision": d.Revision}))
	e.want(400, e.do("POST", "/api/ai/reset-layer", aiMap{"revision": d.Revision, "confirm": true, "overlay": aiMap{}}))
	e.want(409, e.do("POST", "/api/ai/reset-layer", aiMap{"revision": d.Revision - 1, "confirm": true}))
	aiPost(e, "reset-layer", aiMap{"revision": d.Revision, "confirm": true})
	if state := aiGet(e); state["dirty"] != true || state["version"] != float64(3) || state["layer"] != true {
		t.Fatal("reset bypassed draft review", state)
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
	draft := decode[draftReply](t, e.want(200, e.do("GET", "/api/draft", nil)))
	draft.Config["lines"].([]any)[0].(aiMap)["name"] = "Bearer PRIVATE"
	saved := decode[draftReply](t, e.want(200, e.do("PUT", "/api/draft", draft)))
	e.want(200, e.do("POST", "/api/publish", aiMap{"revision": saved.Revision}))
	ctx := t.Context()
	instance, err := db.CreateInstance(ctx, "router", "ws://router:9090", "controller-private", false)
	if err != nil {
		t.Fatal(err)
	}
	start := e.now.Truncate(time.Minute).Add(-2 * time.Minute)
	segment := stats.Segment{ID: "unknown", From: start, To: start.Add(time.Minute)}
	if err := db.Commit(ctx, stats.Batch{InstanceID: instance.ID, Generation: instance.Generation, Sequence: 1, Rows: []stats.BucketRow{{Minute: start, Observed: segment, Outbound: "proxy", Domain: "sample.example", Line: "sk-PRIVATE", Category: "SK-PRIVATE", Download: 1024}}}); err != nil {
		t.Fatal(err)
	}
	scope := aiMap{"instances": []string{instance.ID}, "devices": []string{"d1"}, "allTraffic": true, "days": 3}
	call := aiMCP(e, scope)
	for _, query := range []struct {
		name string
		args aiMap
		want string
	}{
		{"get_routing", aiMap{}, "l1"},
		{"query_traffic", aiMap{"groupBy": "line"}, "line:"},
		{"query_traffic", aiMap{"groupBy": "category"}, "category:"},
	} {
		got := call(query.name, query.args)
		if strings.Contains(got, "PRIVATE") || !strings.Contains(got, query.want) {
			t.Errorf("MCP %s did not redact credential labels or dropped the result", query.name)
		}
	}
	var calls atomic.Int32
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		msg := aiMap{"role": "assistant", "content": "已分析"}
		if calls.Add(1) == 1 {
			msg["tool_calls"] = []any{
				aiMap{"id": "query", "type": "function", "function": aiMap{"name": "query_traffic", "arguments": `{"groupBy":"domain"}`}},
				aiMap{"id": "lines", "type": "function", "function": aiMap{"name": "query_traffic", "arguments": `{"groupBy":"line"}`}},
				aiMap{"id": "categories", "type": "function", "function": aiMap{"name": "query_traffic", "arguments": `{"groupBy":"category"}`}},
				aiMap{"id": "routing", "type": "function", "function": aiMap{"name": "get_routing", "arguments": `{}`}},
			}
		} else if !strings.Contains(string(body), "sample.example") || strings.Contains(string(body), "controller-private") || strings.Contains(string(body), "PRIVATE") || !strings.Contains(string(body), "line:") || !strings.Contains(string(body), "category:") || !strings.Contains(string(body), "l1") {
			t.Error("expected scoped domain and aliased labels without credentials in model input")
		}
		_ = json.NewEncoder(w).Encode(aiMap{"choices": []any{aiMap{"message": msg}}})
	}))
	defer llm.Close()
	aiPost(e, "settings", aiMap{"enabled": true, "model": "fake", "baseUrl": llm.URL, "scope": scope})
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

func aiMCP(e *env, scope aiMap) func(string, aiMap) string {
	t := e.t
	t.Helper()
	aiPost(e, "settings", aiMap{"mcpEnabled": true, "scope": scope})
	key := aiPost(e, "token", aiMap{"name": "MCP", "scope": scope, "write": true})["token"].(string)
	return func(name string, args aiMap) string {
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
}

func aiToolText(t *testing.T, response string, dst any) {
	t.Helper()
	var rpc struct {
		Result struct {
			Content []struct{ Text string }
			IsError bool
		}
	}
	if json.Unmarshal([]byte(response), &rpc) != nil || rpc.Result.IsError || len(rpc.Result.Content) != 1 || json.Unmarshal([]byte(rpc.Result.Content[0].Text), dst) != nil {
		t.Fatalf("invalid tool response: %s", response)
	}
}

func TestAIHistoryScope(t *testing.T) {
	e := setup(t)
	e.signIn()
	for _, item := range []struct {
		age     time.Duration
		devices []model.Device
	}{
		{25 * time.Hour, []model.Device{{ID: "d1"}}},
		{24 * time.Hour, []model.Device{{ID: "d1"}, {ID: "d2"}}},
		{time.Hour, []model.Device{{ID: "d2"}}},
		{0, []model.Device{{ID: "d1"}}},
		{-time.Minute, []model.Device{{ID: "d1"}}},
	} {
		if _, err := e.st.Publish(model.Config{Devices: item.devices}, e.now.Add(-item.age)); err != nil {
			t.Fatal(err)
		}
	}
	if got := aiMCP(e, aiMap{"days": 1, "allTraffic": true})("list_versions", aiMap{}); !strings.Contains(got, `"isError":true`) {
		t.Errorf("empty device grant: %s", got)
	}
	var rows []aiMap
	aiToolText(t, aiMCP(e, aiMap{"days": 1, "devices": []string{"d1"}})("list_versions", aiMap{}), &rows)
	if len(rows) != 2 || rows[0]["version"] != float64(4) || rows[1]["version"] != float64(2) || len(rows[0]) != 2 || rows[0]["at"] == nil {
		t.Fatalf("unscoped version summaries: %v", rows)
	}
}

func TestAIPolicyProjection(t *testing.T) {
	e := aiSetup(t)
	call := aiMCP(e, aiMap{"devices": []string{"d1"}})
	const safe = "下载 cdn.example.com 走直连；视频、办公优先主力。"
	e.want(400, e.do("POST", "/api/ai/policy", aiMap{"global": "key=PRIVATE", "lines": aiMap{"l1": "主力"}}))
	for _, unsafe := range []string{
		"订阅：https://sub.example/get?token=PRIVATE", "Bearer PRIVATE", "密码：PRIVATE", "api_key = PRIVATE",
		"sk-proj-PRIVATE", "user:PRIVATE@node.example:443", "节点 192.0.2.10:8080", "pwd=PRIVATE", "server: node.example",
		"节点地址：edge.example.org", "节点口令：PRIVATE",
	} {
		w := e.do("POST", "/api/ai/policy", aiMap{"global": safe, "lines": aiMap{"l1": unsafe}})
		if w.Code != 400 || strings.Contains(w.Body.String(), "PRIVATE") || strings.Contains(w.Body.String(), "edge.example.org") {
			t.Errorf("unsafe policy accepted or echoed: %s (%d)", unsafe, w.Code)
		}
	}
	// Old databases may contain text confirmed before these checks existed.
	if err := e.st.AssistantTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE ai_control SET policy=?`, `{"version":1,
			"global":"节点地址：edge.example.org；https://PRIVATE.example/sub?token=PRIVATE 下载 cdn.example.com 走直连",
			"lines":{"l1":"节点口令：PRIVATE；视频优先；password=PRIVATE","https://PRIVATE.example":"旧线路"}}`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	got := call("get_routing", aiMap{})
	if strings.Contains(got, "PRIVATE") || strings.Contains(got, "edge.example.org") ||
		!strings.Contains(got, "下载 cdn.example.com 走直连") || !strings.Contains(got, "视频优先") {
		t.Errorf("unsafe or over-redacted legacy policy: %s", got)
	}
	aiPost(e, "policy", aiMap{"version": 1, "global": safe, "lines": aiMap{"l1": "视频优先"}})
	if got := call("get_routing", aiMap{}); !strings.Contains(got, safe) || !strings.Contains(got, "视频优先") {
		t.Fatal(got)
	}
}

func TestAIManualReviewDiff(t *testing.T) {
	e := setup(t)
	e.signIn()
	e.publish()
	d := decode[draftReply](t, e.want(200, e.do("GET", "/api/draft", nil)))
	d.Config["layers"] = []model.Layer{{ID: "mine", Name: "手写规则", Overlay: model.Overlay{
		Categories: []model.CategoryOp{{Op: "add", Name: "local", Target: &model.Target{Kind: "direct"}}},
		Sections:   []model.SectionOp{{Op: "add", ID: "own:one", Category: "local", Rules: []string{"DOMAIN,manual.example"}}},
	}}}
	d.Config["devices"].([]any)[0].(aiMap)["layers"] = []string{"mine"}
	saved := decode[draftReply](t, e.want(200, e.do("PUT", "/api/draft", d)))
	e.want(200, e.do("POST", "/api/publish", aiMap{"revision": saved.Revision}))
	aiPost(e, "policy", aiMap{"global": "主力优先", "lines": aiMap{"l1": "主力"}})
	call := aiMCP(e, aiMap{"devices": []string{"d1"}})
	var inventory struct {
		Routing struct {
			Devices []struct {
				Sections []struct{ Source, TargetLayer, Category string }
			}
		}
	}
	aiToolText(t, call("get_routing", aiMap{}), &inventory)
	var change aiMap
	for _, sec := range inventory.Routing.Devices[0].Sections {
		if sec.Source == "manual" {
			change = aiMap{"action": "manual_target", "layer": sec.TargetLayer, "category": sec.Category, "line": "l1"}
		}
	}
	params := aiMap{"changes": []aiMap{change}}
	if got := call("simulate_changes", params); !strings.Contains(got, "category-") || strings.Contains(got, "第 2 段") {
		t.Fatal(got)
	}
	params["title"], params["reason"], params["risk"] = "改向", "用途", "风险"
	var proposed struct{ ID string }
	aiToolText(t, call("propose_changes", params), &proposed)
	preview := aiPost(e, "preview", aiMap{"id": proposed.ID, "selected": []int{0}})
	diff := preview["diff"].([]any)
	if preview["manual"] != true || len(diff) != 4 ||
		!strings.Contains(diff[0].(string), "分类去向 → direct") || !strings.Contains(diff[1].(string), "分类去向 → l1") ||
		!strings.Contains(diff[2].(string), "第 2 段 DOMAIN,manual.example → direct") || !strings.Contains(diff[3].(string), "第 2 段 DOMAIN,manual.example → l1") {
		t.Fatal(diff)
	}
	approval := aiMap{"id": proposed.ID, "selected": []int{0}, "stamp": preview["stamp"]}
	e.want(400, e.do("POST", "/api/ai/approve", approval))
	aiPost(e, "approve-manual", approval)
}

func TestAISimulationRejectsChangedInputs(t *testing.T) {
	db := statsDB(t)
	e := aiSetup(t, func(o *Options) { o.StatsDB = db })
	instance, err := db.CreateInstance(t.Context(), "router", "ws://router:9090", "controller-private", false)
	if err != nil {
		t.Fatal(err)
	}
	// NoteEvidence updates the run after routing resolution, before the sample read.
	// Advance the cache generation at that point without a timing-dependent race.
	if err := e.st.AssistantTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`CREATE TRIGGER change_inputs AFTER UPDATE OF body ON ai_records
			WHEN NEW.kind='run' AND NEW.body->>'evidenceFrom'<>OLD.body->>'evidenceFrom'
			BEGIN UPDATE input_generation SET generation=generation+1; END`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		msg := aiMap{"role": "assistant", "content": "完成"}
		if calls.Add(1) == 1 {
			msg["tool_calls"] = []any{aiMap{"id": "sim", "type": "function", "function": aiMap{"name": "simulate_changes", "arguments": `{"changes":[{"action":"set","domain":"download.example.org","line":"direct"}]}`}}}
		}
		_ = json.NewEncoder(w).Encode(aiMap{"choices": []any{aiMap{"message": msg}}})
	}))
	defer llm.Close()
	aiPost(e, "settings", aiMap{"enabled": true, "model": "fake", "baseUrl": llm.URL, "scope": aiMap{"devices": []string{"d1"}, "instances": []string{instance.ID}, "days": 1}})
	aiPost(e, "run", aiMap{"kind": "analysis"})
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		run := aiGet(e)["runs"].([]any)[0].(aiMap)
		if run["status"] != "running" {
			if run["status"] != "failed" || calls.Load() != 1 || run["evidenceFrom"] == run["at"] {
				t.Fatalf("stale simulation returned to model: %+v", run)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("simulation timed out")
}

func TestAISharedToolsAndStaleApproval(t *testing.T) {
	e := aiSetup(t)
	call := aiMCP(e, aiMap{"devices": []string{"d1"}, "days": 7})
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

func TestAICatalog(t *testing.T) {
	e := aiSetup(t)
	call := aiMCP(e, aiMap{"devices": []string{"d1"}})
	aiPost(e, "policy", aiMap{"global": "下载直连", "lines": aiMap{"l1": "主力"}})
	changes := []aiMap{{"action": "set", "domain": "example.org", "line": "direct", "name": "文档"}, {"action": "set", "domain": "download.example.com", "line": "direct", "name": "软件下载"}}
	params := aiMap{"title": "不长期保存的标题", "reason": "不长期保存的依据", "risk": "低", "changes": changes}
	var p aiMap
	aiToolText(t, call("propose_changes", params), &p)
	if rows := aiGet(e)["publishedRules"].([]any); len(rows) != 0 {
		t.Fatal("pending proposal shown as published")
	}
	req := aiMap{"id": p["id"], "selected": []int{1}}
	req["stamp"] = aiPost(e, "preview", req)["stamp"]
	aiPost(e, "approve", req)
	check := func() {
		t.Helper()
		rows, ok := aiGet(e)["publishedRules"].([]any)
		if !ok || len(rows) != 1 {
			t.Fatalf("expected only the selected group, got %v", rows)
		}
		r := rows[0].(aiMap)
		if r["name"] != "软件下载" || r["domain"] != "download.example.com" || r["line"] != "direct" || r["version"] != float64(3) || r["proposalId"] != p["id"] || r["source"] != "MCP" || r["at"] == nil {
			t.Fatal(r)
		}
	}
	check()
	aiPost(e, "clear", aiMap{})
	check()
	if body := e.do("GET", "/api/ai", nil).Body.String(); strings.Contains(body, "不长期保存") {
		t.Fatal("retained private analysis")
	}
	out, err := e.st.Output("d1")
	if err != nil || strings.Contains(string(out.Content), "软件下载") {
		t.Fatal("metadata in output")
	}
}
