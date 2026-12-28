package routing_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"subhub/internal/model"
	"subhub/internal/routing"
	"subhub/internal/rules"
)

// Keep the agent useful with a full-size rule library, not only a toy FINAL.
func TestFullRuleLibraryAnalysis(t *testing.T) {
	const dir = "../rules/testdata/acl4ssr"
	read := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, path))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	ini, err := rules.ParseINI(read("ACL4SSR_Online_Full.ini"))
	if err != nil {
		t.Fatal(err)
	}
	input := rules.Input{Base: ini, Files: map[string]rules.List{}, DefaultLine: "main", Lines: []model.Line{{ID: "main", Name: "主力"}, {ID: "ai", Name: "AI 服务"}}}
	for _, url := range ini.URLs() {
		input.Files[url] = rules.ParseList(read(strings.TrimPrefix(url, "https://raw.githubusercontent.com/ACL4SSR/ACL4SSR/master/")))
	}
	cfg := model.Config{Lines: input.Lines, DefaultLine: input.DefaultLine, Layers: []model.Layer{{ID: routing.LayerID, Name: "AI"}}, Devices: []model.Device{{ID: "router", Layers: []string{routing.LayerID}}}}
	resolve := func(c model.Config, _ []string) (rules.Resolved, error) {
		in := input
		in.Layers = []rules.Layer{{ID: routing.LayerID, Overlay: c.Layers[0].Overlay}}
		return rules.Resolve(in), nil
	}
	devices := []string{"router"}
	view, err := routing.View(cfg, devices, resolve)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(view)
	if err != nil || len(data) > 256<<10 || strings.Contains(string(data), "https://") {
		t.Fatal("unsafe or oversized model context", len(data), err)
	}
	change := []routing.Change{{Action: "set", Domain: "copilot.microsoft.com", Line: "ai"}}
	candidate, preview, err := routing.AdminPreview(cfg, devices, change, resolve)
	if err != nil {
		t.Fatal(err)
	}
	after, err := resolve(candidate, nil)
	if err != nil || rules.Match(after, "copilot.microsoft.com").Target.Line != "ai" || len(preview.Diff) == 0 {
		t.Fatal("expected a visible effective override", err)
	}
	if rules.Match(after, "www.bing.com").Target.Line == "ai" {
		t.Fatal("changed unrelated site")
	}
}
