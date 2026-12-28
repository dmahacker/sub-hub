package rules

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"subhub/internal/model"
)

// page runs the edits of web/src/lib/overlay.ts, so that what the page saves
// and what Resolve makes of it are tested together.
type page struct {
	t   *testing.T
	in  io.Writer
	out *bufio.Reader
	cfg model.Config
	ini INI
}

const pageScript = `
import { createInterface } from 'node:readline'
import * as overlay from '../../web/src/lib/overlay.ts'
for await (const line of createInterface({ input: process.stdin })) {
  const { fn, config, args } = JSON.parse(line)
  console.log(JSON.stringify(overlay[fn](config, 'm', ...args)))
}`

func newPage(t *testing.T, sections ...string) *page {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	cmd := exec.Command(node, "--input-type=module", "-e", pageScript)
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = in.Close()
		if err := cmd.Wait(); err != nil {
			t.Log(stderr.String())
		}
	})
	p := &page{t: t, in: in, out: bufio.NewReader(out), ini: INI{Final: "Rest", Defaults: map[string]model.Target{"Rest": {Kind: "direct"}}}}
	for _, s := range sections {
		p.ini.Defaults[s] = model.Target{Kind: "direct"}
		p.ini.Sections = append(p.ini.Sections, INISection{ID: s, Category: s, Inline: &Rule{Type: "DOMAIN", Value: strings.ToLower(s) + ".example"}})
	}
	p.cfg.Layers = []model.Layer{{ID: "m", Name: "m"}}
	return p
}

func (p *page) do(fn string, args ...any) {
	p.t.Helper()
	raw, _ := json.Marshal(map[string]any{"fn": fn, "config": p.cfg, "args": args})
	_, _ = fmt.Fprintf(p.in, "%s\n", raw)
	line, err := p.out.ReadBytes('\n')
	if err != nil {
		p.t.Fatalf("%s: %v", fn, err)
	}
	p.cfg = model.Config{}
	if err := json.Unmarshal(line, &p.cfg); err != nil {
		p.t.Fatalf("%s: %v in %s", fn, err, line)
	}
}

func (p *page) resolve() Resolved {
	return Resolve(Input{Base: p.ini, Layers: []Layer{layer("m", p.cfg.Layers[0].Overlay)}, Lines: []model.Line{{ID: "l", Name: "l"}}, DefaultLine: "l"})
}

func (p *page) order() []string {
	out := []string{}
	for _, s := range p.resolve().Sections {
		out = append(out, s.ID)
	}
	return out
}

func (p *page) want(order string) {
	p.t.Helper()
	r := p.resolve()
	if got := strings.Join(p.order(), " "); got != order || len(r.Problems) > 0 {
		p.t.Fatalf("order %q, want %q; problems %+v\n%+v", got, order, r.Problems, p.cfg.Layers[0].Overlay)
	}
}

func TestPageCopyAIRuleKeepsManualMatchWithoutOriginal(t *testing.T) {
	const ai = "subhub-ai-v1"
	p := newPage(t, "Broad")
	p.ini.Sections[0].Inline = &Rule{Type: "DOMAIN-SUFFIX", Value: "example.com"}
	p.cfg.Layers = []model.Layer{{ID: ai, Overlay: model.Overlay{
		Categories: []model.CategoryOp{{Op: "add", Name: "AI", Target: &model.Target{Kind: "line", Line: "l"}}},
		Sections:   []model.SectionOp{{Op: "add", ID: "ai-rule", Category: "AI", Before: "Broad", Rules: []string{"DOMAIN,a.example.com"}}},
	}}}
	p.cfg.Devices = []model.Device{{ID: "phone", Layers: []string{ai}}}
	p.do("copyAIRule", "ai-rule", "DOMAIN,a.example.com", "Manual", model.Target{Kind: "direct"})
	for _, state := range []string{"enabled", "disabled", "removed"} {
		t.Run(state, func(t *testing.T) {
			in := Input{Base: p.ini, Lines: []model.Line{{ID: "l", Name: "l"}}, DefaultLine: "l"}
			for _, l := range p.cfg.Layers {
				if !slices.Contains(p.cfg.Devices[0].Layers, l.ID) || l.ID == ai && state == "disabled" {
					continue
				}
				if l.ID == ai && state == "removed" {
					l.Overlay = model.Overlay{}
				}
				in.Layers = append(in.Layers, layer(l.ID, l.Overlay))
			}
			r := Resolve(in)
			if m := Match(r, "a.example.com"); m.Category != "Manual" || m.Target.Kind != "direct" || len(r.Problems) != 0 {
				t.Fatalf("match %+v; problems %+v", m, r.Problems)
			}
			if m := Match(r, "b.example.com"); m.Category != "Broad" {
				t.Fatalf("unrelated domain: %+v", m)
			}
		})
	}
}

