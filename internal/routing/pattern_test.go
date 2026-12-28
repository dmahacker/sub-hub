package routing

import (
	"strings"
	"testing"

	mihomo "github.com/metacubex/mihomo/config"
	"github.com/metacubex/mihomo/constant"

	"subhub/internal/render"
	"subhub/internal/rules"
)

const (
	playDomain = "xn--ngstr-lra8j.com"
	playRegex  = `r+[0-9]+(---|\.)sn-2x3[a-z0-9-]*`
)

var patternCases = []struct {
	change       Change
	hits, misses []string
}{
	{Change{Domain: playDomain, Match: "regex", Pattern: playRegex},
		[]string{"rr7---sn-2x3a." + playDomain, "rr2.sn-2x3." + playDomain, "RR9---SN-2X3AB-4.XN--NGSTR-LRA8J.COM"},
		[]string{playDomain, "rr7---sn-oji." + playDomain, "rr7---sn-2x3." + playDomain + ".evil.test", "rr7---sn-2x3.xn--ngstr-lra8jxcom", "a.rr2.sn-2x3." + playDomain}},
	{Change{Domain: "Example.ORG", Match: "suffix"},
		[]string{"EXAMPLE.ORG", "a.b.example.org"},
		[]string{"notexample.org", "example.org.evil.test"}},
	{Change{Domain: "example.org", Match: "keyword", Pattern: "exam"},
		[]string{"my-exam2.example.org", "a.EXAM.b.example.org"},
		[]string{"example.org", "a.example.org", "ex.am.example.org", "exam.example.org.evil.test"}},
	{Change{Domain: "example.org", Match: "regex", Pattern: `(cdn|cache)\.r[0-9]+`},
		[]string{"cdn.r1.example.org", "cache.r23.example.org"},
		[]string{"cdnxr1.example.org", "cache.rr1.example.org"}},
}

func TestPatternBoundaries(t *testing.T) {
	for _, tc := range patternCases {
		p, err := ParsePattern(tc.change)
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range tc.hits {
			if !p.Matches(h) {
				t.Errorf("%s missed %q", p.Rule(), h)
			}
		}
		for _, h := range tc.misses {
			if p.Matches(h) {
				t.Errorf("%s matched %q", p.Rule(), h)
			}
		}
	}
}

func TestPatternGrammar(t *testing.T) {
	for _, domain := range []string{"", "com", "CO.UK", "github.io", "127.0.0.1", "::1", "*.org", "a..org", "K.org", "-x.org", "a.org.", strings.Repeat("a", 64) + ".org"} {
		if _, err := ParsePattern(Change{Domain: domain, Match: "suffix"}); err == nil {
			t.Errorf("accepted parent %q", domain)
		}
	}
	for kind, inputs := range map[string][]string{
		"": {"", "a"}, "exact": {""}, "suffix": {"x"}, "other": {"x"},
		"keyword": {"", "a.b", "A", "é", "a,", "b\n", "a*", strings.Repeat("a", 129)},
		"regex": {
			"", "a?b*", "a|b", "(a|)", "(a|a)", "(a|aa)", "((a|b)|c)", "(a|b)+", "(a+|b)", "(a+)+", "(a.|b)",
			"a**", "a*?b", "a+a+", "a*b?a+", "[a-z]+[d-f]*", "[a-c]+(b|d)", `a\.*`,
			"[a-z0-z]", "[z-a]", "[a-aa]", "[a-a]", "[a-zb]", "[a.]", "[^a]", "[]", "[a--]", "[-a]",
			"^a$", `a\1`, "(?=a)", "a.b", "a{2}", "a,", "A", "é", "a\x00", "a\r\n",
			strings.Repeat("a", 129), strings.Repeat("a+b", 9), strings.Repeat("(a|b)", 9),
		},
	} {
		for _, input := range inputs {
			if _, err := ParsePattern(Change{Domain: "example.org", Match: kind, Pattern: input}); err == nil {
				t.Errorf("accepted %s %q", kind, input)
			}
		}
	}
	for _, input := range []string{`x[ab]?[0-9]+\.(cdn|cache)`, `a*b+a*`, `[a-f0-9-]+`, strings.Repeat("a", 128), strings.Repeat("a+b", 8)} {
		if _, err := ParsePattern(Change{Domain: "example.org", Match: "regex", Pattern: input}); err != nil {
			t.Errorf("rejected %q: %v", input, err)
		}
	}
	// The wrapper and escaped label boundary add nine bytes to this input.
	limit := Change{Domain: strings.Repeat("a", 60) + "." + strings.Repeat("b", 58), Match: "regex", Pattern: strings.Repeat("x", 128)}
	if p, err := ParsePattern(limit); err != nil || len(p.Rule().Value) != 256 {
		t.Fatalf("payload boundary: %s, %v", p.Rule(), err)
	}
	limit.Domain += "b"
	if _, err := ParsePattern(limit); err == nil {
		t.Error("accepted oversized rendered expression")
	}
}

