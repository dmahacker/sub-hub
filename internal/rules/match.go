package rules

import (
	"net/netip"
	"net/url"
	"slices"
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

// Listed is a rule of a category as the page shows it.
type Listed struct {
	Rule
	Section string   `json:"section"`
	Also    []string `json:"also,omitempty"` // further sections of the category with the same rule
	Own     bool     `json:"own"`            // written on the page
	Now     string   `json:"now,omitempty"`  // the category that gets this site instead
}

// ListRules returns the rules of a category: those written on the page first,
// then whole sites, then the rest.
func ListRules(r Resolved, category string) []Listed {
	type taker struct {
		at       int
		category string
	}
	exact, suffix := map[string]taker{}, map[string]taker{}
	var keywords []Rule
	var keywordTakers []taker
	first := func(host string) (best taker) {
		consider := func(t taker, ok bool) {
			if ok && (best.at == 0 || t.at < best.at) {
				best = t
			}
		}
		t, ok := exact[host]
		consider(t, ok)
		for name, more := host, true; more; _, name, more = strings.Cut(name, ".") {
			t, ok := suffix[name]
			consider(t, ok)
		}
		for i, k := range keywords {
			consider(keywordTakers[i], strings.Contains(host, k.Value))
		}
		return best
	}

	out, seen, at := []Listed{}, map[string]int{}, 0
	for _, s := range r.Sections {
		for _, rule := range s.Rules {
			at++
			if s.Category == category {
				key := rule.Type + "," + rule.Value
				if i, ok := seen[key]; ok {
					if out[i].Section != s.ID && !slices.Contains(out[i].Also, s.ID) {
						out[i].Also = append(out[i].Also, s.ID)
					}
					continue
				}
				seen[key] = len(out)
				l := Listed{Rule: rule, Section: s.ID, Own: rule.Origin != "" || s.Origin != "" && s.URL == ""}
				if rule.Type == "DOMAIN" || rule.Type == "DOMAIN-SUFFIX" {
					if t := first(rule.Value); t.at != 0 && t.category != category {
						l.Now = t.category
					}
				}
				out = append(out, l)
			}
			t := taker{at, s.Category}
			switch rule.Type {
			case "DOMAIN":
				if _, ok := exact[rule.Value]; !ok {
					exact[rule.Value] = t
				}
			case "DOMAIN-SUFFIX":
				if _, ok := suffix[rule.Value]; !ok {
					suffix[rule.Value] = t
				}
			case "DOMAIN-KEYWORD":
				keywords, keywordTakers = append(keywords, rule), append(keywordTakers, t)
			}
		}
	}
	rank := func(l Listed) int {
		switch {
		case l.Own:
			return 0
		case l.Type == "DOMAIN-SUFFIX":
			return 1
		}
		return 2
	}
	slices.SortStableFunc(out, func(a, b Listed) int { return rank(a) - rank(b) })
	return out
}

// Fate counts sites that a category would get.
type Fate struct {
	Category string       `json:"category"`
	Target   model.Target `json:"target"`
	Count    int          `json:"count"`
}

const maxFates = 300 // sites looked at, spread over the category

// Fates tells where the sites of a category go once it is deleted.
func Fates(r Resolved, category string) []Fate {
	var hosts []string
	for _, l := range ListRules(r, category) {
		if l.Now == "" && (l.Type == "DOMAIN" || l.Type == "DOMAIN-SUFFIX") {
			hosts = append(hosts, l.Value)
		}
	}
	rest := r
	rest.Sections = nil
	for _, s := range r.Sections {
		if s.Category != category {
			rest.Sections = append(rest.Sections, s)
		}
	}
	out := []Fate{}
	step := (len(hosts) + maxFates - 1) / maxFates
	for i := 0; i < len(hosts); i += step {
		m := Match(rest, hosts[i])
		at := slices.IndexFunc(out, func(f Fate) bool { return f.Category == m.Category })
		if at < 0 {
			at = len(out)
			out = append(out, Fate{Category: m.Category, Target: m.Target})
		}
		out[at].Count++
	}
	slices.SortStableFunc(out, func(a, b Fate) int { return b.Count - a.Count })
	return out
}
