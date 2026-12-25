package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"subhub/internal/core"
	"subhub/internal/service"
	"subhub/internal/store"
)

func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "validate" {
		if err := core.ValidateMain(os.Stdin, os.Args[2]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

const (
	origin   = "http://hub.example.com"
	password = "correct horse battery"
)

type env struct {
	t        *testing.T
	h        http.Handler
	st       *store.Store
	log      *bytes.Buffer
	now      time.Time
	upstream *httptest.Server
	hits     atomic.Int64
	cookie   *http.Cookie
	ip       string
}

func setup(t *testing.T, change ...func(*Options)) *env {
	t.Helper()
	e := &env{t: t, log: &bytes.Buffer{}, now: time.Unix(1_800_000_000, 0), ip: "192.0.2.1"}
	e.upstream = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.hits.Add(1)
		switch r.URL.Path {
		case "/sub":
			_, _ = io.WriteString(w, "proxies:\n- {name: HK 1, type: ss, server: node.example.com, port: 1, cipher: aes-128-gcm, password: nodesecret}\n")
		case "/base.ini":
			_, _ = io.WriteString(w, "ruleset=AI,http://"+r.Host+"/ai.list\nruleset=Rest,[]FINAL\n")
		case "/ai.list":
			_, _ = io.WriteString(w, "DOMAIN-SUFFIX,ai.example\n")
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(e.upstream.Close)
	dir := t.TempDir()
	var err error
	if e.st, err = store.Open(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.st.Close() })
	exe, _ := os.Executable()
	log := slog.New(slog.NewTextHandler(e.log, nil))
	now := func() time.Time { return e.now }
	opt := Options{
		Service: service.New(service.Options{Store: e.st, Dir: dir, Exe: exe, Now: now, Log: log}),
		Store:   e.st, Now: now, Log: log,
		Web: fstest.MapFS{"index.html": {Data: []byte("<html>app</html>")}, "assets/app-1.js": {Data: []byte("js")}},
	}
	for _, f := range change {
		f(&opt)
	}
	e.h = New(opt)
	return e
}

// do sends a request like the page would.
func (e *env) do(method, path string, body any, change ...func(*http.Request)) *httptest.ResponseRecorder {
	e.t.Helper()
	var r io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		r = strings.NewReader(b)
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			e.t.Fatal(err)
		}
		r = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, origin+path, r)
	req.RemoteAddr = e.ip + ":1234"
	if method != http.MethodGet {
		req.Header.Set("Origin", origin)
	}
	if e.cookie != nil {
		req.AddCookie(e.cookie)
	}
	for _, f := range change {
		f(req)
	}
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, req)
	return w
}

func (e *env) want(code int, w *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	e.t.Helper()
	if w.Code != code {
		e.t.Fatalf("status %d, want %d: %s", w.Code, code, w.Body)
	}
	return w
}

func (e *env) login(pw string) *httptest.ResponseRecorder {
	return e.do("POST", "/api/login", map[string]string{"username": "admin", "password": pw})
}

func (e *env) signIn() *http.Cookie {
	e.t.Helper()
	if err := SetPassword(e.st, "admin", password); err != nil {
		e.t.Fatal(err)
	}
	w := e.want(200, e.login(password))
	e.cookie = w.Result().Cookies()[0]
	return e.cookie
}

func decode[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("%v: %s", err, w.Body)
	}
	return v
}

func TestEverythingNeedsASession(t *testing.T) {
	e := setup(t)
	if err := SetPassword(e.st, "admin", password); err != nil {
		t.Fatal(err)
	}
	for _, r := range Routes {
		method, path, _ := strings.Cut(r, " ")
		path = strings.NewReplacer("{id}", "x", "{snapshot}", "1", "{version}", "1").Replace(path)
		if w := e.do(method, path, nil); w.Code != http.StatusUnauthorized {
			t.Errorf("%s = %d", r, w.Code)
		}
	}
	if len(Routes) < 20 {
		t.Fatalf("only %d routes registered", len(Routes))
	}
	e.cookie = &http.Cookie{Name: cookieName, Value: "forged"}
	e.want(401, e.do("GET", "/api/status", nil))
}

