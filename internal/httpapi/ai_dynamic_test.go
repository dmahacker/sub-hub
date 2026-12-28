package httpapi

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"subhub/internal/identity"
	"subhub/internal/model"
	"subhub/internal/stats"
)

const dynamicPattern = `r+[0-9]+(---|\.)sn-2x3[a-z0-9-]*`
const dynamicDomain = "xn--ngstr-lra8j.com"

func dynamicSetup(t *testing.T, db *stats.DB) *env {
	t.Helper()
	e := setup(t, func(o *Options) { o.StatsDB = db })
	// Keep both real generation markers inside the store's retention window.
	e.now = time.Now().UTC().Truncate(time.Minute).Add(-time.Hour)
	e.signIn()
	e.publish()
	d := decode[draftReply](t, e.want(200, e.do("GET", "/api/draft", nil)))
	d.Config["layers"] = []model.Layer{{ID: "mine", Name: "手写规则", Overlay: model.Overlay{
		Categories: []model.CategoryOp{{Op: "add", Name: "downloads", Target: &model.Target{Kind: "line", Line: "l1"}}},
		Sections:   []model.SectionOp{{Op: "add", ID: "own:cdn", Category: "downloads", Rules: []string{"DOMAIN-SUFFIX," + dynamicDomain}}},
	}}}
	d.Config["devices"].([]any)[0].(aiMap)["layers"] = []string{"mine"}
	saved := decode[draftReply](t, e.want(200, e.do("PUT", "/api/draft", d)))
	e.want(200, e.do("POST", "/api/publish", aiMap{"revision": saved.Revision}))
	e.now = e.now.Add(time.Minute)
	aiPost(e, "layer", aiMap{"devices": []string{"d1"}})
	e.want(200, e.do("POST", "/api/publish", aiMap{"revision": aiGet(e)["revision"]}))
	e.now = e.now.Add(5 * time.Minute)
	return e
}

func dynamicRPC(e *env, scope aiMap, write bool) func(string, aiMap) string {
	e.t.Helper()
	key := aiPost(e, "token", aiMap{"name": "test", "scope": scope, "write": write})["token"].(string)
	return func(name string, args aiMap) string {
		e.t.Helper()
		req := aiMap{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}
		if name != "" {
			req["method"], req["params"] = "tools/call", aiMap{"name": name, "arguments": args}
		}
		w := e.do("POST", "/mcp", req, func(r *http.Request) {
			r.RemoteAddr, r.Host = "127.0.0.1:12", "localhost"
			r.Header.Del("Cookie")
			r.Header.Del("Origin")
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Authorization", "Bearer "+key)
		})
		body := e.want(200, w).Body.String()
		for _, secret := range []string{key, e.upstream.URL, "linksecret", "nodesecret", "controller-private"} {
			if strings.Contains(body, secret) {
				e.t.Fatal("credential in MCP response")
			}
		}
		return body
	}
}

func dynamicProposal(changes ...aiMap) aiMap {
	return aiMap{"title": "下载", "reason": "按策略试验", "risk": "影响未来主机", "changes": changes}
}

func checkDynamicSchemas(t *testing.T, response string) {
	t.Helper()
	var list struct{ Result struct{ Tools []aiMap } }
	if err := json.Unmarshal([]byte(response), &list); err != nil || len(list.Result.Tools) != 7 {
		t.Fatalf("wrong tool inventory: %v, %v", list, err)
	}
	var schemas []aiMap
	for _, tool := range list.Result.Tools {
		if tool["name"] != "simulate_changes" && tool["name"] != "propose_changes" {
			continue
		}
		changes := tool["inputSchema"].(aiMap)["properties"].(aiMap)["changes"].(aiMap)
		schemas = append(schemas, changes)
		item := changes["items"].(aiMap)
		fields := item["properties"].(aiMap)
		match, _ := fields["match"].(aiMap)
		pattern, _ := fields["pattern"].(aiMap)
		if !reflect.DeepEqual(match["enum"], []any{"suffix", "keyword", "regex"}) || pattern["type"] != "string" ||
			!reflect.DeepEqual(item["required"], []any{"action"}) || item["additionalProperties"] != false {
			t.Errorf("incompatible %s schema: %v", tool["name"], item)
		}
	}
	if len(schemas) != 2 || !reflect.DeepEqual(schemas[0], schemas[1]) {
		t.Fatal("simulate and propose must advertise the same changes")
	}
}

