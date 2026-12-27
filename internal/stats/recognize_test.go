package stats

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"subhub/internal/identity"
)

func runtimeFixture(id string) (ProxyView, RuleView, identity.Output) {
	out := identity.Output{
		ID: id, LatestID: id, DeviceName: "router", GeneratedAt: sampleTime.Add(-time.Hour),
		Nodes: map[string]identity.Node{
			"shared": {Type: "vmess", Source: id, SourceName: "provider-" + id, Name: "node-" + id},
			"own":    {Type: "shadowsocks", Own: true, Name: "own", SourceName: "not-provider"},
		},
		Groups: map[string]identity.Group{
			"视频":      {Role: identity.RoleCategory, Type: "Selector", Members: []string{"视频 · 默认", "manual", "DIRECT"}},
			"视频 · 默认": {Role: identity.RoleDefault, Type: "Selector", Members: []string{"line"}, Hidden: true},
			"line":    {Role: identity.RoleLine, Type: "Fallback", Members: []string{"fast", "own"}},
			"fast":    {Role: identity.RoleFallback, Type: "URLTest", Members: []string{"shared"}, Hidden: true},
			"manual":  {Role: identity.RoleLine, Type: "Selector", Members: []string{"own", "shared"}},
		},
		Rules: []identity.Rule{{Type: "DomainSuffix", Payload: "example.org", Proxy: "视频"}, {Type: "Match", Proxy: "DIRECT"}},
	}
	p := ProxyView{Proxies: map[string]ProxyInfo{"shared": {Type: "Vmess"}, "own": {Type: "Shadowsocks"}}}
	if id != "" {
		p.Proxies[identity.MarkerPrefix+id] = ProxyInfo{Type: "Selector", Hidden: true, All: []string{"DIRECT"}}
	}
	for name, g := range out.Groups {
		p.Proxies[name] = ProxyInfo{Type: g.Type, Hidden: g.Hidden, All: append([]string{}, g.Members...)}
	}
	r := RuleView{Rules: []RuntimeRule{{Type: "DomainSuffix", Payload: "example.org", Proxy: "视频"}, {Type: "Match", Proxy: "DIRECT"}}}
	return p, r, out
}

func lookupFixture(out identity.Output) Lookup {
	return func(id string) (identity.Output, error) {
		if id != out.ID {
			return identity.Output{}, errors.New("not found")
		}
		return out, nil
	}
}

func TestRecognize(t *testing.T) {
	const marker = identity.MarkerPrefix + "A"
	for _, tc := range []string{"absent", "double", "unknown", "expired", "visible", "wrong-member", "missing-rules", "missing-proxies"} {
		t.Run(tc, func(t *testing.T) {
			p, r, out := runtimeFixture("A")
			lookup := lookupFixture(out)
			switch tc {
			case "absent":
				delete(p.Proxies, marker)
			case "double":
				p.Proxies[identity.MarkerPrefix+"B"] = p.Proxies[marker]
			case "unknown":
				p.Proxies[identity.MarkerPrefix+"B"] = p.Proxies[marker]
				delete(p.Proxies, marker)
			case "expired":
				lookup = func(string) (identity.Output, error) { return out, errors.New("expired") }
			case "visible":
				p.Proxies[marker] = ProxyInfo{Type: "Selector", All: []string{"DIRECT"}}
			case "wrong-member":
				p.Proxies[marker].All[0] = "own"
			case "missing-rules":
				r = RuleView{}
			case "missing-proxies":
				p = ProxyView{}
			}
			if got := Recognize(p, r, lookup).Identity; got.State != "unknown" || got.Config != "" || got.Device != "" {
				t.Fatal(got)
			}
		})
	}
	for _, tc := range []string{"order", "disabled", "payload", "proxy", "member", "type", "hidden", "missing-group", "missing-node"} {
		t.Run(tc, func(t *testing.T) {
			p, r, out := runtimeFixture("A")
			switch tc {
			case "order":
				r.Rules[0], r.Rules[1] = r.Rules[1], r.Rules[0]
			case "disabled":
				r.Rules[0].Extra.Disabled = true
			case "payload":
				r.Rules[0].Payload = "other.org"
			case "proxy":
				r.Rules[0].Proxy = "DIRECT"
			case "member":
				p.Proxies["manual"].All[0] = "shared"
			case "type":
				p.Proxies["fast"] = ProxyInfo{Type: "LoadBalance", Hidden: true, All: []string{"shared"}}
			case "hidden":
				p.Proxies["fast"] = ProxyInfo{Type: "URLTest", All: []string{"shared"}}
			case "missing-group":
				delete(p.Proxies, "fast")
			case "missing-node":
				delete(p.Proxies, "shared")
			}
			if got := Recognize(p, r, lookupFixture(out)).Identity; got.State != "modified" || got.Config != "A" {
				t.Fatal(got)
			}
		})
	}
	p, r, out := runtimeFixture("A")
	if err := json.Unmarshal([]byte(`{"proxies":{"manual":{"type":"select","all":["own","shared"],"now":"shared","history":[1]},"fast":{"type":"url-test","all":["shared"],"hidden":true}}}`), &p); err != nil {
		t.Fatal(err)
	}
	if got := Recognize(p, r, lookupFixture(out)).Identity; got.State != "latest" || got.Device != "router" {
		t.Fatal(got)
	}
	out.LatestID, out.LatestGeneratedAt = "B", sampleTime
	if got := Recognize(p, r, lookupFixture(out)).Identity; got.State != "old" || got.Config != "A" || got.LatestAt != sampleTime || got.GeneratedAt != out.GeneratedAt {
		t.Fatal(got)
	}
}

