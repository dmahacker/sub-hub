package aitrace

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestPublicRecognizesOnlyControlledFailures(t *testing.T) {
	for _, code := range []string{"limit", "query", "params", "large", "policy", "permission", "tool", "storage", "busy", "call_limit"} {
		err := New(code)
		wrapped := fmt.Errorf("private error: %w", err)
		if Public(err) == "" || Public(wrapped) != err.Error() || Controlled(wrapped) != err {
			t.Errorf("code %q not safely recognized: %q", code, Public(wrapped))
		}
		wantRecoverable := code == "limit" || code == "query" || code == "params" || code == "large" || code == "policy"
		if Recoverable(wrapped) != wantRecoverable {
			t.Errorf("wrong recovery classification for %q", code)
		}
	}
	for _, err := range []error{nil, New("private code"), errors.New(New("query").Error()), errors.Join(New("query"), New("storage"))} {
		if Public(err) != "" || Recoverable(err) {
			t.Errorf("uncontrolled error was classified: %v", err)
		}
	}
	if !strings.Contains(Public(New("limit")), "单次查询 limit 应为 1 到 100") || !strings.Contains(Public(HTTPStatus(429)), "HTTP 429") || strings.Contains(Public(HTTPStatus(999)), "999") {
		t.Fatal("missing limit hint or unsafe HTTP status")
	}
}

func TestStepJSONNames(t *testing.T) {
	data, err := json.Marshal(Step{Index: 1, Kind: "model", Name: "model", Status: "failed", At: time.Now(), DurationMs: 5, Input: "input", Output: "output", Error: "error", PromptTokens: 1, CompletionTokens: 2, TotalTokens: 3})
	var fields map[string]any
	if err != nil || json.Unmarshal(data, &fields) != nil || len(fields) != 12 {
		t.Fatalf("unexpected JSON: %s (%v)", data, err)
	}
	for _, name := range []string{"index", "kind", "name", "status", "at", "durationMs", "input", "output", "error", "promptTokens", "completionTokens", "totalTokens"} {
		if _, present := fields[name]; !present {
			t.Errorf("missing %q: %s", name, data)
		}
	}
}
