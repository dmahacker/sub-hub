// Package httpapi serves the page, its API and the subscription links.
package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"subhub/internal/assistant"
	"subhub/internal/fetch"
	"subhub/internal/model"
	"subhub/internal/rules"
	"subhub/internal/service"
	"subhub/internal/stats"
	"subhub/internal/store"
)

const (
	maxBody             = 5 << 20
	updateIntervalHours = "12"
)

type Options struct {
	Service        *service.Service
	Store          *store.Store
	StatsDB        *stats.DB
	StatsManager   StatsManager
	Web            fs.FS
	TrustedProxies []netip.Prefix
	Now            func() time.Time
	Log            *slog.Logger
	StartAI        func(func())
	AIContext      context.Context
}

type server struct {
	Options
	limit   limiter
	hashing chan struct{}
	ai      *assistant.Manager
}

type handler func(http.ResponseWriter, *http.Request) error

// Routes lists every registered route that needs a session.
var Routes []string

func (s *server) routes() []struct {
	pattern string
	handle  handler
} {
	return []struct {
		pattern string
		handle  handler
	}{
		{"POST /api/logout", s.logout},
		{"POST /api/password", s.changePassword},
		{"GET /api/status", s.status},
		{"GET /api/sources", s.sources},
		{"POST /api/sources", s.createSource},
		{"PUT /api/sources/{id}", s.updateSource},
		{"DELETE /api/sources/{id}", s.deleteSource},
		{"GET /api/sources/{id}", s.sourceDetail},
		{"POST /api/sources/{id}/refresh", s.refreshSource},
		{"POST /api/sources/{id}/import", s.importSource},
		{"POST /api/sources/{id}/snapshots/{snapshot}", s.useSnapshot},
		{"DELETE /api/sources/{id}/pending", s.dropPending},
		{"POST /api/nodes/parse", s.parseNodes},
		{"POST /api/nodes", s.addNodes},
		{"GET /api/nodes/{id}", s.nodeText},
		{"PUT /api/nodes/{id}", s.saveNode},
		{"GET /api/draft", s.draft},
		{"PUT /api/draft", s.saveDraft},
		{"GET /api/published", s.published},
		{"GET /api/view", s.view},
		{"GET /api/view/rules", s.viewRules},
		{"GET /api/view/fates", s.viewFates},
		{"GET /api/match", s.match},
		{"GET /api/summary", s.summary},
		{"GET /api/draft/review", s.reviewDraft},
		{"POST /api/draft/discard", s.discardDraft},
		{"POST /api/publish", s.publishReviewed},
		{"POST /api/history/compare", s.compareHistory},
		{"POST /api/history/preview", s.previewHistory},
		{"POST /api/history/confirm", s.confirmHistory},
		{"POST /api/history/regenerate", s.regenerateHistory},
		{"GET /api/history", s.history},
		{"GET /api/ai", s.aiState},
		{"POST /api/ai/{action}", s.aiAction},
		{"GET /api/feeds", s.feeds},
		{"POST /api/feeds/refresh", s.refreshFeed},
		{"POST /api/feeds/version", s.useFeedVersion},
		{"POST /api/lines/preview", s.previewLine},
		{"GET /api/layers/{id}/export", s.exportLayer},
		{"GET /api/layers/{id}/overlay", s.subscribedOverlay},
		{"POST /api/overlay/parse", s.parseOverlay},
		{"GET /api/devices/{id}/link", s.deviceLink},
		{"POST /api/devices/{id}/link", s.resetDeviceLink},
		{"GET /api/settings", s.settings},
		{"PUT /api/settings", s.saveSettings},
		{"GET /api/stats/instances", s.withStatsManager(s.statsInstances)},
		{"POST /api/stats/instances", s.withStatsManager(s.createStatsInstance)},
		{"PUT /api/stats/instances/{id}", s.withStatsManager(s.updateStatsInstance)},
		{"DELETE /api/stats/instances/{id}", s.withStatsManager(s.deleteStatsInstance)},
		{"POST /api/stats/instances/test", s.withStatsManager(s.testStatsInstance)},
		{"POST /api/stats/instances/{id}/clear", s.withStatsManager(s.clearStatsInstance)},
		{"POST /api/stats/query", s.statsQuery},
		{"GET /api/geo", s.geo},
		{"POST /api/geo/refresh", s.refreshGeo},
		{"GET /api/backup", s.backup},
	}
}

