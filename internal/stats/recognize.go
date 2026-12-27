package stats

import (
	"maps"
	"slices"
	"strings"
	"time"

	"subhub/internal/identity"
)

type Lookup func(id string) (identity.Output, error)

// Observation carries immutable evidence from one inspection. The caller stamps
// the stream generation, dispatch sequence and request boundaries.
type Observation struct {
	Generation, Sequence int64
	From, To             time.Time
	Identity             Segment

	proxies ProxyView
	rules   RuleView
	output  identity.Output
}

func Recognize(p ProxyView, r RuleView, lookup Lookup) Observation {
	o := Observation{Identity: Segment{State: "unknown"}, proxies: p, rules: r}
	id := markerID(p)
	if id == "" || lookup == nil || r.Rules == nil {
		return o
	}
	out, err := lookup(id)
	if err != nil || out.ID != id {
		return o
	}
	// Legacy snapshots cannot distinguish an override from the original
	// protocol. Keep runtime evidence only until the output is republished.
	for _, node := range out.Nodes {
		if node.Type == "" {
			return o
		}
	}
	state := "latest"
	if out.ID != out.LatestID {
		state = "old"
	}
	if !matchesOutput(p, r, out) {
		state = "modified"
	}
	o.output = out
	o.Identity = Segment{State: state, Config: id, Device: out.DeviceName, GeneratedAt: out.GeneratedAt, LatestAt: out.LatestGeneratedAt}
	return o
}

func markerID(p ProxyView) string {
	var id string
	for name, info := range p.Proxies {
		if suffix, ok := strings.CutPrefix(name, identity.MarkerPrefix); ok {
			if id != "" || suffix == "" || !info.Hidden || adapterType(info.Type) != "selector" || !slices.Equal(info.All, []string{"DIRECT"}) {
				return ""
			}
			id = suffix
		}
	}
	return id
}

func adapterType(name string) string {
	t := identity.NodeType(name)
	switch t {
	case "select":
		return "selector"
	case "url-test":
		return "urltest"
	case "load-balance":
		return "loadbalance"
	}
	return t
}

// Use positive adapter evidence. In particular a selector, REJECT, DNS, PASS
// or an unknown future adapter isn't a proxy just because it isn't DIRECT.
func proxyNode(info ProxyInfo) bool {
	if info.All != nil {
		return false
	}
	switch adapterType(info.Type) {
	case "shadowsocks", "shadowsocksr", "snell", "socks5", "http", "vmess", "vless", "trojan",
		"hysteria", "hysteria2", "wireguard", "tuic", "ssh", "mieru", "anytls", "sudoku", "masque",
		"trusttunnel", "shadowquic", "openvpn", "tailscale", "zerotier", "easytier", "gostrelay":
		return true
	}
	return false
}

func sameProxies(a, b ProxyView) bool {
	return maps.EqualFunc(a.Proxies, b.Proxies, func(x, y ProxyInfo) bool {
		return adapterType(x.Type) == adapterType(y.Type) && x.Hidden == y.Hidden && (x.All == nil) == (y.All == nil) && slices.Equal(x.All, y.All)
	})
}

func matchesGroup(info ProxyInfo, g identity.Group) bool {
	return adapterType(info.Type) == adapterType(g.Type) && info.Hidden == g.Hidden && slices.Equal(info.All, g.Members)
}

func matchesNode(info ProxyInfo, node identity.Node) bool {
	return proxyNode(info) && adapterType(info.Type) == identity.NodeType(node.Type)
}

func matchesOutput(p ProxyView, r RuleView, out identity.Output) bool {
	if !slices.EqualFunc(r.Rules, out.Rules, func(actual RuntimeRule, expected identity.Rule) bool {
		return !actual.Extra.Disabled && actual.Type == expected.Type && actual.Payload == expected.Payload && actual.Proxy == expected.Proxy
	}) {
		return false
	}
	for name, g := range out.Groups {
		if !matchesGroup(p.Proxies[name], g) {
			return false
		}
	}
	for name, node := range out.Nodes {
		if !matchesNode(p.Proxies[name], node) {
			return false
		}
	}
	return true
}

// A new server publication affects latest/old, not the observed run. Two
// different overrides of the same output, however, are not interchangeable.
func (o Observation) sameEvidence(next Observation) bool {
	return o.Identity.Config == next.Identity.Config && (o.Identity.State == "modified") == (next.Identity.State == "modified") &&
		sameProxies(o.proxies, next.proxies) && slices.Equal(o.rules.Rules, next.rules.Rules)
}

// A proposal is applied only after both sides of the interval agree. A proxy
// type can be confirmed even when the subscription itself is unrecognized.
type proposal struct {
	terminal                       string
	proxy, matched                 bool
	category, line, provider, node string
}

func (o Observation) propose(l Labels) (proposal, bool) {
	p := o.proxies.Proxies
	var base proposal
	if l.Candidate != "" && proxyNode(p[l.Candidate]) {
		base.terminal = l.Candidate
	}
	base.proxy = base.terminal != "" || l.privateTerminal != "" && proxyNode(p[l.privateTerminal])
	if len(l.Chain) == 0 || o.output.ID == "" {
		return base, false
	}
	result := base
	if l.Outbound != OutboundDirect {
		n := o.output.Nodes[l.Candidate]
		if base.terminal == "" || !matchesNode(p[l.Candidate], n) {
			return base, p[l.Chain[0]].Type == ""
		}
		result.setNode(n)
	}
	for i := 1; i < len(l.Chain); i++ {
		name, child := l.Chain[i], l.Chain[i-1]
		info := p[name]
		// A dialer chain can have multiple real nodes. The snapshot does
		// not describe their edges, so no unique source can be inferred.
		if proxyNode(info) {
			return base, false
		}
		if !slices.Contains(info.All, child) {
			return base, true
		}
		g, exists := o.output.Groups[name]
		if !exists || !matchesGroup(info, g) {
			return base, false
		}
		switch g.Role {
		case identity.RoleLine:
			if result.line != "" {
				return base, false
			}
			result.line = name
		case identity.RoleCategory:
			if result.category != "" {
				return base, false
			}
			result.category = name
		case identity.RoleDefault, identity.RoleFallback:
		default:
			return base, false
		}
	}
	result.matched = true
	return result, false
}

func (r *proposal) setNode(n identity.Node) {
	if validName(n.Name) {
		r.node = n.Name
	}
	if n.Own {
		r.provider = DBNotApplicable
	} else if validName(n.SourceName) {
		r.provider = n.SourceName
	}
}
