package httpapi

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"

	"subhub/internal/model"
)

func TestAIMCPChangeDiagnostics(t *testing.T) {
	e := setup(t)
	e.signIn()
	e.publish()
	call := aiMCP(e, aiMap{"devices": []string{"d1"}})
	changes := []aiMap{
		{"action": "set", "domain": "a.cdn.example", "line": "direct"},
		{"action": "set", "domain": "b.cdn.example", "line": "direct"},
	}
	sim := aiMap{"changes": changes}
	proposal := aiMap{"title": "下载", "reason": "诊断", "risk": "低", "changes": changes}
	check := func(tool string, args aiMap, code, hint string) {
		t.Helper()
		body := call(tool, args)
		var rpc struct {
			Result struct {
				IsError bool
				Content []struct{ Text string }
			}
		}
		if json.Unmarshal([]byte(body), &rpc) != nil || !rpc.Result.IsError || len(rpc.Result.Content) != 1 ||
			!strings.HasPrefix(rpc.Result.Content[0].Text, code+":") || !strings.Contains(rpc.Result.Content[0].Text, hint) ||
			strings.Contains(body, "cdn.example") || strings.Contains(body, "hidden-device") {
			t.Errorf("want redacted %s (%s), got %s", code, hint, body)
		}
	}
	check("simulate_changes", sim, "AI_LAYER_DISABLED", "发布")
	check("propose_changes", proposal, "POLICY_NOT_CONFIRMED", "确认分流策略")

	cfg, _, err := e.st.Published()
	if err != nil {
		t.Fatal(err)
	}
	publish := func() {
		t.Helper()
		if _, err := e.st.Publish(cfg, e.now); err != nil {
			t.Fatal(err)
		}
	}
	cfg.Layers = []model.Layer{{ID: "mine", Name: "手写规则", Overlay: model.Overlay{
		Categories: []model.CategoryOp{{Op: "add", Name: "local", Target: &model.Target{Kind: "line", Line: "l1"}}},
		Sections:   []model.SectionOp{{Op: "add", ID: "own:one", Category: "local", Rules: []string{"DOMAIN-SUFFIX,cdn.example"}}},
	}}, {ID: "subhub-ai-v1", Name: "AI"}}
	cfg.Devices[0].Layers = []string{"mine"}
	publish()
	check("simulate_changes", sim, "AI_LAYER_DISABLED", "启用")
	cfg.Devices = append(cfg.Devices, model.Device{ID: "hidden-device", Layers: []string{"subhub-ai-v1"}})
	publish()
	check("simulate_changes", sim, "AI_LAYER_DISABLED", "启用")
	cfg.Devices[0].Layers = []string{"mine", "subhub-ai-v1"}
	publish()
	if got := call("simulate_changes", sim); !strings.Contains(got, `"isError":true`) || strings.Contains(got, "hidden-device") || strings.Contains(got, "AI_LAYER_DISABLED") || strings.Contains(got, "MANUAL_CHANGE") {
		t.Fatalf("shared layer not fully authorized: %s", got)
	}
	cfg.Devices = cfg.Devices[:1]
	publish()
	check("simulate_changes", sim, "MANUAL_CHANGE_REQUIRES_SINGLE", "单独")
	// Policy is required for submission, not simulation. A single exception can be previewed.
	var report aiMap
	aiToolText(t, call("simulate_changes", aiMap{"changes": changes[:1]}), &report)
	aiPost(e, "policy", aiMap{"global": "主力优先", "lines": aiMap{"l1": "主力"}})
	check("propose_changes", proposal, "MANUAL_CHANGE_REQUIRES_SINGLE", "单独")
	if proposals, _ := aiGet(e)["proposals"].([]any); len(proposals) != 0 {
		t.Fatal("rejected call created a proposal")
	}
}

func TestAIMCPStaleGrantHidesChangeDiagnostics(t *testing.T) {
	e := setup(t)
	e.signIn()
	e.publish()
	call := aiMCP(e, aiMap{"devices": []string{"d1"}})
	cfg, _, err := e.st.Published()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Devices[0].ID = "replacement"
	if _, err := e.st.Publish(cfg, e.now); err != nil {
		t.Fatal(err)
	}
	change := aiMap{"action": "set", "domain": "test.example", "line": "l1"}
	for _, tool := range []string{"simulate_changes", "propose_changes"} {
		args := aiMap{"changes": []aiMap{change}}
		if tool == "propose_changes" {
			args["title"], args["reason"], args["risk"] = "t", "r", "k"
		}
		for _, line := range []string{"l1", "absent"} {
			change["line"] = line
			got := call(tool, args)
			if !strings.Contains(got, `"isError":true`) || !strings.Contains(got, "未授权") {
				t.Errorf("%s leaked routing state to stale grant: %s", tool, got)
			}
		}
	}
}

