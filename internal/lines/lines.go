// Package lines names nodes and picks the ones that belong to a line.
package lines

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"subhub/internal/core"
	"subhub/internal/model"
)

// Sep joins a source prefix and the provider's node name. Prefixes must not
// contain "|", so the original name can always be recovered.
const Sep = " | "

var regions = []struct {
	code, flag string
	pattern    *regexp.Regexp
}{
	{"HK", "🇭🇰", pattern(`香港|深港|沪港|广港|京港|hong ?kong`, `hk|hkg`)},
	{"TW", "🇹🇼", pattern(`台湾|臺灣|台灣|台北|台中|高雄|新北|彰化|taiwan|taipei`, `tw|twn`)},
	{"JP", "🇯🇵", pattern(`日本|东京|東京|大阪|埼玉|沪日|深日|广日|京日|japan|tokyo|osaka`, `jp|jpn`)},
	{"SG", "🇸🇬", pattern(`新加坡|狮城|獅城|坡县|singapore`, `sg|sgp`)},
	{"US", "🇺🇸", pattern(`美国|美國|美西|美东|洛杉矶|圣何塞|硅谷|西雅图|芝加哥|纽约|达拉斯|凤凰城|united states|los angeles|san jose|silicon valley|seattle|chicago|new york|dallas`, `us|usa`)},
	{"KR", "🇰🇷", pattern(`韩国|韓國|首尔|首爾|春川|korea|seoul`, `kr|kor`)},
}

// pattern matches words anywhere and codes only when no letter touches them,
// so that AUS is not US while US01 still is.
func pattern(words, codes string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)(?:` + words + `)|(?:^|[^a-z])(?:` + codes + `)(?:$|[^a-z])`)
}

var anyFlag = regexp.MustCompile(`[\x{1F1E6}-\x{1F1FF}]{2}`)

// Region guesses the region from a node name. A flag decides, otherwise the
// region mentioned first. The Chinese flag is ignored because providers also
// put it on Taiwan nodes.
func Region(name string) string {
	for _, flag := range anyFlag.FindAllString(name, -1) {
		if flag == "🇨🇳" {
			continue
		}
		for _, r := range regions {
			if r.flag == flag {
				return r.code
			}
		}
		return "OTHER"
	}
	best, at := "OTHER", len(name)+1
	for _, r := range regions {
		if m := r.pattern.FindStringIndex(name); m != nil && m[0] < at {
			best, at = r.code, m[0]
		}
	}
	return best
}

// Own tells the nodes of the user from those of a provider, which all have a
// prefix. Their names must not contain Sep.
func Own(name string) bool { return !strings.Contains(name, Sep) }

// Original strips the source prefix added by Rename.
func Original(name string) string {
	if _, rest, ok := strings.Cut(name, Sep); ok {
		return rest
	}
	return name
}

// Rename drops nodes whose name contains an excluded word, prefixes the rest
// and keeps dialer-proxy references consistent. The input is not modified.
func Rename(prefix string, nodes []core.Node, exclude []string) ([]core.Node, []core.Skipped) {
	drop := make([]string, len(nodes)) // reason, empty when kept
	index := map[string]int{}          // original name -> first kept node
	for i, n := range nodes {
		for _, word := range exclude {
			word = strings.TrimSpace(word)
			if word != "" && strings.Contains(strings.ToLower(n.Name), strings.ToLower(word)) {
				drop[i] = fmt.Sprintf("名称包含“%s”", word)
				break
			}
		}
		if _, seen := index[n.Name]; !seen && drop[i] == "" {
			index[n.Name] = i
		}
	}
	dialer := func(i int) string {
		if v := core.MapGet(nodes[i].Raw, "dialer-proxy"); v != nil && v.Value != "DIRECT" {
			return v.Value
		}
		return ""
	}
	for i := range nodes {
		if drop[i] != "" {
			continue
		}
		at := i
		for steps := 0; dialer(at) != ""; steps++ {
			next, ok := index[dialer(at)]
			if !ok || steps > len(nodes) {
				drop[i] = "它依赖的前置节点不可用"
				break
			}
			at = next
		}
	}

	used := map[string]bool{}
	renamed := make([]string, len(nodes))
	var skipped []core.Skipped
	for i, n := range nodes {
		if drop[i] != "" {
			skipped = append(skipped, core.Skipped{Name: n.Name, Reason: drop[i]})
			continue
		}
		name := prefix + Sep + n.Name
		for k := 2; used[name]; k++ {
			name = fmt.Sprintf("%s%s%s %d", prefix, Sep, n.Name, k)
		}
		used[name] = true
		renamed[i] = name
	}
	var out []core.Node
	for i, n := range nodes {
		if drop[i] != "" {
			continue
		}
		n = n.With("name", renamed[i])
		if d := dialer(i); d != "" {
			n = n.With("dialer-proxy", renamed[index[d]])
		}
		n.Name = renamed[i]
		out = append(out, n)
	}
	return out, skipped
}

// Group holds the nodes one source contributes to a line.
type Group struct {
	Source string   `json:"source"`
	Nodes  []string `json:"nodes"`
}

// Select returns the matching nodes per source, in the order of the line's
// sources. Sources without a match are left out. The filters are for providers:
// a node of the user was picked by itself and always stays.
func Select(l model.Line, all map[string][]core.Node) ([]Group, error) {
	compile := func(label, s string) (*regexp.Regexp, error) {
		if s == "" {
			return nil, nil
		}
		re, err := regexp.Compile("(?i)" + s)
		if err != nil {
			return nil, fmt.Errorf("“%s”的写法无效：%s", label, s)
		}
		return re, nil
	}
	include, err := compile("名称包含", l.Include)
	if err != nil {
		return nil, err
	}
	exclude, err := compile("名称排除", l.Exclude)
	if err != nil {
		return nil, err
	}
	var out []Group
	for _, src := range l.Sources {
		g := Group{Source: src}
		for _, n := range all[src] {
			if Own(n.Name) {
				g.Nodes = append(g.Nodes, n.Name)
				continue
			}
			name := Original(n.Name)
			if include != nil && !include.MatchString(name) ||
				exclude != nil && exclude.MatchString(name) ||
				len(l.Regions) > 0 && !slices.Contains(l.Regions, Region(name)) {
				continue
			}
			g.Nodes = append(g.Nodes, n.Name)
		}
		if len(g.Nodes) > 0 {
			out = append(out, g)
		}
	}
	return out, nil
}
