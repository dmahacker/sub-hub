package stats

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestLabels(t *testing.T) {
	var c Counter
	c.Push(snapshot(t, 0, 0, 0))
	i := c.Push(snapshot(t, 2, 1, 2, `{
		"id":"x", "start":"2026-12-27T18:01:00+08:00", "upload":1, "download":2,
		"metadata":{"sourceIP":"2001:0DB8:0::A","host":"EXample.ORG.","destinationIP":"192.0.2.1","processPath":"/private"},
		"rule":"DomainSuffix", "rulePayload":"EXAMPLE.org.", "chains":["A | 香港 01","高质量","视频 · 默认","视频"]
	}`))
	checkDelta(t, i, Bytes{1, 2})
	labels := i.Present[ConnectionKey{"x", sampleTime.Add(time.Second)}].Labels
	if labels.SourceIP != "2001:db8::a" || labels.Host != "example.org" || labels.Rule != "DOMAIN-SUFFIX" || labels.RulePayload != "example.org" ||
		labels.Outbound != OutboundUnknown || labels.Candidate != "A | 香港 01" || !slices.Equal(labels.Chain, []string{"A | 香港 01", "高质量", "视频 · 默认", "视频"}) {
		t.Fatal(labels)
	}
	for _, host := range []string{"", "127.0.0.1", "192.0.2.1.", "::1", "[::1]", "a:80", "https://a.org/private", "a.org?q", "a.org/path", "a..org", "a.org..", "-bad", "bad-", "_bad", "bad\n", strings.Repeat("x", 64), strings.Repeat("a.", 127) + "b"} {
		if got := hostname(host); got != "" {
			t.Errorf("unsafe host %q returned %q", host, got)
		}
	}
	if sourceIP("::ffff:192.0.2.2") != "192.0.2.2" || sourceIP("fe80::1%eth0") != "" || sourceIP("not-an-ip") != "" {
		t.Fatal("invalid IP normalization")
	}
}

func TestLabelsRules(t *testing.T) {
	for _, tc := range []struct{ rule, payload, wantRule, wantPayload string }{
		{"Domain", "A.EXAMPLE", "DOMAIN", "a.example"},
		{"DOMAIN-SUFFIX", "secret.example/path", "DOMAIN-SUFFIX", ""},
		{"IPCIDR", "2001:0DB8::1/64", "IP-CIDR", "2001:db8::/64"},
		{"IP-CIDR", "1.2.3.4", "IP-CIDR", ""},
		{"RuleSet", "视频_A-1", "RULE-SET", "视频_A-1"},
		{"RuleSet", "https://example.org?t=secret", "RULE-SET", ""},
		{"RuleSet", strings.Repeat("a", 300), "RULE-SET", ""},
		{"Match", "never", "MATCH", ""}, {"ProcessPath", "/private", "PROCESS-PATH", ""},
		{"DomainRegex", ".*secret", "DOMAIN-REGEX", ""}, {"bad/path", "payload", "", ""},
	} {
		rule, payload := ruleLabel(tc.rule, tc.payload)
		if rule != tc.wantRule || payload != tc.wantPayload {
			t.Errorf("%+v: got %q, %q", tc, rule, payload)
		}
	}
}

func TestLabelsChain(t *testing.T) {
	for _, tc := range []struct {
		chain     []string
		candidate string
		outbound  Outbound
	}{
		{[]string{"DIRECT", "视频"}, "", OutboundDirect},
		{[]string{"自建"}, "自建", OutboundUnknown},
		{[]string{"策略组", "DIRECT"}, "策略组", OutboundUnknown},
		{[]string{"REJECT"}, "", OutboundUnknown}, {[]string{"GLOBAL"}, "", OutboundUnknown},
		{nil, "", OutboundUnknown},
	} {
		l := chainLabels(tc.chain)
		if l.Candidate != tc.candidate || l.Outbound != tc.outbound || !slices.Equal(l.Chain, tc.chain) {
			t.Errorf("%+v: %+v", tc, l)
		}
	}
	for _, chain := range [][]string{{""}, {"node", "bad\nname"}, {"https://example.org?token=value"}, {"/path"}, {strings.Repeat("x", 300)}, slices.Repeat([]string{"node"}, 100)} {
		if l := chainLabels(chain); len(l.Chain) != 0 || l.Candidate != "" || l.Outbound != OutboundUnknown {
			t.Errorf("unsafe chain retained: %+v", l)
		}
	}
}

func TestLabelsDirectWithUnsafeChain(t *testing.T) {
	for _, chain := range [][]string{
		{"DIRECT", "视频/直播"},
		{"DIRECT", "bad\nname"},
		append([]string{"DIRECT"}, slices.Repeat([]string{"group"}, 32)...),
	} {
		if l := chainLabels(chain); l.Outbound != OutboundDirect || len(l.Chain) != 0 || l.Candidate != "" {
			t.Errorf("expected direct without unsafe chain: %+v", l)
		}
	}
}