func New(o Options) http.Handler {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	s := &server{Options: o, hashing: make(chan struct{}, 2)}
	if o.Store != nil {
		if m, err := assistant.New(o.Store, o.Now); err == nil {
			s.ai = m
			m.SetExecutor(s.executeAI)
			if o.StartAI != nil && o.AIContext != nil {
				o.StartAI(func() { m.Serve(o.AIContext) })
			}
		} else {
			o.Log.Warn("AI 存储不可用，已停用智能分流")
		}
	}
	r := chi.NewRouter()
	r.Use(securityHeaders)
	r.With(noStore).HandleFunc("/mcp", s.mcp)

	r.Get("/s/{token}", s.subscription)
	r.Head("/s/{token}", s.subscription)
	r.Handle("/s/*", http.NotFoundHandler())

	r.Group(func(r chi.Router) {
		r.Use(noStore, s.checkOrigin)
		r.Get("/api/me", s.wrap(s.me))
		r.Post("/api/login", s.wrap(s.login))
		r.Group(func(r chi.Router) {
			r.Use(s.requireSession)
			var list []string
			for _, route := range s.routes() {
				method, path, _ := strings.Cut(route.pattern, " ")
				r.Method(method, path, s.wrap(route.handle))
				list = append(list, route.pattern)
			}
			Routes = list
			r.Handle("/api/*", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				reply(w, http.StatusNotFound, errorBody{"接口不存在"})
			}))
		})
	})
	r.Get("/*", s.page)
	return r
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		next.ServeHTTP(w, r)
	})
}

func noStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

type errorBody struct {
	Error string `json:"error"`
}

type httpError struct {
	code    int
	message string
}

func (e httpError) Error() string { return e.message }

func reply(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// fail answers with the message. All errors from the service are written for
// the user; anything from the database or system is logged and kept generic.
func (s *server) fail(w http.ResponseWriter, r *http.Request, err error) {
	code, message := http.StatusBadRequest, err.Error()
	var he httpError
	var pathErr *fs.PathError
	switch {
	case errors.As(err, &he):
		code = he.code
	case errors.Is(err, store.ErrNotFound):
		code = http.StatusNotFound
	case errors.Is(err, store.ErrConflict):
		code, message = http.StatusConflict, "配置已在别处修改，请重新载入后再改"
	case errors.As(err, &pathErr), strings.Contains(message, "SQLITE"), strings.Contains(message, "sql:"):
		s.Log.Error("request failed", "route", chi.RouteContext(r.Context()).RoutePattern(), "error", err)
		code, message = http.StatusInternalServerError, "服务器内部错误，详情见日志"
	}
	reply(w, code, errorBody{message})
}

func (s *server) wrap(h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := h(w, r); err != nil {
			s.fail(w, r, err)
		}
	}
}

func readAll(w http.ResponseWriter, r *http.Request, limit int64) ([]byte, error) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return nil, httpError{http.StatusRequestEntityTooLarge, "内容过大"}
	}
	return body, err
}

func read(w http.ResponseWriter, r *http.Request, v any) error {
	body, err := readAll(w, r, maxBody)
	if err != nil {
		return err
	}
	if json.Unmarshal(body, v) != nil {
		return httpError{http.StatusBadRequest, "请求格式不正确"}
	}
	return nil
}

func number(r *http.Request, name string) (int64, error) {
	n, err := strconv.ParseInt(chi.URLParam(r, name), 10, 64)
	if err != nil {
		return 0, store.ErrNotFound
	}
	return n, nil
}

// subscription answers clients from the database only. Every failure uses an
// error status, so clients keep what they have.
func (s *server) subscription(w http.ResponseWriter, r *http.Request) {
	out, err := s.Service.Serve(chi.URLParam(r, "token"))
	switch {
	case errors.Is(err, store.ErrNotFound):
		http.NotFound(w, r)
		return
	case err != nil:
		s.Log.Error("subscription", "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	case out.Content == nil:
		http.Error(w, "not published yet", http.StatusServiceUnavailable)
		return
	}
	if err := s.Store.MarkFetched(out.Device, s.Now()); err != nil {
		s.Log.Error("subscription", "error", err)
	}
	h := w.Header()
	h.Set("Content-Type", "text/yaml; charset=utf-8")
	h.Set("Cache-Control", "private, no-cache")
	h.Set("Profile-Update-Interval", updateIntervalHours)
	h.Set("ETag", `"`+out.ETag+`"`)
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(out.Content))
}

