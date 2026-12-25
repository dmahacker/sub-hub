package render

import (
	"bytes"

	"go.yaml.in/yaml/v3"
)

// Mihomo writes a config with proxies, proxy-groups and rules only. DNS, TUN
// and ports belong to the client.
type Mihomo struct{}

type mihomoGroup struct {
	Name      string   `yaml:"name"`
	Type      string   `yaml:"type"`
	Proxies   []string `yaml:"proxies"`
	URL       string   `yaml:"url,omitempty"`
	Interval  int      `yaml:"interval,omitempty"`
	Tolerance int      `yaml:"tolerance,omitempty"`
	Hidden    bool     `yaml:"hidden,omitempty"`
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
			m.URL, m.Interval = ir.Test.URL, ir.Test.Interval
		}
		if g.Kind == KindFastest {
			m.Tolerance = ir.Test.Tolerance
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
