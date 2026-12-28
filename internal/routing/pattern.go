package routing

import (
	"errors"
	"regexp"
	"strings"

	"golang.org/x/net/publicsuffix"

	"subhub/internal/rules"
)

const (
	maxPatternBytes   = 128
	maxPatternPayload = 256
	maxPatternChoices = 8
	regexStart        = `^(?:`
	regexEnd          = `)\.`
	// Commit to the first keyword occurrence. Retrying every occurrence on a
	// parent mismatch would make Mihomo's backtracking engine quadratic.
	keywordStart = `^(?>[a-z0-9.-]*?`
	keywordEnd   = `)[a-z0-9.-]*\.`
)

var (
	errPattern     = errors.New("请指定有效的父域名和受支持的后缀、关键词或受限正则")
	keywordLiteral = regexp.MustCompile(`^[a-z0-9-]+$`)
	branchLiteral  = regexp.MustCompile(`^(?:[a-z0-9-]|\\\.)+$`)
)

// Pattern is a validated dynamic scope. Its canonical fields identify the
// rule independently of the requested action or destination.
type Pattern struct {
	Domain, Match, Pattern string
	rule                   rules.Rule
	relative               *regexp.Regexp
}

// ParsePattern checks the scope only. Exact and manual edits use their own
// validation and do not acquire public suffix or pattern restrictions.
func ParsePattern(c Change) (Pattern, error) {
	if !validDomain(c.Domain) || len(c.Pattern) > maxPatternBytes {
		return Pattern{}, errPattern
	}
	p := Pattern{Domain: strings.ToLower(c.Domain), Match: c.Match, Pattern: c.Pattern}
	if suffix, _ := publicsuffix.PublicSuffix(p.Domain); suffix == p.Domain {
		return Pattern{}, errPattern
	}
	var expression string
	switch c.Match {
	case "suffix":
		if c.Pattern != "" {
			return Pattern{}, errPattern
		}
		p.rule = rules.Rule{Type: "DOMAIN-SUFFIX", Value: p.Domain}
		return p, nil
	case "keyword":
		if !keywordLiteral.MatchString(c.Pattern) {
			return Pattern{}, errPattern
		}
		expression = keywordStart + c.Pattern + keywordEnd
	case "regex":
		if !validRelativeRegex(c.Pattern) {
			return Pattern{}, errPattern
		}
		re, err := regexp.Compile(regexStart + c.Pattern + `)$`)
		if err != nil || re.MatchString("") {
			return Pattern{}, errPattern
		}
		p.relative = re
		expression = regexStart + c.Pattern + regexEnd
	default:
		return Pattern{}, errPattern
	}
	expression += regexp.QuoteMeta(p.Domain) + "$"
	if len(expression) > maxPatternPayload {
		return Pattern{}, errPattern
	}
	p.rule = rules.Rule{Type: "DOMAIN-REGEX", Value: expression}
	return p, nil
}

func (p Pattern) Matches(host string) bool {
	if !validDomain(host) {
		return false
	}
	host = strings.ToLower(host)
	if host == p.Domain {
		return p.Match == "suffix"
	}
	relative, ok := strings.CutSuffix(host, "."+p.Domain)
	if !ok {
		return false
	}
	switch p.Match {
	case "suffix":
		return true
	case "keyword":
		return strings.Contains(relative, p.Pattern)
	default:
		return p.relative != nil && p.relative.MatchString(relative)
	}
}

// DescribeRule decodes the stored scope for display, not for authorization.
func DescribeRule(text string) Pattern {
	r, err := rules.ParseRule(text)
	if err != nil {
		return Pattern{}
	}
	if r.Type == "DOMAIN" {
		return Pattern{Domain: r.Value}
	}
	p, _ := patternFromRule(r)
	return p
}

func (p Pattern) Rule() rules.Rule { return p.rule }

