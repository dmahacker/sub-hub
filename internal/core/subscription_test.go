package core

import (
	"encoding/base64"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

const links = "ss://YWVzLTEyOC1nY206cGFzcw==@a.example.com:8388#HK-01\n" +
	"trojan://secret@b.example.com:443?sni=b.example.com#JP-01\n"

func names(nodes []Node) string {
	var out []string
	for _, n := range nodes {
		out = append(out, n.Name)
	}
	return strings.Join(out, "|")
}

func TestParseSubscriptionFormats(t *testing.T) {
	clash := `
port: 7890
proxies:
  - {name: HK-01, type: ss, server: a.example.com, port: 8388, cipher: aes-128-gcm, password: pass}
  - {name: JP-01, type: trojan, server: b.example.com, port: 443, password: secret}
proxy-groups:
  - {name: ignored, type: select, proxies: [HK-01]}
rules: ["MATCH,ignored"]
`
	for name, body := range map[string]string{
		"clash yaml":   clash,
		"yaml bom":     "\ufeff" + clash,
		"plain links":  links,
		"base64 links": base64.StdEncoding.EncodeToString([]byte(links)),
	} {
		t.Run(name, func(t *testing.T) {
			nodes, skipped, err := ParseSubscription([]byte(body))
			if err != nil {
				t.Fatal(err)
			}
			if got := names(nodes); got != "HK-01|JP-01" {
				t.Fatalf("nodes = %q", got)
			}
			if len(skipped) != 0 {
				t.Fatalf("skipped = %v", skipped)
			}
		})
	}
}

func TestParseSubscriptionRejectsNonSubscriptions(t *testing.T) {
	for name, body := range map[string]string{
		"empty":         "",
		"whitespace":    " \n\t ",
		"html":          "<!DOCTYPE html><html><body>Please log in</body></html>",
		"html w/ link":  "<html>\n<a href=\"x\">ss://foo</a>\n</html>",
		"no proxies":    "port: 7890\nrules: []\n",
		"empty proxies": "proxies: []\n",
		"json error":    `{"code":403,"message":"disabled"}`,
		"plain text":    "subscription disabled",
	} {
		t.Run(name, func(t *testing.T) {
			nodes, _, err := ParseSubscription([]byte(body))
			if err == nil {
				t.Fatalf("accepted as %d nodes", len(nodes))
			}
		})
	}
}

func TestBadNodeIsSkippedAndOthersKept(t *testing.T) {
	nodes, skipped, err := ParseSubscription([]byte(`
proxies:
  - {name: good, type: ss, server: a.example.com, port: 1, cipher: aes-128-gcm, password: topsecret}
  - {name: bad-cipher, type: ss, server: a.example.com, port: 1, cipher: nope, password: topsecret}
  - {name: bad-type, type: carrier-pigeon, server: a.example.com, port: 1}
  - {type: ss, server: a.example.com, port: 1, cipher: aes-128-gcm, password: topsecret}
  - just a string
`))
	if err != nil {
		t.Fatal(err)
	}
	if names(nodes) != "good" {
		t.Fatalf("nodes = %q", names(nodes))
	}
	if len(skipped) != 4 {
		t.Fatalf("skipped = %+v", skipped)
	}
	for _, s := range skipped {
		if s.Reason == "" {
			t.Errorf("%q has no reason", s.Name)
		}
		if strings.Contains(s.Reason, "topsecret") || strings.Contains(s.Reason, "a.example.com") {
			t.Errorf("reason leaks node parameters: %s", s.Reason)
		}
	}
}

func TestAllNodesInvalidIsAnError(t *testing.T) {
	_, skipped, err := ParseSubscription([]byte("proxies:\n  - {name: x, type: nope}\n"))
	if err == nil {
		t.Fatal("expected error")
	}
	if len(skipped) != 1 {
		t.Fatalf("skipped = %v; the reasons must still be reported", skipped)
	}
}

// mihomo reads an unquoted 00000001 as the number 1 and 1e10 as 1E+10, which
// breaks the node. Such values must reach the client as the original text.
func TestNumberLikeTextSurvives(t *testing.T) {
	nodes, skipped, err := ParseSubscription([]byte(`
proxies:
  - name: reality
    type: vless
    server: a.example.com
    port: 443
    uuid: 11111111-1111-1111-1111-111111111111
    tls: true
    servername: www.example.com
    reality-opts:
      public-key: jNXHt1yRo0vDuchQlIP6Z0ZvjT3KtzVI-T4E7RoLJS0
      short-id: 00000001
  - {name: exp, type: trojan, server: a.example.com, port: 443, password: 1e10}
  - {name: octal, type: trojan, server: a.example.com, port: 443, password: 0123}
  - {name: date, type: trojan, server: a.example.com, port: 443, password: 2024-01-01}
`))
	if err != nil || len(nodes) != 4 {
		t.Fatalf("nodes=%d skipped=%v err=%v", len(nodes), skipped, err)
	}
	decode := func(i int) map[string]any {
		out, err := yaml.Marshal(nodes[i].Raw)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := yaml.Unmarshal(out, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	if got := decode(0)["reality-opts"].(map[string]any)["short-id"]; got != "00000001" {
		t.Errorf("short-id = %#v", got)
	}
	for i, want := range map[int]string{1: "1e10", 2: "0123", 3: "2024-01-01"} {
		if got := decode(i)["password"]; got != want {
			t.Errorf("password = %#v, want %q", got, want)
		}
	}
	if got := decode(0)["port"]; got != 443 {
		t.Errorf("ordinary numbers must stay numbers, port = %#v", got)
	}
}

func TestAnchorsAndMergeKeysAreExpanded(t *testing.T) {
	nodes, skipped, err := ParseSubscription([]byte(`
common: &c {type: ss, server: a.example.com, cipher: aes-128-gcm, password: pass, port: 1}
proxies:
  - {<<: *c, name: one}
  - {<<: *c, name: two, port: 2}
`))
	if err != nil || names(nodes) != "one|two" {
		t.Fatalf("nodes=%q skipped=%v err=%v", names(nodes), skipped, err)
	}
	out, err := yaml.Marshal(nodes[1].Raw)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := yaml.Unmarshal(out, &m); err != nil {
		t.Fatalf("not self-contained: %v\n%s", err, out)
	}
	if strings.Contains(string(out), "<<") || m["port"] != 2 || m["server"] != "a.example.com" {
		t.Fatalf("bad expansion:\n%s", out)
	}
}

func TestAliasBombIsRejected(t *testing.T) {
	var b strings.Builder
	b.WriteString("a0: &a0 [x,x,x,x,x,x,x,x,x,x]\n")
	for i := 1; i < 10; i++ {
		p, c := string(rune('0'+i-1)), string(rune('0'+i))
		b.WriteString("a" + c + ": &a" + c + " [" + strings.TrimSuffix(strings.Repeat("*a"+p+",", 10), ",") + "]\n")
	}
	b.WriteString("proxies:\n  - {name: x, type: ss, server: a, port: 1, cipher: aes-128-gcm, password: p, extra: *a9}\n")
	if _, _, err := ParseSubscription([]byte(b.String())); err == nil {
		t.Fatal("expected error")
	}
}

// A provider must not be able to put an unproxied exit into a line.
func TestBuiltinOutboundsAreNotNodes(t *testing.T) {
	nodes, skipped, err := ParseSubscription([]byte(`
proxies:
  - {name: good, type: ss, server: a.example.com, port: 1, cipher: aes-128-gcm, password: p}
  - {name: a, type: direct}
  - {name: b, type: dns}
  - {name: c, type: reject}
`))
	if err != nil || names(nodes) != "good" || len(skipped) != 3 {
		t.Fatalf("nodes=%q skipped=%v err=%v", names(nodes), skipped, err)
	}
}

func TestDialerProxySpellings(t *testing.T) {
	nodes, _, err := ParseSubscription([]byte("proxies:\n- {name: x, type: ss, server: a.example.com, port: 1, cipher: aes-128-gcm, password: p, Dialer_Proxy: y}\n"))
	if err != nil || MapGet(nodes[0].Raw, "dialer-proxy") == nil {
		t.Fatalf("%v %v", nodes, err)
	}
}

func TestTooManyNodes(t *testing.T) {
	big := "a: &a {name: x, type: ss, server: a.example.com, port: 1, cipher: aes-128-gcm, password: p}\nproxies:\n" + strings.Repeat("- *a\n", 200000)
	if _, _, err := ParseSubscription([]byte(big)); err == nil {
		t.Fatal("accepted")
	}
}

// mihomo prints share links it cannot read, including their credentials.
func TestNothingIsPrinted(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "print-check")
	cmd.Stdout, cmd.Stderr = w, w
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	if out, _ := io.ReadAll(r); len(out) > 0 {
		t.Fatalf("printed: %s", out)
	}
}
