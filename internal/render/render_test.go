package render

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"subhub/internal/core"
	"subhub/internal/lines"
	"subhub/internal/model"
	"subhub/internal/rules"
)

func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "validate" {
		if err := core.ValidateMain(os.Stdin, os.Args[2]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func nodes(t *testing.T, prefix string, names ...string) []core.Node {
	t.Helper()
	var b strings.Builder
	b.WriteString("proxies:\n")
	for _, n := range names {
		fmt.Fprintf(&b, "- {name: %q, type: ss, server: a.example.com, port: 1, cipher: aes-128-gcm, password: p}\n", n)
	}
	parsed, _, err := core.ParseSubscription([]byte(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	out, _ := lines.Rename(prefix, parsed, nil)
	return out
}

func input(t *testing.T) Input {
	return Input{
		Rules: rules.Resolved{
			Categories: []rules.Category{
				{Name: "🤖 AI", Target: model.Target{Kind: "line", Line: "good"}},
				{Name: "Video", Target: model.Target{Kind: "default"}},
				{Name: "Ads", Target: model.Target{Kind: "reject"}},
				{Name: "CN", Target: model.Target{Kind: "direct"}},
				{Name: "Rest", Target: model.Target{Kind: "default"}},
				{Name: "Unused", Target: model.Target{Kind: "line", Line: "spare"}},
			},
			Sections: []rules.Section{
				{ID: "1", Category: "🤖 AI", Rules: []rules.Rule{{Type: "DOMAIN-SUFFIX", Value: "ai.example"}, {Type: "IP-CIDR", Value: "192.0.2.0/24", NoResolve: true}}},
				{ID: "2", Category: "Ads", Rules: []rules.Rule{{Type: "DOMAIN-REGEX", Value: "^ad{1,2}\\."}}},
				{ID: "3", Category: "Video", Rules: []rules.Rule{{Type: "DOMAIN", Value: "v.example"}}},
				{ID: "4", Category: "CN", Rules: []rules.Rule{{Type: "GEOIP", Value: "CN"}}},
			},
			Final: "Rest",
		},
		Lines: []model.Line{
			{ID: "good", Name: "高质量", Mode: "fallback", Sources: []string{"empty", "a", "b"}},
			{ID: "bulk", Name: "大流量", Mode: "auto", Sources: []string{"b"}},
			{ID: "spare", Name: "备用", Mode: "manual", Sources: []string{"a"}},
		},
		DefaultLine: "bulk",
		Nodes:       map[string][]core.Node{"a": nodes(t, "A", "HK 1", "US 1"), "b": nodes(t, "B", "JP 1")},
		SourceNames: map[string]string{"a": "机场 A", "b": "机场 B", "empty": "机场 C"},
		Test:        model.TestOptions{URL: "http://t.example.com/204", Interval: 300, Tolerance: 50},
	}
}

type doc struct {
	Proxies []map[string]any `yaml:"proxies"`
	Groups  []group          `yaml:"proxy-groups"`
	Rules   []string         `yaml:"rules"`
}

type group struct {
	Name      string   `yaml:"name"`
	Type      string   `yaml:"type"`
	Proxies   []string `yaml:"proxies"`
	Hidden    bool     `yaml:"hidden"`
	URL       string   `yaml:"url"`
	Interval  int      `yaml:"interval"`
	Tolerance int      `yaml:"tolerance"`
	Timeout   int      `yaml:"timeout"`
	Failures  int      `yaml:"max-failed-times"`
	Lazy      *bool    `yaml:"lazy"`
	Status    string   `yaml:"expected-status"`
}

func build(t *testing.T, in Input) (IR, []byte, doc) {
	t.Helper()
	ir, problems := Build(in)
	if len(problems) != 0 {
		t.Fatalf("problems: %+v", problems)
	}
	out, err := Mihomo{}.Render(ir)
	if err != nil {
		t.Fatal(err)
	}
	var d doc
	if err := yaml.Unmarshal(out, &d); err != nil {
		t.Fatal(err)
	}
	return ir, out, d
}

func (d doc) group(t *testing.T, name string) group {
	t.Helper()
	for _, g := range d.Groups {
		if g.Name == name {
			return g
		}
	}
	t.Fatalf("no group %q", name)
	return group{}
}

func TestLineHealth(t *testing.T) {
	in := input(t)
	_, original, _ := build(t, in)
	for _, key := range []string{"lazy:", "max-failed-times:", "timeout:", "expected-status:"} {
		if strings.Contains(string(original), key) {
			t.Fatalf("legacy config gained %s", key)
		}
	}
	set := func(i int, jsonText string) {
		t.Helper()
		if err := json.Unmarshal([]byte(jsonText), &in.Lines[i]); err != nil {
			t.Fatal(err)
		}
	}
	const override = `{"health":{"url":"https://probe.example/204","interval":60,"tolerance":25,"timeout":4500,"maxFailedTimes":2,"lazy":false,"expectedStatus":"204"}}`
	set(0, override)
	ir, _, d := build(t, in)
	for _, name := range []string{"高质量", "高质量 · 机场 A", "高质量 · 机场 B"} {
		g := d.group(t, name)
		want := 25
		if name == "高质量" {
			want = 0
		}
		if g.URL != "https://probe.example/204" || g.Interval != 60 || g.Timeout != 4500 || g.Failures != 2 || g.Lazy == nil || *g.Lazy || g.Status != "204" || g.Tolerance != want {
			t.Errorf("wrong policy: %+v", g)
		}
	}
	if g := d.group(t, "大流量"); g.Interval != 300 || g.Lazy != nil || g.Tolerance != 50 {
		t.Errorf("leaked: %+v", g)
	}
	validate(t, ir)
	set(0, `{"health":null}`)
	_, restored, _ := build(t, in)
	if string(restored) != string(original) {
		t.Error("inherit did not restore original subscription")
	}
	set(1, override)
	_, _, d = build(t, in)
	if g := d.group(t, "大流量"); g.Interval != 60 || g.Tolerance != 25 || g.Lazy == nil || *g.Lazy {
		t.Errorf("auto: %+v", g)
	}
	in.Lines[1].Mode = model.ModeManual
	_, _, d = build(t, in)
	if g := d.group(t, "大流量"); g.URL != "" || g.Lazy != nil || g.Status != "" || g.Timeout != 0 {
		t.Errorf("manual: %+v", g)
	}
}

func validate(t *testing.T, ir IR) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	out, err := Mihomo{}.Render(ir.Without("GEOIP", "GEOSITE", "IP-ASN"))
	if err != nil {
		t.Fatal(err)
	}
	if err := core.Validate(context.Background(), exe, t.TempDir(), out); err != nil {
		t.Fatalf("mihomo rejects the output: %v\n%s", err, out)
	}
}

func TestMihomoOutput(t *testing.T) {
	ir, out, d := build(t, input(t))
	validate(t, ir)

	var top map[string]any
	if err := yaml.Unmarshal(out, &top); err != nil {
		t.Fatal(err)
	}
	if len(top) != 3 {
		t.Errorf("only proxies, proxy-groups and rules are allowed, got %d keys", len(top))
	}

	// A line switches between providers; the provider without nodes is left out.
	good := d.group(t, "高质量")
	if good.Type != "fallback" || !reflect.DeepEqual(good.Proxies, []string{"高质量 · 机场 A", "高质量 · 机场 B"}) || good.Hidden {
		t.Errorf("fallback line = %+v", good)
	}
	sub := d.group(t, "高质量 · 机场 A")
	if sub.Type != "url-test" || !sub.Hidden || !reflect.DeepEqual(sub.Proxies, []string{"A | HK 1", "A | US 1"}) {
		t.Errorf("sub group = %+v", sub)
	}
	if sub.URL != "http://t.example.com/204" || sub.Interval != 300 || sub.Tolerance != 50 {
		t.Errorf("test options = %+v", sub)
	}
	if g := d.group(t, "大流量"); g.Type != "url-test" || !reflect.DeepEqual(g.Proxies, []string{"B | JP 1"}) {
		t.Errorf("auto line = %+v", g)
	}

	for name, want := range map[string][2][]string{
		"🤖 AI":  {{"高质量"}, {"🤖 AI · 默认", "大流量", "DIRECT"}},
		"Video": {{"大流量"}, {"Video · 默认", "高质量", "DIRECT"}},
		"CN":    {{"DIRECT"}, {"CN · 默认", "高质量", "大流量", "DIRECT"}},
		"Ads":   {{"REJECT"}, {"Ads · 默认", "DIRECT"}},
	} {
		def, shown := d.group(t, name+" · 默认"), d.group(t, name)
		if def.Type != "select" || !def.Hidden || !reflect.DeepEqual(def.Proxies, want[0]) {
			t.Errorf("%s default = %+v", name, def)
		}
		if shown.Type != "select" || shown.Hidden || !reflect.DeepEqual(shown.Proxies, want[1]) {
			t.Errorf("%s = %+v", name, shown)
		}
	}
	for _, g := range d.Groups {
		if strings.HasPrefix(g.Name, "备用") || strings.HasPrefix(g.Name, "Unused") {
			t.Errorf("unused group in output: %s", g.Name)
		}
	}
	want := []string{
		"DOMAIN-SUFFIX,ai.example,🤖 AI", "IP-CIDR,192.0.2.0/24,🤖 AI,no-resolve",
		"DOMAIN-REGEX,^ad{1,2}\\.,Ads", "DOMAIN,v.example,Video", "GEOIP,CN,CN", "MATCH,Rest",
	}
	if !reflect.DeepEqual(d.Rules, want) {
		t.Errorf("rules = %q", d.Rules)
	}
}

func TestManualLine(t *testing.T) {
	in := input(t)
	in.DefaultLine = "spare"
	ir, _, d := build(t, in)
	validate(t, ir)
	if g := d.group(t, "备用"); g.Type != "select" || !reflect.DeepEqual(g.Proxies, []string{"A | HK 1", "A | US 1"}) {
		t.Errorf("manual line = %+v", g)
	}
	for _, p := range d.Proxies {
		if p["name"] == nil || p["server"] != "a.example.com" {
			t.Errorf("proxy = %v", p)
		}
	}
}

func TestGeoRulesAreOnlyRemovedFromTheCopy(t *testing.T) {
	ir, _, d := build(t, input(t))
	copied := ir.Without("GEOIP")
	if len(copied.Rules) != len(ir.Rules)-1 {
		t.Fatalf("copy has %d rules, original %d", len(copied.Rules), len(ir.Rules))
	}
	if !strings.Contains(strings.Join(d.Rules, "\n"), "GEOIP,CN,CN") {
		t.Fatal("the real output must keep GEOIP")
	}
}

func TestBuildProblems(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*Input)
		object string
	}{
		"line without nodes":      {func(in *Input) { in.Lines[0].Regions = []string{"KR"} }, "高质量"},
		"line with a bad pattern": {func(in *Input) { in.Lines[0].Include = "(" }, "高质量"},
		"same name":               {func(in *Input) { in.Lines[1].Name = "Video" }, "Video"},
		"reserved name":           {func(in *Input) { in.Lines[1].Name = "DIRECT" }, "DIRECT"},
		"reserved suffix":         {func(in *Input) { in.Lines[1].Name = "x · 默认" }, "x · 默认"},
		"comma in name":           {func(in *Input) { in.Lines[1].Name = "a,b" }, "a,b"},
		"empty name":              {func(in *Input) { in.Lines[1].Name = " " }, "未命名的线路"},
		"missing default":         {func(in *Input) { in.DefaultLine = "gone" }, "Video"},
	} {
		t.Run(name, func(t *testing.T) {
			in := input(t)
			tc.change(&in)
			_, problems := Build(in)
			for _, p := range problems {
				if p.Object == tc.object && p.Blocking && p.Message != "" {
					return
				}
			}
			t.Fatalf("problems = %+v", problems)
		})
	}
}

// A broken line that nothing uses must not stop publishing.
func TestUnusedLineMayBeEmpty(t *testing.T) {
	in := input(t)
	in.Lines[2].Sources = nil
	build(t, in)
}

func TestDialerProxyTargetsAreIncluded(t *testing.T) {
	parsed, _, err := core.ParseSubscription([]byte(`
proxies:
- {name: entry, type: ss, server: a.example.com, port: 1, cipher: aes-128-gcm, password: p}
- {name: HK exit, type: ss, server: b.example.com, port: 1, cipher: aes-128-gcm, password: p, dialer-proxy: entry}
`))
	if err != nil {
		t.Fatal(err)
	}
	in := input(t)
	in.Nodes["b"], _ = lines.Rename("B", parsed, nil)
	in.Lines[0].Sources = []string{"a"}
	in.Lines[1].Regions = []string{"HK"}
	ir, _, d := build(t, in)
	validate(t, ir)
	if g := d.group(t, "大流量"); !reflect.DeepEqual(g.Proxies, []string{"B | HK exit"}) {
		t.Fatalf("group = %+v", g)
	}
	var names []string
	for _, p := range d.Proxies {
		names = append(names, p["name"].(string))
	}
	if !strings.Contains(strings.Join(names, ","), "B | entry") {
		t.Fatalf("proxies = %v", names)
	}
}
