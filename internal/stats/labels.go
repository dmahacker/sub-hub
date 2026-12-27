package stats

import (
	"net/netip"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

type Outbound string

const (
	OutboundUnknown Outbound = "unknown"
	OutboundDirect  Outbound = "direct"
	OutboundProxy   Outbound = "proxy"
)

// Candidate is a terminal name, not proof of a proxy. Only set OutboundProxy
// after verifying the terminal's type or matching a known output's node.
type Labels struct {
	SourceIP, Host    string
	Rule, RulePayload string
	Chain             []string
	Candidate         string
	Outbound          Outbound
	// A rejected chain may still have a verifiable terminal. Use it only
	// for an in-memory lookup, never as a display label.
	privateTerminal string
}

func chainLabels(chain []string) Labels {
	l := Labels{Outbound: OutboundUnknown}
	// A rejected policy label must not erase an explicit terminal DIRECT.
	if len(chain) > 0 && chain[0] == "DIRECT" {
		l.Outbound = OutboundDirect
	}
	if len(chain) == 0 || len(chain) > 32 {
		return l
	}
	for _, name := range chain {
		if !validName(name) {
			return l
		}
	}
	switch chain[0] {
	case "DIRECT", "REJECT", "REJECT-DROP", "PASS", "PASS-RULE", "COMPATIBLE", "GLOBAL":
	default:
		if safeChainName(chain[0]) {
			l.Candidate = chain[0]
		} else {
			l.privateTerminal = chain[0]
		}
	}
	for _, name := range chain {
		if !safeChainName(name) {
			return l
		}
	}
	l.Chain = chain
	return l
}

func safeChainName(name string) bool {
	return !strings.ContainsAny(name, `/\?#@`)
}

func validName(name string) bool {
	if len(name) == 0 || len(name) > 255 || strings.TrimSpace(name) != name {
		return false
	}
	for _, r := range name {
		if !unicode.IsPrint(r) || r == utf8.RuneError {
			return false
		}
	}
	return true
}

func sourceIP(raw string) string {
	ip, err := netip.ParseAddr(raw)
	if err != nil || ip.Zone() != "" {
		return ""
	}
	return ip.Unmap().String()
}

func hostname(raw string) string {
	host := strings.TrimSuffix(raw, ".")
	if len(host) == 0 || len(host) > 253 {
		return ""
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return ""
	}
	for part := range strings.SplitSeq(host, ".") {
		if len(part) == 0 || len(part) > 63 || part[0] == '-' || part[len(part)-1] == '-' {
			return ""
		}
		for _, r := range part {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
				return ""
			}
		}
	}
	return strings.ToLower(host)
}

var (
	ruleType    = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]{0,47}$`)
	ruleSetName = regexp.MustCompile(`^[\pL\pN_.-]+$`)
	// The controller reports names like DomainSuffix and IPCIDR, not YAML tokens.
	ruleAliases = map[string]string{
		"DOMAINSUFFIX": "DOMAIN-SUFFIX", "DOMAINKEYWORD": "DOMAIN-KEYWORD", "DOMAINREGEX": "DOMAIN-REGEX",
		"IPCIDR": "IP-CIDR", "IPCIDR6": "IP-CIDR6", "SRCIPCIDR": "SRC-IP-CIDR", "IPASN": "IP-ASN",
		"RULESET": "RULE-SET", "PROCESSNAME": "PROCESS-NAME", "PROCESSPATH": "PROCESS-PATH",
		"DSTPORT": "DST-PORT", "SRCPORT": "SRC-PORT",
	}
)

func ruleLabel(rule, payload string) (string, string) {
	if !ruleType.MatchString(rule) {
		return "", ""
	}
	rule = strings.ToUpper(rule)
	if canonical, ok := ruleAliases[rule]; ok {
		rule = canonical
	}
	switch rule {
	case "DOMAIN", "DOMAIN-SUFFIX":
		return rule, hostname(payload)
	case "RULE-SET":
		if len(payload) <= 255 && ruleSetName.MatchString(payload) {
			return rule, payload
		}
	case "IP-CIDR", "IP-CIDR6", "SRC-IP-CIDR":
		if p, err := netip.ParsePrefix(payload); err == nil {
			return rule, p.Masked().String()
		}
	}
	return rule, ""
}
