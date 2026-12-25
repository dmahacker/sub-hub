package core

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/metacubex/mihomo/adapter"
	"github.com/metacubex/mihomo/common/convert"
	"go.yaml.in/yaml/v3"
)

// Node is one proxy. Raw is self-contained: it has no aliases or merge keys,
// and text that merely looks like a number is quoted.
type Node struct {
	Name string
	Raw  *yaml.Node
}

// Skipped describes a node that was left out and why. Reason never contains
// node parameters.
type Skipped struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

var (
	ErrEmpty   = errors.New("返回内容为空")
	ErrHTML    = errors.New("返回的是网页，不是订阅内容")
	ErrNoNodes = errors.New("返回的不是订阅内容：没有找到节点")
	ErrInvalid = errors.New("没有一个节点可以使用")
)

const (
	maxNodes      = 10000
	maxComplexity = 2_000_000 // YAML nodes in all proxies after expanding aliases
)

// Outbounds of mihomo itself. Accepting them from a provider would let traffic
// leave a line without a proxy.
var builtinTypes = map[string]bool{"direct": true, "dns": true, "reject": true, "rematch": true}

// ParseSubscription reads a Clash YAML document or a list of share links.
// When every node is invalid the skip reasons are returned with the error.
func ParseSubscription(body []byte) (nodes []Node, skipped []Skipped, err error) {
	defer func() { // the content is untrusted and mostly handled by mihomo
		if recover() != nil {
			nodes, skipped, err = nil, nil, errors.New("内容无法解析")
		}
	}()
	body = bytes.TrimSpace(bytes.TrimPrefix(bytes.TrimSpace(body), []byte("\ufeff")))
	if len(body) == 0 {
		return nil, nil, ErrEmpty
	}
	if body[0] == '<' {
		return nil, nil, ErrHTML
	}

	raws := clashProxies(body)
	if raws == nil {
		raws = linkProxies(body)
	}
	if len(raws) == 0 {
		return nil, nil, ErrNoNodes
	}

	if len(raws) > maxNodes {
		return nil, nil, fmt.Errorf("节点过多，最多支持 %d 个", maxNodes)
	}

	total := maxComplexity
	for i, raw := range raws {
		node, name, err := checkNode(raw, &total)
		if err != nil {
			if name == "" {
				name = fmt.Sprintf("第 %d 个节点", i+1)
			}
			skipped = append(skipped, Skipped{Name: name, Reason: err.Error()})
			continue
		}
		nodes = append(nodes, node)
	}
	if len(nodes) == 0 {
		return nil, skipped, ErrInvalid
	}
	return nodes, skipped, nil
}

func clashProxies(body []byte) []*yaml.Node {
	var doc yaml.Node
	if yaml.Unmarshal(body, &doc) != nil || len(doc.Content) == 0 {
		return nil
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil
	}
	list := MapGet(root, "proxies")
	if list != nil && list.Kind == yaml.AliasNode {
		list = list.Alias
	}
	if list == nil || list.Kind != yaml.SequenceNode {
		return nil
	}
	return list.Content
}

func linkProxies(body []byte) []*yaml.Node {
	maps, err := convert.ConvertsV2Ray(body)
	if err != nil {
		return nil
	}
	var out []*yaml.Node
	for _, m := range maps {
		n := new(yaml.Node)
		if n.Encode(m) == nil {
			out = append(out, n)
		}
	}
	return out
}

func checkNode(raw *yaml.Node, total *int) (Node, string, error) {
	limit := min(5000, *total)
	budget := limit
	n, err := expand(raw, 0, &budget)
	*total -= limit - budget
	if err != nil {
		return Node{}, "", err
	}
	if n.Kind != yaml.MappingNode {
		return Node{}, "", errors.New("格式不正确")
	}
	var name string
	if v := MapGet(n, "name"); v != nil && v.Kind == yaml.ScalarNode {
		name = strings.TrimSpace(v.Value)
	}
	if name == "" {
		return Node{}, "", errors.New("没有名称")
	}
	if t := MapGet(n, "type"); t != nil && builtinTypes[t.Value] {
		return Node{}, name, errors.New("不是代理节点")
	}
	// mihomo accepts other spellings of this key; the rest of sub-hub has to find it.
	for i := 0; i+1 < len(n.Content); i += 2 {
		if strings.ReplaceAll(strings.ToLower(n.Content[i].Value), "_", "-") == "dialer-proxy" {
			n.Content[i].Value = "dialer-proxy"
		}
	}
	// Prefer the quoted form; fall back in case a field really wants a number.
	quoted := quoteNumberLike(n)
	if tryProxy(quoted) == nil {
		return Node{Name: name, Raw: quoted}, name, nil
	}
	if err := tryProxy(n); err != nil {
		return Node{}, name, errors.New(redact(err.Error(), n))
	}
	return Node{Name: name, Raw: n}, name, nil
}

