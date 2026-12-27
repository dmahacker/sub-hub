package stats

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestControllerNormalizeAddress(t *testing.T) {
	for input, want := range map[string]string{
		"WS://Router.LAN.:09090/":    "ws://router.lan:9090",
		"wss://192.168.1.1:443":      "wss://192.168.1.1:443",
		"wss://[2001:0DB8::1]:9090":  "wss://[2001:db8::1]:9090",
		"ws://[::ffff:127.0.0.1]:80": "ws://127.0.0.1:80",
	} {
		got, err := NormalizeAddress(input)
		if err != nil || got != want {
			t.Errorf("NormalizeAddress(%q) = %q, %v; want %q", input, got, err, want)
		}
	}
	for _, input := range []string{
		"", "router:9090", "http://router:9090", "https://router:9090", "ws://router", "ws://:9090",
		"ws://router:0", "ws://router:65536", "ws://router:x", "ws://bad host:1", "ws://[router]:1",
		"ws://::1:9090", "ws://user:private@router:9090", "ws://@router:1", "ws://router:1?token=private",
		"ws://router:1?", "ws://router:1#", "ws://router:1/#private", "ws://router:1/connections",
		"ws://router:1//", "ws://router:1/%2f", "ws://router:1/../", "ws://router:1\n",
	} {
		if c, err := NewClient(input, "private"); c != nil || err != ErrInvalidAddress {
			t.Errorf("expected sanitized invalid address error for %q; got %v", input, err)
		}
	}
}

func controllerClient(t *testing.T, serverURL, secret string) *Client {
	t.Helper()
	c, err := NewClient("ws"+strings.TrimPrefix(serverURL, "http"), secret)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

const controllerFrame = `{"uploadTotal":1,"downloadTotal":2,"connections":[]}`

func controllerSocket(t *testing.T, w http.ResponseWriter, r *http.Request, frames ...[]byte) {
	t.Helper()
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		t.Error(err)
		return
	}
	defer conn.CloseNow()
	for _, frame := range frames {
		if err := conn.Write(r.Context(), websocket.MessageText, frame); err != nil {
			return // Test may have closed after the first frame.
		}
	}
}

func TestControllerReadOnly(t *testing.T) {
	var mu sync.Mutex
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer private" {
			t.Error("expected authenticated GET")
		}
		mu.Lock()
		requests = append(requests, r.RequestURI)
		count := len(requests)
		mu.Unlock()
		switch r.RequestURI {
		case "/connections?interval=2000":
			if count == 1 {
				controllerSocket(t, w, r, []byte(controllerFrame), []byte(`{"invalid":"private"}`))
				return
			}
			controllerSocket(t, w, r, []byte(controllerFrame), []byte(controllerFrame))
		case "/proxies":
			if count == 6 {
				io.WriteString(w, `{"proxies":{"subhub-meta-id":{"type":"Selector","all":["DIRECT"],"hidden":true,"now":"B","history":[1]}}}`)
			} else {
				io.WriteString(w, `{"proxies":{"subhub-meta-id":{"type":"Selector","all":["DIRECT"],"hidden":true,"now":"A"}}}`)
			}
		case "/rules":
			io.WriteString(w, `{"rules":[{"type":"Domain","payload":"a.test","proxy":"DIRECT","extra":{"disabled":true,"hitCount":5}}]}`)
		default:
			t.Error("unexpected request")
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	c := controllerClient(t, server.URL, "private")
	if c.http.Transport.(*http.Transport).Proxy != nil {
		t.Fatal("transport must not consult a proxy")
	}
	ctx := t.Context()
	if err := c.Test(ctx); err != nil {
		t.Fatalf("one-frame test: %v", err)
	}
	stop := errors.New("stop sampling")
	seen := 0
	start := time.Now()
	err := c.Stream(ctx, func(frame Frame) error {
		if frame.At.Before(start) || frame.At.After(time.Now()) || frame.total != (Bytes{1, 2}) {
			t.Fatal("expected decoded frame with local receive time")
		}
		seen++
		if seen == 2 {
			return stop
		}
		return nil
	})
	if err != stop || seen != 2 {
		t.Fatalf("Stream = %v, seen %d", err, seen)
	}
	p, r, err := c.Inspect(ctx, false)
	if err != nil || p.Proxies["subhub-meta-id"].Type != "Selector" || r.Rules != nil {
		t.Fatalf("partial inspection: %v", err)
	}
	p, r, err = c.Inspect(ctx, true)
	info := p.Proxies["subhub-meta-id"]
	if err != nil || !info.Hidden || !slices.Equal(info.All, []string{"DIRECT"}) || len(r.Rules) != 1 {
		t.Fatalf("full inspection: %v", err)
	}
	rule := r.Rules[0]
	if rule.Type != "Domain" || rule.Payload != "a.test" || rule.Proxy != "DIRECT" || !rule.Extra.Disabled {
		t.Fatal("rule structure lost")
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(requests, []string{"/connections?interval=2000", "/connections?interval=2000", "/proxies", "/proxies", "/rules", "/proxies"}) {
		t.Fatalf("unexpected requests: %q", requests)
	}
}

func TestControllerInspection(t *testing.T) {
	const before = `{"proxies":{"subhub-meta-a":{"type":"Selector","all":["A","B"]},"A":{"type":"Vmess"}}}`
	for _, tc := range []struct {
		name, first, rules, last string
		want                     error
	}{
		{"empty", `{"proxies":{}}`, `{"rules":[]}`, `{"proxies":{}}`, nil},
		{"absent proxies", `{}`, "", "", ErrIncompatible},
		{"null proxies", `{"proxies":null}`, "", "", ErrIncompatible},
		{"invalid node", `{"proxies":{"A":null}}`, "", "", ErrIncompatible},
		{"absent rules", before, `{}`, before, ErrIncompatible},
		{"null rules", before, `{"rules":null}`, before, ErrIncompatible},
		{"invalid rule", before, `{"rules":[{}]}`, before, ErrIncompatible},
		{"trailing data", before, `{"rules":[]} private`, before, ErrIncompatible},
		{"missing second view", before, `{"rules":[]}`, `{}`, ErrIncompatible},
		{"marker", before, `{"rules":[]}`, strings.Replace(before, "meta-a", "meta-b", 1), ErrInconsistent},
		{"type", before, `{"rules":[]}`, strings.Replace(before, "Vmess", "Direct", 1), ErrInconsistent},
		{"members", before, `{"rules":[]}`, strings.Replace(before, `"A","B"`, `"B","A"`, 1), ErrInconsistent},
		{"hidden", before, `{"rules":[]}`, strings.Replace(before, `"all"`, `"hidden":true,"all"`, 1), ErrInconsistent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var index atomic.Int32
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if _, ok := r.Header["Authorization"]; ok {
					t.Error("empty secret sent")
				}
				io.WriteString(w, []string{tc.first, tc.rules, tc.last}[index.Add(1)-1])
			}))
			defer s.Close()
			p, r, err := controllerClient(t, s.URL, "").Inspect(t.Context(), true)
			if err != tc.want || (err == nil) != (p.Proxies != nil) || (err == nil) != (r.Rules != nil) {
				t.Fatalf("Inspect = %v, want %v and views only on success", err, tc.want)
			}
		})
	}
}

