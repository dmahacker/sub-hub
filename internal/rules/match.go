package rules

import (
	"net/netip"
	"net/url"
	"strings"

	"github.com/dlclark/regexp2"

	"subhub/internal/model"
)

// MatchResult tells which rule a host hits. No DNS lookup is made: IPRule is
// the first rule before the hit whose outcome depends on the resolved address
// or on a data file, and IPCategory is where the host goes if it applies.
type MatchResult struct {
	Host       string       `json:"host"`
	Rule       string       `json:"rule"` // "FINAL" when nothing else matched
	Section    string       `json:"section,omitempty"`
	Category   string       `json:"category"`
	Layer      string       `json:"layer,omitempty"`
	Target     model.Target `json:"target"`
	IPRule     string       `json:"ipRule,omitempty"`
	IPCategory string       `json:"ipCategory,omitempty"`
}

// Match accepts a domain, an IP address or a URL.
func Match(r Resolved, input string) MatchResult {
	host := strings.TrimSpace(input)
	if strings.Contains(host, "://") {
		if u, err := url.Parse(host); err == nil {
			host = u.Hostname()
		}
	}
	host, _, _ = strings.Cut(host, "/")
	if ap, err := netip.ParseAddrPort(host); err == nil {
		host = ap.Addr().String()
	} else if name, _, ok := strings.Cut(host, ":"); ok && strings.Count(host, ":") == 1 {
		host = name
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	addr, addrErr := netip.ParseAddr(strings.Trim(host, "[]"))
	addr = addr.Unmap()
	isIP := addrErr == nil

	m := MatchResult{Host: host}
	finish := func(rule, section, category, layer string) MatchResult {
		m.Rule, m.Section, m.Category, m.Layer = rule, section, category, layer
		for _, c := range r.Categories {
			if c.Name == category {
				m.Target = c.Target
			}
		}
		return m
	}
	for _, s := range r.Sections {
		for _, rule := range s.Rules {
			hit, unsure := false, false
			switch rule.Type {
			case "DOMAIN":
				hit = !isIP && host == rule.Value
			case "DOMAIN-SUFFIX":
				hit = !isIP && (host == rule.Value || strings.HasSuffix(host, "."+rule.Value))
			case "DOMAIN-KEYWORD":
				hit = !isIP && strings.Contains(host, rule.Value)
			case "DOMAIN-REGEX":
				if re, err := regexp2.Compile(rule.Value, regexp2.IgnoreCase); err == nil && !isIP {
					hit, _ = re.MatchString(host)
				}
			case "IP-CIDR", "IP-CIDR6":
				if isIP {
					p, err := netip.ParsePrefix(rule.Value)
					hit = err == nil && p.Contains(addr)
				} else {
					unsure = !rule.NoResolve
				}
			case "GEOIP", "IP-ASN":
				unsure = isIP || !rule.NoResolve
			case "GEOSITE":
				unsure = !isIP
			}
			if unsure && m.IPRule == "" {
				m.IPRule, m.IPCategory = rule.String(), s.Category
			}
			if hit {
				layer := rule.Origin
				if layer == "" {
					layer = s.Origin
				}
				return finish(rule.String(), s.ID, s.Category, layer)
			}
		}
	}
	return finish("FINAL", "", r.Final, "")
}
