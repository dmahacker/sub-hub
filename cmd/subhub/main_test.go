package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"subhub/internal/httpapi"
	"subhub/internal/identity"
	"subhub/internal/stats"
	"subhub/internal/store"
)

func TestBackupNeedsAnExistingDatabase(t *testing.T) {
	dir := t.TempDir()
	if err := run([]string{"backup", "-data", filepath.Join(dir, "typo"), filepath.Join(dir, "b.db")}); err == nil {
		t.Fatal("an empty backup was reported as success")
	}
	if files, _ := os.ReadDir(dir); len(files) != 0 {
		t.Fatalf("created %v", files)
	}
}

type hubClient struct {
	t      *testing.T
	url    string
	client *http.Client
}

func (h hubClient) request(method, path, body string, want int) []byte {
	h.t.Helper()
	req, err := http.NewRequest(method, h.url+path, strings.NewReader(body))
	if err != nil {
		h.t.Fatal(err)
	}
	req.Header.Set("Origin", h.url)
	resp, err := h.client.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != want {
		h.t.Fatalf("%s: status %d, want %d, read error: %v", method, resp.StatusCode, want, err)
	}
	return data
}

func (h hubClient) waitInstance(timeout time.Duration, ready func(stats.InstanceStatus) bool) stats.InstanceStatus {
	h.t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		var list struct{ Instances []stats.InstanceStatus }
		data := h.request("GET", "/api/stats/instances", "", 200)
		if err := json.Unmarshal(data, &list); err != nil || len(list.Instances) != 1 {
			h.t.Fatalf("want one instance: %v", err)
		}
		in := list.Instances[0]
		if ready(in) {
			return in
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("instance timed out: %s, identity %s/%s, last sample %v", in.Status, in.Identity.State, in.Identity.Config, in.LastSample)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func seedHub(t *testing.T, dir string) string {
	t.Helper()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := httpapi.SetPassword(st, "admin", "local password"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"A", "B"} {
		out := store.Output{Device: "router", Content: []byte("subscription-" + id), At: time.Now()}
		meta := identity.Output{ID: id, ContentKey: id, Device: out.Device, DeviceName: "Home",
			Nodes: map[string]identity.Node{"shared": {Name: "node", Type: "shadowsocks", SourceName: "provider-" + id}}}
		if err := st.SaveOutput(out, meta); err != nil {
			t.Fatal(err)
		}
	}
	token, err := st.DeviceToken("router")
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func startHub(t *testing.T, dir string) (hubClient, string, func()) {
	t.Helper()
	token := seedHub(t, dir)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := serveHTTP(ctx, dir, ln, nil); err != nil {
			t.Errorf("serve: %v", err)
		}
	}()
	stop := func() {
		cancel()
		select {
		case <-done:
		case <-time.After(12 * time.Second):
			t.Fatal("serve did not shut down")
		}
	}
	t.Cleanup(stop)
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	h := hubClient{t, "http://" + ln.Addr().String(), &http.Client{Jar: jar, Timeout: 5 * time.Second}}
	h.request("POST", "/api/login", `{"username":"admin","password":"local password"}`, 200)
	return h, token, stop
}

func TestServeWithoutStats(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "traffic.db"), 0o700); err != nil {
		t.Fatal(err)
	}
	h, token, _ := startHub(t, dir)
	h.request("GET", "/api/stats/instances", "", 503)
	h.request("POST", "/api/stats/query", "{}", 503)
	h.request("GET", "/api/status", "", 200)
	if string(h.request("GET", "/s/"+token, "", 200)) != "subscription-B" {
		t.Fatal("cached subscription unavailable")
	}
}

func TestServeStatsListenerFailure(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := serveHTTP(ctx, t.TempDir(), ln, nil); !errors.Is(err, net.ErrClosed) || ctx.Err() != nil {
		t.Fatalf("listener failure did not stop background work: %v, context: %v", err, ctx.Err())
	}
}

const baseline = `{"uploadTotal":10,"downloadTotal":2,"connections":[]}`

type testController struct {
	address string
	useB    atomic.Bool
	streams atomic.Int32
	frames  chan string
}

func newTestController(t *testing.T, preflight bool) *testController {
	t.Helper()
	c := &testController{frames: make(chan string)}
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/proxies":
			id := "A"
			if c.useB.Load() {
				id = "B"
			}
			_, _ = fmt.Fprintf(w, `{"proxies":{"subhub-meta-%s":{"type":"Selector","hidden":true,"all":["DIRECT"]},"shared":{"type":"Shadowsocks"}}}`, id)
		case "/rules":
			_, _ = io.WriteString(w, `{"rules":[]}`)
		case "/connections":
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer conn.CloseNow()
			ctx := conn.CloseRead(r.Context())
			probe := c.streams.Add(1) == 1 && preflight
			frame := baseline
			ticker := time.NewTicker(4 * time.Second)
			defer ticker.Stop()
			for {
				if conn.Write(ctx, websocket.MessageText, []byte(frame)) != nil || probe {
					return
				}
				select {
				case frame = <-c.frames:
				case <-ticker.C:
				case <-ctx.Done():
					return
				}
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(controller.Close)
	c.address = "ws" + strings.TrimPrefix(controller.URL, "http")
	return c
}

func (c *testController) send(h hubClient, frame string) {
	h.t.Helper()
	before := time.Now()
	select {
	case c.frames <- frame:
	case <-time.After(3 * time.Second):
		h.t.Fatal("collector not connected")
	}
	h.waitInstance(3*time.Second, func(in stats.InstanceStatus) bool {
		return in.LastSample != nil && in.LastSample.After(before)
	})
}

func TestServeStatsShutdownFlush(t *testing.T) {
	dir := t.TempDir()
	controller := newTestController(t, false)
	db, err := stats.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.CreateInstance(t.Context(), "home", controller.address, "test-secret", true)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	h, _, stop := startHub(t, dir)
	first := h.waitInstance(3*time.Second, func(in stats.InstanceStatus) bool {
		return in.Status == "collecting" && in.Identity.State == "old" && in.Identity.Config == "A" && in.LastSample != nil
	})
	controller.send(h, `{"uploadTotal":17,"downloadTotal":2,"connections":[]}`)
	stop()
	db, err = stats.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	from := first.LastSample.Truncate(time.Minute)
	result, err := db.Query(t.Context(), stats.Query{From: from, To: from.Add(2 * time.Minute), Timezone: "UTC", GroupBy: "instance"}, time.Now())
	if err != nil || result.Summary.Total.Upload != 7 {
		t.Fatalf("missing final collector flush: %+v, %v", result.Summary, err)
	}
}