func dynamicTraffic(t *testing.T) (*env, string, func(string, aiMap) string, func(int64, time.Time, ...string)) {
	t.Helper()
	db := statsDB(t)
	e := dynamicSetup(t, db)
	instance, err := db.CreateInstance(t.Context(), "router", "ws://router:9090", "controller-private", true)
	if err != nil {
		t.Fatal(err)
	}
	scope := aiMap{"devices": []string{"d1"}, "instances": []string{instance.ID}, "days": 1}
	aiPost(e, "settings", aiMap{"mcpEnabled": true})
	aiPost(e, "policy", aiMap{"global": "下载直连", "lines": aiMap{"l1": "主力"}})
	call := dynamicRPC(e, scope, true)

	observe := func(seq int64, at time.Time, domains ...string) {
		t.Helper()
		out, err := e.st.Output("d1")
		if err != nil {
			t.Fatal(err)
		}
		marker := regexp.MustCompile(identity.MarkerPrefix + `([a-f0-9]+)`).FindSubmatch(out.Content)
		if marker == nil {
			t.Fatal("missing generated marker")
		}
		id := string(marker[1])
		seg := stats.Segment{ID: id, Config: id, State: "latest", GeneratedAt: out.At, From: out.At, To: at.Add(time.Minute)}
		batch := stats.Batch{InstanceID: instance.ID, Generation: instance.Generation, Sequence: seq}
		for _, domain := range domains {
			row := stats.BucketRow{Minute: at, Observed: seg, Origin: seg, Domain: domain, Line: "主力", Outbound: "proxy", Download: 7}
			if out.ConfigVersion == 4 {
				row.Line, row.Outbound, row.Download = stats.DBNotApplicable, "direct", 11
			}
			batch.Rows = append(batch.Rows, row)
		}
		if err := db.Commit(t.Context(), batch); err != nil {
			t.Fatal(err)
		}
	}
	return e, instance.ID, call, observe
}

func TestAIDynamicSimulationBudget(t *testing.T) {
	e, _, call, observe := dynamicTraffic(t)
	var hosts []string
	for i := range 1000 {
		hosts = append(hosts, fmt.Sprintf("r%d.%s.%s.%s", i, strings.Repeat("a", 63), strings.Repeat("b", 63), dynamicDomain))
	}
	observe(1, e.now.Add(-time.Minute), hosts...)
	change := aiMap{"action": "set", "domain": dynamicDomain, "match": "suffix", "line": "direct"}
	var sim aiMap
	aiToolText(t, call("simulate_changes", aiMap{"changes": []aiMap{change}}), &sim)
	encoded, err := json.Marshal(sim)
	routes, _ := sim["routes"].([]any)
	if err != nil || len(encoded) > 256<<10 || sim["truncated"] != true || sim["matchedDomains"] != float64(len(hosts)) ||
		len(routes) == 0 || len(routes) >= len(hosts) || routes[0].(aiMap)["bytes"] != float64(7) ||
		len(sim["diff"].([]any)) == 0 || len(sim["conflicts"].([]any)) == 0 || !strings.Contains(string(encoded), "估算仅限可用样本") {
		t.Fatalf("budget: %v, bytes=%d, matched=%v, routes=%d, truncated=%v", err, len(encoded), sim["matchedDomains"], len(routes), sim["truncated"])
	}
}

