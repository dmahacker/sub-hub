package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"path"
	"sync"
	"time"

	"subhub/internal/fetch"
	"subhub/internal/model"
	"subhub/internal/rules"
	"subhub/internal/store"
)

const (
	feedBase    = "base"    // ACL4SSR style document and its lists
	feedOverlay = "overlay" // overlay document and its lists
	feedList    = "list"    // single list added on the page
)

type feedRef struct {
	model.Feed
	kind, name string
}

// feedRefs lists the remote documents a configuration needs. Lists added on the
// page follow the update settings of the base.
func feedRefs(cfg model.Config) []feedRef {
	var out []feedRef
	seen := map[string]bool{"": true}
	add := func(f model.Feed, kind, name string) {
		if !seen[f.URL] {
			seen[f.URL] = true
			out = append(out, feedRef{f, kind, name})
		}
	}
	add(cfg.Base, feedBase, "base")
	for _, l := range cfg.Layers {
		if l.Feed != nil {
			add(*l.Feed, feedOverlay, l.Name)
			continue
		}
		for _, sec := range l.Overlay.Sections {
			if sec.Op == model.OpAdd {
				add(model.Feed{URL: sec.URL, IntervalHours: cfg.Base.IntervalHours, UseProxy: cfg.Base.UseProxy}, feedList, sec.Category)
			}
		}
	}
	return out
}

// allFeeds covers the draft and the published configuration.
func (s *Service) allFeeds() ([]feedRef, error) {
	draft, _, err := s.Draft()
	if err != nil {
		return nil, err
	}
	published, _, err := s.st.Published()
	if err != nil {
		return nil, err
	}
	out := feedRefs(draft)
	for _, r := range feedRefs(published) {
		known := false
		for _, x := range out {
			known = known || x.URL == r.URL
		}
		if !known {
			out = append(out, r)
		}
	}
	return out, nil
}

// RefreshFeed downloads a rule document with everything it refers to. The cache
// is replaced as a whole or not at all.
func (s *Service) RefreshFeed(ctx context.Context, link string) error {
	refs, err := s.allFeeds()
	if err != nil {
		return err
	}
	for _, r := range refs {
		if r.URL == link {
			if err := s.refreshFeed(ctx, r); err != nil {
				return err
			}
			return s.Regenerate(ctx)
		}
	}
	return store.ErrNotFound
}

func (s *Service) refreshFeed(ctx context.Context, r feedRef) error {
	defer s.keys.lock("feed:" + r.URL)()
	files, err := s.downloadFeed(ctx, r)
	if err != nil {
		s.log.Warn("rules update failed", "kind", r.kind, "name", r.name, "reason", err)
		return errors.Join(err, s.st.FeedFailed(r.URL, err.Error(), s.now()))
	}
	s.log.Info("rules updated", "kind", r.kind, "name", r.name, "files", len(files))
	old, err := s.st.Feed(r.URL)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if old.Current != 0 && maps.EqualFunc(old.Files, files, bytes.Equal) {
		return s.st.FeedUnchanged(r.URL, s.now())
	}
	return s.st.SaveFeed(r.URL, files, s.now())
}

func (s *Service) downloadFeed(ctx context.Context, r feedRef) (map[string][]byte, error) {
	proxy, err := s.proxy(r.UseProxy)
	if err != nil {
		return nil, err
	}
	get := func(link string) ([]byte, error) {
		res, err := fetch.Get(ctx, fetch.Request{URL: link, UserAgent: DefaultUserAgent, Proxy: proxy})
		if err != nil {
			return nil, err
		}
		body := bytes.TrimSpace(res.Body)
		if len(body) == 0 {
			return nil, errors.New("返回内容为空")
		}
		if body[0] == '<' {
			return nil, errors.New("返回的是网页，不是规则")
		}
		return res.Body, nil
	}
	main, err := get(r.URL)
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{r.URL: main}
	var urls []string
	switch r.kind {
	case feedBase:
		ini, err := rules.ParseINI(main)
		if err != nil {
			return nil, err
		}
		urls = ini.URLs()
	case feedOverlay:
		o, err := rules.ParseOverlay(main)
		if err != nil {
			return nil, err
		}
		for _, sec := range o.Sections {
			if sec.URL != "" {
				urls = append(urls, sec.URL)
			}
		}
	case feedList:
		return files, checkList(main)
	}

	var wg sync.WaitGroup
	var mu sync.Mutex
	var failed error
	slots := make(chan struct{}, 6)
	started := map[string]bool{r.URL: true}
	for _, link := range urls {
		if started[link] {
			continue
		}
		started[link] = true
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			body, err := get(link)
			if err == nil {
				err = checkList(body)
			}
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if failed == nil {
					failed = fmt.Errorf("规则文件 %s 下载失败：%w", shortLink(link), err)
				}
				return
			}
			files[link] = body
		})
	}
	wg.Wait()
	return files, failed
}

func checkList(b []byte) error {
	l := rules.ParseList(b)
	if len(l.Rules) == 0 && len(l.Skipped) > 0 {
		return errors.New("里面没有可用的规则")
	}
	return nil
}

func shortLink(link string) string {
	u, err := url.Parse(link)
	if err != nil {
		return "（未知）"
	}
	return path.Base(u.Path)
}

// ensureFeeds downloads documents that have no cache yet. Failures are kept in
// the cache record and show up as problems. With retry unset, documents that
// already failed once are left alone so that saving a draft stays quick.
func (s *Service) ensureFeeds(ctx context.Context, cfg model.Config, retry bool) error {
	for _, r := range feedRefs(cfg) {
		f, err := s.st.Feed(r.URL)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if f.Current != 0 || err == nil && !retry {
			continue
		}
		_ = s.refreshFeed(ctx, r) // recorded in the cache
	}
	return nil
}

// FeedStatus describes one cached rule document.
type FeedStatus struct {
	URL         string              `json:"url"`
	Kind        string              `json:"kind"`
	Name        string              `json:"name"`
	Cached      bool                `json:"cached"`
	Current     int64               `json:"current"`
	At          time.Time           `json:"at"`
	LastAttempt time.Time           `json:"lastAttempt"`
	LastError   string              `json:"lastError"`
	History     []store.FeedVersion `json:"history"`
}

func (s *Service) Feeds() ([]FeedStatus, error) {
	refs, err := s.allFeeds()
	if err != nil {
		return nil, err
	}
	out := []FeedStatus{}
	for _, r := range refs {
		f, err := s.st.Feed(r.URL)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
		history, err := s.st.FeedHistory(r.URL)
		if err != nil {
			return nil, err
		}
		out = append(out, FeedStatus{URL: r.URL, Kind: r.kind, Name: r.name, Cached: f.Current != 0, Current: f.Current, At: f.At, LastAttempt: f.LastAttempt, LastError: f.LastError, History: history})
	}
	return out, nil
}

func (s *Service) UseFeedVersion(ctx context.Context, link string, id int64) error {
	if err := s.st.UseFeedVersion(link, id); err != nil {
		return err
	}
	return s.Regenerate(ctx)
}
