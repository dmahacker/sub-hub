package service

import (
	"encoding/json"
	"strings"
	"subhub/internal/model"
	"testing"
)

func TestLineHealthValidation(t *testing.T) {
	check := func(key string, v any) error {
		t.Helper()
		h := map[string]any{"url": "https://probe.example/204", "interval": 60, "tolerance": 0, "timeout": 5000, "maxFailedTimes": 2, "lazy": false, "expectedStatus": "204"}
		h[key] = v
		data, err := json.Marshal(map[string]any{"health": h})
		if err != nil {
			t.Fatal(err)
		}
		l := model.Line{ID: "fast", Name: "大流量", Mode: model.ModeAuto}
		if err := json.Unmarshal(data, &l); err != nil {
			t.Fatal(err)
		}
		return checkConfig(model.Config{Lines: []model.Line{l}, Test: model.TestOptions{URL: "https://example.org", Interval: 300}})
	}
	for _, status := range []string{"*", "204"} {
		if err := check("expectedStatus", status); err != nil {
			t.Fatal(err)
		}
	}
	for k, values := range map[string][]any{"url": {"ftp://bad"}, "interval": {9, 86401}, "tolerance": {-1, 10001}, "timeout": {0, 60001}, "maxFailedTimes": {1, 101}, "expectedStatus": {"", "099", "600", "200-204"}} {
		for _, v := range values {
			if err := check(k, v); err == nil || !strings.Contains(err.Error(), "大流量") {
				t.Errorf("%s=%v: %v", k, v, err)
			}
		}
	}
}
