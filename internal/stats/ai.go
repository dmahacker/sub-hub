package stats

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"
)

// AIScope is supplied by the server, not by the tool caller. AllTraffic grants
// whole-instance traffic access; otherwise Devices contains subscription IDs.
type AIScope struct {
	Instances  []string  `json:"instances"`
	Devices    []string  `json:"devices"`
	Days       int       `json:"days"`
	AllTraffic bool      `json:"allTraffic"`
	Lookup     Lookup    `json:"-"` // store.Identity
	Now        time.Time `json:"-"` // AISamples clock; zero uses time.Now
	// BeforeRead binds the validated window to a run before opening the snapshot.
	BeforeRead func(time.Time) error `json:"-"`
}

// Allows separates hard grant boundaries from correctable query syntax.
// Optional endpoints default to the authorized window inside AIQuery.
func (s AIScope) Allows(q Query, now time.Time) bool {
	if s.Days < 1 || s.Days > DBRetentionDays || len(s.Instances) == 0 || len(s.Instances) > 100 || slices.Contains(s.Instances, "") ||
		!s.AllTraffic && (s.Lookup == nil || len(s.Devices) == 0 || slices.Contains(s.Devices, "")) {
		return false
	}
	for _, ids := range [][]string{q.Instances, q.Filters["instance"]} {
		if len(ids) > 100 {
			return false
		}
		for _, id := range ids {
			if !slices.Contains(s.Instances, id) {
				return false
			}
		}
	}
	return (q.From.IsZero() || !q.From.Before(now.Truncate(time.Minute).Add(-time.Duration(s.Days)*24*time.Hour))) && !q.To.After(now)
}

// Both entry points use complete, half-open UTC minutes. A caller cannot move
// the lookback horizon backwards by supplying an earlier end time.
func (s AIScope) window(q Query, now time.Time) (Result, error) {
	if q.From.IsZero() || !s.Allows(q, now) {
		return Result{}, ErrInvalidQuery
	}
	if q.Timezone == "" {
		q.Timezone = "UTC"
	}
	return q.calendar()
}

// A segment's device column is only a historical display name. Only the
// connection origin's marker, never the observation segment, identifies an
// output. Resolve each distinct marker once, including expired snapshots.
const aiOrigin = ` FROM buckets b LEFT JOIN segments s ON s.instance_id=b.instance_id AND s.id=b.origin
	AND s.state IN ('latest','old','path','modified')`
const aiWindow = ` WHERE b.instance_id IN (SELECT value FROM json_each(?)) AND b.minute>=? AND b.minute<?`

type aiTraffic struct {
	tx     *sql.Tx
	from   string
	args   []any
	owners map[string]string
}