func TestAIDynamicProposalFlow(t *testing.T) {
	e, instanceID, call, observe := dynamicTraffic(t)
	checkDynamicSchemas(t, call("", nil))
	const host = "rr7---sn-2x3a." + dynamicDomain
	const future = "rr9.sn-2x3b." + dynamicDomain
	observe(1, e.now.Add(-time.Minute), host, dynamicDomain)
	change := aiMap{"action": "set", "domain": strings.ToUpper(dynamicDomain), "match": "regex", "pattern": dynamicPattern, "line": "direct"}
	var sim, submitted aiMap
	aiToolText(t, call("simulate_changes", aiMap{"changes": []aiMap{change}}), &sim)
	aiToolText(t, call("propose_changes", dynamicProposal(change)), &submitted)
	state := aiGet(e)
	p := state["proposals"].([]any)[0].(aiMap)
	change["domain"] = dynamicDomain
	if state["version"] != float64(3) || p["status"] != "pending" || p["manual"] != true || submitted["id"] != p["id"] || submitted["manual"] != true ||
		!reflect.DeepEqual(p["changes"], []any{change}) {
		t.Errorf("not a canonical independent proposal: %v", p)
	}
	req := aiMap{"id": p["id"], "selected": []int{0}}
	preview := aiPost(e, "preview", req)
	for _, report := range []aiMap{sim, preview} {
		routes := report["routes"].([]any)
		if report["manual"] != true || report["matchedDomains"] != float64(1) || len(routes) != 1 || !reflect.DeepEqual(report["devices"], []any{"d1"}) ||
			!reflect.DeepEqual(routes[0], aiMap{"instance": instanceID, "device": "d1", "domain": host, "before": "l1", "after": "direct", "bytes": float64(7), "uncertain": false, "shadowed": false}) {
			t.Fatalf("bad preview evidence: %v", report)
		}
		c := report["conflicts"].([]any)[0].(aiMap)
		if c["kind"] != "priority" || c["device"] != "d1" || c["line"] != "l1" || c["detail"] == nil || c["rule"] == nil {
			t.Fatal(c)
		}
	}
	const rule = `DOMAIN-REGEX,^(?:` + dynamicPattern + `)\.xn--ngstr-lra8j\.com$`
	if !strings.Contains(preview["diff"].([]any)[0].(string), rule) || sim["conflicts"].([]any)[0].(aiMap)["rule"] == preview["conflicts"].([]any)[0].(aiMap)["rule"] {
		t.Fatal("missing admin diff or MCP redaction")
	}
	req["stamp"], req["confirmDynamic"] = preview["stamp"], true
	// A late sample inside the same window changes the evidence, not the config.
	observe(2, e.now.Add(-2*time.Minute), "rr2.sn-2x3c."+dynamicDomain)
	e.want(409, e.do("POST", "/api/ai/approve-manual", req))
	updated := aiPost(e, "preview", aiMap{"id": p["id"], "selected": []int{0}})
	if updated["matchedDomains"] != float64(2) || updated["stamp"] == req["stamp"] {
		t.Fatal("evidence not bound to stamp")
	}
	req["stamp"] = updated["stamp"]
	e.now = e.now.Add(time.Minute) // approval must use the preview's complete minutes
	for range 2 {
		if v := aiPost(e, "approve-manual", req)["version"]; v != float64(4) {
			t.Fatal(v)
		}
	}
	out, err := e.st.Output("d1")
	if err != nil || out.ConfigVersion != 4 || !strings.Contains(string(out.Content), rule) || aiGet(e)["version"] != float64(4) {
		t.Fatalf("wrong generated subscription: %v", err)
	}
	catalog, ok := aiGet(e)["publishedRules"].([]any)
	if !ok || len(catalog) != 1 {
		t.Fatalf("missing dynamic rule: %v", catalog)
	}
	row := catalog[0].(aiMap)
	if row["domain"] != dynamicDomain || row["match"] != "regex" || row["pattern"] != dynamicPattern || row["rule"] != rule || row["previous"] != "l1" || row["proposalId"] != p["id"] {
		t.Fatal(row)
	}
	var hit aiMap
	aiToolText(t, call("explain_route", aiMap{"device": "d1", "domain": future}), &hit)
	if hit["parent"] != dynamicDomain || hit["match"] != "regex" || hit["pattern"] != dynamicPattern || hit["line"] != "direct" {
		t.Fatal(hit)
	}
	observe(3, e.now.Add(time.Minute), host, future, dynamicDomain)
	e.now = e.now.Add(4 * time.Minute)
	effect := aiPost(e, "effect", aiMap{"id": p["id"]})
	rows, _ := effect["rows"].([]any)
	if len(rows) != 2 || !strings.Contains(effect["summary"].(string), "仅发布后核验到 1 个域名") {
		t.Fatalf("wrong effect: %v", effect)
	}
	for _, raw := range rows {
		r := raw.(aiMap)
		if r["domain"] != host || r["device"] != "d1" || r["instance"] != instanceID || !(r["line"] == "l1" && r["before"] == float64(7) || r["line"] == "direct" && r["after"] == float64(11)) {
			t.Fatal(r)
		}
	}
	delete(change, "line")
	change["action"] = "remove"
	aiToolText(t, call("simulate_changes", aiMap{"changes": []aiMap{change}}), &sim)
	if sim["manual"] != true || sim["matchedDomains"] != float64(3) {
		t.Fatal(sim)
	}
	aiToolText(t, call("propose_changes", dynamicProposal(change)), &submitted)
	remove := aiMap{"id": submitted["id"], "selected": []int{0}}
	remove["stamp"] = aiPost(e, "preview", remove)["stamp"]
	e.want(400, e.do("POST", "/api/ai/approve-manual", remove))
	remove["confirmDynamic"] = true
	aiPost(e, "approve-manual", remove)
	if out, err := e.st.Output("d1"); err != nil || out.ConfigVersion != 5 || strings.Contains(string(out.Content), rule) {
		t.Fatal("dynamic remove did not regenerate the subscription")
	}
	if rows := aiGet(e)["publishedRules"].([]any); len(rows) != 0 {
		t.Fatalf("removed rule still listed: %v", rows)
	}
}

