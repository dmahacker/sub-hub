package core

import (
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"go.yaml.in/yaml/v3"
)

// ParseNodes reads nodes that a person copied from somewhere: share links, one
// node in YAML, a list of them, or a whole document. Each one has to work on
// its own. Entries that cannot be used are returned with the reason, also when
// nothing else is left.
func ParseNodes(text []byte) (nodes []Node, skipped []Skipped, err error) {
	defer func() { // see ParseSubscription
		if recover() != nil {
			nodes, skipped, err = nil, nil, errors.New("内容无法解析")
		}
	}()
	text = bytes.TrimPrefix(text, []byte("\ufeff"))
	switch trimmed := bytes.TrimSpace(text); {
	case len(trimmed) == 0:
		return nil, nil, ErrEmpty
	case trimmed[0] == '<':
		return nil, nil, ErrHTML
	}

	total := maxComplexity
	add := func(label string, raw *yaml.Node) {
		node, name, err := checkOwn(raw, &total)
		if err != nil {
			if name == "" {
				name = label
			}
			skipped = append(skipped, Skipped{Name: name, Reason: err.Error()})
			return
		}
		nodes = append(nodes, node)
	}

	raws := yamlNodes(text)
	if raws == nil && !bytes.Contains(text, []byte("://")) {
		raws = linkProxies(text) // the whole list in base64
	}
	if len(raws) > maxNodes {
		return nil, nil, fmt.Errorf("节点过多，最多支持 %d 个", maxNodes)
	}
	for i, raw := range raws {
		add(fmt.Sprintf("第 %d 个节点", i+1), raw)
	}
	if raws == nil {
		for i, line := range strings.Split(string(text), "\n") {
			line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "- "))
			if line == "" || line[0] == '#' {
				continue
			}
			label := fmt.Sprintf("第 %d 行", i+1)
			if isWebLink(line) {
				skipped = append(skipped, Skipped{Name: label, Reason: "这像是订阅链接，请用“添加机场”"})
				continue
			}
			found := linkProxies([]byte(line))
			if len(found) == 0 {
				skipped = append(skipped, Skipped{Name: label, Reason: "不是能识别的节点链接"})
			}
			for _, raw := range found {
				add(label, raw)
			}
		}
	}
	switch {
	case len(nodes) > 0:
		return nodes, skipped, nil
	case len(skipped) > 0:
		return nil, skipped, ErrInvalid
	}
	return nil, nil, ErrNoNodes
}

// isWebLink tells a web address from an HTTP proxy, which has no path.
func isWebLink(line string) bool {
	u, err := url.Parse(line)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && (strings.Trim(u.Path, "/") != "" || u.RawQuery != "")
}

// yamlNodes finds the nodes in a document, a list or a single mapping.
func yamlNodes(text []byte) []*yaml.Node {
	if list := clashProxies(text); list != nil {
		return list
	}
	var doc yaml.Node
	if yaml.Unmarshal(text, &doc) != nil || len(doc.Content) == 0 {
		return nil
	}
	root := doc.Content[0]
	switch root.Kind {
	case yaml.MappingNode:
		if MapGet(root, "type") != nil {
			return []*yaml.Node{root}
		}
	case yaml.SequenceNode:
		for _, n := range root.Content {
			if n.Kind == yaml.MappingNode {
				return root.Content
			}
		}
	}
	return nil
}

// checkOwn is checkNode for a node without a provider: the name may be missing,
// and there is no other node it could dial through.
func checkOwn(raw *yaml.Node, total *int) (Node, string, error) {
	budget := min(5000, *total)
	n, err := expand(raw, 0, &budget)
	if err != nil {
		return Node{}, "", err
	}
	nameless := false
	if n.Kind == yaml.MappingNode {
		if v := MapGet(n, "name"); v == nil || strings.TrimSpace(v.Value) == "" {
			nameless = true
			name := "节点"
			if s := MapGet(n, "server"); s != nil && s.Value != "" {
				name = s.Value
			}
			n = Node{Raw: n}.With("name", name).Raw
		}
	}
	node, name, err := checkNode(n, total)
	if err == nil {
		if v := MapGet(node.Raw, "dialer-proxy"); v != nil && v.Value != "" && v.Value != "DIRECT" {
			err = errors.New("它要通过另一个前置节点（dialer-proxy）连接，不能单独使用")
		}
	}
	if err != nil {
		if nameless { // the stand-in may come from a broken link
			name = ""
		}
		return Node{}, name, err
	}
	return node, name, nil
}

// Text writes the parameters for editing, without the name. ParseNodes reads it.
func (n Node) Text() string {
	var plain func(n *yaml.Node) *yaml.Node
	plain = func(n *yaml.Node) *yaml.Node {
		c := *n
		c.Style &^= yaml.FlowStyle
		c.Content = make([]*yaml.Node, len(n.Content))
		for i, child := range n.Content {
			c.Content[i] = plain(child)
		}
		return &c
	}
	root := plain(n.Raw)
	// The type and the address first, as people write it.
	first, rest := []*yaml.Node{}, []*yaml.Node{}
	for _, key := range []string{"type", "server", "port"} {
		for i := 0; i+1 < len(root.Content); i += 2 {
			if root.Content[i].Value == key {
				first = append(first, root.Content[i], root.Content[i+1])
			}
		}
	}
	for i := 0; i+1 < len(root.Content); i += 2 {
		switch root.Content[i].Value {
		case "name", "type", "server", "port":
		default:
			rest = append(rest, root.Content[i], root.Content[i+1])
		}
	}
	root.Content = append(first, rest...)
	var b bytes.Buffer
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	_ = enc.Encode(root) // plain scalars, maps and lists always encode
	return b.String()
}
