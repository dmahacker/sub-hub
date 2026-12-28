package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"

	"github.com/go-chi/chi/v5"

	"subhub/internal/stats"
)

// StatsManager owns instance writes, including address validation and testing
// a controller before enabling collection. Historical queries only need the DB.
type StatsManager interface {
	List(ctx context.Context) ([]stats.InstanceStatus, error)
	CreateMode(ctx context.Context, name, address, secret string, enabled bool, mode string) error
	UpdateMode(ctx context.Context, id, name string, enabled bool, secret *string, mode string) error
	TestMode(ctx context.Context, id, address string, secret *string, mode string) error
	Clear(ctx context.Context, id string) error
	Delete(ctx context.Context, id string) error
}

var statsUnavailable = httpError{http.StatusServiceUnavailable, "流量统计暂不可用"}

func (s *server) hasStatsManager() bool {
	// A nil *stats.Manager passed through Options isn't a nil interface.
	m := reflect.ValueOf(s.StatsManager)
	return s.StatsDB != nil && m.IsValid() && (m.Kind() != reflect.Pointer || !m.IsNil())
}

func (s *server) withStatsManager(h handler) handler {
	if !s.hasStatsManager() {
		return func(http.ResponseWriter, *http.Request) error { return statsUnavailable }
	}
	return h
}

// Never pass raw database, controller or wrapped errors to fail: they may
// contain credentials, controller addresses or traffic details.
func statsError(err error) error {
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return httpError{http.StatusNotFound, "采集实例不存在"}
	case errors.Is(err, stats.ErrInvalidInstance):
		return httpError{http.StatusBadRequest, "实例设置不正确或地址重复"}
	case errors.Is(err, stats.ErrInvalidAddress):
		return httpError{http.StatusBadRequest, "控制器地址不正确"}
	case errors.Is(err, stats.ErrInvalidQuery):
		return httpError{http.StatusBadRequest, "统计查询条件不正确"}
	case errors.Is(err, stats.ErrUnauthorized):
		return httpError{http.StatusBadGateway, "控制器鉴权失败，请检查密钥"}
	case errors.Is(err, stats.ErrOffline):
		return httpError{http.StatusBadGateway, "无法连接控制器"}
	case errors.Is(err, stats.ErrInvalidPage):
		return httpError{http.StatusBadGateway, "控制器分钟统计数据不合法"}
	case errors.Is(err, stats.ErrIncompatible):
		return httpError{http.StatusBadGateway, "控制器响应格式不兼容"}
	default:
		return statsUnavailable
	}
}

func statsWrite(w http.ResponseWriter, err error) error {
	if err != nil {
		return statsError(err)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// Reject unknown fields rather than silently ignoring an address on update.
func readStats(w http.ResponseWriter, r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	err := dec.Decode(v)
	if err == nil {
		err = dec.Decode(&struct{}{})
		if err == io.EOF {
			return nil
		}
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return httpError{http.StatusRequestEntityTooLarge, "内容过大"}
	}
	return httpError{http.StatusBadRequest, "请求格式不正确"}
}

func (s *server) statsInstances(w http.ResponseWriter, r *http.Request) error {
	list, err := s.StatsManager.List(r.Context())
	if err != nil {
		return statsError(err)
	}
	size, err := s.StatsDB.SizeBytes()
	if err != nil {
		return statsUnavailable
	}
	if list == nil {
		list = []stats.InstanceStatus{}
	}
	reply(w, http.StatusOK, map[string]any{"instances": list, "sizeBytes": size, "retentionDays": stats.DBRetentionDays})
	return nil
}

// Only omission selects the compatibility default. Never silently treat an
// invalid mode as a request for the high-frequency snapshot collector.
type statsMode string

func (m *statsMode) UnmarshalJSON(data []byte) error {
	var mode string
	if json.Unmarshal(data, &mode) != nil || (mode != stats.ModeNative && mode != stats.ModeSnapshot) {
		return stats.ErrInvalidInstance
	}
	*m = statsMode(mode)
	return nil
}

func (s *server) createStatsInstance(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Name    string    `json:"name"`
		Address string    `json:"address"`
		Secret  string    `json:"secret"`
		Enabled *bool     `json:"enabled"`
		Mode    statsMode `json:"mode"`
	}
	if err := readStats(w, r, &in); err != nil {
		return err
	}
	if in.Enabled == nil {
		return statsError(stats.ErrInvalidInstance)
	}
	return statsWrite(w, s.StatsManager.CreateMode(r.Context(), in.Name, in.Address, in.Secret, *in.Enabled, string(in.Mode)))
}

func (s *server) updateStatsInstance(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Name    string    `json:"name"`
		Secret  *string   `json:"secret"`
		Enabled *bool     `json:"enabled"`
		Mode    statsMode `json:"mode"`
	}
	if err := readStats(w, r, &in); err != nil {
		return err
	}
	if in.Enabled == nil {
		return statsError(stats.ErrInvalidInstance)
	}
	return statsWrite(w, s.StatsManager.UpdateMode(r.Context(), chi.URLParam(r, "id"), in.Name, *in.Enabled, in.Secret, string(in.Mode)))
}

func (s *server) testStatsInstance(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		ID      string    `json:"id"`
		Address string    `json:"address"`
		Secret  *string   `json:"secret"`
		Mode    statsMode `json:"mode"`
	}
	if err := readStats(w, r, &in); err != nil {
		return err
	}
	if (in.ID == "") == (in.Address == "") {
		return statsError(stats.ErrInvalidInstance)
	}
	return statsWrite(w, s.StatsManager.TestMode(r.Context(), in.ID, in.Address, in.Secret, string(in.Mode)))
}

func (s *server) clearStatsInstance(w http.ResponseWriter, r *http.Request) error {
	return s.eraseInstance(w, r, s.StatsManager.Clear)
}

func (s *server) deleteStatsInstance(w http.ResponseWriter, r *http.Request) error {
	return s.eraseInstance(w, r, s.StatsManager.Delete)
}

func (s *server) eraseInstance(w http.ResponseWriter, r *http.Request, erase func(context.Context, string) error) error {
	id := chi.URLParam(r, "id")
	if err := erase(r.Context(), id); err != nil {
		return statsError(err)
	}
	if s.ai != nil {
		if err := s.ai.ClearInstance(id); err != nil {
			return httpError{500, "统计已清空，但 AI 记录清理失败，请在 AI 页面清除记录"}
		}
	}
	return statsWrite(w, nil)
}

func (s *server) statsQuery(w http.ResponseWriter, r *http.Request) error {
	if s.StatsDB == nil {
		return statsUnavailable
	}
	var q stats.Query
	if err := readStats(w, r, &q); err != nil {
		return err
	}
	result, err := s.StatsDB.Query(r.Context(), q, s.Now())
	if err != nil {
		return statsError(err)
	}
	reply(w, http.StatusOK, result)
	return nil
}
