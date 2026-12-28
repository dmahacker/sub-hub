package routing

import (
	"errors"
	"strings"
	"testing"

	"subhub/internal/model"
	"subhub/internal/rules"
)

func TestViewAndExplainAreScopedAndRedacted(t *testing.T) {
	cfg := manual()
	cfg.Lines[0].Name = "fast @ 203.0.113.10:1234 SECRET"
	cfg.Lines[1].Include = "SECRET"
	cfg.Devices = append(cfg.Devices, model.Device{ID: "hidden", Name: "SECRET"})
	cfg.Layers[0].ID = "SECRET"
	cfg.Layers[0].Overlay.Sections[0].ID = "https://SECRET.test/path?token=SECRET"
	cfg.Devices[0].Layers[1] = "SECRET"
	cfg.Devices[0].Name = "SECRET"
	resolve := base(inline("https://SECRET.test", "Sites", "PROCESS-NAME,SECRET"), inline("SECRET", "Sites", "DOMAIN-REGEX,^SECRET$"))
	v, err := View(cfg, []string{"d"}, resolve)
	if err != nil {
		t.Fatal(err)
	}
	data := encoded(t, v)
	for _, want := range []string{"经济线路", "bulk", ref("layer", "SECRET"), ref("section", cfg.Layers[0].Overlay.Sections[0].ID), ref("category", "local"), "DOMAIN," + host} {
		if !strings.Contains(data, want) {
			t.Fatalf("missing %s in %s", want, data)
		}
	}
	explanation, err := Explain(cfg, "d", host, resolve)
	if err != nil {
		t.Fatal(err)
	}
	why := encoded(t, explanation)
	for _, want := range []string{`"uncertain":true`, "DOMAIN," + host, "direct", ref("section", cfg.Layers[0].Overlay.Sections[0].ID)} {
		if !strings.Contains(why, want) {
			t.Fatalf("missing %s in %s", want, why)
		}
	}
	for _, forbidden := range []string{"SECRET", "hidden", "https://", "203.0.113.10", "own:", "^"} {
		if strings.Contains(data+why, forbidden) {
			t.Fatalf("leaked %s", forbidden)
		}
	}
	if _, err := View(cfg, nil, resolve); err == nil {
		t.Fatal("empty authorization")
	}
	if _, err := Explain(cfg, "none", host, resolve); err == nil {
		t.Fatal("unknown device")
	}
	if _, err := Explain(cfg, "d", "https://SECRET.example", resolve); err == nil {
		t.Fatal("URL input")
	}
	if _, err := View(cfg, []string{"d"}, func(model.Config, []string) (rules.Resolved, error) {
		return rules.Resolved{}, errors.New("SECRET")
	}); err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("raw resolver error: %v", err)
	}
}

func TestViewHidesCredentialLabels(t *testing.T) {
	cfg := manual()
	for _, name := range []string{"sk-example", "Bearer PRIVATE", "节点口令 PRIVATE", "API_KEY PRIVATE", strings.Repeat("a", 32)} {
		cfg.Lines[0].Name = name
		v, err := View(cfg, []string{"d"}, base())
		if err != nil || v.(configView).Lines[0].Name != "" || v.(configView).Lines[0].ID != cfg.Lines[0].ID {
			t.Errorf("unsafe routing label %q: %v", name, err)
		}
	}
}
