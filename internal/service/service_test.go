package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"

	"subhub/internal/core"
	"subhub/internal/model"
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

// web is a fake internet: paths with bodies, and a request counter per path.
type web struct {
	*httptest.Server
	mu    sync.Mutex
	pages map[string]string
	hits  map[string]int
}

func newWeb(t *testing.T) *web {
	w := &web{pages: map[string]string{}, hits: map[string]int{}}
	w.Server = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.hits[r.URL.Path]++
		body, ok := w.pages[r.URL.Path]
		if !ok {
			rw.WriteHeader(http.StatusInternalServerError)
			return
		}
		rw.Header().Set("Subscription-Userinfo", "upload=1; download=2; total=100; expire=0")
		_, _ = rw.Write([]byte(body))
	}))
	t.Cleanup(w.Close)
	return w
}

func (w *web) set(path, body string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if body == "" {
		delete(w.pages, path)
	} else {
		w.pages[path] = body
	}
}

func (w *web) count(path string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.hits[path]
}

func proxies(names ...string) string {
	var b strings.Builder
	b.WriteString("proxies:\n")
	for _, n := range names {
		fmt.Fprintf(&b, "- {name: %q, type: ss, server: a.example.com, port: 1, cipher: aes-128-gcm, password: nodesecret}\n", n)
	}
	return b.String()
}

type env struct {
	*Service
	t    *testing.T
	st   *store.Store
	web  *web
	log  *bytes.Buffer
	now  time.Time
	exe  string
	data string
}

func setup(t *testing.T) *env {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, web: newWeb(t), log: &bytes.Buffer{}, now: time.Now().Truncate(time.Second), exe: exe, data: t.TempDir()}
	if e.st, err = store.Open(e.data); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.st.Close() })
	e.Service = New(Options{Store: e.st, Dir: e.data, Exe: exe, Now: func() time.Time { return e.now }, Log: slog.New(slog.NewTextHandler(e.log, nil))})
	e.web.set("/a", proxies("HK 1", "HK 2", "US 1", "US 2"))
	e.web.set("/b", proxies("JP 1", "JP 2"))
	e.web.set("/base.ini", "ruleset=AI,"+e.web.URL+"/ai.list\nruleset=Rest,[]FINAL\n")
	e.web.set("/ai.list", "DOMAIN-SUFFIX,ai.example\n")
	return e
}

func (e *env) ok(err error) {
	e.t.Helper()
	if err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) source(id string) store.Source {
	e.t.Helper()
	src, err := e.st.Source(id)
	e.ok(err)
	return src
}

func (e *env) addSource(id string) {
	e.t.Helper()
	e.ok(e.SaveSource(context.Background(), store.Source{ID: id, Name: "机场 " + id, Prefix: strings.ToUpper(id), URL: e.web.URL + "/" + id + "?token=linksecret", Enabled: true}))
	e.ok(e.RefreshSource(context.Background(), id))
}

func (e *env) config() model.Config {
	return model.Config{
		Base:        model.Feed{URL: e.web.URL + "/base.ini", IntervalHours: 24},
		Lines:       []model.Line{{ID: "l1", Name: "高质量", Mode: "auto", Sources: []string{"a"}}, {ID: "l2", Name: "大流量", Mode: "auto", Sources: []string{"b"}}},
		DefaultLine: "l1",
		Layers:      []model.Layer{{ID: "mine", Name: "我的规则"}},
		Devices:     []model.Device{{ID: "d1", Name: "路由器", Layers: []string{"mine"}, Format: "mihomo"}},
		Test:        model.TestOptions{URL: "http://t.example.com/204", Interval: 300, Tolerance: 50},
	}
}

func (e *env) save(cfg model.Config) {
	e.t.Helper()
	_, rev, err := e.Draft()
	e.ok(err)
	_, err = e.SaveDraft(context.Background(), cfg, rev)
	e.ok(err)
}

func (e *env) publish(cfg model.Config) {
	e.t.Helper()
	e.save(cfg)
	_, rev, err := e.Draft()
	e.ok(err)
	e.ok(e.Publish(context.Background(), rev))
}