// page serves the built frontend. Unknown paths belong to its router.
func (s *server) page(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/")
	if info, err := fs.Stat(s.Web, name); name == "" || err != nil || info.IsDir() {
		if strings.HasPrefix(name, "assets/") {
			http.NotFound(w, r)
			return
		}
		name = "index.html"
	}
	body, err := fs.ReadFile(s.Web, name)
	if err != nil {
		http.Error(w, "frontend is not built, run: make build", http.StatusServiceUnavailable)
		return
	}
	if strings.HasPrefix(name, "assets/") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(body))
}

func (s *server) status(w http.ResponseWriter, _ *http.Request) error {
	st, err := s.Service.Status()
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, st)
	return nil
}

type sourceView struct {
	store.Source
	Node        *service.NodeInfo `json:"node,omitempty"` // for a node of the user
	Nodes       int               `json:"nodes"`
	Current     int64             `json:"current"`
	Pending     *store.Snapshot   `json:"pending"`
	UserInfo    string            `json:"userInfo"`
	LastSuccess time.Time         `json:"lastSuccess"`
	LastAttempt time.Time         `json:"lastAttempt"`
	LastError   string            `json:"lastError"`
}

func (s *server) sourceView(src store.Source) (sourceView, error) {
	v := sourceView{Source: src, Nodes: s.Service.NodeCount(src), Current: src.Current, LastSuccess: src.LastSuccess, LastAttempt: src.LastAttempt, LastError: src.LastError}
	if src.Kind == store.KindNode {
		info := s.Service.NodeInfo(src)
		v.Node = &info
	}
	if v.Exclude == nil {
		v.Exclude = []string{}
	}
	snaps, err := s.Store.Snapshots(src.ID)
	for _, snap := range snaps {
		if snap.ID == src.Current {
			v.UserInfo = snap.UserInfo
		}
		if snap.ID == src.Pending {
			v.Pending = &snap
		}
	}
	return v, err
}

func (s *server) sources(w http.ResponseWriter, _ *http.Request) error {
	list, err := s.Store.Sources()
	if err != nil {
		return err
	}
	out := []sourceView{}
	for _, src := range list {
		v, err := s.sourceView(src)
		if err != nil {
			return err
		}
		out = append(out, v)
	}
	reply(w, http.StatusOK, out)
	return nil
}

func (s *server) replySource(w http.ResponseWriter, id string) error {
	src, err := s.Store.Source(id)
	if err != nil {
		return err
	}
	v, err := s.sourceView(src)
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, v)
	return nil
}

func (s *server) createSource(w http.ResponseWriter, r *http.Request) error {
	var src store.Source
	if err := read(w, r, &src); err != nil {
		return err
	}
	src.ID, src.Kind = service.NewID(), ""
	if err := s.Service.SaveSource(r.Context(), src); err != nil {
		return err
	}
	return s.replySource(w, src.ID)
}

func (s *server) updateSource(w http.ResponseWriter, r *http.Request) error {
	id := chi.URLParam(r, "id")
	src, err := s.Store.Source(id)
	if err != nil {
		return err
	}
	kind := src.Kind
	if err := read(w, r, &src); err != nil {
		return err
	}
	src.ID, src.Kind = id, kind
	if err := s.Service.SaveSource(r.Context(), src); err != nil {
		return err
	}
	return s.replySource(w, id)
}

