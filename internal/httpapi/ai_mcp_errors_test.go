package httpapi

import (
	"encoding/json"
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
