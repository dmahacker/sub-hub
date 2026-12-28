package stats

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"subhub/internal/aitext"
)

var aiSafeName = regexp.MustCompile(`^[\pL\pN_-]{1,40}$`)
var aiSafeID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,100}$`)

// A caller can reuse aliases after restart but cannot test guessed raw
// addresses via filters. The signing key never leaves the traffic store.
func (db *DB) aiLabel(dim, raw string) string {
	if raw == "" || raw == DBNotApplicable || raw == queryOwn {
		return raw
	}
	switch dim {
	case "domain":
		return hostname(raw)
	case "outbound", "instance":
		return raw
	case "config", "device":
		if aiSafeID.MatchString(raw) {
			return raw
		}
	case "category", "line":
		if aiSafeName.MatchString(raw) && raw != "direct" && !aitext.Sensitive(raw) {
			return raw
		}
	case "rule":
		kind, payload, _ := strings.Cut(raw, ",")
		switch kind {
		case "MATCH":
			return kind
		case "DOMAIN", "DOMAIN-SUFFIX":
			if host := hostname(payload); host != "" {
				return kind + "," + host
			}
		}
	}
	mac := hmac.New(sha256.New, db.aiAliasKey)
	mac.Write([]byte(dim + "\x00" + raw))
	return dim + ":" + hex.EncodeToString(mac.Sum(nil)[:12])
}

type aiQueryRow struct {
	Instance string    `json:"instance"`
	From     time.Time `json:"from,omitzero"`
	To       time.Time `json:"to,omitzero"`
	QueryRow
}

type aiQueryResult struct {
	From        time.Time     `json:"from"`
	To          time.Time     `json:"to"`
	Granularity string        `json:"granularity,omitempty"`
	Coverage    QueryCoverage `json:"coverage"`
	Rows        []aiQueryRow  `json:"rows"`
	TotalRows   int           `json:"totalRows"`
	Truncated   bool          `json:"truncated"`
}

func aiColumn(dim string) string {
	switch dim {
	case "time":
		return "b.minute"
	case "device":
		return queryColumns["config"]
	case "instance", "config", "domain", "rule", "line", "category", "outbound", "sourceIP", "provider", "node":
		return queryColumns[dim]
	}
	return ""
}

// AIQuery uses Query's dimensions and pagination, but never combines instances
// or returns sessions, raw label filters or unscoped totals. Pass row.key back
// in filters for drilldown (including opaque labels).
func (db *DB) AIQuery(ctx context.Context, scope AIScope, now time.Time, q Query) (any, error) {
	if q.GroupBy == "" {
		q.GroupBy = "domain"
	}
	if aiColumn(q.GroupBy) == "" {
		return nil, ErrInvalidQuery
	}
	if q.To.IsZero() {
		q.To = now.Truncate(time.Minute)
	}
	if q.From.IsZero() {
		q.From = now.Truncate(time.Minute).Add(-time.Duration(min(7, scope.Days)) * 24 * time.Hour)
	}
	if q.Limit == 0 {
		q.Limit = 100
	}
	dims := []string{q.GroupBy}
	for dim, keys := range q.Filters {
		if aiColumn(dim) == "" || len(keys) > 100 {
			return nil, ErrInvalidQuery
		}
		for _, key := range keys {
			if len(key) > 512 {
				return nil, ErrInvalidQuery
			}
			if _, err := queryValue(dim, key); err != nil {
				return nil, err
			}
		}
		if len(keys) > 0 && dim != q.GroupBy && dim != "instance" {
			dims = append(dims, dim)
		}
	}
	groups := make(map[aiQueryRow]QueryAmount)
	r, err := db.aiRead(ctx, scope, now, q, func(a aiTraffic, r *Result) error {
		// Aggregate only the requested dimensions and filters in SQLite. Apply
		// drilldown to the public keys, never their private backing values.
		columns := []string{"b.instance_id", "l.outbound"}
		var group aiQueryRow
		var minute int64
		var outbound string
		var amount QueryAmount
		values := make([]string, len(dims))
		dest := []any{&group.Instance, &outbound}
		for i, dim := range dims {
			columns = append(columns, aiColumn(dim))
			if dim == "time" {
				dest = append(dest, &minute)
			} else {
				dest = append(dest, &values[i])
			}
		}
		dest = append(dest, &amount.Upload, &amount.Download)
		fields := strings.Join(columns, ",")
		rows, err := a.tx.QueryContext(ctx, `SELECT `+fields+`,sum(b.upload),sum(b.download)`+a.from+` GROUP BY `+fields, a.args...)
		if err != nil {
			return err
		}
		defer rows.Close()
	traffic:
		for rows.Next() {
			if err := rows.Scan(dest...); err != nil {
				return err
			}
			for i, dim := range dims {
				raw := values[i]
				if dim == "time" {
					// Use the same clipped calendar intervals as coverage. They
					// partition the SQL window even across repeated local hours.
					idx := sort.Search(len(r.Series), func(j int) bool { return r.Series[j].To.Unix() > minute })
					p := r.Series[idx]
					raw = p.From.Format(time.RFC3339) + "/" + p.To.Format(time.RFC3339)
					if i == 0 {
						group.From, group.To = p.From, p.To
					}
				} else {
					if dim == "device" {
						raw = a.owners[raw]
					}
					raw = db.aiLabel(dim, raw)
				}
				key, label := queryKey(dim, raw)
				if keys := q.Filters[dim]; len(keys) > 0 && !slices.Contains(keys, key) {
					continue traffic
				}
				if i == 0 {
					group.Key, group.Label = key, label
				}
			}
			total := groups[group]
			if !total.add(amount) || outbound == "unknown" && !r.Coverage.Unknown.add(amount) {
				return ErrInvalidQuery
			}
			groups[group] = total
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	result := aiQueryResult{From: r.From, To: r.To, Coverage: r.Coverage, Rows: []aiQueryRow{}, TotalRows: len(groups)}
	if q.GroupBy == "time" {
		result.Granularity = r.Granularity
	}
	if q.Offset >= len(groups) {
		return result, nil
	}
	rows := make([]aiQueryRow, 0, len(groups))
	for row, amount := range groups {
		row.QueryAmount = amount
		rows = append(rows, row)
	}
	slices.SortFunc(rows, func(a, b aiQueryRow) int {
		if q.GroupBy == "time" {
			return cmp.Or(a.From.Compare(b.From), cmp.Compare(a.Instance, b.Instance))
		}
		ta := uint64(a.Upload) + uint64(a.Download)
		tb := uint64(b.Upload) + uint64(b.Download)
		return cmp.Or(cmp.Compare(tb, ta), cmp.Compare(a.Instance, b.Instance), cmp.Compare(a.Key, b.Key))
	})
	end := min(len(rows), q.Offset+q.Limit)
	result.Rows = rows[q.Offset:end]
	result.Truncated = end < len(rows)
	return result, nil
}