func TestRecognizePaths(t *testing.T) {
	for _, tc := range []struct {
		name, id, chain, outbound, category, line, provider, node string
		origin                                                    bool
	}{
		{"fallback", "A", `["shared","fast","line","视频 · 默认","视频"]`, "proxy", "视频", "line", "provider-A", "node-A", true},
		{"manual", "A", `["shared","manual","视频"]`, "proxy", "视频", "manual", "provider-A", "node-A", true},
		{"own", "A", `["own","manual","视频"]`, "proxy", "视频", "manual", DBNotApplicable, "own", true},
		{"direct", "A", `["DIRECT","视频"]`, "direct", "视频", DBNotApplicable, DBNotApplicable, DBNotApplicable, true},
		{"external", "", `["shared","manual","视频"]`, "proxy", "", "", "", "shared", false},
		{"not-node", "", `["manual"]`, "unknown", "", "", "", "", false},
		{"unverified", "", `["missing","manual"]`, "unknown", "", "", "", "", false},
		{"nested", "A", `["own","shared","manual","视频"]`, "proxy", "", "", "", "own", false},
		{"changed-group", "A", `["shared","manual","视频"]`, "proxy", "", "", "", "shared", false},
		{"rules-only", "A", `["shared","manual","视频"]`, "proxy", "视频", "manual", "provider-A", "node-A", true},
		{"other-node-overridden", "A", manualChain, "proxy", "视频", "manual", "provider-A", "node-A", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, r, out := runtimeFixture(tc.id)
			out.LatestID = "B"
			if tc.name == "changed-group" {
				p.Proxies["manual"].All[0] = "other"
			}
			if tc.name == "rules-only" {
				r.Rules[0].Extra.Disabled = true
			}
			if tc.name == "other-node-overridden" {
				p.Proxies["own"] = ProxyInfo{Type: "Trojan"}
			}
			o := Recognize(p, r, lookupFixture(out))
			var c Counter
			w := NewWindow(1)
			w.Add(c.Push(snapshot(t, 0, 0, 0)))
			w.Observe(inspection(o, 1, 0, 0))
			w.Add(c.Push(snapshot(t, 2, 0, 3, connectionJSON("x", 1, 0, 3, tc.chain))))
			row := onlyRow(t, w.Observe(inspection(o, 2, 2, 2)))
			if row.Download != 3 || row.Chain != tc.chain || row.Outbound != tc.outbound || row.Category != tc.category || row.Line != tc.line || row.Provider != tc.provider || row.Node != tc.node || (row.Origin.ID != "") != tc.origin {
				t.Fatal(row)
			}
		})
	}
}

