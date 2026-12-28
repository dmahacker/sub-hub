package routing

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"subhub/internal/model"
)

func TestAdminPreviewLocatesMaskedOriginalRulesWithoutExposingSecrets(t *testing.T) {
	cfg := manual()
	cfg.Layers[0].Name = "SECRET"
	cfg.Lines[1].Name = "https://SECRET.test"
	sec := &cfg.Layers[0].Overlay.Sections[0]
	sec.ID = "https://SECRET.test/path?token=SECRET"
	sec.Rules = []string{"DOMAIN-KEYWORD,down", `DOMAIN-REGEX,^download\.`, `DOMAIN-REGEX,^d{1, 2}ownload\.`,
		`DOMAIN-REGEX,^SECRET$`, `DOMAIN-REGEX,https://SECRET.test`, "PROCESS-NAME,SECRET", `DOMAIN-REGEX,^unrelated$`}
	resolve := base(inline("first", "Sites", "DOMAIN,"+host))
	next, tool := preview(t, cfg, resolve, set(host))
	candidate, admin, err := AdminPreview(cfg, []string{"d"}, []Change{set(host)}, resolve)
	if err != nil || !admin.Manual || !reflect.DeepEqual(candidate, next) || !reflect.DeepEqual(tool.Routes, admin.Routes) {
		t.Fatalf("admin changed preview semantics: %+v %v", admin, err)
	}
	if len(admin.Warnings) != len(sec.Rules) {
		t.Fatalf("missing original rules: %v", admin.Warnings)
	}
	for i, want := range []string{"DOMAIN-KEYWORD,down", `DOMAIN-REGEX,^download\.`, `DOMAIN-REGEX,^d{1,2}ownload\.`, "DOMAIN-REGEX", "DOMAIN-REGEX", "PROCESS-NAME", "DOMAIN-REGEX"} {
		warning := admin.Warnings[i]
		if !strings.Contains(warning, want) || !strings.Contains(warning, fmt.Sprintf("第 2 段第 %d 条", i+1)) || !strings.Contains(warning, "direct") {
			t.Fatalf("missing original position, rule or target: %s", warning)
		}
	}
	for _, forbidden := range []string{"SECRET", "https://", "unrelated", "section-", "rule-", "category-", "layer-"} {
		if strings.Contains(encoded(t, admin), forbidden) {
			t.Fatalf("admin leaked %q: %+v", forbidden, admin)
		}
	}
	for _, forbidden := range []string{"SECRET", "https://", "DOMAIN-KEYWORD,down", "^download", "^d{", "unrelated"} {
		if strings.Contains(encoded(t, tool), forbidden) {
			t.Fatalf("tool leaked %q: %+v", forbidden, tool)
		}
	}
	if _, _, err := AdminPreview(cfg, nil, []Change{set(host)}, resolve); err == nil {
		t.Fatal("missing authorization")
	}
}

func TestAdminPreviewRetargetShowsOriginalDestinationEvenWhenMasked(t *testing.T) {
	cfg := manual()
	cfg.Layers[0].Overlay.Sections[1].Rules = []string{"DOMAIN," + host}
	resolve := base(inline("first", "Rest", "DOMAIN,"+host))
	change := Change{Action: "manual_target", Layer: ref("layer", "mine"), Category: ref("category", "local"), Line: "bulk"}
	_, got, err := AdminPreview(cfg, []string{"d"}, []Change{change}, resolve)
	if err != nil {
		t.Fatal(err)
	}
	if got.Routes[0].After != "fast" || !strings.Contains(strings.Join(got.Diff, " "), "→ bulk") || len(got.Warnings) != 2 || !strings.Contains(got.Warnings[1], "→ direct") {
		t.Fatalf("expected original direct rule, new bulk target and unchanged first hit: %+v", got)
	}
	for _, edit := range []string{"- 第 1 层 · 第 1 项分类去向 → direct", "+ 第 1 层 · 第 1 项分类去向 → bulk"} {
		if !strings.Contains(strings.Join(got.Diff, "\n"), edit) {
			t.Errorf("missing actual category operation %q: %v", edit, got.Diff)
		}
	}
	if len(got.Routes) != 1 {
		t.Fatalf("duplicate rules must not duplicate simulated traffic: %+v", got.Routes)
	}
	for _, position := range []int{2, 3} {
		for sign, line := range map[string]string{"-": "direct", "+": "bulk"} {
			want := fmt.Sprintf("%s d · 第 %d 段 DOMAIN,%s → %s", sign, position, host, line)
			if !strings.Contains(strings.Join(got.Diff, "\n"), want) {
				t.Errorf("missing retargeted section %q: %v", want, got.Diff)
			}
		}
	}
}

func TestAdminPreviewDiffDescribesEditedRulesNotOpaqueReferences(t *testing.T) {
	existing, _ := preview(t, config(), base(), set(host))
	layer, section := ref("layer", "mine"), ref("section", "own:two")
	for _, tc := range []struct {
		cfg    model.Config
		change Change
		want   []string
	}{
		{config(), set(host), []string{"+ ", host, "bulk"}},
		{existing, Change{Action: "set", Domain: host, Line: "direct"}, []string{"- ", "+ ", host, "bulk", "direct"}},
		{existing, Change{Action: "remove", Domain: host}, []string{"- ", host, "bulk"}},
		{manual(), Change{Action: "manual_add", Layer: layer, Section: section, Domain: "extra.test"}, []string{"+ ", "extra.test", "direct"}},
		{manual(), Change{Action: "manual_remove", Layer: layer, Section: section, Domain: "two.test"}, []string{"- ", "two.test", "direct"}},
		{manual(), Change{Action: "manual_target", Layer: layer, Category: ref("category", "local"), Line: "bulk"}, []string{"- ", "+ ", "two.test", host, "bulk", "direct"}},
		{manual(), Change{Action: "manual_move", Layer: layer, Section: section, Before: ref("section", "own:one")}, []string{"- ", "+ ", "two.test", "第 2 段", "第 1 段", "direct"}},
	} {
		t.Run(tc.change.Action, func(t *testing.T) {
			_, result, err := AdminPreview(tc.cfg, []string{"d"}, []Change{tc.change}, base())
			if err != nil {
				t.Fatal(err)
			}
			diff := strings.Join(result.Diff, "\n")
			for _, want := range tc.want {
				if !strings.Contains(diff, want) {
					t.Fatalf("missing %q: %s", want, diff)
				}
			}
			for _, forbidden := range []string{"section-", "category-", "layer-"} {
				if strings.Contains(encoded(t, result), forbidden) {
					t.Fatalf("opaque admin preview: %+v", result)
				}
			}
		})
	}
}
