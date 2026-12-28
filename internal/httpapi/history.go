package httpapi

import (
	"net/http"

	"subhub/internal/service"
)

func (s *server) compareHistory(w http.ResponseWriter, r *http.Request) error {
	var in struct{ From, To int64 }
	if err := read(w, r, &in); err != nil {
		return err
	}
	diff, err := s.Service.CompareHistory(in.From, in.To)
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, diff)
	return nil
}

type historyRequest struct {
	Action  string `json:"action"`
	Version int64  `json:"version"`
	Stamp   string `json:"stamp"`
}

func (s *server) previewHistory(w http.ResponseWriter, r *http.Request) error {
	var in historyRequest
	if err := read(w, r, &in); err != nil {
		return err
	}
	result, err := s.Service.HistoryPreview(r.Context(), in.Action, in.Version)
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, result)
	return nil
}

func (s *server) confirmHistory(w http.ResponseWriter, r *http.Request) error {
	var in historyRequest
	if err := read(w, r, &in); err != nil {
		return err
	}
	version, err := s.Service.ConfirmHistory(r.Context(), in.Action, in.Version, in.Stamp)
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, map[string]int64{"version": version})
	return nil
}

func (s *server) regenerateHistory(w http.ResponseWriter, r *http.Request) error {
	if err := s.Service.Regenerate(r.Context()); err != nil {
		return err
	}
	return s.status(w, r)
}

func (s *server) discardDraft(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Revision int64 }
	if err := read(w, r, &in); err != nil {
		return err
	}
	if err := s.Service.DiscardDraft(in.Revision); err != nil {
		return err
	}
	return s.draft(w, r)
}

func (s *server) reviewDraft(w http.ResponseWriter, _ *http.Request) error {
	review, err := s.Service.ReviewDraft()
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, review)
	return nil
}

func (s *server) publishReviewed(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Revision int64
		Stamp    string
	}
	if err := read(w, r, &in); err != nil {
		return err
	}
	version, err := s.Service.PublishReviewed(r.Context(), in.Revision, in.Stamp)
	if err != nil {
		return err
	}
	status, err := s.Service.Status()
	if err != nil {
		return err
	}
	// Keep the live status fields for legacy clients. A retry can refer to
	// an earlier publication than the one currently serving devices.
	reply(w, http.StatusOK, struct {
		service.Status
		PublishedVersion int64 `json:"publishedVersion"`
	}{status, version})
	return nil
}
