package evidence

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"

	"subhub/internal/identity"
	"subhub/internal/model"
	"subhub/internal/routing"
	"subhub/internal/stats"
	"subhub/internal/store"
)

func canSample(db *stats.DB, scope stats.AIScope) bool {
	return db != nil && scope.Lookup != nil && len(scope.Instances) > 0 && len(scope.Devices) > 0 && scope.Days > 0 && scope.Days <= stats.DBRetentionDays
}

type marker struct {
	device string
	latest bool
}

type origin struct {
	marker string
	at     time.Time
}

type samples struct {
	stats.AISampleResult
	markers  map[string]marker
	versions map[origin]int64
}

type sampleFilter struct {
	domains []string
	pattern *routing.Pattern
}

// Reuse the same marker lookup that authorized each origin. Do not re-read a
// potentially replaced output, or retain the full node and rule snapshots.
func readSamples(ctx context.Context, db *stats.DB, st *store.Store, scope stats.AIScope, w window, filter sampleFilter) (samples, error) {
	lookup := scope.Lookup
	markers := map[string]marker{}
	scope.Lookup = func(id string) (identity.Output, error) {
		o, err := lookup(id)
		if err == nil && id == o.ID {
			markers[id] = marker{o.Device, id == o.LatestID}
		}
		return o, err
	}
	var r stats.AISampleResult
	var err error
	if p := filter.pattern; p != nil {
		r, err = db.AISamplesUnderDomain(ctx, scope, w.from, w.to, p.Domain)
		// Missing hosts are unknown bytes, never evidence of a pattern hit.
		r.Rows = slices.DeleteFunc(r.Rows, func(row stats.AISample) bool {
			return row.Domain != "" && !p.Matches(row.Domain)
		})
	} else {
		r, err = db.AISamples(ctx, scope, w.from, w.to, filter.domains)
	}
	if err != nil {
		return samples{}, err
	}
	versions := make(map[origin]int64)
	for _, row := range r.Rows {
		key := origin{row.Config, row.OriginGeneratedAt}
		if _, seen := versions[key]; seen || !row.Verified || key.at.IsZero() || key.at.Nanosecond() != 0 {
			continue
		}
		versions[key], err = st.GenerationVersion(key.marker, key.at)
		if err != nil {
			return samples{}, err
		}
	}
	return samples{r, markers, versions}, nil
}

// Regenerating identical content updates the marker's timestamp without
// replacing existing segments. Only the generation recorded at connection
// origin distinguishes a same-version refresh from reuse after rollback.
func (s samples) matches(row stats.AISample, v store.Version, next time.Time) bool {
	m, ok := s.markers[row.Config]
	generated := row.OriginGeneratedAt
	if !row.Verified || !ok || m.device != row.Device || generated.IsZero() {
		return false
	}
	if generated.Before(v.At) || !generated.Before(s.To) || !next.IsZero() && !generated.Before(next) {
		return false
	}
	// Time windows alone cannot establish attribution, especially at the
	// publication second. Missing historical associations stay unknown.
	return s.versions[origin{row.Config, generated}] == v.Version
}

var safeID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

func lineIDs(db *stats.DB, cfg model.Config) map[string]string {
	ids := map[string]string{model.ToDirect: model.ToDirect}
	for _, line := range cfg.Lines {
		if safeID.MatchString(line.ID) && line.Name != "" {
			ids[db.AILineLabel(line.Name)] = line.ID
		}
	}
	return ids
}

func coverage(s stats.AISampleResult) string {
	const stamp = "2006-01-02 15:04"
	var text strings.Builder
	fmt.Fprintf(&text, "[%s, %s) UTC，采集覆盖率", s.From.UTC().Format(stamp), s.To.UTC().Format(stamp))
	if len(s.Coverage.Instances) == 0 {
		text.WriteString("未知")
	}
	for _, in := range s.Coverage.Instances {
		fmt.Fprintf(&text, " %s %.1f%%（缺口 %.0f 秒）", in.ID, 100*in.CoveredSeconds/max(1, in.ExpectedSeconds), max(0, in.ExpectedSeconds-in.CoveredSeconds))
	}
	if s.Truncated {
		text.WriteString("，样本已截断")
	}
	return text.String()
}

func add(total, bytes int64) (int64, error) {
	if bytes < 0 || total > math.MaxInt64-bytes {
		return 0, stats.ErrInvalidQuery
	}
	return total + bytes, nil
}
