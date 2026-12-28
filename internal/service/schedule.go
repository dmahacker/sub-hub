package service

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"subhub/internal/core"
	"subhub/internal/fetch"
	"subhub/internal/render"
	"subhub/internal/store"
)

const retryAfter = time.Hour

// Run performs due updates until the context ends.
func (s *Service) Run(ctx context.Context) {
	if err := s.recoverPublication(ctx); err != nil {
		s.log.Error("recover publication", "error", err)
	}
	timer := time.NewTicker(time.Minute)
	defer timer.Stop()
	for {
		s.Tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
	}
}

// due is based on the last attempt, so updates missed while the service was
// down are made up for once. Failures are retried sooner, but not constantly.
func (s *Service) due(hours int, last time.Time, failed bool) bool {
	if hours <= 0 {
		return false
	}
	wait := time.Duration(hours) * time.Hour
	if failed && wait > retryAfter {
		wait = retryAfter
	}
	return !s.now().Before(last.Add(wait))
}

// Tick updates everything that is due and then rebuilds the outputs once.
func (s *Service) Tick(ctx context.Context) {
	s.tick.Lock()
	defer s.tick.Unlock()
	sources, err := s.st.Sources()
	if err != nil {
		s.log.Error("schedule", "error", err)
		return
	}
	feeds, err := s.allFeeds()
	if err != nil {
		s.log.Error("schedule", "error", err)
		return
	}
	var wg sync.WaitGroup
	var updated atomic.Bool
	for _, src := range sources {
		if src.Enabled && src.URL != "" && s.due(src.IntervalHours, src.LastAttempt, src.LastError != "") {
			wg.Go(func() {
				if s.refreshSource(ctx, src.ID) == nil {
					updated.Store(true)
				}
			})
		}
	}
	for _, r := range feeds {
		f, err := s.st.Feed(r.URL)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			s.log.Error("schedule", "error", err)
			continue
		}
		if s.due(r.IntervalHours, f.LastAttempt, f.LastError != "") {
			wg.Go(func() {
				if s.refreshFeed(ctx, r) == nil {
					updated.Store(true)
				}
			})
		}
	}
	wg.Wait()
	if updated.Load() {
		if err := s.Regenerate(ctx); err != nil {
			s.log.Error("regenerate", "error", err)
		}
	}
}

// GeoFile is a data file mihomo needs to check certain rule types.
type GeoFile struct {
	Name  string // as looked up by mihomo
	URL   string
	Type  string // rule type that needs it
	Probe string // value used to check a download
}

const geoRelease = "https://github.com/MetaCubeX/meta-rules-dat/releases/download/latest/"

var DefaultGeoFiles = []GeoFile{
	{"geoip.metadb", geoRelease + "geoip.metadb", "GEOIP", "CN"},
	{"GeoSite.dat", geoRelease + "geosite.dat", "GEOSITE", "cn"},
	{"ASN.mmdb", geoRelease + "GeoLite2-ASN.mmdb", "IP-ASN", "13335"},
}

func (s *Service) missingGeo(ir render.IR) []string {
	var out []string
	for _, g := range s.geo {
		if !slices.ContainsFunc(ir.Rules, func(r render.Rule) bool { return r.Type == g.Type }) {
			continue
		}
		if _, err := os.Stat(filepath.Join(s.geoDir, g.Name)); err != nil {
			out = append(out, g.Type)
		}
	}
	return out
}

type GeoStatus struct {
	Name string    `json:"name"`
	Type string    `json:"type"`
	At   time.Time `json:"at"` // zero when missing
	Size int64     `json:"size"`
}

func (s *Service) Geo() ([]GeoStatus, error) {
	out := []GeoStatus{}
	for _, g := range s.geo {
		st := GeoStatus{Name: g.Name, Type: g.Type}
		info, err := os.Stat(filepath.Join(s.geoDir, g.Name))
		if err == nil {
			st.At, st.Size = info.ModTime(), info.Size()
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		out = append(out, st)
	}
	return out, nil
}

// RefreshGeo downloads the data files. Each one is tried out before it replaces
// the previous file.
func (s *Service) RefreshGeo(ctx context.Context) error {
	defer s.keys.lock("geo")()
	settings, err := s.Settings()
	if err != nil {
		return err
	}
	proxy, err := s.proxy(settings.GeoUseProxy)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.geoDir, 0o700); err != nil {
		return err
	}
	var failed []error
	for _, g := range s.geo {
		if err := s.refreshGeoFile(ctx, g, proxy); err != nil {
			failed = append(failed, fmt.Errorf("%s：%w", g.Name, err))
		}
	}
	return errors.Join(append(failed, s.Regenerate(ctx))...)
}

func (s *Service) refreshGeoFile(ctx context.Context, g GeoFile, proxy string) error {
	res, err := fetch.Get(ctx, fetch.Request{URL: g.URL, UserAgent: DefaultUserAgent, Proxy: proxy, Timeout: 3 * time.Minute, MaxBytes: 100 << 20})
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(s.geoDir, "check-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	file := filepath.Join(tmp, g.Name)
	if err := os.WriteFile(file, res.Body, 0o600); err != nil {
		return err
	}
	if err := core.Validate(ctx, s.exe, tmp, []byte("rules: ['"+g.Type+","+g.Probe+",DIRECT', 'MATCH,DIRECT']\n")); err != nil {
		return errors.New("下载的文件无法使用")
	}
	s.generate.Lock() // not while a config is being checked
	defer s.generate.Unlock()
	// The rename and SQLite write cannot be atomic. Invalidate the previous
	// fingerprint first, including for callers reading through a transaction.
	key := "geo-input:" + g.Name
	if err := s.st.SetSetting(key, nil); err != nil {
		return err
	}
	if err := os.Rename(file, filepath.Join(s.geoDir, g.Name)); err != nil {
		s.geoDirty = true
		return err
	}
	if err := s.st.SetSetting(key, sha256.Sum256(res.Body)); err != nil {
		s.geoDirty = true
		return err
	}
	return nil
}

// reconcileGeo runs during construction or under generate after a failed
// refresh. A zero digest denotes an absent file, nil an interrupted update.
func (s *Service) reconcileGeo() error {
	s.geoDirty = true
	for _, g := range s.geo {
		key := "geo-input:" + g.Name
		var saved *[sha256.Size]byte
		found, err := s.st.Setting(key, &saved)
		if err != nil {
			return err
		}
		var digest [sha256.Size]byte
		file, err := os.Open(filepath.Join(s.geoDir, g.Name))
		if err == nil {
			h := sha256.New()
			_, err = io.Copy(h, file)
			if err := errors.Join(err, file.Close()); err != nil {
				return err
			}
			copy(digest[:], h.Sum(nil))
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		} else if !found {
			continue
		}
		if saved == nil || *saved != digest {
			if err := s.st.SetSetting(key, digest); err != nil {
				return err
			}
		}
	}
	s.geoDirty = false
	return nil
}
