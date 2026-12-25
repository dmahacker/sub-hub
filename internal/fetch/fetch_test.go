package fetch

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestGet(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Subscription-Userinfo", "upload=1; download=2; total=10; expire=0")
		_, _ = w.Write([]byte("ua=" + r.UserAgent()))
	}))
	defer srv.Close()
	res, err := Get(context.Background(), Request{URL: srv.URL, UserAgent: "clash.meta"})
	if err != nil {
		t.Fatal(err)
	}
	if string(res.Body) != "ua=clash.meta" || res.Header.Get("Subscription-Userinfo") == "" {
		t.Fatalf("%s %v", res.Body, res.Header)
	}
}

// Links carry credentials, so no error may repeat any part of them.
func TestErrorsNeverContainTheLink(t *testing.T) {
	status := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(403) }))
	defer status.Close()
	slow := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	defer slow.Close()
	loop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, r.URL.String(), http.StatusFound)
	}))
	defer loop.Close()
	away := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "file:///etc/passwd?token=topsecret", http.StatusFound)
	}))
	defer away.Close()
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	untrusted := httptest.NewTLSServer(http.NotFoundHandler())
	defer untrusted.Close()

	for name, tc := range map[string]struct{ url, want string }{
		"status":        {status.URL, "403"},
		"timeout":       {slow.URL, "超时"},
		"redirect loop": {loop.URL, "重定向"},
		"redirect away": {away.URL, "重定向"},
		"refused":       {closed.URL, "连接"},
		"certificate":   {untrusted.URL, "证书"},
		"scheme":        {"ftp://h.example.com", "http"},
		"unparsable":    {"http://h.example.com:bad", "链接"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Get(context.Background(), Request{URL: tc.url + "/sub?token=topsecret", Timeout: 300 * time.Millisecond})
			if err == nil {
				t.Fatal("expected error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not mention %q", err, tc.want)
			}
			for _, secret := range []string{"topsecret", "127.0.0.1", "h.example.com"} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("error leaks %q: %v", secret, err)
				}
			}
		})
	}
}

func TestSizeLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", 101)))
	}))
	defer srv.Close()
	if _, err := Get(context.Background(), Request{URL: srv.URL, MaxBytes: 100}); err == nil {
		t.Fatal("oversized body accepted")
	}
	if _, err := Get(context.Background(), Request{URL: srv.URL, MaxBytes: 101}); err != nil {
		t.Fatal(err)
	}
}

func TestProxyIsUsedOnlyWhenRequested(t *testing.T) {
	proxied := 0
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		proxied++
		_, _ = w.Write([]byte("via proxy"))
	}))
	defer proxy.Close()
	direct := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("direct"))
	}))
	defer direct.Close()

	// An environment proxy of the host must not be picked up silently.
	t.Setenv("HTTP_PROXY", proxy.URL)
	res, err := Get(context.Background(), Request{URL: "http://unresolvable.invalid/"})
	if err == nil {
		t.Fatalf("environment proxy was used: %s", res.Body)
	}
	res, err = Get(context.Background(), Request{URL: direct.URL})
	if err != nil || string(res.Body) != "direct" || proxied != 0 {
		t.Fatalf("%s %v proxied=%d", res.Body, err, proxied)
	}
	res, err = Get(context.Background(), Request{URL: "http://unresolvable.invalid/", Proxy: proxy.URL})
	if err != nil || string(res.Body) != "via proxy" {
		t.Fatalf("%s %v", res.Body, err)
	}
}

func TestCheckProxy(t *testing.T) {
	for s, ok := range map[string]bool{
		"": true, "http://127.0.0.1:7890": true, "socks5://user:pw@127.0.0.1:1080": true,
		"127.0.0.1:7890": false, "ss://x": false, "http://": false,
	} {
		if err := CheckProxy(s); (err == nil) != ok {
			t.Errorf("%q: %v", s, err)
		}
	}
}
