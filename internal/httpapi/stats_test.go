package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"subhub/internal/stats"
)

func TestStatsInstanceStatus(t *testing.T) {
	at := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	status := stats.InstanceStatus{
		Instance: stats.Instance{ID: "a", Mode: stats.ModeNative, Name: "router", Address: "ws://router:9090", Enabled: true, HasSecret: true, Generation: 12, Sequence: 3},
		Status:   "collecting", LastSample: &at, LastSealedAt: &at, LastGap: "clock", LastGapAt: &at,
		Identity: stats.IdentityStatus{State: "latest", Device: "home", Config: "public", CheckedAt: &at},
	}
	data, err := json.Marshal(status)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"id": "a", "name": "router", "address": "ws://router:9090", "enabled": true, "hasSecret": true,
		"mode": "native", "lastSealedAt": "2026-12-27T12:00:00Z", "lastGap": "clock", "lastGapAt": "2026-12-27T12:00:00Z",
		"status": "collecting", "lastSample": "2026-12-27T12:00:00Z", "lastCommit": nil,
		"identity": map[string]any{"state": "latest", "device": "home", "config": "public", "generatedAt": nil, "latestAt": nil, "checkedAt": "2026-12-27T12:00:00Z"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected status: %s", data)
	}
}

func TestStatsRoutesUnavailable(t *testing.T) {
	e := setup(t)
	e.want(401, e.do("GET", "/api/stats/instances", nil))
	e.signIn()
	for _, route := range []struct{ method, path string }{
		{"GET", "/instances"}, {"POST", "/instances"}, {"PUT", "/instances/a"},
		{"DELETE", "/instances/a"}, {"POST", "/instances/test"}, {"POST", "/instances/a/clear"}, {"POST", "/query"},
	} {
		e.want(503, e.do(route.method, "/api/stats"+route.path, nil))
	}
	path := e.publish()
	e.cookie = nil
	e.want(200, e.do("GET", path, nil))
}

func TestStatsRoutesMissingDependency(t *testing.T) {
	m := &fakeStatsManager{}
	e := setup(t, func(o *Options) { o.StatsManager = m })
	e.signIn()
	e.want(503, e.do("POST", instancesPath+"/test", `{"id":"a"}`))
	if len(m.calls) != 0 {
		t.Fatal("unavailable storage should disable instance management")
	}
	db := statsDB(t)
	e = setup(t, func(o *Options) { o.StatsDB = db })
	e.signIn()
	e.want(503, e.do("GET", instancesPath, nil))
}

const instancesPath = "/api/stats/instances"

type statsCall struct {
	method, id, name, address, mode string
	enabled                         bool
	secret                          *string
}

type fakeStatsManager struct {
	calls []statsCall
	list  []stats.InstanceStatus
	err   error
}

func (m *fakeStatsManager) List(context.Context) ([]stats.InstanceStatus, error) {
	return m.list, m.err
}

func (m *fakeStatsManager) CreateMode(_ context.Context, name, address, secret string, enabled bool, mode string) error {
	m.calls = append(m.calls, statsCall{method: "create", mode: mode, name: name, address: address, enabled: enabled, secret: &secret})
	return m.err
}

func (m *fakeStatsManager) UpdateMode(_ context.Context, id, name string, enabled bool, secret *string, mode string) error {
	m.calls = append(m.calls, statsCall{method: "update", mode: mode, id: id, name: name, enabled: enabled, secret: secret})
	return m.err
}

func (m *fakeStatsManager) TestMode(_ context.Context, id, address string, secret *string, mode string) error {
	m.calls = append(m.calls, statsCall{method: "test", mode: mode, id: id, address: address, secret: secret})
	return m.err
}

func (m *fakeStatsManager) Clear(_ context.Context, id string) error {
	m.calls = append(m.calls, statsCall{method: "clear", id: id})
	return m.err
}

func (m *fakeStatsManager) Delete(_ context.Context, id string) error {
	m.calls = append(m.calls, statsCall{method: "delete", id: id})
	return m.err
}