func (s *server) deleteSource(w http.ResponseWriter, r *http.Request) error {
	if err := s.Service.DeleteSource(r.Context(), chi.URLParam(r, "id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *server) sourceDetail(w http.ResponseWriter, r *http.Request) error {
	d, err := s.Service.SourceDetail(chi.URLParam(r, "id"))
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, d)
	return nil
}

func (s *server) refreshSource(w http.ResponseWriter, r *http.Request) error {
	id := chi.URLParam(r, "id")
	if err := s.Service.RefreshSource(r.Context(), id); err != nil {
		return err
	}
	return s.replySource(w, id)
}

func (s *server) importSource(w http.ResponseWriter, r *http.Request) error {
	id := chi.URLParam(r, "id")
	body, err := readAll(w, r, fetch.DefaultMaxBytes)
	if err != nil {
		return err
	}
	if err := s.Service.ImportSource(r.Context(), id, body); err != nil {
		return err
	}
	return s.replySource(w, id)
}

func (s *server) useSnapshot(w http.ResponseWriter, r *http.Request) error {
	id := chi.URLParam(r, "id")
	snap, err := number(r, "snapshot")
	if err != nil {
		return err
	}
	if err := s.Service.UseSnapshot(r.Context(), id, snap); err != nil {
		return err
	}
	return s.replySource(w, id)
}

func (s *server) dropPending(w http.ResponseWriter, r *http.Request) error {
	id := chi.URLParam(r, "id")
	if err := s.Service.DropPending(id); err != nil {
		return err
	}
	return s.replySource(w, id)
}

type nodesBody struct {
	Text  string   `json:"text"`
	Names []string `json:"names"`
}

func (s *server) parseNodes(w http.ResponseWriter, r *http.Request) error {
	var in nodesBody
	if err := read(w, r, &in); err != nil {
		return err
	}
	out, err := s.Service.ParseNodes(in.Text)
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, out)
	return nil
}

func (s *server) addNodes(w http.ResponseWriter, r *http.Request) error {
	var in nodesBody
	if err := read(w, r, &in); err != nil {
		return err
	}
	ids, err := s.Service.AddNodes(r.Context(), in.Text, in.Names)
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, map[string]any{"ids": ids})
	return nil
}

func (s *server) nodeText(w http.ResponseWriter, r *http.Request) error {
	text, err := s.Service.NodeText(chi.URLParam(r, "id"))
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, map[string]string{"text": text})
	return nil
}

func (s *server) saveNode(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Name    string `json:"name"`
		Text    string `json:"text"`
		Enabled bool   `json:"enabled"`
	}
	if err := read(w, r, &in); err != nil {
		return err
	}
	id := chi.URLParam(r, "id")
	if err := s.Service.SaveNode(r.Context(), id, in.Name, in.Text, in.Enabled); err != nil {
		return err
	}
	return s.replySource(w, id)
}

type draftBody struct {
	Revision int64        `json:"revision"`
	Config   model.Config `json:"config"`
}

func (s *server) draft(w http.ResponseWriter, _ *http.Request) error {
	cfg, rev, err := s.Service.Draft()
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, draftBody{rev, cfg})
	return nil
}

// published returns the live configuration; revision is its version.
func (s *server) published(w http.ResponseWriter, _ *http.Request) error {
	cfg, version, err := s.Service.Published()
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, draftBody{version, cfg})
	return nil
}

func (s *server) saveDraft(w http.ResponseWriter, r *http.Request) error {
	var in draftBody
	if err := read(w, r, &in); err != nil {
		return err
	}
	if _, err := s.Service.SaveDraft(r.Context(), in.Config, in.Revision); err != nil {
		return err
	}
	return s.draft(w, r)
}

// layers returns the requested layers, or all of them without a parameter.
func (s *server) layers(r *http.Request) ([]string, error) {
	if q := r.URL.Query(); q.Has("layers") {
		return strings.Split(q.Get("layers"), ","), nil
	}
	cfg, _, err := s.Service.Draft()
	var out []string
	for _, l := range cfg.Layers {
		out = append(out, l.ID)
	}
	return out, err
}

type sectionView struct {
	ID        string   `json:"id"`
	Category  string   `json:"category"`
	URL       string   `json:"url"`
	Origin    string   `json:"origin"`
	ChangedBy []string `json:"changedBy"`
	Count     int      `json:"count"`
}

func (s *server) view(w http.ResponseWriter, r *http.Request) error {
	layers, err := s.layers(r)
	if err != nil {
		return err
	}
	v, err := s.Service.View(layers)
	if err != nil {
		return err
	}
	sections := []sectionView{}
	for _, sec := range v.Sections {
		sections = append(sections, sectionView{sec.ID, sec.Category, sec.URL, sec.Origin, append([]string{}, sec.ChangedBy...), len(sec.Rules)})
	}
	reply(w, http.StatusOK, map[string]any{
		"categories": v.Categories, "sections": sections, "final": v.Final,
		"skipped": v.Skipped, "problems": append([]rules.Problem{}, v.Problems...),
	})
	return nil
}

