package stats

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
)

var ErrInvalidQuery = errors.New("invalid traffic query")

type Query struct {
	From      time.Time           `json:"from"`
	To        time.Time           `json:"to"`
	Timezone  string              `json:"timezone"`
	Instances []string            `json:"instances"`
	GroupBy   string              `json:"groupBy"`
	Filters   map[string][]string `json:"filters"`
	Offset    int                 `json:"offset"`
	Limit     int                 `json:"limit"`
}

type QueryAmount struct {
	Upload   int64 `json:"upload"`
	Download int64 `json:"download"`
}

type QuerySummary struct {
	Total   QueryAmount `json:"total"`
	Proxy   QueryAmount `json:"proxy"`
	Direct  QueryAmount `json:"direct"`
	Unknown QueryAmount `json:"unknown"`
}

type QueryPoint struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
	QueryAmount
	CoveredSeconds  float64 `json:"coveredSeconds"`
	ExpectedSeconds float64 `json:"expectedSeconds"`
}

type QueryRow struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	QueryAmount
}

type QueryInstanceCoverage struct {
	ID              string  `json:"id"`
	CoveredSeconds  float64 `json:"coveredSeconds"`
	ExpectedSeconds float64 `json:"expectedSeconds"`
}

type QueryCoverage struct {
	CoveredSeconds  float64                 `json:"coveredSeconds"`
	ExpectedSeconds float64                 `json:"expectedSeconds"`
	Unknown         QueryAmount             `json:"unknown"`
	Instances       []QueryInstanceCoverage `json:"instances"`
}

type QuerySession struct {
	ID         string    `json:"id"`
	InstanceID string    `json:"instanceId"`
	From       time.Time `json:"from"`
	To         time.Time `json:"to"`
	State      string    `json:"state"`
	Device     string    `json:"device"`
	Config     string    `json:"config"`
}

type Result struct {
	Summary     QuerySummary   `json:"summary"`
	Series      []QueryPoint   `json:"series"`
	Rows        []QueryRow     `json:"rows"`
	TotalRows   int            `json:"totalRows"`
	Coverage    QueryCoverage  `json:"coverage"`
	Conflicts   int64          `json:"conflicts"`
	Sessions    []QuerySession `json:"sessions"`
	Granularity string         `json:"granularity"`
	From        time.Time      `json:"from"`
	To          time.Time      `json:"to"`
}

// Only these fixed expressions enter SQL. Config is a property of the
// connection's origin, even when that segment is outside the requested range.
var queryColumns = map[string]string{
	"instance": "b.instance_id", "sourceIP": "l.source_ip", "domain": "l.domain",
	"rule": "l.rule", "category": "l.category", "line": "l.line",
	// Only a confirmed self-hosted proxy has a non-applicable provider.
	// Use a query-only NUL-prefixed value (not a valid name) for both
	// grouping and filtering, including data collected before the split.
	"provider": `CASE WHEN l.provider=char(0) AND l.outbound='proxy' THEN char(0)||'own' ELSE l.provider END`,
	"node":     "l.node", "outbound": "l.outbound", "chain": "l.chain",
	"config": "coalesce(s.config,'')", "originSession": "b.origin", "observedSession": "b.observed",
}

const queryOwn = DBNotApplicable + "own"

func queryRawID(dim string) bool {
	return dim == "instance" || dim == "config" || dim == "originSession" || dim == "observedSession"
}

func queryKey(dim, value string) (key, label string) {
	switch value {
	case "":
		if dim == "domain" {
			return ":missing", "无域名"
		}
		return ":missing", "未识别"
	case queryOwn:
		return ":own", "自建节点"
	case DBNotApplicable:
		if dim == "provider" || dim == "line" || dim == "node" {
			return ":direct", "直连"
		}
		return ":na", "不适用"
	}
	if dim == "outbound" {
		label = map[string]string{"direct": "直连", "proxy": "代理", "unknown": "未识别"}[value]
		return "v:" + value, label
	}
	if queryRawID(dim) {
		return value, value
	}
	return "v:" + value, value
}