func (a *aiTraffic) authorize(ctx context.Context, s AIScope) error {
	a.owners = make(map[string]string)
	var markers []string
	if s.Lookup != nil {
		rows, err := a.tx.QueryContext(ctx, `SELECT DISTINCT s.config`+aiOrigin+aiWindow+` AND s.config<>''`, a.args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			out, err := s.Lookup(id)
			if err == nil && out.ID == id && out.Device != "" && (s.AllTraffic || slices.Contains(s.Devices, out.Device)) {
				a.owners[id] = out.Device
				markers = append(markers, id)
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
	}
	// Apply the grant before any totals, limits, or drilldown. For whole-
	// instance reads, leave unconfirmed origins as NULL, not as config IDs.
	a.from = aiOrigin + ` AND s.config IN (SELECT value FROM json_each(?))
		JOIN labels l ON l.instance_id=b.instance_id AND l.id=b.label_id` + aiWindow
	a.args = append([]any{queryList(markers)}, a.args...)
	if !s.AllTraffic {
		a.from += ` AND s.config IS NOT NULL`
	}
	return nil
}

// Use the same WAL snapshot and coverage calculation as Query, but never read
// the admin timeline, conflicts or cross-device totals into the tool response.
func (db *DB) aiRead(ctx context.Context, s AIScope, now time.Time, q Query, read func(aiTraffic, *Result) error) (Result, error) {
	r, err := s.window(q, now)
	if err != nil {
		return Result{}, err
	}
	if s.BeforeRead != nil {
		if err := s.BeforeRead(q.From); err != nil {
			return Result{}, err
		}
	}
	if len(q.Instances) == 0 {
		q.Instances = s.Instances
	}
	tx, err := db.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Result{}, aiReadError(ctx)
	}
	defer tx.Rollback()
	if _, err = r.queryInstances(ctx, tx, q); err != nil {
		return Result{}, aiReadError(ctx)
	}
	if len(r.Coverage.Instances) == 0 {
		return r, nil
	}
	ids := make([]string, len(r.Coverage.Instances))
	for i, in := range r.Coverage.Instances {
		ids[i] = in.ID
	}
	selected := queryList(ids)
	if err := r.queryCoverage(ctx, tx, selected, now); err != nil {
		return Result{}, aiReadError(ctx)
	}
	a := aiTraffic{tx: tx, args: []any{selected, r.From.Unix(), r.To.Unix()}}
	if err := a.authorize(ctx, s); err != nil {
		return Result{}, aiReadError(ctx)
	}
	if err := read(a, &r); err != nil {
		return Result{}, aiReadError(ctx)
	}
	if err := tx.Commit(); err != nil {
		return Result{}, aiReadError(ctx)
	}
	return r, nil
}

func aiReadError(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return errors.New("traffic analysis unavailable")
}

const aiSampleLimit = 1000

type AISampleResult struct {
	From      time.Time     `json:"from"`
	To        time.Time     `json:"to"`
	Coverage  QueryCoverage `json:"coverage"`
	Rows      []AISample    `json:"rows"`
	Truncated bool          `json:"truncated"`
}

// Config is the original output marker, not a config version. Verified means
// there is domain and path evidence, not that a client adopted an entire version.
type AISample struct {
	Instance          string    `json:"instance"`
	Device            string    `json:"device"`
	Domain            string    `json:"domain"`
	Line              string    `json:"line"`
	Config            string    `json:"config"`
	OriginGeneratedAt time.Time `json:"-"` // recorded on the connection origin, before any marker reuse
	Bytes             int64     `json:"bytes"`
	Verified          bool      `json:"verified"`
}

// AILineLabel maps a configured proxy line name to its AISamples label.
func (db *DB) AILineLabel(name string) string {
	return db.aiLabel("line", name)
}

// AISamples keeps distinct origin generations of a reused marker separate. An empty
// domain list requests all domains; include "" to also select missing domains
// alongside specific targets.
func (db *DB) AISamples(ctx context.Context, scope AIScope, from, to time.Time, domains []string) (AISampleResult, error) {
	if len(domains) > aiSampleLimit {
		return AISampleResult{}, ErrInvalidQuery
	}
	wanted := make([]string, len(domains))
	for i, d := range domains {
		wanted[i] = hostname(d)
		if d != "" && wanted[i] == "" {
			return AISampleResult{}, ErrInvalidQuery
		}
	}
	return db.aiSamples(ctx, scope, from, to, wanted, "")
}

// AISamplesUnderDomain includes the parent, its subdomains and missing-domain
// rows so callers can account for traffic without hostname evidence.
func (db *DB) AISamplesUnderDomain(ctx context.Context, scope AIScope, from, to time.Time, domain string) (AISampleResult, error) {
	domain = hostname(domain)
	if domain == "" {
		return AISampleResult{}, ErrInvalidQuery
	}
	return db.aiSamples(ctx, scope, from, to, nil, domain)
}

func (db *DB) aiSamples(ctx context.Context, scope AIScope, from, to time.Time, wanted []string, underDomain string) (AISampleResult, error) {
	now := scope.Now
	if now.IsZero() {
		now = time.Now()
	}
	result := AISampleResult{Rows: []AISample{}}
	r, err := db.aiRead(ctx, scope, now, Query{From: from, To: to}, func(a aiTraffic, r *Result) error {
		if underDomain != "" {
			suffix := "." + underDomain
			a.from += ` AND (l.domain='' OR l.domain=? OR substr(l.domain,?)=?)`
			a.args = append(a.args, underDomain, -len(suffix), suffix)
		} else if len(wanted) > 0 {
			a.from += ` AND l.domain IN (SELECT value FROM json_each(?))`
			a.args = append(a.args, queryList(wanted))
		}
		// Compute unknown outbound totals before truncation. Keep modified
		// snapshots distinct from independently verified paths for this output.
		rows, err := a.tx.QueryContext(ctx, `SELECT b.instance_id,coalesce(s.config,''),l.domain,
			CASE l.outbound WHEN 'direct' THEN char(0) WHEN 'proxy' THEN l.line ELSE '' END,
			coalesce(s.state='modified',0),l.outbound,s.generated_at_ns,sum(b.upload)+sum(b.download) AS bytes,
			sum(sum(CASE WHEN l.outbound='unknown' THEN b.upload ELSE 0 END)) OVER (),
			sum(sum(CASE WHEN l.outbound='unknown' THEN b.download ELSE 0 END)) OVER ()`+a.from+`
			GROUP BY 1,2,3,4,5,6,7 ORDER BY bytes DESC,1,2,3,4,5,6,7 LIMIT ?`, append(a.args, aiSampleLimit+1)...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			if len(result.Rows) == aiSampleLimit {
				result.Truncated = true
				break
			}
			var row AISample
			var modified bool
			var outbound string
			var generated sql.NullInt64
			if err := rows.Scan(&row.Instance, &row.Config, &row.Domain, &row.Line, &modified, &outbound, &generated, &row.Bytes, &r.Coverage.Unknown.Upload, &r.Coverage.Unknown.Download); err != nil {
				return err
			}
			if generated.Valid {
				row.OriginGeneratedAt = time.Unix(0, generated.Int64).UTC()
			}
			row.Device = a.owners[row.Config]
			row.Domain = hostname(row.Domain)
			switch {
			case outbound == "direct":
				row.Line = "direct"
			case row.Line == DBNotApplicable:
				row.Line = ""
			default:
				row.Line = db.AILineLabel(row.Line)
			}
			row.Verified = row.Device != "" && row.Domain != "" && row.Line != "" && !modified
			result.Rows = append(result.Rows, row)
		}
		return rows.Err()
	})
	if err != nil {
		return AISampleResult{}, err
	}
	result.From, result.To, result.Coverage = r.From, r.To, r.Coverage
	return result, nil
}