func (e *env) output(device string) store.Output {
	e.t.Helper()
	out, err := e.st.Output(device)
	e.ok(err)
	return out
}

func (e *env) ready() {
	e.t.Helper()
	e.addSource("a")
	e.addSource("b")
	e.publish(e.config())
	if out := e.output("d1"); out.Error != "" || !strings.Contains(string(out.Content), "DOMAIN-SUFFIX,ai.example,AI") {
		e.t.Fatalf("setup failed: %q\n%s", out.Error, out.Content)
	}
}

func TestOutputIdentity(t *testing.T) {
	e := setup(t)
	e.addSource("a")
	e.addSource("b")
	cfg := e.config()
	cfg.Lines[0].Mode = model.ModeFallback
	cfg.Devices = append(cfg.Devices, model.Device{ID: "d2", Name: "手机", Format: "mihomo", Layers: []string{"mine"}})
	e.publish(cfg)
	marker := regexp.MustCompile(`name: subhub-meta-([0-9a-f]{32})\n`)
	id := func(out store.Output) string {
		t.Helper()
		matches := marker.FindAllSubmatch(out.Content, -1)
		if out.Error != "" || len(matches) != 1 {
			t.Fatalf("%s: got %d markers; error %q", out.Device, len(matches), out.Error)
		}
		sum := sha256.Sum256(out.Content)
		if out.ETag != hex.EncodeToString(sum[:16]) {
			t.Fatal("ETag does not describe the marked output")
		}
		return string(matches[0][1])
	}
	a1 := e.output("d1")
	first := id(a1)
	var doc struct {
		Groups []struct {
			Name, Type string
			Hidden     bool
			Proxies    []string
		} `yaml:"proxy-groups"`
		Rules []string
	}
	e.ok(yaml.Unmarshal(a1.Content, &doc))
	g := doc.Groups[len(doc.Groups)-1]
	if g.Name != "subhub-meta-"+first || g.Type != "select" || !g.Hidden || !slices.Equal(g.Proxies, []string{"DIRECT"}) || strings.Contains(strings.Join(doc.Rules, "\n"), g.Name) {
		t.Fatalf("unexpected marker: %+v", g)
	}
	if first == id(e.output("d2")) {
		t.Fatal("devices with the same content share a marker")
	}
	// Simulate republishing identical content from a legacy snapshot.
	legacy, err := e.st.Identity(first)
	e.ok(err)
	for name, node := range legacy.Nodes {
		node.Type = ""
		legacy.Nodes[name] = node
	}
	e.ok(e.st.SaveOutput(a1, legacy))
	e.now = e.now.Add(time.Hour)
	e.ok(e.Regenerate(t.Context()))
	a2 := e.output("d1")
	if first != id(a2) || !bytes.Equal(a1.Content, a2.Content) {
		t.Fatal("rebuilding changed the marker or output")
	}
	upgraded, err := e.st.Identity(first)
	e.ok(err)
	if got := upgraded.Nodes["A | HK 1"].Type; got != "shadowsocks" {
		t.Fatalf("same-content regeneration did not upgrade protocol: %q", got)
	}
	e.now = e.now.Add(time.Hour)
	e.web.set("/a", strings.ReplaceAll(proxies("HK 1", "HK 2", "US 1", "US 2"), "nodesecret", "rotatedsecret"))
	e.ok(e.RefreshSource(t.Context(), "a"))
	a3 := e.output("d1")
	latest := id(a3)
	if latest == first {
		t.Fatal("a change to node parameters alone must change the marker")
	}
	old, err := e.st.Identity(first)
	e.ok(err)
	if old.Device != "d1" || old.DeviceName != "路由器" || old.LatestID != latest || !old.LatestGeneratedAt.Equal(a3.At) || !old.GeneratedAt.Equal(a2.At) {
		t.Fatal("wrong historical identity or latest output")
	}
	if byKey, err := e.st.IdentityByContent("d1", old.ContentKey); err != nil || byKey.ID != first {
		t.Fatalf("cannot find old content: %v", err)
	}
	if old.Groups["AI"].Role != "category" || old.Groups["AI · 默认"].Role != "default" || old.Groups["高质量"].Role != "line" || old.Groups["高质量 · 机场 a"].Role != "fallback" || !slices.Equal(old.Groups["AI · 默认"].Members, []string{"高质量"}) {
		t.Fatalf("lost group roles or edges: %+v", old.Groups)
	}
	if n := old.Nodes["A | HK 1"]; n.Source != "a" || n.SourceName != "机场 a" || n.Name != "HK 1" || n.Own {
		t.Fatalf("lost node source: %+v", n)
	}
	if len(old.Rules) != 2 || old.Rules[0].Type != "DomainSuffix" || old.Rules[0].Payload != "ai.example" || old.Rules[0].Proxy != "AI" || old.Rules[1].Type != "Match" || old.Rules[1].Proxy != "Rest" {
		t.Fatalf("lost ordered rules: %+v", old.Rules)
	}
	token, err := e.st.DeviceToken("d1")
	e.ok(err)
	data, err := json.Marshal(old)
	e.ok(err)
	for _, secret := range []string{token, "linksecret", "nodesecret", "a.example.com", "password", "proxy-groups"} {
		if bytes.Contains(data, []byte(secret)) {
			t.Fatal("snapshot contains credentials or config")
		}
	}
	assertUnchanged := func(reason string) {
		t.Helper()
		got := e.output("d1")
		current, err := e.st.Identity(latest)
		e.ok(err)
		if !strings.Contains(got.Error, reason) || !bytes.Equal(got.Content, a3.Content) || got.ETag != a3.ETag || current.LatestID != latest || !current.GeneratedAt.Equal(a3.At) {
			t.Fatalf("failed update changed output or identity; error %q", got.Error)
		}
	}
	e.now = e.now.Add(time.Hour)
	e.Service.exe = e.data + "/missing-validator"
	e.web.set("/a", proxies("HK 1", "HK 2", "HK 3"))
	e.ok(e.RefreshSource(t.Context(), "a"))
	assertUnchanged("校验")
	e.Service.exe = e.exe
	src := e.source("a")
	src.Prefix = "subhub-meta-conflict"
	e.ok(e.SaveSource(t.Context(), src))
	assertUnchanged("subhub-meta-")
}

