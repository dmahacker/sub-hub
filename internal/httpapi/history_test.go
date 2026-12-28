package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"subhub/internal/service"
)

func TestHistoryHandlers(t *testing.T) {
	var s server
	e := setup(t, func(o *Options) { s.Options = *o })
	e.signIn()
	e.publish()
	cfg, rev, err := s.Service.Draft()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Test.URL = "https://secret.example/test"
	rev, err = s.Service.SaveDraft(t.Context(), cfg, rev)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Service.Publish(t.Context(), rev); err != nil {
		t.Fatal(err)
	}
	post := func(h handler, in any, want int) string {
		t.Helper()
		raw, _ := json.Marshal(in)
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/api/history", bytes.NewReader(raw))
		s.wrap(h)(w, r)
		if w.Code != want || strings.Contains(w.Body.String(), "secret") {
			t.Fatal(w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	if !strings.Contains(post(s.compareHistory, map[string]int{"from": 2, "to": 1}, 200), "modify") {
		t.Fatal("missing diff")
	}
	in := map[string]any{"action": "rollback", "version": 1}
	post(s.confirmHistory, in, 400)
	var p service.HistoryReview
	if err := json.Unmarshal([]byte(post(s.previewHistory, in, 200)), &p); err != nil || p.Stamp == "" {
		t.Fatal(p, err)
	}
	in["stamp"] = p.Stamp
	for range 2 {
		if !strings.Contains(post(s.confirmHistory, in, 200), `"version":3`) {
			t.Fatal("wrong version")
		}
	}
	// A manual review must identify the exact revision that was displayed.
	draft, rev, err := s.Service.Draft()
	if err != nil {
		t.Fatal(err)
	}
	draft.Test.Interval++
	rev, err = s.Service.SaveDraft(t.Context(), draft, rev)
	if err != nil {
		t.Fatal(err)
	}
	var review service.DraftReview
	if err := json.Unmarshal([]byte(post(s.reviewDraft, nil, 200)), &review); err != nil || review.Revision != rev || review.Stamp == "" {
		t.Fatal(review, err)
	}
	post(s.discardDraft, map[string]int64{"revision": rev - 1}, 409)
	post(s.discardDraft, map[string]int64{"revision": rev}, 200)
	post(s.publishReviewed, review, 409)
	if status, err := s.Service.Status(); err != nil || status.Version != 3 || status.Dirty {
		t.Fatal(status, err)
	}
}

func TestHistoryManualRetryReturnsOriginalVersion(t *testing.T) {
	var s server
	e := setup(t, func(o *Options) { s.Options = *o })
	e.signIn()
	e.publish()
	publish := func(raw []byte, want, current int64) {
		t.Helper()
		w := httptest.NewRecorder()
		s.wrap(s.publishReviewed)(w, httptest.NewRequest("POST", "/api/publish", bytes.NewReader(raw)))
		var result struct{ PublishedVersion, Version int64 }
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != 200 || result.PublishedVersion != want || result.Version != current {
			t.Errorf("expected receipt %d, live %d; got %d %s", want, current, w.Code, w.Body.String())
		}
	}
	var lost []byte
	for v := int64(2); v <= 3; v++ {
		cfg, rev, err := s.Service.Draft()
		if err != nil {
			t.Fatal(err)
		}
		cfg.Test.Interval++
		if _, err := s.Service.SaveDraft(t.Context(), cfg, rev); err != nil {
			t.Fatal(err)
		}
		review, err := s.Service.ReviewDraft()
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(review)
		if err != nil {
			t.Fatal(err)
		}
		publish(raw, v, v)
		if v == 2 {
			lost = raw
		}
	}
	publish(lost, 2, 3)
}