func TestAIDynamicGuard(t *testing.T) {
	e := dynamicSetup(t, nil)
	scope := aiMap{"devices": []string{"d1"}}
	aiPost(e, "settings", aiMap{"mcpEnabled": true})
	call, read := dynamicRPC(e, scope, true), dynamicRPC(e, scope, false)
	change := aiMap{"action": "set", "domain": dynamicDomain, "match": "suffix", "line": "direct"}
	proposal := dynamicProposal(change)
	var report, submitted aiMap
	aiToolText(t, read("simulate_changes", aiMap{"changes": []aiMap{change}}), &report)
	if report["matchedDomains"] != float64(0) || !reflect.DeepEqual(report["routes"], []any{}) || !strings.Contains(call("propose_changes", proposal), "POLICY_NOT_CONFIRMED:") {
		t.Fatal("wrong static simulation or policy guard")
	}
	aiPost(e, "policy", aiMap{"global": "下载直连", "lines": aiMap{"l1": "主力"}})
	if strings.Contains(read("", nil), "propose_changes") || !strings.Contains(read("propose_changes", proposal), `"error"`) || !strings.Contains(call("approve-manual", aiMap{}), `"error"`) {
		t.Fatal("unexpected MCP write permission")
	}
	if rows, _ := aiGet(e)["proposals"].([]any); len(rows) != 0 {
		t.Fatal(rows)
	}
	aiToolText(t, call("propose_changes", proposal), &submitted)
	req := aiMap{"id": submitted["id"], "selected": []int{0}}
	req["stamp"] = aiPost(e, "preview", req)["stamp"]
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"confirmDynamic":null`, `"confirmDynamic":"true"`, `"confirmDynamic":true,"confirmDynamic":null`, `"ConfirmDynamic":true`} {
		e.want(400, e.do("POST", "/api/ai/approve-manual", strings.TrimSuffix(string(raw), "}")+","+field+"}"))
	}
	e.want(400, e.do("POST", "/api/ai/approve-manual", req))
	req["confirmDynamic"] = false
	e.want(400, e.do("POST", "/api/ai/approve-manual", req))
	req["confirmDynamic"] = true
	e.want(400, e.do("POST", "/api/ai/approve", req))
	e.now = e.now.Add(16 * time.Minute)
	e.want(409, e.do("POST", "/api/ai/approve-manual", req))
	req["stamp"] = aiPost(e, "preview", req)["stamp"]
	if err := e.st.AssistantTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE input_generation SET generation=generation+1`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	e.want(409, e.do("POST", "/api/ai/approve-manual", req))
	req["stamp"] = aiPost(e, "preview", req)["stamp"]
	for _, item := range aiGet(e)["tokens"].([]any) {
		if token := item.(aiMap); token["write"] == true {
			aiPost(e, "revoke", aiMap{"id": token["id"]})
		}
	}
	e.want(409, e.do("POST", "/api/ai/approve-manual", req))
	e.want(409, e.do("POST", "/api/ai/preview", req))
	if state := aiGet(e); state["version"] != float64(3) || state["proposals"].([]any)[0].(aiMap)["status"] != "expired" {
		t.Fatal("guard bypassed")
	}
	call = dynamicRPC(e, scope, true)
	aiToolText(t, call("propose_changes", proposal), &submitted)
	req["id"] = submitted["id"]
	req["stamp"] = aiPost(e, "preview", req)["stamp"]
	aiPost(e, "policy", aiMap{"version": 1, "global": "下载优先主力", "lines": aiMap{"l1": "主力"}})
	e.want(409, e.do("POST", "/api/ai/approve-manual", req))
	if aiGet(e)["version"] != float64(3) {
		t.Fatal("stale policy allowed publication")
	}
}