func TestSessionCookie(t *testing.T) {
	e := setup(t)
	c := e.signIn()
	if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Secure || c.MaxAge != 30*24*3600 {
		t.Fatalf("%+v", c)
	}
	e.want(200, e.do("GET", "/api/status", nil))
	e.now = e.now.Add(30*24*time.Hour + time.Second)
	e.want(401, e.do("GET", "/api/status", nil))

	e.signIn()
	e.want(204, e.do("POST", "/api/logout", nil))
	e.want(401, e.do("GET", "/api/status", nil))
}

func TestSecureCookieBehindHTTPSProxy(t *testing.T) {
	e := setup(t, func(o *Options) { o.TrustedProxies = MustPrefixes("192.0.2.0/24") })
	if err := SetPassword(e.st, "admin", password); err != nil {
		t.Fatal(err)
	}
	w := e.do("POST", "/api/login", map[string]string{"username": "admin", "password": password}, func(r *http.Request) {
		r.Header.Set("X-Forwarded-Proto", "https")
		r.Header.Set("Origin", "https://hub.example.com")
	})
	if c := e.want(200, w).Result().Cookies()[0]; !c.Secure {
		t.Fatal("cookie must be Secure over HTTPS")
	}
}

func TestNoPasswordMeansNoLogin(t *testing.T) {
	e := setup(t)
	e.want(403, e.login(""))
	me := decode[map[string]any](t, e.want(200, e.do("GET", "/api/me", nil)))
	if me["configured"] != false || me["user"] != "" {
		t.Fatalf("%v", me)
	}
}