func TestAIDynamicMCPDiagnostics(t *testing.T) {
	e := dynamicSetup(t, nil)
	call := aiMCP(e, aiMap{"devices": []string{"d1"}})
	aiPost(e, "policy", aiMap{"global": "下载直连", "lines": aiMap{"l1": "主力"}})
	check := func(code, hint string, changes ...aiMap) {
		t.Helper()
		for _, tool := range []string{"simulate_changes", "propose_changes"} {
			args := aiMap{"changes": changes}
			if tool == "propose_changes" {
				args = dynamicProposal(changes...)
			}
			got := call(tool, args)
			if !strings.Contains(got, `"isError":true`) || !strings.Contains(got, `"text":"`+code+":") || !strings.Contains(got, hint) ||
				strings.Contains(got, dynamicDomain) || strings.Contains(got, "private") || strings.Contains(got, "hidden-device") {
				t.Errorf("%s: expected redacted %s (%s), got %s", tool, code, hint, got)
			}
		}
	}
	for _, fields := range []aiMap{
		{"match": "keyword"}, {"match": "regex", "pattern": "(private)+"}, {"match": "suffix", "pattern": "private"},
		{"match": "global"}, {"pattern": "private"}, {"action": "manual_add", "match": "suffix"},
		{"match": "keyword", "domain": "co.uk", "pattern": "private"},
	} {
		change := aiMap{"action": "set", "domain": dynamicDomain, "line": "direct"}
		maps.Copy(change, fields)
		check("INVALID_DYNAMIC_PATTERN", "pattern", change)
	}
	change := aiMap{"action": "set", "domain": dynamicDomain, "match": "keyword", "pattern": "private", "line": "direct"}
	check("DYNAMIC_CHANGE_REQUIRES_SINGLE", "单独", aiMap{"action": "set", "domain": "test.example", "line": "l1"}, change)
	check("DYNAMIC_CHANGE_UNAVAILABLE", "DOMAIN-SUFFIX", aiMap{"action": "set", "domain": "private.example", "match": "suffix", "line": "direct"})
	var sim aiMap
	aiToolText(t, call("simulate_changes", aiMap{"changes": []aiMap{change}}), &sim)
	cfg, _, err := e.st.Published()
	if err != nil {
		t.Fatal(err)
	}
	hidden := cfg.Devices[0]
	hidden.ID = "hidden-device"
	cfg.Devices = append(cfg.Devices, hidden)
	if _, err := e.st.Publish(cfg, e.now); err != nil {
		t.Fatal(err)
	}
	check("DYNAMIC_CHANGE_UNAVAILABLE", "共享", change)
	if rows, _ := aiGet(e)["proposals"].([]any); len(rows) != 0 {
		t.Fatal("invalid calls created proposals")
	}
}

func TestAIDynamicWireValidation(t *testing.T) {
	e := dynamicSetup(t, nil)
	call := aiMCP(e, aiMap{"devices": []string{"d1"}})
	aiPost(e, "policy", aiMap{"global": "下载直连", "lines": aiMap{"l1": "主力"}})
	// A malformed optional field must not silently downgrade an operation to exact.
	for _, fields := range []aiMap{
		{"match": ""}, {"match": nil}, {"match": "suffix", "pattern": ""}, {"pattern": nil},
		{"Match": "suffix"}, {"match": "suffix", "confirmDynamic": true},
	} {
		fields["action"], fields["domain"], fields["line"] = "set", dynamicDomain, "direct"
		for _, response := range []string{call("simulate_changes", aiMap{"changes": []aiMap{fields}}), call("propose_changes", dynamicProposal(fields))} {
			if !strings.Contains(response, `"isError":true`) {
				t.Errorf("accepted invalid wire input: %v", fields)
			}
		}
	}
	var exact aiMap
	aiToolText(t, call("simulate_changes", aiMap{"changes": []aiMap{{"action": "set", "domain": "old.example", "line": "l1", "layer": "", "section": ""}}}), &exact)
	if _, ok := exact["matchedDomains"]; ok {
		t.Error("legacy exact request became dynamic")
	}
	for _, title := range []string{"", "模拟不接受提案标题"} {
		if got := call("simulate_changes", aiMap{"changes": []aiMap{{"action": "set", "domain": "old.example", "line": "l1"}}, "title": title}); !strings.Contains(got, `"isError":true`) {
			t.Error("simulation accepted a field outside its schema")
		}
	}
	if rows, _ := aiGet(e)["proposals"].([]any); len(rows) != 0 {
		t.Fatal("malformed changes staged")
	}
}