func TestDisablingKeepsTheUsersChanges(t *testing.T) {
	p := newPage(t, "A", "B", "C")
	p.do("addRule", "C", "DOMAIN,mine.example", "end")
	p.do("moveSection", "C", map[string]string{"before": "B"})
	p.do("setTargets", []string{"C"}, map[string]string{"kind": "reject"})
	check := func() {
		t.Helper()
		p.want("A C B")
		if m := Match(p.resolve(), "mine.example"); m.Category != "C" || m.Target.Kind != "reject" {
			t.Fatalf("%+v", m)
		}
	}
	check()
	p.do("disableSection", "C")
	p.want("A B")
	p.do("enableSection", "C")
	check()
	p.do("disableCategory", "C")
	p.want("A B")
	p.do("enableCategory", "C")
	check()
}

func TestRestoringOneSectionLeavesTheOthers(t *testing.T) {
	p := newPage(t, "S1", "S2", "S3", "S4")
	p.do("moveSection", "S3", map[string]string{"before": "S2"})
	p.do("moveSection", "S4", map[string]string{"before": "S2"})
	p.do("moveSection", "S4", map[string]string{"before": "S3"})
	p.want("S1 S4 S3 S2")
	p.do("restoreSection", "S3", p.order())
	p.want("S1 S4 S2 S3")
}

func TestReplacingARuleFromBelow(t *testing.T) {
	p := newPage(t, "A", "B")
	p.do("replaceRule", "A", "DOMAIN,a.example", "DOMAIN-SUFFIX,new.example")
	p.want("A B")
	if m := Match(p.resolve(), "a.example"); m.Category != "Rest" {
		t.Fatalf("%+v", m)
	}
	if m := Match(p.resolve(), "x.new.example"); m.Category != "A" {
		t.Fatalf("%+v", m)
	}
}

// Whatever the user does, the page's own idea of the order must hold.
func TestRandomPageEdits(t *testing.T) {
	for seed := range uint64(40) {
		rnd := rand.New(rand.NewPCG(seed, 1))
		p := newPage(t, "A", "B", "C", "D", "E", "F")
		var hidden, log []string
		for step := range 25 {
			before := p.order()
			if len(before) < 3 {
				break
			}
			x := before[rnd.IntN(len(before))]
			rest := slices.DeleteFunc(slices.Clone(before), func(s string) bool { return s == x })
			want := rest // the others must keep their order in any case
			exact := false
			var op string
			switch k := rnd.IntN(10); {
			case k < 5:
				at := rnd.IntN(len(rest))
				place := map[string]string{"before": rest[at]}
				if rnd.IntN(2) == 0 {
					place, at = map[string]string{"after": rest[at]}, at+1
				}
				op = fmt.Sprint("move ", x, place)
				p.do("moveSection", x, place)
				want, exact = slices.Insert(slices.Clone(rest), at, x), true
			case k < 7:
				op = "restore " + x
				p.do("restoreSection", x, before)
			case k < 8:
				op = "disable " + x
				p.do("disableSection", x, before)
				hidden = append(hidden, x)
				exact = true
			case k < 9 && len(hidden) > 0:
				x = hidden[0]
				hidden = hidden[1:]
				op = "enable " + x
				p.do("enableSection", x)
				want = before
			default:
				x = fmt.Sprintf("own:%d", step)
				op = "add " + x
				p.do("addSection", map[string]any{"id": x, "category": "A", "rules": []string{"DOMAIN,x.example"}, "before": before[0]})
				want, exact = append([]string{x}, before...), true
			}
			log = append(log, op)
			got := p.order()
			compare := got
			if !exact {
				compare = slices.DeleteFunc(slices.Clone(got), func(s string) bool { return s == x })
			}
			if r := p.resolve(); !slices.Equal(compare, want) || len(r.Problems) > 0 {
				t.Fatalf("seed %d: after %s\n got %v\nwant %v (exact %v)\nproblems %+v", seed, strings.Join(log, "; "), got, want, exact, r.Problems)
			}
		}
	}
}