func TestRecognizeNodeProtocol(t *testing.T) {
	for _, tc := range []struct {
		name, published, runtime, state string
	}{
		{"ss", "ss", "Shadowsocks", "latest"},
		{"ssr", "ssr", "ShadowsocksR", "latest"},
		{"gost", "gost-relay", "GostRelay", "latest"},
		{"case", "wireguard", "WireGuard", "latest"},
		{"replaced", "ss", "Trojan", "modified"},
		{"legacy", "", "Shadowsocks", "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, r, out := runtimeFixture("A")
			node := out.Nodes["shared"]
			node.Type = tc.published
			out.Nodes["shared"] = node
			p.Proxies["shared"] = ProxyInfo{Type: tc.runtime}
			o := Recognize(p, r, lookupFixture(out))
			if o.Identity.State != tc.state || (o.Identity.Config == "") != (tc.state == "unknown") {
				t.Errorf("wrong identity: %+v", o.Identity)
			}
			var c Counter
			w := NewWindow(1)
			w.Add(c.Push(snapshot(t, 0, 0, 0)))
			w.Observe(inspection(o, 1, 0, 0))
			w.Add(c.Push(snapshot(t, 2, 0, 3, connectionJSON("x", 1, 0, 3, manualChain))))
			row := onlyRow(t, w.Observe(inspection(o, 2, 2, 2)))
			if row.Outbound != "proxy" || row.Download != 3 {
				t.Fatal(row)
			}
			if tc.state == "latest" {
				if row.Provider != "provider-A" || row.Origin.Config != "A" {
					t.Fatal(row)
				}
			} else if row.Provider != "" || row.Origin.ID != "" || row.Node != "shared" {
				t.Fatal("unverified node mapped to published provider", row)
			}
		})
	}
}

func TestRecognizePrivateChain(t *testing.T) {
	for _, tc := range []struct {
		terminal, policy, kind, outbound, node string
	}{
		{"shared", "视频/直播", "Vmess", "proxy", "shared"},
		{"香港 #01", "视频", "Shadowsocks", "proxy", ""},
		{"https://example.org/private?token=secret", "视频", "Trojan", "proxy", ""},
		{"name@private", "视频", "Selector", "unknown", ""},
		{"missing#01", "视频", "", "unknown", ""},
	} {
		p, r, out := runtimeFixture("A")
		p.Proxies[tc.terminal] = ProxyInfo{Type: tc.kind}
		o := Recognize(p, r, lookupFixture(out))
		chain, err := json.Marshal([]string{tc.terminal, tc.policy})
		if err != nil {
			t.Fatal(err)
		}
		var c Counter
		w := NewWindow(1)
		w.Add(c.Push(snapshot(t, 0, 0, 0)))
		w.Observe(inspection(o, 1, 0, 0))
		for sec := 2; sec <= 4; sec += 2 {
			w.Add(c.Push(snapshot(t, sec, 0, int64(sec), connectionJSON("x", 1, 0, int64(sec), string(chain)))))
			row := onlyRow(t, w.Observe(inspection(o, int64(sec), sec, sec)))
			if row.Outbound != tc.outbound || row.Download != 2 || row.Node != tc.node || row.Chain != "" || row.Provider != "" || row.Line != "" || row.Category != "" || row.Origin.ID != "" {
				t.Errorf("wrong outbound or unsafe label stored: %+v", row)
			}
		}
	}
}

func TestRecognizePrivateChainChangedEvidence(t *testing.T) {
	var c Counter
	w := NewWindow(1)
	external := func(kind string) Observation {
		p, r, _ := runtimeFixture("")
		p.Proxies["香港 #01"] = ProxyInfo{Type: kind}
		return Recognize(p, r, nil)
	}
	w.Add(c.Push(snapshot(t, 0, 0, 0)))
	w.Observe(inspection(external("Shadowsocks"), 1, 0, 0))
	w.Add(c.Push(snapshot(t, 2, 0, 1, connectionJSON("x", 1, 0, 1, `["香港 #01","视频/直播"]`))))
	row := onlyRow(t, w.Observe(inspection(external("Trojan"), 2, 2, 2)))
	if row.Outbound != "unknown" || row.Node != "" || row.Chain != "" {
		t.Fatal("unconfirmed private terminal was used", row)
	}
}
