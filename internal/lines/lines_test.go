package lines

import (
	"strings"
	"testing"

	"subhub/internal/core"
	"subhub/internal/model"
)

func TestRegion(t *testing.T) {
	for name, want := range map[string]string{
		"US-01":             "US",
		"us01":              "US",
		"🇺🇸 洛杉矶":            "US",
		"AUS 01":            "OTHER",
		"🇦🇺 Sydney US":      "OTHER", // the flag decides
		"Bonus 01":          "OTHER",
		"香港 IPLC":           "HK",
		"HK02":              "HK",
		"🇨🇳 台湾 01":          "TW", // this flag is commonly used for Taiwan
		"新北 01":             "TW",
		"Tokyo Premium":     "JP",
		"日本 x2":             "JP",
		"台灣 01":             "TW",
		"狮城 03":             "SG",
		"Singapore":         "SG",
		"KR | 首尔":           "KR",
		"德国 法兰克福":           "OTHER",
		"剩余流量 100GB":        "OTHER",
		"香港中转 -> 美国 (exit)": "HK", // first mention wins
	} {
		if got := Region(name); got != want {
			t.Errorf("%s = %s, want %s", name, got, want)
		}
	}
}

func parse(t *testing.T, extra ...string) []core.Node {
	t.Helper()
	nodes, skipped, err := core.ParseSubscription([]byte("proxies:\n" + strings.Join(extra, "\n") + "\n"))
	if err != nil || len(skipped) > 0 {
		t.Fatalf("%v %v", skipped, err)
	}
	return nodes
}

func ss(name, more string) string {
	return `- {name: "` + name + `", type: ss, server: a.example.com, port: 1, cipher: aes-128-gcm, password: p` + more + `}`
}

func names(nodes []core.Node) string {
	var out []string
	for _, n := range nodes {
		out = append(out, n.Name)
	}
	return strings.Join(out, ",")
}

func TestRename(t *testing.T) {
	in := parse(t, ss("HK", ""), ss("HK", ""), ss("HK 2", ""), ss("剩余流量：1GB", ""), ss("Expire Date", ""))
	got, skipped := Rename("A", in, []string{"剩余流量", "expire", " "})
	if names(got) != "A | HK,A | HK 2,A | HK 2 2" {
		t.Fatalf("names = %s", names(got))
	}
	if len(skipped) != 2 {
		t.Fatalf("skipped = %v", skipped)
	}
	for _, n := range got {
		if v := core.MapGet(n.Raw, "name"); v.Value != n.Name {
			t.Errorf("raw name %q, want %q", v.Value, n.Name)
		}
	}
	if in[0].Name != "HK" || core.MapGet(in[0].Raw, "name").Value != "HK" {
		t.Error("the cached node was modified")
	}
}

func TestRenameKeepsDialerProxyConsistent(t *testing.T) {
	in := parse(t,
		ss("entry", ""),
		ss("exit", ", dialer-proxy: entry"),
		ss("lost", ", dialer-proxy: some-group"),
		ss("chained", ", dialer-proxy: lost"),
	)
	got, skipped := Rename("A", in, nil)
	if names(got) != "A | entry,A | exit" || len(skipped) != 2 {
		t.Fatalf("names = %s, skipped = %v", names(got), skipped)
	}
	if v := core.MapGet(got[1].Raw, "dialer-proxy"); v.Value != "A | entry" {
		t.Fatalf("dialer-proxy = %s", v.Value)
	}
	if core.MapGet(in[1].Raw, "dialer-proxy").Value != "entry" {
		t.Error("the cached node was modified")
	}
}

func TestSelect(t *testing.T) {
	a, _ := Rename("A", parse(t, ss("HK 1", ""), ss("US 1", ""), ss("HK game", "")), nil)
	b, _ := Rename("B", parse(t, ss("JP 1", ""), ss("hk 9", "")), nil)
	all := map[string][]core.Node{"a": a, "b": b}
	show := func(l model.Line) string {
		t.Helper()
		groups, err := Select(l, all)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, g := range groups {
			out = append(out, g.Source+":"+strings.Join(g.Nodes, ","))
		}
		return strings.Join(out, ";")
	}
	for _, tc := range []struct {
		line model.Line
		want string
	}{
		{model.Line{Sources: []string{"b", "a"}}, "b:B | JP 1,B | hk 9;a:A | HK 1,A | US 1,A | HK game"},
		{model.Line{Sources: []string{"a", "b"}, Regions: []string{"HK"}}, "a:A | HK 1,A | HK game;b:B | hk 9"},
		{model.Line{Sources: []string{"a", "b"}, Regions: []string{"JP", "US"}}, "a:A | US 1;b:B | JP 1"},
		{model.Line{Sources: []string{"a", "b"}, Include: "HK", Exclude: "game|9$"}, "a:A | HK 1"},
		{model.Line{Sources: []string{"a", "gone"}, Regions: []string{"KR"}}, ""},
	} {
		if got := show(tc.line); got != tc.want {
			t.Errorf("%+v\n got %s\nwant %s", tc.line, got, tc.want)
		}
	}
	for _, l := range []model.Line{{Include: "("}, {Exclude: "["}} {
		if _, err := Select(l, all); err == nil {
			t.Errorf("invalid pattern accepted: %+v", l)
		}
	}
}

// The prefix is ours, so it must not influence region or name filters.
func TestSelectIgnoresThePrefix(t *testing.T) {
	n, _ := Rename("US Air", parse(t, ss("HK 1", "")), nil)
	all := map[string][]core.Node{"a": n}
	for _, l := range []model.Line{
		{Sources: []string{"a"}, Regions: []string{"US"}},
		{Sources: []string{"a"}, Include: "Air"},
	} {
		if g, err := Select(l, all); err != nil || len(g) != 0 {
			t.Errorf("%+v matched %v (%v)", l, g, err)
		}
	}
}