func TestWritesNeedTheRightOrigin(t *testing.T) {
	e := setup(t)
	e.signIn()
	for name, o := range map[string]string{"other site": "https://evil.example.com", "missing": "", "null": "null"} {
		w := e.do("POST", "/api/publish", map[string]int{"revision": 1}, func(r *http.Request) {
			r.Header.Del("Origin")
			if o != "" {
				r.Header.Set("Origin", o)
			}
		})
		if w.Code != http.StatusForbidden {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
}

func TestLoginLock(t *testing.T) {
	e := setup(t)
	e.signIn()
	e.cookie = nil
	for range 5 {
		e.want(401, e.login("wrong"))
	}
	e.want(429, e.login(password))
	e.ip = "192.0.2.2"
	e.want(200, e.login(password)) // others are not affected
	e.ip = "192.0.2.1"
	e.now = e.now.Add(15*time.Minute + time.Second)
	e.want(200, e.login(password))
}

func TestForwardedForIsOnlyTrustedFromProxies(t *testing.T) {
	try := func(e *env, i int) int {
		return e.do("POST", "/api/login", map[string]string{"username": "admin", "password": "wrong"}, func(r *http.Request) {
			r.Header.Set("X-Forwarded-For", fmt.Sprintf("198.51.100.%d", i))
		}).Code
	}
	e := setup(t)
	e.signIn()
	for i := range 5 {
		try(e, i)
	}
	if code := try(e, 99); code != 429 {
		t.Fatalf("a forged header evades the lock: %d", code)
	}

	e = setup(t, func(o *Options) { o.TrustedProxies = MustPrefixes("192.0.2.1/32") })
	e.signIn()
	for i := range 6 {
		if code := try(e, i); code != 401 {
			t.Fatalf("clients behind the proxy share a lock: %d", code)
		}
	}
	// Only the address added by the proxy itself counts.
	for range 5 {
		e.do("POST", "/api/login", map[string]string{"username": "admin", "password": "wrong"}, func(r *http.Request) {
			r.Header.Set("X-Forwarded-For", fmt.Sprintf("10.9.8.%d, 198.51.100.77", time.Now().UnixNano()%250))
		})
	}
	w := e.do("POST", "/api/login", map[string]string{"username": "admin", "password": password}, func(r *http.Request) {
		r.Header.Set("X-Forwarded-For", "1.2.3.4, 198.51.100.77")
	})
	e.want(429, w)
}

func TestChangePasswordEndsOtherSessions(t *testing.T) {
	e := setup(t)
	other := e.signIn()
	mine := e.want(200, e.login(password)).Result().Cookies()[0]
	e.cookie = mine
	e.want(403, e.do("POST", "/api/password", map[string]string{"current": "wrong", "next": "another long one"}))
	e.want(400, e.do("POST", "/api/password", map[string]string{"current": password, "next": "short"}))
	e.want(204, e.do("POST", "/api/password", map[string]string{"current": password, "next": "another long one"}))
	e.want(200, e.do("GET", "/api/status", nil))
	e.cookie = other
	e.want(401, e.do("GET", "/api/status", nil))
	e.want(401, e.login(password))
	e.want(200, e.login("another long one"))
}

type draftReply struct {
	Revision int64          `json:"revision"`
	Config   map[string]any `json:"config"`
}

// publish walks through what a new user does and returns the device link path.
func (e *env) publish() (path string) {
	e.t.Helper()
	src := decode[map[string]any](e.t, e.want(200, e.do("POST", "/api/sources", map[string]any{
		"name": "机场", "prefix": "A", "url": e.upstream.URL + "/sub?token=linksecret", "enabled": true})))
	id := src["id"].(string)
	e.want(200, e.do("POST", "/api/sources/"+id+"/refresh", nil))
	d := decode[draftReply](e.t, e.want(200, e.do("GET", "/api/draft", nil)))
	d.Config["base"] = map[string]any{"url": e.upstream.URL + "/base.ini", "intervalHours": 0}
	d.Config["lines"] = []any{map[string]any{"id": "l1", "name": "主力", "mode": "auto", "sources": []string{id}}}
	d.Config["defaultLine"] = "l1"
	d.Config["devices"] = []any{map[string]any{"id": "d1", "name": "路由器", "format": "mihomo", "layers": []string{}}}
	saved := decode[draftReply](e.t, e.want(200, e.do("PUT", "/api/draft", d)))
	link := decode[map[string]string](e.t, e.want(200, e.do("GET", "/api/devices/d1/link", nil)))
	e.want(503, e.do("GET", link["path"], nil))
	e.want(200, e.do("POST", "/api/publish", map[string]any{"revision": saved.Revision}))
	return link["path"]
}

func TestSubscription(t *testing.T) {
	e := setup(t)
	e.signIn()
	path := e.publish()
	e.cookie = nil
	e.upstream.Close()
	before := e.hits.Load()

	w := e.want(200, e.do("GET", path, nil))
	if !strings.Contains(w.Body.String(), "A | HK 1") || w.Header().Get("ETag") == "" || w.Header().Get("Profile-Update-Interval") != "12" {
		t.Fatalf("%v\n%s", w.Header(), w.Body)
	}
	if w.Header().Get("Subscription-Userinfo") != "" || w.Header().Get("Cache-Control") != "private, no-cache" {
		t.Fatalf("%v", w.Header())
	}
	e.want(304, e.do("GET", path, nil, func(r *http.Request) { r.Header.Set("If-None-Match", w.Header().Get("ETag")) }))
	if head := e.want(200, e.do("HEAD", path, nil)); head.Body.Len() != 0 {
		t.Fatal("HEAD returned a body")
	}
	e.want(404, e.do("GET", "/s/nope", nil))
	e.want(404, e.do("GET", "/s/", nil))
	if e.hits.Load() != before {
		t.Fatal("a download triggered upstream requests")
	}
	if out, _ := e.st.Output("d1"); !out.FetchedAt.Equal(e.now) {
		t.Fatalf("fetch time not recorded: %v", out.FetchedAt)
	}

	e.signIn()
	fresh := decode[map[string]string](t, e.want(200, e.do("POST", "/api/devices/d1/link", nil)))["path"]
	e.want(404, e.do("GET", path, nil))
	e.want(200, e.do("GET", fresh, nil))

	for _, secret := range []string{"linksecret", "nodesecret", strings.TrimPrefix(path, "/s/"), strings.TrimPrefix(fresh, "/s/"), password} {
		if strings.Contains(e.log.String(), secret) {
			t.Errorf("log contains a secret:\n%s", e.log)
		}
	}
}

func TestDraftConflictAndLineInUse(t *testing.T) {
	e := setup(t)
	e.signIn()
	e.publish()
	d := decode[draftReply](t, e.want(200, e.do("GET", "/api/draft", nil)))
	e.want(200, e.do("PUT", "/api/draft", d))
	w := e.want(409, e.do("PUT", "/api/draft", d))
	if !strings.Contains(w.Body.String(), "别处") {
		t.Fatalf("%s", w.Body)
	}
	d = decode[draftReply](t, e.want(200, e.do("GET", "/api/draft", nil)))
	d.Config["lines"] = []any{}
	w = e.want(400, e.do("PUT", "/api/draft", d))
	if !strings.Contains(w.Body.String(), "默认线路") || !strings.Contains(w.Body.String(), "主力") {
		t.Fatalf("%s", w.Body)
	}
}

func TestPublishedConfigIsNotTheDraft(t *testing.T) {
	e := setup(t)
	e.signIn()
	if p := decode[draftReply](t, e.want(200, e.do("GET", "/api/published", nil))); p.Revision != 0 {
		t.Fatalf("%+v", p)
	}
	e.publish()
	d := decode[draftReply](t, e.want(200, e.do("GET", "/api/draft", nil)))
	d.Config["devices"].([]any)[0].(map[string]any)["name"] = "changed"
	e.want(200, e.do("PUT", "/api/draft", d))
	p := decode[draftReply](t, e.want(200, e.do("GET", "/api/published", nil)))
	if p.Revision != 1 || p.Config["devices"].([]any)[0].(map[string]any)["name"] != "路由器" {
		t.Fatalf("%+v", p)
	}
}

func TestViewDoesNotSendAllRules(t *testing.T) {
	e := setup(t)
	e.signIn()
	e.publish()
	v := decode[struct {
		Sections []map[string]any `json:"sections"`
	}](t, e.want(200, e.do("GET", "/api/view", nil)))
	if len(v.Sections) != 1 || v.Sections[0]["count"] != float64(1) || v.Sections[0]["rules"] != nil {
		t.Fatalf("%v", v)
	}
	id := v.Sections[0]["id"].(string)
	page := decode[struct {
		Total int              `json:"total"`
		Rules []map[string]any `json:"rules"`
	}](t, e.want(200, e.do("GET", "/api/view/rules?section="+strings.ReplaceAll(id, "#", "%23")+"&q=AI.exa", nil)))
	if page.Total != 1 || page.Rules[0]["value"] != "ai.example" {
		t.Fatalf("%+v", page)
	}
	all := decode[struct {
		Total int              `json:"total"`
		Rules []map[string]any `json:"rules"`
	}](t, e.want(200, e.do("GET", "/api/view/rules?category=AI", nil)))
	if all.Total != 1 || all.Rules[0]["section"] != id || all.Rules[0]["own"] != false {
		t.Fatalf("%+v", all)
	}
	fates := decode[[]map[string]any](t, e.want(200, e.do("GET", "/api/view/fates?category=AI", nil)))
	if len(fates) != 1 || fates[0]["count"] != float64(1) {
		t.Fatalf("%+v", fates)
	}
	m := decode[map[string]any](t, e.want(200, e.do("GET", "/api/match?host=x.ai.example", nil)))
	if m["category"] != "AI" {
		t.Fatalf("%v", m)
	}
}

func TestRequestLimits(t *testing.T) {
	e := setup(t)
	e.signIn()
	e.want(400, e.do("PUT", "/api/draft", "{not json"))
	e.want(413, e.do("PUT", "/api/draft", `{"x":"`+strings.Repeat("a", 6<<20)+`"}`))
	e.want(404, e.do("GET", "/api/nope", nil))
}

func TestBackupDownload(t *testing.T) {
	e := setup(t)
	e.signIn()
	e.publish()
	w := e.want(200, e.do("GET", "/api/backup", nil))
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, store.FileName), w.Body.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	if list, err := st.Sources(); err != nil || len(list) != 1 {
		t.Fatalf("%v %v", list, err)
	}
}

func TestPages(t *testing.T) {
	e := setup(t)
	for _, path := range []string{"/", "/traffic"} {
		w := e.want(200, e.do("GET", path, nil))
		if !strings.Contains(w.Body.String(), "app") || w.Header().Get("Content-Security-Policy") == "" || w.Header().Get("Cache-Control") != "no-cache" {
			t.Fatalf("%s: %v %s", path, w.Header(), w.Body)
		}
	}
	if w := e.want(200, e.do("GET", "/assets/app-1.js", nil)); !strings.Contains(w.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("%v", w.Header())
	}
	e.want(404, e.do("GET", "/assets/gone.js", nil))
}

func TestIPv6ClientsAreLimitedByNetwork(t *testing.T) {
	e := setup(t)
	e.signIn()
	for i := range 5 {
		e.ip = fmt.Sprintf("[2001:db8:1:2::%d]", i+1)
		e.want(401, e.login("wrong"))
	}
	e.ip = "[2001:db8:1:2::99]"
	e.want(429, e.login(password))
	e.ip = "[2001:db8:1:3::1]"
	e.want(200, e.login(password))
}

// Importing an exported layer again must not reuse its identifiers.
func TestImportedSectionsGetNewIDs(t *testing.T) {
	e := setup(t)
	e.signIn()
	doc := "version: 1\nsections:\n- {op: add, id: own-1, category: AI, rules: ['DOMAIN,x.example']}\n- {op: move, id: own-1, before: other}\nrules:\n- {op: add, section: own-1, rule: 'DOMAIN,y.example'}\n"
	type reply struct {
		Overlay struct {
			Sections []struct{ ID string }
			Rules    []struct{ Section string }
		}
	}
	first := decode[reply](t, e.want(200, e.do("POST", "/api/overlay/parse", doc)))
	if first.Overlay.Sections[0].ID != "own-1" {
		t.Fatalf("%+v", first)
	}
	d := decode[draftReply](t, e.want(200, e.do("GET", "/api/draft", nil)))
	d.Config["layers"] = []any{map[string]any{"id": "m", "name": "m", "overlay": map[string]any{"sections": []any{map[string]any{"op": "add", "id": "own-1", "category": "AI", "rules": []string{"DOMAIN,x.example"}}}}}}
	e.want(200, e.do("PUT", "/api/draft", d))
	got := decode[reply](t, e.want(200, e.do("POST", "/api/overlay/parse", doc))).Overlay
	if id := got.Sections[0].ID; id == "own-1" || got.Sections[1].ID != id || got.Rules[0].Section != id {
		t.Fatalf("%+v", got)
	}
	// Editing the text of that layer replaces it, so its identifiers stay.
	if got := decode[reply](t, e.want(200, e.do("POST", "/api/overlay/parse?layer=m", doc))).Overlay; got.Sections[0].ID != "own-1" {
		t.Fatalf("%+v", got)
	}
}

func TestOwnNodes(t *testing.T) {
	e := setup(t)
	e.signIn()
	text := "- {name: Home, type: ss, server: h.example.com, port: 1, cipher: aes-128-gcm, password: nodesecret}\n- {name: Bad, type: nope}"
	parsed := decode[service.ParsedNodes](t, e.want(200, e.do("POST", "/api/nodes/parse", map[string]any{"text": text})))
	if len(parsed.Nodes) != 1 || parsed.Nodes[0].Server != "h.example.com" || len(parsed.Skipped) != 1 {
		t.Fatalf("%+v", parsed)
	}
	ids := decode[map[string][]string](t, e.want(200, e.do("POST", "/api/nodes", map[string]any{"text": text, "names": []string{"家里"}})))["ids"]
	list := e.want(200, e.do("GET", "/api/sources", nil)).Body.String()
	if !strings.Contains(list, `"kind":"node"`) || !strings.Contains(list, "家里") || strings.Contains(list, "nodesecret") {
		t.Fatal(list)
	}
	got := decode[map[string]string](t, e.want(200, e.do("GET", "/api/nodes/"+ids[0], nil)))["text"]
	e.want(200, e.do("PUT", "/api/nodes/"+ids[0], map[string]any{"name": "新家", "text": got, "enabled": true}))
	// A node is not a provider, whatever the request claims.
	e.want(404, e.do("PUT", "/api/sources/"+ids[0], map[string]any{"name": "x", "prefix": "x", "kind": ""}))
	e.want(404, e.do("POST", "/api/sources/"+ids[0]+"/import", "proxies: []"))
	e.want(204, e.do("DELETE", "/api/sources/"+ids[0], nil))
	e.want(404, e.do("GET", "/api/nodes/"+ids[0], nil))
	if strings.Contains(e.log.String(), "nodesecret") {
		t.Fatal("secret in log")
	}
}