func queryValue(dim, key string) (string, error) {
	if key == "" || strings.IndexByte(key, 0) >= 0 {
		return "", ErrInvalidQuery
	}
	switch key {
	case ":missing":
		return "", nil
	case ":na":
		return DBNotApplicable, nil
	case ":direct":
		if dim == "provider" || dim == "line" || dim == "node" {
			return DBNotApplicable, nil
		}
		return "", ErrInvalidQuery
	case ":own":
		if dim == "provider" {
			return queryOwn, nil
		}
		return "", ErrInvalidQuery
	}
	if queryRawID(dim) {
		return key, nil
	}
	if v, ok := strings.CutPrefix(key, "v:"); ok && v != "" {
		return v, nil
	}
	return "", ErrInvalidQuery
}

// Bind a list as one parameter so multi-select does not depend on SQLite's
// variable limit. The lists consist exclusively of strings.
func queryList(values []string) string {
	data, _ := json.Marshal(values)
	return string(data)
}

func (q Query) trafficSQL() (string, []any, error) {
	group := queryColumns[q.GroupBy]
	if group == "" {
		return "", nil, ErrInvalidQuery
	}
	var conditions []string
	var args []any
	for dim, keys := range q.Filters {
		column := queryColumns[dim]
		if column == "" {
			return "", nil, ErrInvalidQuery
		}
		if len(keys) == 0 || dim == "instance" {
			continue
		}
		values := make([]string, len(keys))
		for i, key := range keys {
			v, err := queryValue(dim, key)
			if err != nil {
				return "", nil, err
			}
			values[i] = v
			if dim == "provider" && key == ":na" {
				// Older clients selected both direct and self-hosted traffic.
				values = append(values, queryOwn)
			}
		}
		conditions = append(conditions, column+" IN (SELECT value FROM json_each(?))")
		args = append(args, queryList(values))
	}
	// NULL groups are nonmatches. Keep them in the same scan to count
	// unfiltered unknown traffic, distinct from a missing (empty) label.
	if len(conditions) > 0 {
		group = "CASE WHEN " + strings.Join(conditions, " AND ") + " THEN " + group + " END"
	}
	join := ""
	if q.GroupBy == "config" || len(q.Filters["config"]) > 0 {
		join = " LEFT JOIN segments s ON s.instance_id=b.instance_id AND s.id=b.origin"
	}
	return `SELECT ` + group + `,l.outbound,sum(b.upload),sum(b.download)
		FROM buckets b JOIN labels l ON l.id=b.label_id` + join + `
		WHERE b.instance_id IN (SELECT value FROM json_each(?)) AND b.minute>=? AND b.minute<?
		GROUP BY 1,2`, args, nil
}

func (q Query) calendar() (Result, error) {
	span := q.To.Sub(q.From)
	if span <= 0 || span > DBRetentionDays*24*time.Hour || q.Offset < 0 || q.Limit < 0 || q.Limit > 100 ||
		q.Timezone == "" || q.Timezone == "Local" || slices.Contains(q.Instances, "") || slices.Contains(q.Filters["instance"], "") {
		return Result{}, ErrInvalidQuery
	}
	for _, t := range []time.Time{q.From, q.To} {
		if !t.Equal(t.Truncate(time.Minute)) || !t.Equal(time.Unix(0, t.UnixNano())) {
			return Result{}, ErrInvalidQuery
		}
	}
	loc, err := time.LoadLocation(q.Timezone)
	if err != nil {
		return Result{}, ErrInvalidQuery
	}
	r := Result{From: q.From.In(loc), To: q.To.In(loc), Rows: []QueryRow{}, Sessions: []QuerySession{}, Coverage: QueryCoverage{Instances: []QueryInstanceCoverage{}}}
	switch {
	case span <= 6*time.Hour:
		r.Granularity = "minute"
	case span <= 7*24*time.Hour:
		r.Granularity = "hour"
	default:
		r.Granularity = "day"
	}
	// Walk actual stored minutes, not wall-clock durations. A local hour can
	// repeat, and some zones skip midnight or change offsets by half an hour.
	start := r.From
	_, offset := start.Zone()
	for t := start.Add(time.Minute); !t.After(r.To); t = t.Add(time.Minute) {
		_, nextOffset := t.Zone()
		newHour := t.Minute() == 0 || nextOffset != offset
		if r.Granularity == "minute" || t.Equal(r.To) || t.YearDay() != start.YearDay() || r.Granularity == "hour" && newHour {
			r.Series = append(r.Series, QueryPoint{From: start, To: t})
			start, offset = t, nextOffset
		}
	}
	return r, nil
}

