package core_test

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/metacubex/mihomo/config"
	"github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/hub/route"
	"github.com/metacubex/mihomo/tunnel"

	"subhub/internal/identity"
	"subhub/internal/render"
	"subhub/internal/rules"
)

func TestHiddenMarkerRuntime(t *testing.T) {
	// Parsing and the controller both use process-wide state.
	if os.Getenv("SUBHUB_MARKER_CHILD") == "" {
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestHiddenMarkerRuntime$", "-test.v")
		cmd.Dir = t.TempDir()
		cmd.Env = append(os.Environ(), "SUBHUB_MARKER_CHILD=1", "HOME="+cmd.Dir)
		out, err := cmd.CombinedOutput()
		t.Logf("%s", out)
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	constant.SetHomeDir(dir)
	socket := filepath.Join(dir, "controller.sock")
	route.ReCreateServer(&route.Config{UnixAddr: socket})
	client := http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			for {
				conn, err := d.DialContext(ctx, "unix", socket)
				if err == nil || ctx.Err() != nil {
					return conn, err
				}
				time.Sleep(10 * time.Millisecond)
			}
		},
	}}
	get := func(path string, dst any) {
		t.Helper()
		resp, err := client.Get("http://localhost" + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if err := json.NewDecoder(resp.Body).Decode(dst); err != nil {
			t.Fatal(err)
		}
	}
	const id = "0123456789abcdef0123456789abcdef"
	const marker = "subhub-meta-" + id
	ir := render.IR{
		Groups: []render.Group{{Name: "policy", Kind: render.KindSelect, Members: []string{"REJECT", "DIRECT"}}},
		Final:  "DIRECT",
	}
	for _, raw := range []string{`DOMAIN,blocked.test`, `DOMAIN-REGEX,^[a-z, 0-9]+\.test$`, "DOMAIN-REGEX,^[a b  ,  ,\tc]+$"} {
		r, err := rules.ParseRule(raw)
		if err != nil {
			t.Fatal(err)
		}
		ir.Rules = append(ir.Rules, render.Rule{Rule: r, Group: "policy"})
	}
	type proxy struct {
		Type, Now string
		All       []string
		Hidden    bool
	}
	type view struct {
		Proxies map[string]proxy
		Rules   []identity.Rule
	}
	load := func(ir render.IR) view {
		t.Helper()
		text, err := (render.Mihomo{}).Render(ir)
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := config.Parse(text)
		if err != nil {
			t.Fatal(err)
		}
		tunnel.UpdateProxies(cfg.Proxies, cfg.Providers)
		tunnel.UpdateRules(cfg.Rules, cfg.SubRules, cfg.RuleProviders)
		var v view
		get("/proxies", &v)
		get("/rules", &v)
		for host, want := range map[string]string{"blocked.test": "REJECT", "a1.test": "REJECT", "other.example": "DIRECT"} {
			m := &constant.Metadata{Host: host}
			var got string
			for _, r := range cfg.Rules {
				if ok, target := r.Match(m, constant.RuleMatchHelper{}); ok {
					for p := cfg.Proxies[target]; p != nil; p = p.Unwrap(m, false) {
						got = p.Name()
					}
					break
				}
			}
			if got != want {
				t.Fatalf("%s routed to %q, want %q", host, got, want)
			}
		}
		return v
	}
	before := load(ir)
	after := load(ir.WithMarker(id))
	g, marked := before.Proxies["GLOBAL"], after.Proxies["GLOBAL"]
	t.Logf("GLOBAL %v -> %v, default %q -> %q", g.All, marked.All, g.Now, marked.Now)
	if g.Now == "" || marked.Now != g.Now || !slices.Equal(marked.All, append(g.All, marker)) {
		t.Fatal("unexpected GLOBAL change")
	}
	p := after.Proxies[marker]
	if !p.Hidden || p.Type != "Selector" || p.Now != "DIRECT" || !slices.Equal(p.All, []string{"DIRECT"}) {
		t.Fatalf("marker not exposed as hidden DIRECT selector: %+v", p)
	}
	delete(after.Proxies, marker)
	marked.All = g.All
	after.Proxies["GLOBAL"] = marked
	if len(before.Rules) != len(ir.Rules)+1 || !reflect.DeepEqual(before, after) {
		t.Fatalf("other proxies or rules changed: %+v -> %+v", before, after)
	}
	if got := ir.Identity().Rules; !slices.Equal(got, after.Rules) {
		t.Fatalf("snapshot %q differs from /rules %q", got, after.Rules)
	}
}