func statsDB(t *testing.T) *stats.DB {
	t.Helper()
	db, err := stats.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestStatsRoutes(t *testing.T) {
	db, m := statsDB(t), &fakeStatsManager{}
	e := setup(t, func(o *Options) { o.StatsDB, o.StatsManager = db, m })
	e.signIn()
	w := e.want(200, e.do("GET", instancesPath, nil))
	size, err := db.SizeBytes()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"instances": []any{}, "sizeBytes": float64(size), "retentionDays": float64(stats.DBRetentionDays)}
	if !reflect.DeepEqual(decode[map[string]any](t, w), want) || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("unexpected empty list: %s", w.Body)
	}
	secret, clear := "test-secret", ""
	for _, tc := range []struct {
		method, path, body string
		want               statsCall
	}{
		{"POST", "", `{"name":"router","address":"ws://router:9090","enabled":true,"secret":"test-secret"}`, statsCall{method: "create", name: "router", address: "ws://router:9090", enabled: true, secret: &secret}},
		{"POST", "", `{"name":"router","address":"ws://router:9090","enabled":true,"secret":"test-secret","mode":"native"}`, statsCall{method: "create", name: "router", address: "ws://router:9090", enabled: true, secret: &secret, mode: "native"}},
		{"PUT", "/a", `{"name":"new","enabled":true,"mode":"snapshot"}`, statsCall{method: "update", id: "a", name: "new", enabled: true, mode: "snapshot"}},
		{"POST", "/test", `{"id":"a","mode":"native"}`, statsCall{method: "test", id: "a", mode: "native"}},
		{"PUT", "/a", `{"name":"new","enabled":false}`, statsCall{method: "update", id: "a", name: "new"}},
		{"PUT", "/a", `{"name":"new","enabled":true,"secret":""}`, statsCall{method: "update", id: "a", name: "new", enabled: true, secret: &clear}},
		{"PUT", "/a", `{"name":"new","enabled":true,"secret":"test-secret"}`, statsCall{method: "update", id: "a", name: "new", enabled: true, secret: &secret}},
		{"POST", "/test", `{"id":"a"}`, statsCall{method: "test", id: "a"}},
		{"POST", "/test", `{"id":"a","secret":"test-secret"}`, statsCall{method: "test", id: "a", secret: &secret}},
		{"POST", "/test", `{"address":"wss://new:443","secret":"test-secret"}`, statsCall{method: "test", address: "wss://new:443", secret: &secret}},
		{"POST", "/a/clear", "", statsCall{method: "clear", id: "a"}},
		{"DELETE", "/a", "", statsCall{method: "delete", id: "a"}},
	} {
		m.calls = nil
		path := instancesPath + tc.path
		e.want(403, e.do(tc.method, path, tc.body, func(r *http.Request) { r.Header.Set("Origin", "https://other.example") }))
		w := e.want(204, e.do(tc.method, path, tc.body))
		if w.Body.Len() != 0 || !reflect.DeepEqual(m.calls, []statsCall{tc.want}) {
			t.Errorf("%s %s: unexpected response body or manager call: %v", tc.method, path, m.calls)
		}
	}
	m.list = []stats.InstanceStatus{{Instance: stats.Instance{ID: "a", HasSecret: true}, Status: "disabled", Identity: stats.IdentityStatus{State: "unknown"}}}
	w = e.want(200, e.do("GET", instancesPath, nil))
	if !strings.Contains(w.Body.String(), `"hasSecret":true`) || strings.Contains(w.Body.String()+e.log.String(), secret) {
		t.Fatal("missing secret indicator or leaked secret")
	}
}

func TestStatsRoutesRejectInvalidRequests(t *testing.T) {
	db, m := statsDB(t), &fakeStatsManager{}
	e := setup(t, func(o *Options) { o.StatsDB, o.StatsManager = db, m })
	e.signIn()
	for _, tc := range []struct{ method, path, body string }{
		{"POST", "", `{"name":"router","address":"ws://router:9090"}`},
		{"POST", "", `{"name":"router","address":"ws://router:9090","enabled":null}`},
		{"PUT", "/a", `{"name":"new"}`},
		{"PUT", "/a", `{"name":"new","enabled":false,"address":"ws://other:9090"}`},
		{"POST", "/test", `{"id":"a","address":"ws://other:9090"}`},
		{"POST", "/test", `{}`},
		{"POST", "/test", `{"id":"a","mode":""}`},
		{"PUT", "/a", `{"name":"new","enabled":true,"mode":"auto"}`},
		{"POST", "", `{"name":"router","address":"ws://router:9090","enabled":true,"mode":null}`},
		{"POST", "/test", `{"id":""}`},
		{"POST", "/test", `{"id":"a"} {}`},
		{"POST", "/test", `{"secret":"test-secret"`},
		{"POST", "/test", `{"id":"a","test-secret":true}`},
	} {
		w := e.want(400, e.do(tc.method, instancesPath+tc.path, tc.body))
		if strings.Contains(w.Body.String(), "test-secret") {
			t.Fatal("decoder error leaked request data")
		}
	}
	e.want(413, e.do("POST", instancesPath+"/test", `{"id":"a","secret":"`+strings.Repeat("a", maxBody)+`"}`))
	if len(m.calls) > 0 || strings.Contains(e.log.String(), "test-secret") {
		t.Fatal("invalid input reached the manager or logs")
	}
}

