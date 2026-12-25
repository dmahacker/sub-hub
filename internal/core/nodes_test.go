package core

import (
	"strings"
	"testing"
)

func TestParseNodesAcceptsWhatPeopleCopy(t *testing.T) {
	const ss = "ss://YWVzLTEyOC1nY206c2VjcmV0cHc@a.example.com:8388#Home"
	for name, tc := range map[string]struct{ text, want string }{
		"one link":         {ss, "Home"},
		"links":            {"# mine\n" + ss + "\n\n socks5://u:secretpw@b.example.com:1080#Office \n", "Home,Office"},
		"single node":      {"name: A\ntype: socks5\nserver: a.example.com\nport: 1080\n", "A"},
		"flow style":       {"{name: A, type: socks5, server: a.example.com, port: 1080}", "A"},
		"indented snippet": {"\n  - name: A\n    type: socks5\n    server: a.example.com\n    port: 1080\n  - {name: B, type: http, server: b.example.com, port: 80}\n", "A,B"},
		"whole config":     {"port: 7890\nproxies:\n  - {name: A, type: socks5, server: a.example.com, port: 1080}\n", "A"},
	} {
		nodes, skipped, err := ParseNodes([]byte(tc.text))
		var names []string
		for _, n := range nodes {
			names = append(names, n.Name)
		}
		if err != nil || len(skipped) != 0 || strings.Join(names, ",") != tc.want {
			t.Errorf("%s: %v %v %v", name, names, skipped, err)
		}
	}
}

func TestParseNodesSaysWhatItCouldNotUse(t *testing.T) {
	nodes, skipped, err := ParseNodes([]byte("socks5://u:secretpw@b.example.com:1080#Office\nvless://secretpw\nhttps://airport.example.com/sub?token=secretpw\n"))
	if err != nil || len(nodes) != 1 || len(skipped) != 2 {
		t.Fatalf("%v %+v %v", nodes, skipped, err)
	}
	if skipped[0].Name != "第 2 行" || !strings.Contains(skipped[1].Reason, "订阅链接") {
		t.Errorf("%+v", skipped)
	}
	_, skipped, err = ParseNodes([]byte("- {name: A, type: socks5, server: a.example.com, port: 1080, dialer-proxy: B}\n- {name: D, type: direct}"))
	if err == nil || len(skipped) != 2 || !strings.Contains(skipped[0].Reason, "前置") {
		t.Errorf("%+v %v", skipped, err)
	}
	for _, s := range skipped {
		if strings.Contains(s.Reason+s.Name, "secretpw") {
			t.Errorf("secret in %+v", s)
		}
	}
	for _, text := range []string{"", "hello", "<html></html>", "- 1\n- 2", "name: x"} {
		if nodes, _, err := ParseNodes([]byte(text)); err == nil {
			t.Errorf("%q: accepted %v", text, nodes)
		}
	}
}

func TestNodeText(t *testing.T) {
	nodes, _, err := ParseNodes([]byte("{name: A, type: vless, server: a.example.com, port: 443, uuid: 6e0b0d1c-0000-4000-8000-000000000001, tls: true, reality-opts: {public-key: CrrQSjAG_YkHLwvM2M-7XkKJilgL5upBKCp0od0tLhE, short-id: 00000001}}"))
	if err != nil {
		t.Fatal(err)
	}
	text := nodes[0].Text()
	if !strings.HasPrefix(text, "type: vless\nserver: a.example.com\n") || strings.Contains(text, "name:") || !strings.Contains(text, `short-id: "00000001"`) {
		t.Fatalf("%s", text)
	}
	if again, _, err := ParseNodes([]byte(text)); err != nil || again[0].Text() != text {
		t.Fatalf("%v %v", again, err)
	}
}