// patternFromRule verifies the complete representation, not its provenance.
// Callers must separately verify AI ownership and isolation before trusting it.
func patternFromRule(r rules.Rule) (Pattern, error) {
	if len(r.Value) > maxPatternPayload {
		return Pattern{}, errPattern
	}
	var c Change
	switch r.Type {
	case "DOMAIN-SUFFIX":
		c.Match, c.Domain = "suffix", r.Value
	case "DOMAIN-REGEX":
		value, ok := strings.CutSuffix(r.Value, "$")
		if !ok {
			return Pattern{}, errPattern
		}
		start, end := regexStart, regexEnd
		c.Match = "regex"
		if strings.HasPrefix(value, keywordStart) {
			start, end, c.Match = keywordStart, keywordEnd, "keyword"
		}
		body, ok := strings.CutPrefix(value, start)
		at := strings.LastIndex(body, end) // a fixed branch can also end before a dot
		if !ok || at < 0 {
			return Pattern{}, errPattern
		}
		c.Pattern = body[:at]
		c.Domain = strings.ReplaceAll(body[at+len(end):], `\.`, ".")
	default:
		return Pattern{}, errPattern
	}
	p, err := ParsePattern(c)
	if err != nil || p.Rule() != r {
		return Pattern{}, errPattern
	}
	return p, nil
}

// Every quantified atom must be disjoint from the next possible input,
// including across nullable atoms. Thus a failed match cannot redistribute
// characters among repeats in Mihomo. Go executes only the validated subset.
func validRelativeRegex(s string) bool {
	var pending string
	choices := 0
	for len(s) > 0 {
		var first string
		branch := s[0] == '('
		switch s[0] {
		case '(':
			body, rest, ok := strings.Cut(s[1:], ")")
			if !ok {
				return false
			}
			first = branchStarts(body)
			choices += strings.Count(body, "|")
			s = rest
		case '[':
			body, rest, ok := strings.Cut(s[1:], "]")
			if !ok {
				return false
			}
			first, s = classChars(body), rest
		case '\\':
			if !strings.HasPrefix(s, `\.`) {
				return false
			}
			first, s = ".", s[2:]
		default:
			if !keywordLiteral.MatchString(s[:1]) {
				return false
			}
			first, s = s[:1], s[1:]
		}
		if first == "" || strings.ContainsAny(first, pending) {
			return false
		}
		if len(s) == 0 || !strings.ContainsRune("*+?", rune(s[0])) {
			pending = ""
			continue
		}
		if branch {
			return false
		}
		choices++
		if s[0] == '+' {
			pending = ""
		}
		pending += first
		s = s[1:]
	}
	return choices <= maxPatternChoices && !strings.Contains(pending, ".")
}

// Fixed alternatives must be prefix-free so only one can consume the input.
func branchStarts(body string) string {
	parts := strings.Split(body, "|")
	if len(parts) < 2 {
		return ""
	}
	var starts string
	for i, part := range parts {
		if !branchLiteral.MatchString(part) {
			return ""
		}
		for _, other := range parts[:i] {
			if strings.HasPrefix(other, part) || strings.HasPrefix(part, other) {
				return ""
			}
		}
		starts += strings.ReplaceAll(part, `\.`, ".")[:1]
	}
	return starts
}

// Class members are distinct lowercase letters, digits, ascending ranges
// within either alphabet, and an optional final literal hyphen.
func classChars(body string) string {
	var chars string
	for len(body) > 0 {
		if body == "-" {
			return chars + "-"
		}
		lo, hi := body[0], body[0]
		body = body[1:]
		if len(body) >= 2 && body[0] == '-' {
			hi, body = body[1], body[2:]
			if lo >= hi {
				return ""
			}
		}
		if !(lo >= 'a' && hi <= 'z' || lo >= '0' && hi <= '9') {
			return ""
		}
		for ch := lo; ch <= hi; ch++ {
			if strings.IndexByte(chars, ch) >= 0 {
				return ""
			}
			chars += string(ch)
		}
	}
	return chars
}
