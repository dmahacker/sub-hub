package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"subhub/internal/core"
	"subhub/internal/lines"
	"subhub/internal/render"
	"subhub/internal/store"
)

// A node of the user is stored as a source of its own, so that lines can pick
// it like a provider and the caches, outputs and history work the same way.

const maxAddedNodes = 50

func NewID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b) // never fails
	return hex.EncodeToString(b)
}

// ParsedNodes is what a text contains, before anything is saved.
type ParsedNodes struct {
	Nodes   []NodeInfo     `json:"nodes"`
	Skipped []core.Skipped `json:"skipped"`
}

func (s *Service) ParseNodes(text string) (ParsedNodes, error) {
	out := ParsedNodes{Nodes: []NodeInfo{}, Skipped: []core.Skipped{}}
	nodes, skipped, err := core.ParseNodes([]byte(text))
	if err != nil && len(skipped) == 0 {
		return out, err
	}
	if len(nodes) > maxAddedNodes {
		return out, fmt.Errorf("一次最多添加 %d 个节点。整份订阅请用“添加机场”", maxAddedNodes)
	}
	taken, err := s.takenNames("")
	if err != nil {
		return out, err
	}
	for _, n := range nodes {
		info := nodeInfo(n)
		info.Name = freeName(n.Name, taken)
		taken[info.Name] = true
		out.Nodes = append(out.Nodes, info)
	}
	out.Skipped = append(out.Skipped, skipped...)
	return out, nil
}

// AddNodes saves every usable node in the text and returns the new IDs. Names
// that are given have to be valid and free, the others are made so.
func (s *Service) AddNodes(ctx context.Context, text string, names []string) ([]string, error) {
	defer s.keys.lock("nodes")()
	parsed, err := s.ParseNodes(text)
	if err != nil {
		return nil, err
	}
	if len(parsed.Nodes) == 0 {
		return nil, unusable(parsed.Skipped)
	}
	nodes, _, err := core.ParseNodes([]byte(text))
	if err != nil {
		return nil, err
	}
	taken, err := s.takenNames("")
	if err != nil {
		return nil, err
	}
	final := make([]string, len(nodes))
	for i := range nodes {
		if i < len(names) && strings.TrimSpace(names[i]) != "" {
			final[i] = strings.TrimSpace(names[i])
			if err := checkNodeName(final[i], taken); err != nil {
				return nil, err
			}
			taken[final[i]] = true
		}
	}
	for i, n := range nodes {
		if final[i] == "" {
			final[i] = freeName(n.Name, taken)
			taken[final[i]] = true
		}
	}

	var ids []string
	for i, n := range nodes {
		id := NewID()
		ids = append(ids, id)
		err := s.st.SaveSource(store.Source{ID: id, Kind: store.KindNode, Name: final[i], Prefix: "|" + id, Enabled: true})
		if err == nil {
			err = s.saveNodeText(id, n)
		}
		if err != nil {
			for _, id := range ids {
				_ = s.st.DeleteSource(id)
			}
			return nil, err
		}
	}
	return ids, s.Regenerate(ctx)
}

// SaveNode replaces a node. The name in the text does not count.
func (s *Service) SaveNode(ctx context.Context, id, name, text string, enabled bool) error {
	err := func() error {
		defer s.keys.lock("nodes")()
		defer s.keys.lock("source:" + id)()
		src, err := s.ownNode(id)
		if err != nil {
			return err
		}
		name = strings.TrimSpace(name)
		taken, err := s.takenNames(id)
		if err != nil {
			return err
		}
		if err := checkNodeName(name, taken); err != nil {
			return err
		}
		nodes, skipped, err := core.ParseNodes([]byte(text))
		switch {
		case len(skipped) > 0:
			return unusable(skipped)
		case err != nil:
			return err
		case len(nodes) != 1:
			return errors.New("这里只能放一个节点，其他的请用“添加节点”")
		}
		old, err := s.st.SnapshotRaw(src.Current)
		if err != nil {
			return err
		}
		if string(old) != nodes[0].Text() {
			if err := s.saveNodeText(id, nodes[0]); err != nil {
				return err
			}
		}
		src.Name, src.Enabled = name, enabled
		return s.st.SaveSource(src)
	}()
	if err != nil {
		return err
	}
	return s.Regenerate(ctx)
}

// NodeText returns the parameters of a node for editing.
func (s *Service) NodeText(id string) (string, error) {
	src, err := s.ownNode(id)
	if err != nil {
		return "", err
	}
	raw, err := s.st.SnapshotRaw(src.Current)
	return string(raw), err
}

// NodeInfo describes the node behind a source of its own.
func (s *Service) NodeInfo(src store.Source) NodeInfo {
	raw, err := s.st.SnapshotRaw(src.Current)
	if err != nil {
		return NodeInfo{Name: src.Name}
	}
	nodes, _, err := core.ParseNodes(raw)
	if err != nil {
		return NodeInfo{Name: src.Name}
	}
	return nodeInfo(nodes[0].With("name", src.Name))
}

func (s *Service) ownNode(id string) (store.Source, error) {
	src, err := s.st.Source(id)
	if err == nil && src.Kind != store.KindNode {
		err = store.ErrNotFound
	}
	return src, err
}

func (s *Service) saveNodeText(id string, n core.Node) error {
	_, err := s.st.AddSnapshot(id, store.Snapshot{At: s.now(), Nodes: 1, Origin: "import", Raw: []byte(n.Text())}, true)
	return err
}

// takenNames lists what a node cannot be called, apart from the given source.
func (s *Service) takenNames(except string) (map[string]bool, error) {
	all, err := s.st.Sources()
	if err != nil {
		return nil, err
	}
	cfg, _, err := s.Draft()
	if err != nil {
		return nil, err
	}
	taken := map[string]bool{}
	for _, src := range all {
		if src.ID != except {
			taken[src.Name] = true
		}
	}
	for _, l := range cfg.Lines {
		taken[l.Name] = true
	}
	return taken, nil
}

func checkNodeName(name string, taken map[string]bool) error {
	if err := render.CheckName(name); err != nil {
		return err
	}
	if strings.Contains(name, "|") {
		return errors.New("名称不能包含 |")
	}
	if taken[name] {
		return fmt.Errorf("名称“%s”已经有了，请换一个", name)
	}
	return nil
}

// freeName turns the name in a link into one that can be used.
func freeName(name string, taken map[string]bool) string {
	name = strings.Join(strings.Fields(strings.NewReplacer("|", "-", ",", " ").Replace(name)), " ")
	if render.CheckName(name) != nil {
		name = "节点"
	}
	free := name
	for i := 2; taken[free]; i++ {
		free = fmt.Sprintf("%s %d", name, i)
	}
	return free
}

func unusable(skipped []core.Skipped) error {
	return fmt.Errorf("%s：%s", skipped[0].Name, skipped[0].Reason)
}

func nodeInfo(n core.Node) NodeInfo {
	info := NodeInfo{Name: n.Name, Region: lines.Region(lines.Original(n.Name))}
	if v := core.MapGet(n.Raw, "type"); v != nil {
		info.Type = v.Value
	}
	if v := core.MapGet(n.Raw, "server"); v != nil {
		info.Server = v.Value
	}
	return info
}