func TestPatternRoundTrip(t *testing.T) {
	for _, tc := range patternCases {
		p, err := ParsePattern(tc.change)
		if err != nil {
			t.Fatal(err)
		}
		r := p.Rule()
		if tc.change.Match == "suffix" {
			if r.String() != "DOMAIN-SUFFIX,example.org" {
				t.Fatal(r)
			}
		} else if r.Type != "DOMAIN-REGEX" || !strings.HasPrefix(r.Value, "^") || !strings.HasSuffix(r.Value, "$") || strings.Contains(r.Value, ",") {
			t.Fatal(r)
		}
		stored, err := rules.ParseRule(r.String())
		if err != nil || stored != r {
			t.Fatalf("stored %v: %v", stored, err)
		}
		recovered, err := patternFromRule(stored)
		if err != nil || recovered.Rule() != r || recovered.Domain != strings.ToLower(tc.change.Domain) || recovered.Match != tc.change.Match || recovered.Pattern != tc.change.Pattern {
			t.Fatalf("recovered %+v: %v", recovered, err)
		}
		text, err := (render.Mihomo{}).Render(render.IR{Rules: []render.Rule{{Rule: r, Group: "DIRECT"}}, Final: "REJECT"})
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := mihomo.Parse(text)
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range append(tc.hits, tc.misses...) {
			got, _ := cfg.Rules[0].Match(&constant.Metadata{Host: h}, constant.RuleMatchHelper{})
			if got != p.Matches(h) || got != recovered.Matches(h) {
				t.Errorf("Mihomo %s for %s: %t", r, h, got)
			}
		}
	}
	for _, r := range []rules.Rule{
		{Type: "DOMAIN", Value: "example.org"}, {Type: "DOMAIN-KEYWORD", Value: "a"},
		{Type: "DOMAIN-SUFFIX", Value: "co.uk"}, {Type: "DOMAIN-SUFFIX", Value: "EXAMPLE.ORG"},
		{Type: "DOMAIN-SUFFIX", Value: "example.org", NoResolve: true},
		{Type: "DOMAIN-REGEX", Value: `^a\.example\.org$`}, {Type: "DOMAIN-REGEX", Value: `^(?:.*)\.example\.org$`},
		{Type: "DOMAIN-REGEX", Value: `^(?:a)\.example.org$`}, {Type: "DOMAIN-REGEX", Value: `^(?:a)\.example\.org$|evil`},
	} {
		if _, err := patternFromRule(r); err == nil {
			t.Errorf("recovered uncontrolled rule %s", r)
		}
	}
}

func TestPatternFieldsNeverFallBackToExact(t *testing.T) {
	if got := encoded(t, Change{Action: "remove", Domain: host, Match: "keyword", Pattern: "a"}); got != `{"action":"remove","domain":"download.example.org","match":"keyword","pattern":"a"}` {
		t.Fatal(got)
	}
	if got := encoded(t, set(host)); got != `{"action":"set","domain":"download.example.org","line":"bulk"}` {
		t.Fatal(got)
	}
	// Even with a valid anchor, removing a dynamic exception cannot delete an exact one.
	resolve := base(inline("anchor", "Sites", "DOMAIN-SUFFIX,example.org"))
	cfg, _ := preview(t, dynamicConfig(), resolve, set(host))
	deny(t, cfg, resolve, Change{Action: "remove", Domain: host, Match: "keyword", Pattern: "a"})
	cfg = manual()
	cfg.Devices[0].Format = "mihomo"
	for _, c := range []Change{
		{Action: "set", Domain: host, Line: "bulk", Match: "suffix", Pattern: "a"},
		{Action: "set", Domain: host, Line: "bulk", Match: "suffix", Before: "anchor"},
		{Action: "remove", Domain: host, Line: "bulk", Match: "suffix"},
		{Action: "set", Domain: host, Line: "bulk", Pattern: "a"},
		{Action: "manual_add", Domain: "extra.test", Layer: ref("layer", "mine"), Section: ref("section", "own:one"), Match: "suffix"},
	} {
		deny(t, cfg, resolve, c)
	}
}
