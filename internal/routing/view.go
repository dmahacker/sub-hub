package routing

import (
	"regexp"
	"slices"
	"strings"

	"subhub/internal/aitext"
	"subhub/internal/model"
	"subhub/internal/rules"
)

// Do not expose node filters, labels containing embedded addresses or
// credentials, arbitrary layer/category names, or URL-bearing section IDs.
var lineLabel = regexp.MustCompile(`^[\p{Han}a-zA-Z0-9 _-]{1,32}$`)

func safeRule(r rules.Rule) string {
	switch r.Type {
	case "DOMAIN", "DOMAIN-SUFFIX":
		if validDomain(r.Value) {
			return r.String()
		}
	case "FINAL":
		return "FINAL"
	case "DOMAIN-KEYWORD", "DOMAIN-REGEX", "IP-CIDR", "IP-CIDR6", "SRC-IP-CIDR", "GEOIP", "GEOSITE", "IP-ASN", "SRC-PORT", "DST-PORT", "PROCESS-NAME":
	default:
		return "unknown"
	}
	return r.Type + "," + ref("rule", r.String())
}

type lineView struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

type sectionView struct {
	Section     string   `json:"section"`
	Category    string   `json:"category"`
	Layer       string   `json:"layer,omitempty"`
	TargetLayer string   `json:"targetLayer,omitempty"`
	Line        string   `json:"line"`
	Source      string   `json:"source"`
	Count       int      `json:"count"`
	Rules       []string `json:"rules"`
	Domain      string   `json:"domain,omitempty"`
	Match       string   `json:"match,omitempty"`
	Pattern     string   `json:"pattern,omitempty"`
}

type deviceView struct {
	ID       string        `json:"id"`
	AI       bool          `json:"ai"`
	Final    string        `json:"final"`
	Sections []sectionView `json:"sections"`
}

type configView struct {
	Lines     []lineView   `json:"lines"`
	Devices   []deviceView `json:"devices"`
	Truncated bool         `json:"truncated"`
}

// View is a bounded rule inventory. Explain can drill into hits omitted from
// the sample. Only devices granted by the caller are resolved.
func View(cfg model.Config, devices []string, resolve Resolve) (any, error) {
	var out configView
	for _, l := range cfg.Lines {
		if !validLine(cfg, l.ID) {
			return nil, errRules
		}
		line := lineView{ID: l.ID}
		if lineLabel.MatchString(l.Name) && !aitext.Sensitive(l.Name) {
			line.Name = l.Name
		}
		out.Lines = append(out.Lines, line)
	}
	budget := 512
	for _, d := range cfg.Devices {
		if !slices.Contains(devices, d.ID) || !idPattern.MatchString(d.ID) {
			continue
		}
		s, err := load(cfg, d, resolve)
		if err != nil {
			return nil, err
		}
		dev := deviceView{ID: d.ID, AI: slices.Contains(d.Layers, LayerID), Final: destination(cfg, s.categories[s.Final].Target)}
		for _, sec := range s.Sections {
			if budget <= 0 {
				out.Truncated = true
				break
			}
			budget--
			c := s.categories[sec.Category]
			v := sectionView{Section: ref("section", sec.ID), Category: ref("category", sec.Category), Layer: ref("layer", sec.Origin),
				TargetLayer: ref("layer", c.TargetFrom), Line: destination(cfg, c.Target), Count: len(sec.Rules), Source: "external"}
			if sec.Origin == LayerID {
				v.Source = "ai"
				if p, ok := s.patterns[sec.ID]; ok {
					v.Domain, v.Match, v.Pattern = p.Domain, p.Match, p.Pattern
				}
			} else if sec.URL == "" && layers(cfg.Layers).manual(sec.Origin) {
				v.Source = "manual"
			}
			for _, r := range sec.Rules {
				if budget <= 0 || len(v.Rules) == 10 {
					out.Truncated = true
					break
				}
				budget--
				v.Rules = append(v.Rules, safeRule(r))
			}
			dev.Sections = append(dev.Sections, v)
		}
		out.Devices = append(out.Devices, dev)
	}
	if len(out.Devices) == 0 {
		return nil, errScope
	}
	return out, nil
}

// Explain accepts a single device ID already authorized by the caller.
func Explain(cfg model.Config, device, domain string, resolve Resolve) (any, error) {
	at := slices.IndexFunc(cfg.Devices, func(d model.Device) bool { return d.ID == device })
	if at < 0 || !idPattern.MatchString(device) {
		return nil, errScope
	}
	if !validDomain(domain) {
		return nil, errChange
	}
	s, err := load(cfg, cfg.Devices[at], resolve)
	if err != nil {
		return nil, err
	}
	domain = strings.ToLower(domain)
	m := s.match(domain)
	c := s.categories[m.category]
	var sec rules.Section
	if i := s.index(m.section); i >= 0 {
		sec = s.Sections[i]
	}
	out := map[string]any{
		"device": device, "domain": domain, "line": destination(cfg, c.Target), "rule": safeRule(m.rule),
		"section": ref("section", m.section), "category": ref("category", m.category), "layer": ref("layer", sec.Origin),
		"targetLayer": ref("layer", c.TargetFrom), "manual": layers(cfg.Layers).protected(sec, c, m.rule), "uncertain": m.uncertain,
	}
	if p, ok := s.patterns[m.section]; ok {
		out["parent"], out["match"], out["pattern"] = p.Domain, p.Match, p.Pattern
	}
	return out, nil
}
