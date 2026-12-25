package service

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"subhub/internal/store"
)

const homeNode = "{name: Home, type: ss, server: h.example.com, port: 1, cipher: aes-128-gcm, password: nodesecret}"

func (e *env) addNodes(text string, names ...string) []string {
	e.t.Helper()
	ids, err := e.AddNodes(context.Background(), text, names)
	e.ok(err)
	return ids
}

func TestOwnNodesBelongToLinesOneByOne(t *testing.T) {
	e := setup(t)
	e.ready()
	ids := e.addNodes("- "+homeNode+"\n- "+strings.Replace(homeNode, "Home", "Office", 1), "家里")
	if len(ids) != 2 || e.source(ids[0]).Name != "家里" || e.source(ids[1]).Name != "Office" {
		t.Fatalf("%v", ids)
	}
	cfg := e.config()
	cfg.Lines[0].Sources = []string{ids[0], "a"}
	cfg.Lines[0].Mode = "fallback"
	cfg.Lines[0].Regions = []string{"HK"} // meant for providers; a node picked by hand stays
	e.publish(cfg)
	out := e.output("d1")
	got := string(out.Content)
	if out.Error != "" || !strings.Contains(got, "家里") || strings.Contains(got, "Office") || strings.Contains(got, "US 1") || strings.Contains(got, " | 家里") {
		t.Fatalf("%q\n%s", out.Error, got)
	}

	e.ok(e.SaveNode(context.Background(), ids[0], "新家", strings.Replace(homeNode, "h.example.com", "new.example.com", 1), true))
	if got = string(e.output("d1").Content); !strings.Contains(got, "新家") || !strings.Contains(got, "new.example.com") || strings.Contains(got, "家里") {
		t.Fatalf("edit did not reach the output:\n%s", got)
	}
	text, err := e.NodeText(ids[0])
	if err != nil || !strings.Contains(text, "new.example.com") || strings.Contains(text, "name:") {
		t.Fatalf("%q %v", text, err)
	}
	e.ok(e.SaveNode(context.Background(), ids[0], "新家", text, false))
	if strings.Contains(string(e.output("d1").Content), "new.example.com") {
		t.Fatal("disabled node still used")
	}
	if strings.Contains(e.log.String(), "nodesecret") {
		t.Fatal("secret in log")
	}
}

func TestOwnNodeNames(t *testing.T) {
	e := setup(t)
	e.addSource("a")
	ids := e.addNodes("- " + homeNode + "\n- " + homeNode + "\n- " + strings.Replace(homeNode, "Home", `"US | 1, fast"`, 1) + "\n- " + strings.Replace(homeNode, "Home", "机场 a", 1))
	var names []string
	for _, id := range ids {
		names = append(names, e.source(id).Name)
	}
	if want := []string{"Home", "Home 2", "US - 1 fast", "机场 a 2"}; !slices.Equal(names, want) {
		t.Fatalf("%q", names)
	}
	ctx := context.Background()
	before, _ := e.st.Sources()
	for name, names := range map[string][]string{"taken": {"New", "Home"}, "reserved": {"DIRECT", "x"}, "separator": {"a | b", "x"}, "twice": {"x", "x"}} {
		if _, err := e.AddNodes(ctx, "- "+homeNode+"\n- "+homeNode, names); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if after, _ := e.st.Sources(); len(after) != len(before) {
		t.Fatal("a refused request left nodes behind")
	}
	if err := e.SaveNode(ctx, ids[0], "Home 2", homeNode, true); err == nil {
		t.Error("renamed to a taken name")
	}
	if err := e.SaveNode(ctx, ids[0], "Home", "- "+homeNode+"\n- "+homeNode, true); err == nil {
		t.Error("two nodes in place of one")
	}
	if err := e.SaveNode(ctx, "a", "x", homeNode, true); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("provider edited as a node: %v", err)
	}
	if _, err := e.NodeText("a"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("provider shown as a node: %v", err)
	}
}