// Query reads all tables in a single deferred WAL snapshot. No writer lock
// is needed, and aggregation and pagination never use the collector's state.
func (db *DB) Query(ctx context.Context, q Query, now time.Time) (Result, error) {
	r, err := q.calendar()
	if err != nil {
		return Result{}, err
	}
	statement, args, err := q.trafficSQL()
	if err != nil {
		return Result{}, err
	}
	tx, err := db.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Result{}, err
	}
	defer tx.Rollback()
	names, err := r.queryInstances(ctx, tx, q)
	if err != nil || len(names) == 0 {
		return r, err
	}
	ids := make([]string, len(r.Coverage.Instances))
	for i, in := range r.Coverage.Instances {
		ids[i] = in.ID
	}
	selected := queryList(ids)
	if err := r.queryTimeline(ctx, tx, selected); err != nil {
		return Result{}, err
	}
	if err := r.queryCoverage(ctx, tx, selected, now); err != nil {
		return Result{}, err
	}
	traffic, err := tx.PrepareContext(ctx, statement)
	if err != nil {
		return Result{}, err
	}
	defer traffic.Close()
	groups := make(map[string]QueryAmount)
	for i := range r.Series {
		point := &r.Series[i]
		params := append(args, selected, point.From.Unix(), point.To.Unix())
		if err := r.queryTraffic(ctx, traffic, params, point, groups); err != nil {
			return Result{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return Result{}, err
	}
	r.page(q, names, groups)
	return r, nil
}

func (r *Result) queryInstances(ctx context.Context, tx *sql.Tx, q Query) (map[string]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id,name FROM instances ORDER BY rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names := make(map[string]string)
	filter := q.Filters["instance"]
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		if len(q.Instances) > 0 && !slices.Contains(q.Instances, id) || len(filter) > 0 && !slices.Contains(filter, id) {
			continue
		}
		names[id] = name
		r.Coverage.Instances = append(r.Coverage.Instances, QueryInstanceCoverage{ID: id})
	}
	return names, rows.Err()
}

func (r *Result) queryTimeline(ctx context.Context, tx *sql.Tx, selected string) error {
	err := tx.QueryRowContext(ctx, `SELECT coalesce(sum(count),0) FROM conflicts
		WHERE instance_id IN (SELECT value FROM json_each(?)) AND minute>=? AND minute<?`,
		selected, r.From.Unix(), r.To.Unix()).Scan(&r.Conflicts)
	if err != nil {
		return err
	}
	// Snapshot detections are inclusive, even on zero-duration runs. Native
	// epochs require a traffic observation in the requested minutes: neither
	// an idle gap nor an origin-only reference is an observation.
	rows, err := tx.QueryContext(ctx, `SELECT id,instance_id,from_ns,to_ns,state,device,config FROM segments s
		WHERE instance_id IN (SELECT value FROM json_each(?)) AND to_ns>=? AND from_ns<?
		AND (s.id NOT GLOB ? OR EXISTS (
			SELECT 1 FROM buckets b WHERE b.instance_id=s.instance_id AND b.observed=s.id AND b.minute>=? AND b.minute<?))
		ORDER BY from_ns,instance_id,id`, selected, r.From.UnixNano(), r.To.UnixNano(), nativeSegmentPrefix+"*", r.From.Unix(), r.To.Unix())
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var s QuerySession
		var from, to int64
		if err := rows.Scan(&s.ID, &s.InstanceID, &from, &to, &s.State, &s.Device, &s.Config); err != nil {
			return err
		}
		s.From = time.Unix(0, from).In(r.From.Location())
		s.To = time.Unix(0, to).In(r.From.Location())
		r.Sessions = append(r.Sessions, s)
	}
	return rows.Err()
}

