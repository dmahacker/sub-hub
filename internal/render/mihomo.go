package render

import (
	"bytes"
	"net/netip"
	"strings"

	"go.yaml.in/yaml/v3"

	"subhub/internal/identity"
)

// Mihomo writes a config with proxies, proxy-groups and rules only. DNS, TUN
// and ports belong to the client.
type Mihomo struct{}

type mihomoGroup struct {
	Name           string   `yaml:"name"`
	Type           string   `yaml:"type"`
	Proxies        []string `yaml:"proxies"`
	URL            string   `yaml:"url,omitempty"`
	Interval       int      `yaml:"interval,omitempty"`
	Tolerance      int      `yaml:"tolerance,omitempty"`
	Timeout        int      `yaml:"timeout,omitempty"`
	MaxFailedTimes int      `yaml:"max-failed-times,omitempty"`
	Lazy           *bool    `yaml:"lazy,omitempty"`
	ExpectedStatus string   `yaml:"expected-status,omitempty"`
	Hidden         bool     `yaml:"hidden,omitempty"`
}

func (Mihomo) Render(ir IR) ([]byte, error) {
	var doc struct {
		Proxies []*yaml.Node  `yaml:"proxies"`
		Groups  []mihomoGroup `yaml:"proxy-groups"`
		Rules   []string      `yaml:"rules"`
	}
	doc.Proxies = []*yaml.Node{}
	for _, p := range ir.Proxies {
		n := *p.Raw
		n.Style = yaml.FlowStyle
		doc.Proxies = append(doc.Proxies, &n)
	}
	for _, g := range ir.Groups {
		m := mihomoGroup{Name: g.Name, Type: g.Kind, Proxies: g.Members, Hidden: g.Hidden}
		if g.Kind != KindSelect {
			test := ir.Test
			if h := g.Health; h != nil {
				test = h.TestOptions
				m.Timeout, m.MaxFailedTimes = h.Timeout, h.MaxFailedTimes
				m.Lazy, m.ExpectedStatus = &h.Lazy, h.ExpectedStatus
			}
			m.URL, m.Interval = test.URL, test.Interval
			if g.Kind == KindFastest {
				m.Tolerance = test.Tolerance
			}
		}
		doc.Groups = append(doc.Groups, m)
	}
	for _, r := range ir.Rules {
		line := r.Type + "," + r.Value + "," + r.Group
		if r.NoResolve {
			line += ",no-resolve"
		}
		doc.Rules = append(doc.Rules, line)
	}
	doc.Rules = append(doc.Rules, "MATCH,"+ir.Final)

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	return buf.Bytes(), enc.Close()
}

// WithMarker appends a hidden selector without changing any existing choice.
func (ir IR) WithMarker(id string) IR {
	ir.Groups = append(ir.Groups, Group{Name: identity.MarkerPrefix + id, Kind: KindSelect, Members: []string{Direct}, Hidden: true})
	return ir
}

var groupTypes = map[string]string{KindSelect: "Selector", KindFastest: "URLTest", KindFallback: "Fallback"}

var ruleTypes = map[string]string{
	"DOMAIN": "Domain", "DOMAIN-SUFFIX": "DomainSuffix", "DOMAIN-KEYWORD": "DomainKeyword", "DOMAIN-REGEX": "DomainRegex",
	"IP-CIDR": "IPCIDR", "IP-CIDR6": "IPCIDR", "SRC-IP-CIDR": "SrcIPCIDR", "IP-ASN": "IPASN",
	"DST-PORT": "DstPort", "SRC-PORT": "SrcPort", "GEOIP": "GeoIP", "GEOSITE": "GeoSite", "PROCESS-NAME": "ProcessName",
}

// Identity projects the unmarked IR onto the controller's observable fields.
// For example /rules doesn't distinguish IP-CIDR6 or expose no-resolve.
func (ir IR) Identity() identity.Output {
	out := identity.Output{Nodes: ir.Nodes, Groups: make(map[string]identity.Group, len(ir.Groups)), Rules: make([]identity.Rule, 0, len(ir.Rules)+1)}
	for _, g := range ir.Groups {
		out.Groups[g.Name] = identity.Group{Role: g.Role, Type: groupTypes[g.Kind], Members: g.Members, Hidden: g.Hidden}
	}
	for _, r := range ir.Rules {
		payload := r.Value
		switch r.Type {
		case "DOMAIN-REGEX":
			// Mihomo trims ASCII spaces on each comma-separated field before rejoining the regex.
			parts := strings.Split(payload, ",")
			for i, part := range parts {
				parts[i] = strings.Trim(part, " ")
			}
			payload = strings.Join(parts, ",")
		case "GEOIP":
			payload = strings.ToLower(payload)
		case "IP-CIDR", "IP-CIDR6", "SRC-IP-CIDR":
			prefix, _ := netip.ParsePrefix(payload) // checked by rules.ParseRule
			payload = prefix.String()
		}
		out.Rules = append(out.Rules, identity.Rule{Type: ruleTypes[r.Type], Payload: payload, Proxy: r.Group})
	}
	out.Rules = append(out.Rules, identity.Rule{Type: "Match", Proxy: ir.Final})
	return out
}
