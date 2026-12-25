package rules

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"subhub/internal/model"
)

const upstream = "https://raw.githubusercontent.com/ACL4SSR/ACL4SSR/master/"

func acl4ssr(t *testing.T) Input {
	t.Helper()
	b, err := os.ReadFile("testdata/acl4ssr/ACL4SSR_Online_Full.ini")
	if err != nil {
		t.Fatal(err)
	}
	ini, err := ParseINI(b)
	if err != nil {
		t.Fatal(err)
	}
	in := Input{Base: ini, Files: map[string]List{}, DefaultLine: "main",
		Lines: []model.Line{{ID: "main", Name: "主力"}}}
	for _, u := range ini.URLs() {
		f, err := os.ReadFile(filepath.Join("testdata/acl4ssr", strings.TrimPrefix(u, upstream)))
		if err != nil {
			t.Fatal(err)
		}
		in.Files[u] = ParseList(f)
	}
	return in
}

// small is a compact base: LAN, Ads, AI, LAN again, final.
func small(layers ...Layer) Input {
	ini, err := ParseINI([]byte(`
[custom]
;ruleset=Ads,https://x.example.com/off.list
ruleset=Direct,https://x.example.com/a.list
ruleset=Ads,https://x.example.com/ads.list
ruleset=AI,https://x.example.com/ai.list
ruleset=Direct,https://x.example.com/a.list
ruleset=Direct,[]GEOIP,CN
ruleset=Rest,[]FINAL
custom_proxy_group=Auto` + "`url-test`.*`http://t.example.com`300" + `
custom_proxy_group=Proxy` + "`select`[]Auto`[]DIRECT" + `
custom_proxy_group=AI` + "`select`[]Proxy`[]DIRECT" + `
custom_proxy_group=Direct` + "`select`[]DIRECT`[]Proxy" + `
custom_proxy_group=Ads` + "`select`[]REJECT`[]DIRECT" + `
custom_proxy_group=Rest` + "`select`[]Proxy" + `
`))
	if err != nil {
		panic(err)
	}
	return Input{
		Base: ini, Layers: layers, DefaultLine: "l1",
		Lines: []model.Line{{ID: "l1", Name: "主力"}, {ID: "l2", Name: "大流量"}},
		Files: map[string]List{
			"https://x.example.com/a.list":   ParseList([]byte("DOMAIN-SUFFIX,cn.example\nDOMAIN,dup.example")),
			"https://x.example.com/ads.list": ParseList([]byte("DOMAIN-KEYWORD,adserver")),
			"https://x.example.com/ai.list":  ParseList([]byte("DOMAIN-SUFFIX,ai.example\nDOMAIN-SUFFIX,dup.example")),
		},
	}
}

const (
	a1  = "https://x.example.com/a.list#1"
	a2  = "https://x.example.com/a.list#2"
	ads = "https://x.example.com/ads.list#1"
	ai  = "https://x.example.com/ai.list#1"
	geo = "inline:GEOIP,CN#1"
)

func order(r Resolved) string {
	alias := map[string]string{a1: "a1", a2: "a2", ads: "ads", ai: "ai", geo: "geo"}
	var out []string
	for _, s := range r.Sections {
		if a, ok := alias[s.ID]; ok {
			out = append(out, a)
		} else {
			out = append(out, s.ID)
		}
	}
	return strings.Join(out, " ")
}