func TestFailedRefreshKeepsTheCache(t *testing.T) {
	e := setup(t)
	e.ready()
	before := e.source("a")
	out := e.output("d1")
	for name, page := range map[string]string{"server error": "", "login page": "<html>login</html>", "no valid node": "proxies: [{name: x, type: nope}]"} {
		e.web.set("/a", page)
		if err := e.RefreshSource(context.Background(), "a"); err == nil {
			t.Fatalf("%s: accepted", name)
		}
		src := e.source("a")
		if src.Current != before.Current || src.LastError == "" || !src.LastSuccess.Equal(before.LastSuccess) {
			t.Fatalf("%s: %+v", name, src)
		}
		if strings.Contains(src.LastError, "linksecret") {
			t.Fatalf("%s: link in error: %s", name, src.LastError)
		}
	}
	if got := e.output("d1"); !bytes.Equal(got.Content, out.Content) {
		t.Fatal("output changed")
	}
	if strings.Contains(e.log.String(), "linksecret") || strings.Contains(e.log.String(), "nodesecret") {
		t.Fatalf("secret in log:\n%s", e.log)
	}
}

func TestSuddenLossOfNodesWaitsForConfirmation(t *testing.T) {
	e := setup(t)
	e.ready()
	before := e.source("a")

	e.web.set("/a", proxies("HK 1", "HK 2")) // exactly half is still accepted
	e.ok(e.RefreshSource(context.Background(), "a"))
	half := e.source("a")
	if half.Pending != 0 || half.Current == before.Current {
		t.Fatalf("%+v", half)
	}
	e.ok(e.UseSnapshot(context.Background(), "a", before.Current)) // roll back

	e.web.set("/a", proxies("HK 1"))
	e.ok(e.RefreshSource(context.Background(), "a"))
	src := e.source("a")
	if src.Current != before.Current || src.Pending == 0 {
		t.Fatalf("%+v", src)
	}
	if !strings.Contains(string(e.output("d1").Content), "A | US 2") {
		t.Fatal("pending nodes reached the output")
	}
	e.ok(e.UseSnapshot(context.Background(), "a", src.Pending))
	if strings.Contains(string(e.output("d1").Content), "A | US 2") {
		t.Fatal("confirmed nodes did not reach the output")
	}
}

