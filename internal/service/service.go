// Package service ties the caches, the configuration and the outputs together.
package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"subhub/internal/core"
	"subhub/internal/fetch"
	"subhub/internal/lines"
	"subhub/internal/render"
	"subhub/internal/store"
)

const DefaultUserAgent = "clash.meta"

type Options struct {
	Store *store.Store
	Dir   string // data directory
	Exe   string // program started as `exe validate <dir>`
	Now   func() time.Time
	Log   *slog.Logger
	Geo   []GeoFile // nil: DefaultGeoFiles
}

type Service struct {
	st     *store.Store
	exe    string
	geoDir string
	geo    []GeoFile
	now    func() time.Time
	log    *slog.Logger

	generate sync.Mutex // held while publishing and writing outputs
	geoDirty bool       // protected by generate; disk hashes need reconciliation
	tick     sync.Mutex
	keys     keyedMutex // one download per source or feed at a time

	parsedMu sync.Mutex
	parsed   map[int64]parsedNodes // by snapshot ID; snapshots never change
}

type parsedNodes struct {
	nodes   []core.Node
	skipped []core.Skipped
}

func New(o Options) *Service {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	if o.Geo == nil {
		o.Geo = DefaultGeoFiles
	}
	s := &Service{st: o.Store, exe: o.Exe, geoDir: filepath.Join(o.Dir, "geo"), geo: o.Geo, now: o.Now, log: o.Log, parsed: map[int64]parsedNodes{}}
	// Run is asynchronous; reconcile before the first confirmation can arrive.
	if err := s.reconcileGeo(); err != nil {
		s.log.Error("reconcile GEO inputs", "error", err)
	}
	return s
}