func tryProxy(n *yaml.Node) error {
	var m map[string]any
	if n.Decode(&m) != nil {
		return errors.New("格式不正确")
	}
	proxy, err := adapter.ParseProxy(m)
	if err != nil {
		return err
	}
	return proxy.Close()
}

// quoteNumberLike returns a copy in which plain scalars that a YAML reader
// would turn into a number or date with a different spelling become strings.
// For example mihomo reads `short-id: 00000001` as 1, which breaks the node.
func quoteNumberLike(n *yaml.Node) *yaml.Node {
	c := *n
	if n.Kind == yaml.ScalarNode {
		lossy := false
		switch n.ShortTag() {
		case "!!int":
			i, err := strconv.ParseInt(n.Value, 10, 64)
			lossy = err != nil || strconv.FormatInt(i, 10) != n.Value
		case "!!float", "!!timestamp":
			lossy = true
		}
		if lossy {
			c.Tag, c.Style = "!!str", yaml.DoubleQuotedStyle
		}
		return &c
	}
	c.Content = make([]*yaml.Node, len(n.Content))
	for i, child := range n.Content {
		c.Content[i] = quoteNumberLike(child)
	}
	return &c
}

// expand deep-copies a node, resolving aliases and merge keys so that the
// result does not depend on the rest of the provider's document.
func expand(n *yaml.Node, depth int, budget *int) (*yaml.Node, error) {
	if *budget--; *budget < 0 || depth > 50 {
		return nil, errors.New("内容过于复杂")
	}
	if n.Kind == yaml.AliasNode {
		return expand(n.Alias, depth+1, budget)
	}
	out := &yaml.Node{Kind: n.Kind, Style: n.Style, Tag: n.Tag, Value: n.Value}
	if n.Kind != yaml.MappingNode {
		for _, c := range n.Content {
			e, err := expand(c, depth+1, budget)
			if err != nil {
				return nil, err
			}
			out.Content = append(out.Content, e)
		}
		return out, nil
	}

	var merges []*yaml.Node
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, err := expand(n.Content[i], depth+1, budget)
		if err != nil {
			return nil, err
		}
		v, err := expand(n.Content[i+1], depth+1, budget)
		if err != nil {
			return nil, err
		}
		if k.Tag == "!!merge" {
			if v.Kind == yaml.SequenceNode {
				merges = append(merges, v.Content...)
			} else {
				merges = append(merges, v)
			}
			continue
		}
		out.Content = append(out.Content, k, v)
	}
	for _, m := range merges { // explicit keys win, then earlier merges
		if m.Kind != yaml.MappingNode {
			return nil, errors.New("格式不正确")
		}
		for i := 0; i+1 < len(m.Content); i += 2 {
			if MapGet(out, m.Content[i].Value) == nil {
				out.Content = append(out.Content, m.Content[i], m.Content[i+1])
			}
		}
	}
	return out, nil
}

// MapGet returns the value stored under key, or nil.
func MapGet(m *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

// redact removes the node's own parameters from an error message.
func redact(msg string, n *yaml.Node) string {
	public := map[string]bool{"name": true, "type": true, "cipher": true, "network": true}
	var secrets []string
	var walk func(n *yaml.Node)
	walk = func(n *yaml.Node) {
		if n.Kind == yaml.ScalarNode {
			if len(n.Value) >= 3 && n.Value != "true" && n.Value != "false" {
				secrets = append(secrets, n.Value)
			}
			return
		}
		for i, c := range n.Content {
			if n.Kind == yaml.MappingNode && (i%2 == 0 || public[n.Content[i-1].Value]) {
				continue
			}
			walk(c)
		}
	}
	walk(n)
	sort.Slice(secrets, func(i, j int) bool { return len(secrets[i]) > len(secrets[j]) })
	for _, s := range secrets {
		msg = strings.ReplaceAll(msg, s, "***")
	}
	return msg
}

// With returns a copy whose top-level key holds a string value.
func (n Node) With(key, value string) Node {
	raw := *n.Raw
	raw.Content = slices.Clone(n.Raw.Content)
	v := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
	for i := 0; i+1 < len(raw.Content); i += 2 {
		if raw.Content[i].Value == key {
			raw.Content[i+1] = v
			return Node{Name: n.Name, Raw: &raw}
		}
	}
	raw.Content = append(raw.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, v)
	return Node{Name: n.Name, Raw: &raw}
}