func TestImportUsesTheSameChecks(t *testing.T) {
	e := setup(t)
	e.ok(e.SaveSource(context.Background(), store.Source{ID: "m", Name: "手动", Prefix: "M", Enabled: true}))
	if err := e.RefreshSource(context.Background(), "m"); err == nil {
		t.Fatal("refresh without a link must fail")
	}
	if err := e.ImportSource(context.Background(), "m", []byte("<html></html>")); err == nil {
		t.Fatal("web page imported")
	}
	e.ok(e.ImportSource(context.Background(), "m", []byte(proxies("X"))))
	if e.source("m").Current == 0 {
		t.Fatal("import not used")
	}
}

// Changing how nodes are named or filtered needs no new download.
func TestSourceSettingsApplyWithoutRefresh(t *testing.T) {
	e := setup(t)
	e.ready()
	hits := e.web.count("/a")
	src := e.source("a")
	src.Prefix, src.Exclude = "New", []string{"US"}
	e.ok(e.SaveSource(context.Background(), src))
	got := string(e.output("d1").Content)
	if !strings.Contains(got, "New | HK 1") || strings.Contains(got, "US 1") || e.web.count("/a") != hits {
		t.Fatalf("output not updated from the cache:\n%s", got)
	}
}

func TestSourceValidation(t *testing.T) {
	e := setup(t)
	e.addSource("a")
	for name, src := range map[string]store.Source{
		"empty name":     {ID: "x", Prefix: "X"},
		"empty prefix":   {ID: "x", Name: "x"},
		"prefix with |":  {ID: "x", Name: "x", Prefix: "a|b"},
		"same prefix":    {ID: "x", Name: "x", Prefix: "A"},
		"same name":      {ID: "x", Name: "机场 a", Prefix: "X"},
		"bad link":       {ID: "x", Name: "x", Prefix: "X", URL: "ftp://x"},
		"bad interval":   {ID: "x", Name: "x", Prefix: "X", IntervalHours: -1},
		"missing an id":  {Name: "x", Prefix: "X"},
		"newline prefix": {ID: "x", Name: "x", Prefix: "a\nb"},
	} {
		if err := e.SaveSource(context.Background(), src); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestOneBrokenRuleFileKeepsTheWholeBase(t *testing.T) {
	e := setup(t)
	e.ready()
	url := e.web.URL + "/base.ini"
	before, err := e.st.Feed(url)
	e.ok(err)
	e.web.set("/base.ini", "ruleset=AI,"+e.web.URL+"/ai.list\nruleset=New,"+e.web.URL+"/gone.list\nruleset=Rest,[]FINAL\n")
	e.web.set("/ai.list", "DOMAIN-SUFFIX,changed.example\n")
	if err := e.RefreshFeed(context.Background(), url); err == nil || !strings.Contains(err.Error(), "gone.list") {
		t.Fatalf("err = %v", err)
	}
	after, err := e.st.Feed(url)
	e.ok(err)
	if after.Current != before.Current || after.LastError == "" {
		t.Fatalf("%+v", after)
	}

	e.web.set("/gone.list", "<html>rate limited</html>")
	if err := e.RefreshFeed(context.Background(), url); err == nil {
		t.Fatal("web page accepted as a rule file")
	}
	e.web.set("/gone.list", "DOMAIN,new.example\n")
	e.ok(e.RefreshFeed(context.Background(), url))
	got := string(e.output("d1").Content)
	if !strings.Contains(got, "changed.example") || !strings.Contains(got, "DOMAIN,new.example,New") {
		t.Fatalf("update not published:\n%s", got)
	}
}

func TestDraftDoesNotReachDevices(t *testing.T) {
	e := setup(t)
	e.ready()
	cfg := e.config()
	cfg.Layers[0].Overlay.Categories = []model.CategoryOp{{Op: "set", Name: "AI", Target: &model.Target{Kind: "direct"}}}
	e.save(cfg)
	before := e.output("d1")
	e.web.set("/a", proxies("HK 1", "HK 2", "HK 3", "HK 4"))
	e.ok(e.RefreshSource(context.Background(), "a")) // regenerates from the published config
	got := e.output("d1")
	if bytes.Equal(got.Content, before.Content) || !strings.Contains(string(got.Content), "HK 4") {
		t.Fatal("refresh did not regenerate")
	}
	aiDefault := func(o store.Output) string {
		_, rest, _ := strings.Cut(string(o.Content), "name: AI · 默认")
		return rest[:min(len(rest), 80)]
	}
	if !strings.Contains(aiDefault(got), "高质量") {
		t.Fatalf("draft leaked: %s", aiDefault(got))
	}
	st, err := e.Status()
	e.ok(err)
	if !st.Dirty {
		t.Fatal("draft not reported as unpublished")
	}

	_, rev, _ := e.Draft()
	e.ok(e.Publish(context.Background(), rev))
	if got := e.output("d1"); !strings.Contains(aiDefault(got), "DIRECT") {
		t.Fatalf("not published: %s", aiDefault(got))
	}
	if st, _ = e.Status(); st.Dirty {
		t.Fatal("still dirty after publishing")
	}
}

func TestDevicesFailIndependently(t *testing.T) {
	e := setup(t)
	e.ready()
	before := e.output("d1")
	cfg := e.config()
	cfg.Layers = append(cfg.Layers, model.Layer{ID: "bulk", Name: "bulk", Overlay: model.Overlay{Categories: []model.CategoryOp{{Op: "set", Name: "AI", Target: &model.Target{Kind: "line", Line: "l2"}}}}})
	cfg.Lines[1].Regions = []string{"KR"} // no node matches
	cfg.Devices[0].Layers = []string{"mine", "bulk"}
	cfg.Devices = append(cfg.Devices, model.Device{ID: "d2", Name: "手机", Layers: []string{"mine"}, Format: "mihomo"})
	e.publish(cfg)
	d1, d2 := e.output("d1"), e.output("d2")
	if !bytes.Equal(d1.Content, before.Content) || d1.ETag != before.ETag || !strings.Contains(d1.Error, "大流量") {
		t.Fatalf("d1 must keep its content and name the line: %q", d1.Error)
	}
	if d2.Error != "" || len(d2.Content) == 0 {
		t.Fatalf("d2 = %q", d2.Error)
	}
}

func TestDisabledSourceIsRemovedOrBlocks(t *testing.T) {
	e := setup(t)
	e.ready()
	before := e.output("d1")
	src := e.source("a")
	src.Enabled = false
	e.ok(e.SaveSource(context.Background(), src))
	got := e.output("d1")
	if !bytes.Equal(got.Content, before.Content) || !strings.Contains(got.Error, "高质量") {
		t.Fatalf("an empty line must not be replaced by another one: %q", got.Error)
	}
}

func TestSaveDraftChecks(t *testing.T) {
	e := setup(t)
	e.ready()
	_, rev, _ := e.Draft()
	if _, err := e.SaveDraft(context.Background(), e.config(), rev-1); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("stale draft: %v", err)
	}
	inUse := e.config()
	inUse.Layers[0].Overlay.Categories = []model.CategoryOp{{Op: "set", Name: "AI", Target: &model.Target{Kind: "line", Line: "l2"}}}
	e.save(inUse)
	_, rev, _ = e.Draft()
	inUse.Lines = inUse.Lines[:1]
	if _, err := e.SaveDraft(context.Background(), inUse, rev); err == nil || !strings.Contains(err.Error(), "大流量") || !strings.Contains(err.Error(), "AI") {
		t.Fatalf("deleting a used line: %v", err)
	}
	for name, change := range map[string]func(*model.Config){
		"same line name": func(c *model.Config) { c.Lines[1].Name = "高质量" },
		"reserved name":  func(c *model.Config) { c.Lines[1].Name = "DIRECT" },
		"marker prefix":  func(c *model.Config) { c.Lines[1].Name = "subhub-meta-example" },
		"bad mode":       func(c *model.Config) { c.Lines[1].Mode = "x" },
		"bad pattern":    func(c *model.Config) { c.Lines[1].Include = "(" },
		"bad overlay":    func(c *model.Config) { c.Layers[0].Overlay.Rules = []model.RuleOp{{Op: "add"}} },
		"unusable rule": func(c *model.Config) {
			c.Layers[0].Overlay.Rules = []model.RuleOp{{Op: "add", Section: "x", Rule: "IP-CIDR,nope"}}
		},
		"unusable own rule": func(c *model.Config) {
			c.Layers[0].Overlay.Sections = []model.SectionOp{{Op: "add", ID: "own:1", Category: "AI", Rules: []string{"URL-REGEX,x"}}}
		},
		"bad base link":      func(c *model.Config) { c.Base.URL = "nope" },
		"unnamed device":     func(c *model.Config) { c.Devices[0].Name = "" },
		"unknown format":     func(c *model.Config) { c.Devices[0].Format = "surge" },
		"same device id":     func(c *model.Config) { c.Devices = append(c.Devices, c.Devices[0]) },
		"bad test options":   func(c *model.Config) { c.Test.Interval = 0 },
		"default line gone":  func(c *model.Config) { c.DefaultLine = "zz" },
		"same id for layers": func(c *model.Config) { c.Layers = append(c.Layers, c.Layers[0]) },
	} {
		cfg := e.config()
		change(&cfg)
		if _, err := e.SaveDraft(context.Background(), cfg, rev); err == nil || errors.Is(err, store.ErrConflict) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRollback(t *testing.T) {
	e := setup(t)
	e.ready()
	first, err := e.st.History()
	e.ok(err)
	before := e.output("d1")
	cfg := e.config()
	cfg.DefaultLine = "l2"
	e.publish(cfg)
	if bytes.Equal(e.output("d1").Content, before.Content) {
		t.Fatal("publish had no effect")
	}
	e.ok(e.Rollback(context.Background(), first[0].Version))
	if !bytes.Equal(e.output("d1").Content, before.Content) {
		t.Fatal("rollback did not restore the output")
	}
	if draft, _, _ := e.Draft(); draft.DefaultLine != "l1" {
		t.Fatal("the draft must follow the rollback")
	}
}

func TestLayerFeedsAndPageSections(t *testing.T) {
	e := setup(t)
	e.addSource("a")
	e.addSource("b")
	e.web.set("/over.yaml", "version: 1\ncategories: [{op: set, name: AI, target: 'line:大流量'}]\nsections: [{op: add, id: extra, category: AI, url: '"+e.web.URL+"/extra.list'}]\n")
	e.web.set("/extra.list", "DOMAIN,extra.example\n")
	e.web.set("/page.list", "DOMAIN,page.example\n")
	cfg := e.config()
	cfg.Layers = append(cfg.Layers, model.Layer{ID: "remote", Name: "remote", Feed: &model.Feed{URL: e.web.URL + "/over.yaml"}})
	cfg.Layers[0].Overlay.Sections = []model.SectionOp{{Op: "add", ID: "own:1", Category: "Rest", URL: e.web.URL + "/page.list"}}
	cfg.Devices[0].Layers = []string{"mine", "remote"}
	e.publish(cfg)
	out := e.output("d1")
	for _, want := range []string{"DOMAIN,extra.example,AI", "DOMAIN,page.example,Rest", "B | JP 1"} {
		if !strings.Contains(string(out.Content), want) {
			t.Errorf("missing %q (error %q)", want, out.Error)
		}
	}
	o, err := e.SubscribedOverlay("remote")
	if err != nil || len(o.Sections) != 1 || o.Categories[0].Target.Line != cfg.Lines[1].ID {
		t.Fatalf("%+v %v", o, err)
	}
	if _, err := e.SubscribedOverlay("mine"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a layer kept on the page is not subscribed: %v", err)
	}
	// Renaming the line breaks the document's reference and must not reroute.
	cfg.Lines[1].Name = "便宜"
	e.publish(cfg)
	if got := e.output("d1"); !bytes.Equal(got.Content, out.Content) || !strings.Contains(got.Error, "大流量") {
		t.Fatalf("error = %q", got.Error)
	}
}

func TestSchedule(t *testing.T) {
	e := setup(t)
	e.ready() // sources are manual, the base updates every 24 hours
	src := e.source("b")
	src.IntervalHours = 12
	e.ok(e.SaveSource(context.Background(), src))
	a, b, base := e.web.count("/a"), e.web.count("/b"), e.web.count("/base.ini")
	expect := func(step string, wantB, wantBase int) {
		t.Helper()
		e.Tick(context.Background())
		if e.web.count("/a") != a {
			t.Fatalf("%s: a manual source was updated", step)
		}
		if got := e.web.count("/b") - b; got != wantB {
			t.Fatalf("%s: b updated %d times, want %d", step, got, wantB)
		}
		if got := e.web.count("/base.ini") - base; got != wantBase {
			t.Fatalf("%s: base updated %d times, want %d", step, got, wantBase)
		}
	}
	expect("right away", 0, 0)
	e.now = e.now.Add(12 * time.Hour)
	expect("after 12 hours", 1, 0)
	e.now = e.now.Add(100 * time.Hour) // the service was down for days
	expect("after a long pause", 2, 1)
	expect("again", 2, 1)
	e.web.set("/b", "")
	e.now = e.now.Add(12 * time.Hour)
	expect("failing", 3, 1)
	e.now = e.now.Add(time.Minute)
	expect("no retry storm", 3, 1)
	e.now = e.now.Add(time.Hour)
	expect("retry after an hour", 4, 1)
}

// Concurrent refreshes and publishes must end with the newest state.
func TestConcurrentChanges(t *testing.T) {
	e := setup(t)
	e.ready()
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() { _ = e.RefreshSource(context.Background(), "a") })
		wg.Go(func() { _ = e.Regenerate(context.Background()) })
	}
	cfg := e.config()
	cfg.DefaultLine = "l2"
	e.publish(cfg)
	wg.Wait()
	out := e.output("d1")
	_, version, err := e.st.Published()
	e.ok(err)
	if out.ConfigVersion != version || !strings.Contains(string(out.Content), "B | JP 1") || strings.Contains(string(out.Content), "A | HK 1") {
		t.Fatalf("version %d, want %d\n%s", out.ConfigVersion, version, out.Content)
	}
}

func TestMissingGeodataIsNotedAndKept(t *testing.T) {
	e := setup(t)
	e.web.set("/base.ini", "ruleset=AI,"+e.web.URL+"/ai.list\nruleset=CN,[]GEOIP,CN\nruleset=Rest,[]FINAL\n")
	e.addSource("a")
	e.addSource("b")
	e.publish(e.config())
	out := e.output("d1")
	if out.Error != "" || !strings.Contains(string(out.Content), "GEOIP,CN,CN") || len(out.Notes) == 0 {
		t.Fatalf("error %q notes %v", out.Error, out.Notes)
	}
	match := regexp.MustCompile(`name: subhub-meta-([0-9a-f]{32})\n`).FindSubmatch(out.Content)
	if match == nil {
		t.Fatal("missing marker with GEO rules")
	}
	snapshot, err := e.st.Identity(string(match[1]))
	e.ok(err)
	if len(snapshot.Rules) != 3 || snapshot.Rules[1].Type != "GeoIP" || snapshot.Rules[1].Payload != "cn" {
		t.Fatalf("snapshot lacks unvalidated GEO rule: %+v", snapshot.Rules)
	}
}

func TestNewBaseCategoryIsFlaggedUntilSeen(t *testing.T) {
	e := setup(t)
	e.ready()
	e.web.set("/base.ini", "ruleset=AI,"+e.web.URL+"/ai.list\nruleset=Fresh,"+e.web.URL+"/ai.list\nruleset=Rest,[]FINAL\n")
	e.ok(e.RefreshFeed(context.Background(), e.web.URL+"/base.ini"))
	v, err := e.View([]string{"mine"})
	e.ok(err)
	flagged := ""
	for _, c := range v.Categories {
		if c.IsNew {
			flagged += c.Name
		}
	}
	if flagged != "Fresh" {
		t.Fatalf("flagged %q", flagged)
	}
}

func TestSummary(t *testing.T) {
	e := setup(t)
	e.ready()
	cfg := e.config()
	cfg.Layers[0].Overlay = model.Overlay{
		Categories: []model.CategoryOp{{Op: "set", Name: "AI", Target: &model.Target{Kind: "line", Line: "l2"}}},
		Rules:      []model.RuleOp{{Op: "add", Section: e.web.URL + "/ai.list#1", Rule: "DOMAIN,x.example"}},
	}
	e.save(cfg)
	sum, err := e.Summary()
	e.ok(err)
	if len(sum) != 1 {
		t.Fatalf("%+v", sum)
	}
	d := sum[0]
	if len(d.Targets) != 1 || d.Targets[0] != (TargetChange{Category: "AI", From: "高质量", To: "大流量"}) || d.RulesAdded != 1 || d.RulesRemoved != 0 || d.NodesAdded != 2 || d.NodesRemoved != 0 {
		t.Fatalf("%+v", d)
	}
}

// One unreadable cache must neither stop other lines nor its own next update.
func TestUnreadableCache(t *testing.T) {
	e := setup(t)
	e.ready()
	if _, err := e.st.AddSnapshot("a", store.Snapshot{Raw: []byte("proxies: [{name: x, type: nope}]"), Nodes: 1, At: e.now}, true); err != nil {
		t.Fatal(err)
	}
	cfg := e.config()
	cfg.DefaultLine = "l2"
	e.publish(cfg)
	if out := e.output("d1"); out.Error != "" || !strings.Contains(strings.Join(out.Notes, ""), "机场 a") {
		t.Fatalf("error %q notes %v", out.Error, out.Notes)
	}
	e.ok(e.RefreshSource(context.Background(), "a"))
	if e.source("a").Pending != 0 {
		t.Fatal("must be used like a first download")
	}
}

func TestRepeatedPlaceholderIsStoredOnce(t *testing.T) {
	e := setup(t)
	e.ready()
	e.web.set("/a", proxies("HK 1"))
	for range 4 {
		e.ok(e.RefreshSource(context.Background(), "a"))
	}
	snaps, err := e.st.Snapshots("a")
	e.ok(err)
	if len(snaps) != 2 {
		t.Fatalf("%d snapshots", len(snaps))
	}
}

func TestLinkChangedDuringUpdate(t *testing.T) {
	e := setup(t)
	e.ready()
	before := e.source("a")
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		src := e.source("a")
		src.URL = e.web.URL + "/b"
		e.ok(e.SaveSource(context.Background(), src))
		_, _ = w.Write([]byte(proxies("OLD 1", "OLD 2", "OLD 3")))
	}))
	defer slow.Close()
	src := before
	src.URL = slow.URL
	e.ok(e.SaveSource(context.Background(), src))
	if err := e.RefreshSource(context.Background(), "a"); err == nil || e.source("a").Current != before.Current {
		t.Fatalf("content of the old link was used: %v", err)
	}
}

func TestAcknowledgingNewCategories(t *testing.T) {
	e := setup(t)
	e.ready()
	cfg, _, err := e.Draft()
	e.ok(err)
	cfg.KnownCategories = []string{"AI"}
	e.save(cfg)
	if got, _, _ := e.Draft(); len(got.KnownCategories) != 1 {
		t.Fatalf("%v", got.KnownCategories)
	}
}
