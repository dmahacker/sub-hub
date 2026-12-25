package rules

import (
	"fmt"
	"testing"

	"subhub/internal/model"
)

func TestFates(t *testing.T) {
	r := Resolved{
		Final:      "Rest",
		Categories: []Category{{Name: "Video", Target: model.Target{Kind: "direct"}}, {Name: "Web", Target: model.Target{Kind: "reject"}}, {Name: "Rest"}},
		Sections: []Section{
			{ID: "v", Category: "Video", Rules: []Rule{{Type: "DOMAIN-SUFFIX", Value: "a.example"}, {Type: "DOMAIN", Value: "b.example"}, {Type: "DOMAIN-SUFFIX", Value: "c.test"}, {Type: "DOMAIN-KEYWORD", Value: "video"}}},
			{ID: "w", Category: "Web", Rules: []Rule{{Type: "DOMAIN-SUFFIX", Value: "example"}}},
		},
	}
	got := Fates(r, "Video")
	if len(got) != 2 || got[0].Category != "Web" || got[0].Count != 2 || got[0].Target.Kind != "reject" || got[1].Category != "Rest" || got[1].Count != 1 {
		t.Fatalf("%+v", got)
	}
	if len(r.Sections) != 2 {
		t.Fatal("the input must not change")
	}
	for i := range 5000 {
		r.Sections[0].Rules = append(r.Sections[0].Rules, Rule{Type: "DOMAIN", Value: fmt.Sprintf("n%d.example", i)})
	}
	total := 0
	for _, f := range Fates(r, "Video") {
		total += f.Count
	}
	if total == 0 || total > maxFates {
		t.Fatalf("looked at %d", total)
	}
}

func TestListRules(t *testing.T) {
	r := Resolved{
		Final: "Rest",
		Sections: []Section{
			{ID: "own:1", Category: "Music", Origin: "m", Rules: []Rule{{Type: "DOMAIN-SUFFIX", Value: "song.example"}}},
			{ID: "a", Category: "Media", Rules: []Rule{{Type: "DOMAIN", Value: "x.song.example"}, {Type: "DOMAIN-SUFFIX", Value: "film.example"}}},
			{ID: "b", Category: "Media", Rules: []Rule{{Type: "DOMAIN-SUFFIX", Value: "film.example"}, {Type: "DOMAIN", Value: "mine.example", Origin: "m"}}},
			{ID: "c", Category: "Late", Rules: []Rule{{Type: "DOMAIN-KEYWORD", Value: "example"}}},
		},
	}
	got := ListRules(r, "Media")
	if len(got) != 3 || got[0].Value != "mine.example" || !got[0].Own {
		t.Fatalf("own rules come first: %+v", got)
	}
	if got[1].Now != "" || got[1].Section != "a" || len(got[1].Also) != 1 || got[1].Also[0] != "b" {
		t.Fatalf("whole sites come next: %+v", got[1])
	}
	if got[2].Now != "Music" || got[2].Own {
		t.Fatalf("%+v", got[2])
	}
}