// viewFates tells where the sites of a category would go without it.
func (s *server) viewFates(w http.ResponseWriter, r *http.Request) error {
	layers, err := s.layers(r)
	if err != nil {
		return err
	}
	v, err := s.Service.View(layers)
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, rules.Fates(v, r.URL.Query().Get("category")))
	return nil
}

// viewRules returns one page of the rules of a section or a whole category.
func (s *server) viewRules(w http.ResponseWriter, r *http.Request) error {
	layers, err := s.layers(r)
	if err != nil {
		return err
	}
	v, err := s.Service.View(layers)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	var list []rules.Listed
	if q.Has("category") {
		list = rules.ListRules(v, q.Get("category"))
	} else {
		at := slices.IndexFunc(v.Sections, func(sec rules.Section) bool { return sec.ID == q.Get("section") })
		if at < 0 {
			return store.ErrNotFound
		}
		for _, rule := range v.Sections[at].Rules {
			list = append(list, rules.Listed{Rule: rule, Section: v.Sections[at].ID})
		}
	}
	search := strings.ToLower(strings.TrimSpace(q.Get("q")))
	offset, _ := strconv.Atoi(q.Get("offset"))
	const size = 200
	page, total := []rules.Listed{}, 0
	for _, rule := range list {
		if search != "" && !strings.Contains(strings.ToLower(rule.String()), search) {
			continue
		}
		if total >= offset && len(page) < size {
			page = append(page, rule)
		}
		total++
	}
	reply(w, http.StatusOK, map[string]any{"total": total, "rules": page})
	return nil
}

func (s *server) match(w http.ResponseWriter, r *http.Request) error {
	host := r.URL.Query().Get("host")
	if strings.TrimSpace(host) == "" {
		return httpError{http.StatusBadRequest, "请输入域名或 IP"}
	}
	layers, err := s.layers(r)
	if err != nil {
		return err
	}
	v, err := s.Service.View(layers)
	if err != nil {
		return err
	}
	if v.Final == "" {
		return httpError{http.StatusBadRequest, "规则还没有准备好"}
	}
	reply(w, http.StatusOK, rules.Match(v, host))
	return nil
}

func (s *server) summary(w http.ResponseWriter, _ *http.Request) error {
	v, err := s.Service.Summary()
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, v)
	return nil
}

func (s *server) history(w http.ResponseWriter, _ *http.Request) error {
	v, err := s.Service.History()
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, v)
	return nil
}

func (s *server) feeds(w http.ResponseWriter, _ *http.Request) error {
	v, err := s.Service.Feeds()
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, v)
	return nil
}

type feedBody struct {
	URL string `json:"url"`
	ID  int64  `json:"id"`
}

func (s *server) refreshFeed(w http.ResponseWriter, r *http.Request) error {
	var in feedBody
	if err := read(w, r, &in); err != nil {
		return err
	}
	if err := s.Service.RefreshFeed(r.Context(), in.URL); err != nil {
		return err
	}
	return s.feeds(w, r)
}

func (s *server) useFeedVersion(w http.ResponseWriter, r *http.Request) error {
	var in feedBody
	if err := read(w, r, &in); err != nil {
		return err
	}
	if err := s.Service.UseFeedVersion(r.Context(), in.URL, in.ID); err != nil {
		return err
	}
	return s.feeds(w, r)
}

func (s *server) previewLine(w http.ResponseWriter, r *http.Request) error {
	var l model.Line
	if err := read(w, r, &l); err != nil {
		return err
	}
	groups, err := s.Service.PreviewLine(l)
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, groups)
	return nil
}

func (s *server) subscribedOverlay(w http.ResponseWriter, r *http.Request) error {
	o, err := s.Service.SubscribedOverlay(chi.URLParam(r, "id"))
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, o)
	return nil
}