func TestControllerStatusAndRedirects(t *testing.T) {
	for status, want := range map[int]error{401: ErrUnauthorized, 403: ErrUnauthorized, 302: ErrIncompatible, 500: ErrOffline} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/other" {
					t.Error("followed redirect")
				}
				w.Header().Set("Location", "/other")
				http.Error(w, "private", status)
			}))
			defer s.Close()
			c := controllerClient(t, s.URL, "private")
			_, _, err := c.Inspect(t.Context(), false)
			if ws := c.Test(t.Context()); ws != want || err != want {
				t.Fatalf("HTTP: %v, WS: %v, want %v", err, ws, want)
			}
		})
	}
}

func TestControllerRejectsUntrustedTLS(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("sent request over untrusted TLS")
	}))
	defer s.Close()
	c := controllerClient(t, s.URL, "private")
	_, _, err := c.Inspect(t.Context(), false)
	if ws := c.Test(t.Context()); err != ErrOffline || ws != ErrOffline {
		t.Fatalf("HTTP: %v, WS: %v", err, ws)
	}
}

func TestControllerLimits(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/connections" {
			frame := bytes.Repeat([]byte(" "), 16<<20+1)
			copy(frame, controllerFrame)
			controllerSocket(t, w, r, frame)
			return
		}
		w.(http.Flusher).Flush() // No Content-Length; trailing whitespace counts too.
		io.WriteString(w, `{"proxies":{}}`)
		chunk := strings.Repeat(" ", 1<<20)
		for range 32 {
			io.WriteString(w, chunk)
		}
	}))
	defer s.Close()
	c := controllerClient(t, s.URL, "private")
	_, _, err := c.Inspect(t.Context(), false)
	if ws := c.Test(t.Context()); err != ErrTooLarge || ws != ErrTooLarge || !errors.Is(err, ErrIncompatible) {
		t.Fatalf("HTTP: %v, WS: %v", err, ws)
	}
}

func TestControllerTimeouts(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/connections" {
			w.(http.Flusher).Flush()
		}
		<-r.Context().Done()
	}))
	defer s.Close()
	c := controllerClient(t, s.URL, "")
	if c.http.Timeout != 5*time.Second || c.frameTimeout != 10*time.Second {
		t.Fatal("incorrect controller timeouts")
	}
	c.http.Timeout = 100 * time.Millisecond
	_, _, err := c.Inspect(t.Context(), false)
	if ws := c.Test(t.Context()); err != ErrOffline || ws != ErrOffline {
		t.Fatalf("stalled body: %v, stalled handshake: %v", err, ws)
	}
	idle := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()
		if err := conn.Write(r.Context(), websocket.MessageText, []byte(controllerFrame)); err != nil {
			t.Error(err)
			return
		}
		_, _, _ = conn.Read(r.Context()) // Wait until the client closes the idle stream.
	}))
	defer idle.Close()
	c = controllerClient(t, idle.URL, "")
	c.frameTimeout = 100 * time.Millisecond
	seen := 0
	err = c.Stream(t.Context(), func(Frame) error { seen++; return nil })
	if err != ErrOffline || seen != 1 {
		t.Fatalf("stalled stream: %v, seen %d", err, seen)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err = c.Stream(ctx, func(Frame) error { cancel(); return nil })
	if err != context.Canceled {
		t.Fatalf("cancelled stream: %v", err)
	}
}

func TestControllerIdentityFailureDoesNotStopStream(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/connections" {
			controllerSocket(t, w, r, []byte(controllerFrame), []byte(`{"uploadTotal":-1,"private":1}`))
			return
		}
		http.Error(w, "private", http.StatusUnauthorized)
	}))
	defer s.Close()
	c := controllerClient(t, s.URL, "private")
	seen := 0
	err := c.Stream(t.Context(), func(Frame) error {
		seen++
		if _, _, err := c.Inspect(t.Context(), true); err != ErrUnauthorized {
			t.Fatalf("expected identity failure, got %v", err)
		}
		return nil
	})
	if err != ErrIncompatible || seen != 1 {
		t.Fatalf("invalid second frame: %v, seen %d", err, seen)
	}
}