func TestDroppingAChangeSolvesTheProblem(t *testing.T) {
	for name, o := range map[string]model.Overlay{
		"category gone": {Categories: []model.CategoryOp{{Op: "set", Name: "Gone", Target: to("direct")}}},
		"section gone":  {Sections: []model.SectionOp{{Op: "disable", ID: "gone"}}, Rules: []model.RuleOp{{Op: "add", Section: "gone", Rule: "DOMAIN,z.example"}}},
		"same id twice": {Sections: []model.SectionOp{{Op: "add", ID: "A", Category: "B", Rules: []string{"DOMAIN,z.example"}}}},
		"no category":   {Sections: []model.SectionOp{{Op: "add", ID: "own:1", Category: "Gone", Rules: []string{"DOMAIN,z.example"}}}},
		"place gone":    {Sections: []model.SectionOp{{Op: "add", ID: "own:1", Category: "A", Rules: []string{"DOMAIN,z.example"}, After: "gone"}}},
		"move gone":     {Sections: []model.SectionOp{{Op: "add", ID: "own:1", Category: "A", Rules: []string{"DOMAIN,z.example"}, Before: "A"}, {Op: "move", ID: "own:1", Before: "gone"}}},
		"rule gone":     {Rules: []model.RuleOp{{Op: "remove", Section: "A", Rule: "DOMAIN,z.example"}}},
		"bad own rule":  {Sections: []model.SectionOp{{Op: "add", ID: "own:1", Category: "A", Rules: []string{"DOMAIN,z.example", "URL-REGEX,x"}, Before: "B"}}},
		"final":         {Categories: []model.CategoryOp{{Op: "disable", Name: "Rest"}}},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPage(t, "A", "B")
			p.cfg.Layers[0].Overlay = o
			order := p.order()
			for range 5 {
				r := p.resolve()
				if len(r.Problems) == 0 {
					if !slices.Equal(p.order(), order) {
						t.Fatalf("order changed from %v to %v", order, p.order())
					}
					return
				}
				p.do("dropStale", r.Problems[0])
			}
			t.Fatalf("still there: %+v", p.resolve().Problems)
		})
	}
}

func TestNewestSiteWins(t *testing.T) {
	p := newPage(t, "A", "B")
	add := func(id, category string, rules ...string) { p.do("addSites", id, category, rules, p.order()) }
	goes := func(host, category string) {
		t.Helper()
		r := p.resolve()
		if m := Match(r, host); m.Category != category || len(r.Problems) > 0 {
			t.Fatalf("%s goes to %s, want %s; %+v", host, m.Category, category, r.Problems)
		}
	}
	add("own:1", "B", "DOMAIN-SUFFIX,a.example")
	goes("a.example", "B")
	add("own:2", "A", "DOMAIN-SUFFIX,x.a.example")
	goes("x.a.example", "A")
	goes("a.example", "B")
	add("own:3", "A", "DOMAIN-SUFFIX,y.example") // joins the list in front
	p.want("own:2 own:1 A B")
	add("own:4", "B", "DOMAIN-SUFFIX,y.example", "DOMAIN,z.example") // moves
	goes("y.example", "B")
	goes("x.a.example", "A")
	add("own:5", "A", "DOMAIN-SUFFIX,y.example", "DOMAIN,z.example") // leaves nothing behind
	p.want("own:5 own:2 own:1 A B")

	// A service goes below single sites, but above everything else.
	p.do("addCategory", "S", map[string]string{"kind": "reject"})
	p.do("addSection", map[string]any{"id": "own:s", "category": "S", "rules": []string{"DOMAIN-SUFFIX,example"}, "before": "A"})
	goes("y.example", "A")
	goes("b.example", "S")
}

func TestMovingTheOnlySiteOfACategory(t *testing.T) {
	p := newPage(t, "A")
	p.do("addCategory", "site.example", map[string]string{"kind": "reject"})
	p.do("addSites", "own:1", "site.example", []string{"DOMAIN-SUFFIX,site.example"}, p.order())
	p.do("addSites", "own:2", "site.example", []string{"DOMAIN-SUFFIX,site.example"}, p.order())
	p.want("own:1 A")
	p.do("addSites", "own:3", "A", []string{"DOMAIN-SUFFIX,site.example"}, p.order())
	p.want("own:3 A")
	if len(p.cfg.Layers[0].Overlay.Categories) != 0 {
		t.Fatalf("%+v", p.cfg.Layers[0].Overlay)
	}
}