func (s *server) exportLayer(w http.ResponseWriter, r *http.Request) error {
	cfg, _, err := s.Service.Draft()
	if err != nil {
		return err
	}
	for _, l := range cfg.Layers {
		if l.ID != chi.URLParam(r, "id") || l.Feed != nil {
			continue
		}
		out, err := rules.FormatOverlay(l.Overlay, cfg.Lines)
		if err != nil {
			return err
		}
		w.Header().Set("Content-Type", "text/yaml; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="overlay.yaml"`)
		_, _ = w.Write(out)
		return nil
	}
	return store.ErrNotFound
}

// parseOverlay converts a document into a page layer. Line names that do not
// exist are reported, and those categories fall back to asking the user.
func (s *server) parseOverlay(w http.ResponseWriter, r *http.Request) error {
	body, err := readAll(w, r, maxBody)
	if err != nil {
		return err
	}
	o, err := rules.ParseOverlay(body)
	if err != nil {
		return err
	}
	cfg, _, err := s.Service.Draft()
	if err != nil {
		return err
	}
	unknown := []string{}
	for i, c := range o.Categories {
		if c.Target == nil || c.Target.Kind != model.ToLine {
			continue
		}
		at := slices.IndexFunc(cfg.Lines, func(l model.Line) bool { return l.Name == c.Target.Line })
		if at < 0 {
			unknown = append(unknown, c.Target.Line)
			o.Categories[i].Target = &model.Target{Kind: model.ToDefault}
			continue
		}
		o.Categories[i].Target = &model.Target{Kind: model.ToLine, Line: cfg.Lines[at].ID}
	}
	s.renameSections(&o, cfg, r.URL.Query().Get("layer"))
	slices.Sort(unknown)
	reply(w, http.StatusOK, map[string]any{"overlay": o, "unknownLines": slices.Compact(unknown)})
	return nil
}

// renameSections gives added sections new identifiers when theirs are taken,
// for example because an exported layer is imported again. The document may be
// meant to replace a layer, whose identifiers are then free.
func (s *server) renameSections(o *model.Overlay, cfg model.Config, replaces string) {
	taken := map[string]bool{}
	for _, l := range cfg.Layers {
		if l.ID == replaces {
			continue
		}
		for _, sec := range l.Overlay.Sections {
			taken[sec.ID] = taken[sec.ID] || sec.Op == model.OpAdd
		}
	}
	fresh := map[string]string{}
	for _, sec := range o.Sections {
		if sec.Op == model.OpAdd && taken[sec.ID] {
			fresh[sec.ID] = "own:" + service.NewID()
		}
	}
	rename := func(id *string) {
		if to, ok := fresh[*id]; ok {
			*id = to
		}
	}
	for i := range o.Sections {
		rename(&o.Sections[i].ID)
		rename(&o.Sections[i].Before)
		rename(&o.Sections[i].After)
	}
	for i := range o.Rules {
		rename(&o.Rules[i].Section)
	}
}

func (s *server) knownDevice(id string) error {
	cfg, _, err := s.Service.Draft()
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(cfg.Devices, func(d model.Device) bool { return d.ID == id }) {
		return store.ErrNotFound
	}
	return nil
}

func (s *server) deviceLink(w http.ResponseWriter, r *http.Request) error {
	id := chi.URLParam(r, "id")
	if err := s.knownDevice(id); err != nil {
		return err
	}
	token, err := s.Store.DeviceToken(id)
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, map[string]string{"path": "/s/" + token})
	return nil
}

func (s *server) resetDeviceLink(w http.ResponseWriter, r *http.Request) error {
	id := chi.URLParam(r, "id")
	if err := s.knownDevice(id); err != nil {
		return err
	}
	token, err := s.Store.ResetDeviceToken(id)
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, map[string]string{"path": "/s/" + token})
	return nil
}

func (s *server) settings(w http.ResponseWriter, _ *http.Request) error {
	v, err := s.Service.Settings()
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, v)
	return nil
}

func (s *server) saveSettings(w http.ResponseWriter, r *http.Request) error {
	var v service.Settings
	if err := read(w, r, &v); err != nil {
		return err
	}
	if err := s.Service.SaveSettings(v); err != nil {
		return err
	}
	return s.settings(w, r)
}

func (s *server) geo(w http.ResponseWriter, _ *http.Request) error {
	v, err := s.Service.Geo()
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, v)
	return nil
}

func (s *server) refreshGeo(w http.ResponseWriter, r *http.Request) error {
	if err := s.Service.RefreshGeo(r.Context()); err != nil {
		return err
	}
	return s.geo(w, r)
}

func (s *server) backup(w http.ResponseWriter, r *http.Request) error {
	dir, err := os.MkdirTemp("", "subhub-backup-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	file := filepath.Join(dir, store.FileName)
	if err := s.Store.Backup(file); err != nil {
		return err
	}
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="subhub-`+s.Now().Format("2006-01-02")+`.db"`)
	http.ServeContent(w, r, "", time.Time{}, f)
	return nil
}