func TestStatsRoutesRedactErrors(t *testing.T) {
	db, m := statsDB(t), &fakeStatsManager{}
	e := setup(t, func(o *Options) { o.StatsDB, o.StatsManager = db, m })
	e.signIn()
	for _, tc := range []struct {
		err  error
		code int
	}{
		{stats.ErrInvalidInstance, 400}, {stats.ErrInvalidAddress, 400}, {sql.ErrNoRows, 404},
		{stats.ErrUnauthorized, 502}, {stats.ErrOffline, 502}, {stats.ErrTooLarge, 502},
		{stats.ErrInvalidPage, 502},
		{errors.New("sql: unexpected storage error"), 503},
	} {
		m.err = fmt.Errorf("test-secret 192.0.2.123 private.example: %w", tc.err)
		w := e.want(tc.code, e.do("POST", instancesPath+"/test", `{"id":"a"}`))
		if decode[errorBody](t, w).Error == "" || strings.Contains(w.Body.String(), tc.err.Error()) {
			t.Fatalf("unexpected error response: %s", w.Body)
		}
		for _, value := range []string{"test-secret", "192.0.2.123", "private.example"} {
			if strings.Contains(w.Body.String()+e.log.String(), value) {
				t.Fatal("manager error was not redacted")
			}
		}
	}
	e.want(503, e.do("GET", instancesPath, nil))
}

func TestStatsQuery(t *testing.T) {
	db := statsDB(t)
	var manager *fakeStatsManager
	e := setup(t, func(o *Options) { o.StatsDB, o.StatsManager = db, manager })
	e.signIn()
	e.want(503, e.do("GET", instancesPath, nil))
	ctx := t.Context()
	in, err := db.CreateInstance(ctx, "router", "ws://router:9090", "test-secret", false)
	if err != nil {
		t.Fatal(err)
	}
	start := e.now.Truncate(time.Minute)
	seg := stats.Segment{ID: "observed", From: start, To: start.Add(10 * time.Second)}
	if err := db.Commit(ctx, stats.Batch{InstanceID: in.ID, Generation: in.Generation, Sequence: 1, Rows: []stats.BucketRow{
		{Minute: start, Observed: seg, Outbound: "direct", Domain: "private.example", Download: 7},
		{Minute: start, Observed: seg, Outbound: "direct", Domain: "excluded.example", Download: 8},
	}}); err != nil {
		t.Fatal(err)
	}
	e.now = start.Add(20 * time.Second)
	q := stats.Query{From: start, To: start.Add(time.Minute), Timezone: "UTC", Instances: []string{in.ID}, GroupBy: "domain", Limit: 10}
	const path = "/api/stats/query"
	e.want(403, e.do("POST", path, q, func(r *http.Request) { r.Header.Del("Origin") }))
	all := decode[stats.Result](t, e.want(200, e.do("POST", path, q)))
	if len(all.Rows) != 2 || all.Rows[1].Label != "private.example" {
		t.Fatalf("unexpected groups: %v", all.Rows)
	}
	q.Filters = map[string][]string{"domain": {all.Rows[1].Key}}
	w := e.want(200, e.do("POST", path, q))
	got := decode[stats.Result](t, w)
	if got.Summary.Total.Download != 7 || len(got.Rows) != 1 || got.Rows[0].Label != "private.example" || got.Coverage.ExpectedSeconds != 20 || strings.Contains(w.Body.String(), "test-secret") {
		t.Fatalf("unexpected query result: %s", w.Body)
	}
	invalid := q
	invalid.GroupBy = "private.example"
	e.want(400, e.do("POST", path, invalid))
	e.want(400, e.do("POST", path, `{"from":"private.example"}`))
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	w = e.want(503, e.do("POST", path, q))
	if strings.Contains(w.Body.String(), "sql:") || strings.Contains(e.log.String(), "private.example") {
		t.Fatal("database or filter details leaked")
	}
}