func (r *Result) queryCoverage(ctx context.Context, tx *sql.Tx, selected string, now time.Time) error {
	// Storage has already unioned spans within each UTC minute. Each point
	// starts on a minute boundary; clip only its elapsed end.
	stmt, err := tx.PrepareContext(ctx, `SELECT instance_id,sum(min(to_ns,?)-from_ns) FROM coverage
		WHERE instance_id IN (SELECT value FROM json_each(?)) AND minute>=? AND minute<? AND from_ns<?
		GROUP BY instance_id`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	byInstance := make(map[string]time.Duration)
	count := float64(len(r.Coverage.Instances))
	for i := range r.Series {
		p := &r.Series[i]
		elapsed := min(p.To.Sub(p.From), now.Sub(p.From))
		if elapsed <= 0 {
			break
		}
		p.ExpectedSeconds = elapsed.Seconds() * count
		end := p.From.Add(elapsed).UnixNano()
		rows, err := stmt.QueryContext(ctx, end, selected, p.From.Unix(), p.To.Unix(), end)
		if err != nil {
			return err
		}
		var covered time.Duration
		for rows.Next() {
			var id string
			var ns int64
			if err := rows.Scan(&id, &ns); err != nil {
				rows.Close()
				return err
			}
			covered += time.Duration(ns)
			byInstance[id] += time.Duration(ns)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		p.CoveredSeconds = covered.Seconds()
	}
	elapsed := max(0, min(r.To.Sub(r.From), now.Sub(r.From))).Seconds()
	r.Coverage.ExpectedSeconds = elapsed * count
	for i := range r.Coverage.Instances {
		in := &r.Coverage.Instances[i]
		in.ExpectedSeconds = elapsed
		in.CoveredSeconds = byInstance[in.ID].Seconds()
		r.Coverage.CoveredSeconds += in.CoveredSeconds
	}
	return nil
}

func (a *QueryAmount) add(b QueryAmount) bool {
	a.Upload += b.Upload
	a.Download += b.Download
	return a.Upload >= 0 && a.Download >= 0
}

func (r *Result) queryTraffic(ctx context.Context, stmt *sql.Stmt, args []any, point *QueryPoint, groups map[string]QueryAmount) error {
	rows, err := stmt.QueryContext(ctx, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var group sql.NullString
		var outbound string
		var amount QueryAmount
		if err := rows.Scan(&group, &outbound, &amount.Upload, &amount.Download); err != nil {
			return err
		}
		if outbound == "unknown" && !r.Coverage.Unknown.add(amount) {
			return errors.New("traffic amount overflow")
		}
		if !group.Valid {
			continue
		}
		// Each subtotal is a subset of the checked, nonnegative total.
		if !r.Summary.Total.add(amount) {
			return errors.New("traffic amount overflow")
		}
		switch outbound {
		case "proxy":
			r.Summary.Proxy.add(amount)
		case "direct":
			r.Summary.Direct.add(amount)
		case "unknown":
			r.Summary.Unknown.add(amount)
		}
		point.QueryAmount.add(amount)
		value := groups[group.String]
		value.add(amount)
		groups[group.String] = value
	}
	return rows.Err()
}

func (r *Result) page(q Query, names map[string]string, groups map[string]QueryAmount) {
	r.TotalRows = len(groups)
	if q.Offset >= r.TotalRows {
		return
	}
	rows := make([]QueryRow, 0, len(groups))
	for raw, amount := range groups {
		key, label := queryKey(q.GroupBy, raw)
		if q.GroupBy == "instance" {
			label = names[raw]
		}
		rows = append(rows, QueryRow{Key: key, Label: label, QueryAmount: amount})
	}
	slices.SortFunc(rows, func(a, b QueryRow) int {
		ta := uint64(a.Upload) + uint64(a.Download)
		tb := uint64(b.Upload) + uint64(b.Download)
		return cmp.Or(cmp.Compare(tb, ta), cmp.Compare(a.Key, b.Key))
	})
	if q.Limit == 0 {
		q.Limit = 100
	}
	r.Rows = append(r.Rows, rows[q.Offset:min(len(rows), q.Offset+q.Limit)]...)
}