func category(t *testing.T, r Resolved, name string) Category {
	t.Helper()
	for _, c := range r.Categories {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("no category %q", name)
	return Category{}
}

func to(kind string, line ...string) *model.Target {
	return &model.Target{Kind: kind, Line: strings.Join(line, "")}
}

func layer(id string, o model.Overlay) Layer { return Layer{ID: id, Name: id, Overlay: o} }

func TestBaseImport(t *testing.T) {
	r := Resolve(acl4ssr(t))
	if len(r.Problems) != 0 {
		t.Fatalf("problems: %+v", r.Problems)
	}
	if len(r.Sections) != 32 { // 31 lists and GEOIP; FINAL is separate
		t.Fatalf("sections = %d", len(r.Sections))
	}
	if r.Sections[0].ID != upstream+"Clash/LocalAreaNetwork.list#1" || r.Sections[31].ID != geo {
		t.Fatalf("order: first %s last %s", r.Sections[0].ID, r.Sections[31].ID)
	}
	if r.Final != "🐟 漏网之鱼" {
		t.Fatalf("final = %q", r.Final)
	}
	if r.Skipped["URL-REGEX"] != 9 {
		t.Fatalf("skipped = %v", r.Skipped)
	}
	for name, want := range map[string]string{
		"📺 哔哩哔哩": "direct", // via 全球直连
		"🛑 广告拦截": "reject",
		"💬 Ai平台": "default",
		"📺 巴哈姆特": "default",
		"🐟 漏网之鱼": "default",
	} {
		if got := category(t, r, name).Target.Kind; got != want {
			t.Errorf("%s = %s, want %s", name, got, want)
		}
	}
}

func TestParseINIRequiresAFinalRule(t *testing.T) {
	for _, s := range []string{"", "<html></html>", "ruleset=A,https://x.example.com/a.list"} {
		if _, err := ParseINI([]byte(s)); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
}

func TestParseINISurvivesGroupCycle(t *testing.T) {
	ini, err := ParseINI([]byte("ruleset=A,[]FINAL\ncustom_proxy_group=A`select`[]B\ncustom_proxy_group=B`select`[]A\n"))
	if err != nil || ini.Defaults["A"].Kind != "default" {
		t.Fatalf("%+v %v", ini, err)
	}
}

func TestParseList(t *testing.T) {
	l := ParseList([]byte("\ufeff# comment\r\n" +
		"DOMAIN,a.example\r\n" +
		"DOMAIN-SUFFIX,b.example # note\n" +
		"IP-CIDR,10.0.0.0/8,no-resolve\n" +
		"IP-CIDR6,fe80::/10\n" +
		"DOMAIN-REGEX,^a{1,3}\\.example$\n" +
		"DST-PORT,8000-9000\n" +
		"IP-CIDR,not-an-ip\n" +
		"DOMAIN-REGEX,(\n" +
		"DST-PORT,99999\n" +
		"URL-REGEX,^http\n" +
		"FINAL\n" +
		"garbage\n"))
	want := []Rule{
		{Type: "DOMAIN", Value: "a.example"},
		{Type: "DOMAIN-SUFFIX", Value: "b.example"},
		{Type: "IP-CIDR", Value: "10.0.0.0/8", NoResolve: true},
		{Type: "IP-CIDR6", Value: "fe80::/10"},
		{Type: "DOMAIN-REGEX", Value: `^a{1,3}\.example$`},
		{Type: "DST-PORT", Value: "8000-9000"},
	}
	if !reflect.DeepEqual(l.Rules, want) {
		t.Errorf("rules = %+v", l.Rules)
	}
	total := 0
	for _, n := range l.Skipped {
		total += n
	}
	if total != 6 || l.Skipped["URL-REGEX"] != 1 {
		t.Errorf("skipped = %v", l.Skipped)
	}
}

func TestCategoryOps(t *testing.T) {
	r := Resolve(small(
		layer("mine", model.Overlay{Categories: []model.CategoryOp{
			{Op: "set", Name: "AI", Target: to("line", "l2")},
			{Op: "set", Name: "Rest", Target: to("direct")},
			{Op: "disable", Name: "Ads"},
			{Op: "add", Name: "Crypto", Target: to("line", "l1")},
		}, Sections: []model.SectionOp{{Op: "add", ID: "own:1", Category: "Crypto", Rules: []string{"DOMAIN-SUFFIX,coin.example"}, Before: a1}}}),
		layer("top", model.Overlay{Categories: []model.CategoryOp{{Op: "set", Name: "AI", Target: to("reject")}}}),
	))
	if len(r.Problems) != 0 {
		t.Fatalf("problems: %+v", r.Problems)
	}
	if got := order(r); got != "own:1 a1 ai a2 geo" {
		t.Errorf("order = %s", got)
	}
	if c := category(t, r, "AI"); c.Target.Kind != "reject" || c.TargetFrom != "top" {
		t.Errorf("the upper layer must win: %+v", c)
	}
	if c := category(t, r, "Rest"); c.Target.Kind != "direct" || c.TargetFrom != "mine" {
		t.Errorf("final category can be redirected: %+v", c)
	}
	if c := category(t, r, "Crypto"); c.Origin != "mine" || c.Target.Line != "l1" {
		t.Errorf("Crypto = %+v", c)
	}
	for _, c := range r.Categories {
		if c.Name == "Ads" {
			t.Error("disabled category still listed")
		}
	}
}

// Choosing the line a category already uses is no change.
func TestCategoryChangedBy(t *testing.T) {
	set := func(name string, target *model.Target) model.Overlay {
		return model.Overlay{Categories: []model.CategoryOp{{Op: "set", Name: name, Target: target}}}
	}
	for name, tc := range map[string]struct {
		layers []Layer
		want   []string
	}{
		"same as the default line": {[]Layer{layer("a", set("AI", to("line", "l1")))}, nil},
		"another line":             {[]Layer{layer("a", set("AI", to("line", "l2")))}, []string{"a"}},
		"repeated above":           {[]Layer{layer("a", set("AI", to("line", "l2"))), layer("b", set("AI", to("line", "l2")))}, []string{"a"}},
		"changed back above":       {[]Layer{layer("a", set("AI", to("line", "l2"))), layer("b", set("AI", to("line", "l1")))}, []string{"a", "b"}},
	} {
		r := Resolve(small(tc.layers...))
		if c := category(t, r, "AI"); !reflect.DeepEqual(c.ChangedBy, tc.want) || c.TargetFrom != tc.layers[len(tc.layers)-1].ID {
			t.Errorf("%s: %+v", name, c)
		}
	}
	if c := category(t, Resolve(small(layer("a", set("Direct", to("direct"))))), "Direct"); c.ChangedBy != nil {
		t.Errorf("Direct = %+v", c)
	}
}

func TestSectionOps(t *testing.T) {
	for _, tc := range []struct {
		name string
		op   model.SectionOp
		want string
	}{
		{"move before", model.SectionOp{Op: "move", ID: ai, Before: ads}, "a1 ai ads a2 geo"},
		{"move after", model.SectionOp{Op: "move", ID: a1, After: a2}, "ads ai a2 a1 geo"},
		{"disable one of two", model.SectionOp{Op: "disable", ID: a1}, "ads ai a2 geo"},
		{"add without reference", model.SectionOp{Op: "add", ID: "own:1", Category: "AI", Rules: []string{"DOMAIN,z.example"}}, "a1 ads ai a2 geo own:1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := Resolve(small(layer("m", model.Overlay{Sections: []model.SectionOp{tc.op}})))
			if got := order(r); got != tc.want || len(r.Problems) != 0 {
				t.Fatalf("order = %q, want %q; problems %+v", got, tc.want, r.Problems)
			}
		})
	}
}

func TestRuleOps(t *testing.T) {
	r := Resolve(small(layer("m", model.Overlay{Rules: []model.RuleOp{
		{Op: "add", Section: ai, Position: "start", Rule: "DOMAIN,first.example"},
		{Op: "add", Section: ai, Rule: "IP-CIDR,192.0.2.0/24,no-resolve"},
		{Op: "remove", Section: ai, Rule: "DOMAIN-SUFFIX,dup.example"},
	}})))
	if len(r.Problems) != 0 {
		t.Fatalf("problems: %+v", r.Problems)
	}
	want := []Rule{
		{Type: "DOMAIN", Value: "first.example", Origin: "m"},
		{Type: "DOMAIN-SUFFIX", Value: "ai.example"},
		{Type: "IP-CIDR", Value: "192.0.2.0/24", NoResolve: true, Origin: "m"},
	}
	for _, s := range r.Sections {
		if s.ID == ai {
			if !reflect.DeepEqual(s.Rules, want) || !reflect.DeepEqual(s.ChangedBy, []string{"m"}) {
				t.Fatalf("section = %+v", s)
			}
		}
	}
}

func TestResolveDoesNotModifyItsInput(t *testing.T) {
	in := small(layer("m", model.Overlay{Rules: []model.RuleOp{
		{Op: "remove", Section: a1, Rule: "DOMAIN-SUFFIX,cn.example"},
		{Op: "add", Section: a1, Position: "start", Rule: "DOMAIN,new.example"},
	}}))
	r := Resolve(in)
	if got := in.Files["https://x.example.com/a.list"].Rules[0].Value; got != "cn.example" {
		t.Fatalf("cached list was modified: %s", got)
	}
	for _, s := range r.Sections {
		if s.ID == a2 && len(s.Rules) != 2 {
			t.Fatal("the second section sharing the file was modified")
		}
	}
}

// Changes whose object is gone are reported but never block publishing.
func TestStaleChangesAreReported(t *testing.T) {
	for name, tc := range map[string]struct {
		o    model.Overlay
		want string
	}{
		"set missing category":     {model.Overlay{Categories: []model.CategoryOp{{Op: "set", Name: "Gone", Target: to("direct")}}}, "a1 ads ai a2 geo"},
		"disable missing category": {model.Overlay{Categories: []model.CategoryOp{{Op: "disable", Name: "Gone"}}}, "a1 ads ai a2 geo"},
		"disable missing section":  {model.Overlay{Sections: []model.SectionOp{{Op: "disable", ID: "gone"}}}, "a1 ads ai a2 geo"},
		"move, reference lost":     {model.Overlay{Sections: []model.SectionOp{{Op: "move", ID: ai, Before: "gone"}}}, "a1 ads ai a2 geo"},
		"add, reference lost":      {model.Overlay{Sections: []model.SectionOp{{Op: "add", ID: "own:1", Category: "AI", Rules: []string{"DOMAIN,z.example"}, Before: "gone"}}}, "a1 ads ai a2 geo own:1"},
		"add, category lost":       {model.Overlay{Sections: []model.SectionOp{{Op: "add", ID: "own:1", Category: "Gone", Rules: []string{"DOMAIN,z.example"}}}}, "a1 ads ai a2 geo"},
		"rule, section lost":       {model.Overlay{Rules: []model.RuleOp{{Op: "add", Section: "gone", Rule: "DOMAIN,z.example"}}}, "a1 ads ai a2 geo"},
		"rule already removed":     {model.Overlay{Rules: []model.RuleOp{{Op: "remove", Section: ai, Rule: "DOMAIN,gone.example"}}}, "a1 ads ai a2 geo"},
		"invalid rule":             {model.Overlay{Rules: []model.RuleOp{{Op: "add", Section: ai, Rule: "URL-REGEX,x"}}}, "a1 ads ai a2 geo"},
		"disable final category":   {model.Overlay{Categories: []model.CategoryOp{{Op: "disable", Name: "Rest"}}}, "a1 ads ai a2 geo"},
	} {
		t.Run(name, func(t *testing.T) {
			r := Resolve(small(layer("m", tc.o)))
			if got := order(r); got != tc.want {
				t.Errorf("order = %q, want %q", got, tc.want)
			}
			if len(r.Problems) != 1 || r.Problems[0].Blocking || r.Problems[0].Layer != "m" || r.Problems[0].Message == "" {
				t.Errorf("problems = %+v", r.Problems)
			}
			if r.Final != "Rest" || category(t, r, "Rest").Name == "" {
				t.Error("final rule lost")
			}
		})
	}
}

func TestMissingLineBlocks(t *testing.T) {
	bad := model.Overlay{Categories: []model.CategoryOp{{Op: "set", Name: "AI", Target: to("line", "nope")}}}
	r := Resolve(small(layer("m", bad)))
	if len(r.Problems) != 1 || !r.Problems[0].Blocking || r.Problems[0].Object != "AI" || r.Problems[0].Layer != "m" {
		t.Fatalf("problems = %+v", r.Problems)
	}
	// An upper layer that fixes the target also clears the problem.
	r = Resolve(small(layer("m", bad), layer("n", model.Overlay{Categories: []model.CategoryOp{{Op: "set", Name: "AI", Target: to("direct")}}})))
	if len(r.Problems) != 0 {
		t.Fatalf("problems = %+v", r.Problems)
	}
	in := small()
	in.DefaultLine = ""
	if r = Resolve(in); len(r.Problems) == 0 || !r.Problems[0].Blocking {
		t.Fatal("a missing default line must block")
	}
}

func TestMissingRuleFileBlocks(t *testing.T) {
	r := Resolve(small(layer("m", model.Overlay{Sections: []model.SectionOp{{Op: "add", ID: "own:1", Category: "AI", URL: "https://x.example.com/later.list"}}})))
	if len(r.Problems) != 1 || !r.Problems[0].Blocking {
		t.Fatalf("problems = %+v", r.Problems)
	}
}

func TestOverlayDocumentsUseLineNames(t *testing.T) {
	doc := []byte(`
version: 1
categories:
  - {op: set, name: AI, target: "line:大流量"}
sections:
  - {op: move, id: "` + ai + `", before: "` + a1 + `"}
rules:
  - {op: add, section: "` + ai + `", rule: "DOMAIN,x.example"}
`)
	o, err := ParseOverlay(doc)
	if err != nil {
		t.Fatal(err)
	}
	r := Resolve(small(Layer{ID: "f", Name: "f", Overlay: o, LineNames: true}))
	if len(r.Problems) != 0 || category(t, r, "AI").Target.Line != "l2" {
		t.Fatalf("%+v %+v", r.Problems, category(t, r, "AI"))
	}
	if got := order(r); got != "ai a1 ads a2 geo" {
		t.Fatalf("order = %s", got)
	}

	// Exporting a page layer turns IDs into names and survives a round trip.
	page := model.Overlay{Categories: []model.CategoryOp{{Op: "set", Name: "AI", Target: to("line", "l2")}}, Sections: o.Sections, Rules: o.Rules}
	out, err := FormatOverlay(page, small().Lines)
	if err != nil {
		t.Fatal(err)
	}
	back, err := ParseOverlay(out)
	if err != nil || !reflect.DeepEqual(back, o) {
		t.Fatalf("round trip: %v\n%s", err, out)
	}
	if page.Categories[0].Target.Line != "l2" {
		t.Fatal("export modified the layer")
	}
}

func TestParseOverlayRejectsMistakes(t *testing.T) {
	for name, doc := range map[string]string{
		"empty":          "",
		"html":           "<html></html>",
		"unknown field":  "version: 1\ncategories: [{op: set, nmae: AI, target: direct}]",
		"unknown op":     "version: 1\ncategories: [{op: replace, name: AI, target: direct}]",
		"bad target":     "version: 1\ncategories: [{op: set, name: AI, target: proxy}]",
		"set w/o target": "version: 1\ncategories: [{op: set, name: AI}]",
		"move w/o ref":   "version: 1\nsections: [{op: move, id: x}]",
		"wrong version":  "version: 2",
	} {
		if _, err := ParseOverlay([]byte(doc)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestNewBaseCategoriesAreFlagged(t *testing.T) {
	in := small()
	in.Known = []string{"Direct", "Ads", "Rest"}
	r := Resolve(in)
	if !category(t, r, "AI").IsNew || category(t, r, "Ads").IsNew {
		t.Fatalf("%+v", r.Categories)
	}
}

func TestMatch(t *testing.T) {
	base := acl4ssr(t)
	if m := Match(Resolve(base), "copilot.microsoft.com"); m.Category != "Ⓜ️ 微软Bing" {
		t.Errorf("upstream copilot → %+v", m)
	}
	moved := base
	moved.Layers = []Layer{layer("fix", model.Overlay{Sections: []model.SectionOp{
		{Op: "move", ID: upstream + "Clash/Ruleset/AI.list#1", Before: upstream + "Clash/Bing.list#1"},
		{Op: "move", ID: upstream + "Clash/Ruleset/OpenAi.list#1", Before: upstream + "Clash/Bing.list#1"},
	}})}
	if m := Match(Resolve(moved), "Copilot.Microsoft.com."); m.Category != "💬 Ai平台" {
		t.Errorf("fixed copilot → %+v", m)
	}

	r := Resolve(small())
	for host, want := range map[string]string{
		"ai.example":            "AI",
		"ai.example:8443":       "AI",
		"api.ai.example":        "AI",
		"notai.example":         "Rest",
		"www.adserver1.example": "Ads",
		"dup.example":           "Direct",
		"x.dup.example":         "AI",
	} {
		if m := Match(r, host); m.Category != want {
			t.Errorf("%s → %s, want %s", host, m.Category, want)
		}
	}
	if m := Match(r, "ai.example"); m.IPRule != "" || m.Rule != "DOMAIN-SUFFIX,ai.example" || m.Section != ai {
		t.Errorf("match = %+v", m)
	}
	// Nothing matches by name, but GEOIP comes first and needs an address.
	if m := Match(r, "unknown.example"); m.Category != "Rest" || m.IPRule != "GEOIP,CN" || m.IPCategory != "Direct" {
		t.Errorf("match = %+v", m)
	}
}

func TestMatchAddress(t *testing.T) {
	r := Resolve(small(layer("m", model.Overlay{Rules: []model.RuleOp{{Op: "add", Section: ai, Rule: "IP-CIDR,192.0.2.0/24,no-resolve"}}})))
	if m := Match(r, "192.0.2.7"); m.Category != "AI" || m.Layer != "m" {
		t.Errorf("match = %+v", m)
	}
	// no-resolve rules never apply to a bare domain name
	if m := Match(r, "unknown.example"); m.IPRule != "GEOIP,CN" {
		t.Errorf("match = %+v", m)
	}
}

// The page shows this document for editing, so each small change takes one line.
func TestFormatOverlayIsCompact(t *testing.T) {
	o := model.Overlay{
		Categories: []model.CategoryOp{{Op: "add", Name: "💰 Crypto", Target: to("line", "l1")}},
		Sections:   []model.SectionOp{{Op: "add", ID: "x", Category: "💰 Crypto", Rules: []string{"DOMAIN,a.example", "DOMAIN,b.example"}}, {Op: "disable", ID: "https://x.example/a.list#1"}},
		Rules:      []model.RuleOp{{Op: "add", Section: "x", Position: "end", Rule: "DOMAIN-REGEX,^a{1,2}: [b]$"}},
	}
	out, err := FormatOverlay(o, []model.Line{{ID: "l1", Name: "高质量"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"\n  - {op: add, name: \"💰 Crypto\", target:", "\n  - {op: disable, id:", "\n  - {op: add, section: x, position: end, rule:", "\n      - DOMAIN,b.example\n"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	back, err := ParseOverlay(out)
	if err != nil {
		t.Fatal(err)
	}
	o.Categories[0].Target.Line = "高质量"
	if !reflect.DeepEqual(back, o) {
		t.Fatalf("got %+v\nwant %+v", back, o)
	}
}