type keyedMutex struct {
	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

func (k *keyedMutex) lock(key string) (unlock func()) {
	k.mu.Lock()
	if k.locks == nil {
		k.locks = map[string]*sync.Mutex{}
	}
	m := k.locks[key]
	if m == nil {
		m = &sync.Mutex{}
		k.locks[key] = m
	}
	k.mu.Unlock()
	m.Lock()
	return m.Unlock
}

// Settings apply immediately and are not part of the draft.
type Settings struct {
	Proxy       string `json:"proxy"`
	GeoUseProxy bool   `json:"geoUseProxy"`
}

func (s *Service) Settings() (Settings, error) {
	var v Settings
	_, err := s.st.Setting("settings", &v)
	return v, err
}

func (s *Service) SaveSettings(v Settings) error {
	v.Proxy = strings.TrimSpace(v.Proxy)
	if err := fetch.CheckProxy(v.Proxy); err != nil {
		return err
	}
	return s.st.SetSetting("settings", v)
}

// proxy returns the outbound proxy when use is set.
func (s *Service) proxy(use bool) (string, error) {
	if !use {
		return "", nil
	}
	v, err := s.Settings()
	if err != nil {
		return "", err
	}
	if v.Proxy == "" {
		return "", errors.New("已选择使用出站代理，但设置里还没有填写代理地址")
	}
	return v.Proxy, nil
}

// SaveSource checks and stores a source, then updates the outputs from cache.
func (s *Service) SaveSource(ctx context.Context, src store.Source) error {
	if src.Kind != "" { // see SaveNode
		return store.ErrNotFound
	}
	src.URL = strings.TrimSpace(src.URL)
	if src.ID == "" {
		return errors.New("机场缺少标识")
	}
	if err := render.CheckName(src.Name); err != nil {
		return err
	}
	if src.Prefix == "" || strings.TrimSpace(src.Prefix) != src.Prefix || strings.ContainsAny(src.Prefix, "|\r\n") {
		return errors.New("前缀不能为空，首尾不能有空格，也不能包含 | 或换行")
	}
	if src.URL != "" {
		if err := fetch.CheckURL(src.URL); err != nil {
			return err
		}
	}
	if src.IntervalHours < 0 || src.IntervalHours > 24*30 {
		return errors.New("更新间隔应在 1 到 720 小时之间，0 表示仅手动")
	}
	if strings.ContainsAny(src.UserAgent, "\r\n") {
		return errors.New("User-Agent 不能包含换行")
	}
	all, err := s.st.Sources()
	if err != nil {
		return err
	}
	for _, other := range all {
		if other.ID != src.ID && other.Name == src.Name {
			return errors.New("已有同名的机场或节点")
		}
	}
	if err := s.st.SaveSource(src); err != nil {
		return err
	}
	return s.Regenerate(ctx)
}

func (s *Service) DeleteSource(ctx context.Context, id string) error {
	defer s.keys.lock("source:" + id)()
	if err := s.st.DeleteSource(id); err != nil {
		return err
	}
	return s.Regenerate(ctx)
}

// RefreshSource downloads a source. On failure the cache stays as it was.
func (s *Service) RefreshSource(ctx context.Context, id string) error {
	if err := s.refreshSource(ctx, id); err != nil {
		return err
	}
	return s.Regenerate(ctx)
}

func (s *Service) refreshSource(ctx context.Context, id string) error {
	defer s.keys.lock("source:" + id)()
	src, err := s.st.Source(id)
	if err != nil {
		return err
	}
	if src.URL == "" {
		return errors.New("这个机场没有订阅链接，请粘贴节点来更新")
	}
	ua := src.UserAgent
	if ua == "" {
		ua = DefaultUserAgent
	}
	// Recorded first, so that a crash while updating cannot cause a retry loop.
	if err := s.st.SourceAttempted(id, src.LastError, s.now()); err != nil {
		return err
	}
	proxy, err := s.proxy(src.UseProxy)
	var res fetch.Response
	if err == nil {
		res, err = fetch.Get(ctx, fetch.Request{URL: src.URL, UserAgent: ua, Proxy: proxy})
	}
	if err == nil {
		link := src.URL
		if src, err = s.st.Source(id); err == nil && src.URL != link {
			err = errors.New("更新途中订阅链接被修改了，请再更新一次")
		}
	}
	if err == nil {
		err = s.accept(src, res.Body, res.Header.Get("Subscription-Userinfo"), "fetch")
	}
	if err != nil {
		s.log.Warn("source update failed", "source", id, "reason", err)
		return errors.Join(err, s.st.SourceAttempted(id, err.Error(), s.now()))
	}
	s.log.Info("source updated", "source", id)
	return nil
}

// ImportSource stores pasted or uploaded content after the same checks.
func (s *Service) ImportSource(ctx context.Context, id string, body []byte) error {
	err := func() error {
		defer s.keys.lock("source:" + id)()
		src, err := s.st.Source(id)
		if err != nil {
			return err
		}
		if src.Kind != "" {
			return store.ErrNotFound
		}
		if len(body) > fetch.DefaultMaxBytes {
			return errors.New("内容过大")
		}
		return s.accept(src, body, "", "import")
	}()
	if err != nil {
		return err
	}
	return s.Regenerate(ctx)
}

// accept checks new content and makes it current, or pending when most of the
// nodes disappeared, since providers sometimes answer with a placeholder.
func (s *Service) accept(src store.Source, body []byte, userinfo, origin string) error {
	nodes, _, err := core.ParseSubscription(body)
	if err != nil {
		return err
	}
	kept, _ := lines.Rename(src.Prefix, nodes, src.Exclude)
	if len(kept) == 0 {
		return errors.New("所有节点都被排除关键词过滤掉了")
	}
	if len(userinfo) > 500 {
		userinfo = ""
	}
	use := true
	if src.Current != 0 {
		raw, err := s.st.SnapshotRaw(src.Current)
		if err != nil {
			return err
		}
		if bytes.Equal(raw, body) {
			return s.st.SourceUnchanged(src.ID, userinfo, s.now())
		}
		// A cache that a newer version cannot read any more counts as missing.
		if before, err := s.sourceNodes(src); err == nil {
			use = len(kept)*2 >= len(before.nodes)
		}
	}
	if !use && src.Pending != 0 {
		raw, err := s.st.SnapshotRaw(src.Pending)
		if err != nil {
			return err
		}
		if bytes.Equal(raw, body) {
			return s.st.SourceAttempted(src.ID, "", s.now())
		}
	}
	_, err = s.st.AddSnapshot(src.ID, store.Snapshot{At: s.now(), Nodes: len(kept), UserInfo: userinfo, Origin: origin, Raw: body}, use)
	return err
}

// UseSnapshot confirms a pending download or goes back to an older one.
func (s *Service) UseSnapshot(ctx context.Context, source string, id int64) error {
	err := func() error {
		defer s.keys.lock("source:" + source)()
		return s.st.UseSnapshot(source, id)
	}()
	if err != nil {
		return err
	}
	return s.Regenerate(ctx)
}

func (s *Service) DropPending(source string) error {
	defer s.keys.lock("source:" + source)()
	return s.st.DropPending(source)
}

// sourceNodes returns the named nodes of the current snapshot.
func (s *Service) sourceNodes(src store.Source) (parsedNodes, error) {
	if src.Current == 0 {
		return parsedNodes{}, nil
	}
	s.parsedMu.Lock()
	p, ok := s.parsed[src.Current]
	s.parsedMu.Unlock()
	if !ok {
		raw, err := s.st.SnapshotRaw(src.Current)
		if err != nil {
			return p, err
		}
		parse := core.ParseSubscription
		if src.Kind == store.KindNode {
			parse = core.ParseNodes
		}
		if p.nodes, p.skipped, err = parse(raw); err != nil {
			return p, fmt.Errorf("机场“%s”的缓存无法读取：%w", src.Name, err)
		}
		s.parsedMu.Lock()
		if len(s.parsed) > 64 {
			clear(s.parsed)
		}
		s.parsed[src.Current] = p
		s.parsedMu.Unlock()
	}
	if src.Kind == store.KindNode {
		n := p.nodes[0].With("name", src.Name)
		n.Name = src.Name
		return parsedNodes{nodes: []core.Node{n}}, nil
	}
	nodes, dropped := lines.Rename(src.Prefix, p.nodes, src.Exclude)
	return parsedNodes{nodes, append(append([]core.Skipped{}, p.skipped...), dropped...)}, nil
}

// NodeInfo describes a node without its credentials.
type NodeInfo struct {
	Name   string `json:"name"`
	Type   string `json:"type"`
	Region string `json:"region"`
	Server string `json:"server"`
}

type SourceDetail struct {
	Nodes     []NodeInfo       `json:"nodes"`
	Skipped   []core.Skipped   `json:"skipped"`
	Snapshots []store.Snapshot `json:"snapshots"`
}

func (s *Service) SourceDetail(id string) (SourceDetail, error) {
	d := SourceDetail{Nodes: []NodeInfo{}, Skipped: []core.Skipped{}}
	src, err := s.st.Source(id)
	if err != nil {
		return d, err
	}
	p, err := s.sourceNodes(src)
	if err != nil {
		return d, err
	}
	for _, n := range p.nodes {
		d.Nodes = append(d.Nodes, nodeInfo(n))
	}
	d.Skipped = append(d.Skipped, p.skipped...)
	d.Snapshots, err = s.st.Snapshots(id)
	return d, err
}

// NodeCount returns how many nodes a source currently contributes.
func (s *Service) NodeCount(src store.Source) int {
	p, err := s.sourceNodes(src)
	if err != nil {
		return 0
	}
	return len(p.nodes)
}
