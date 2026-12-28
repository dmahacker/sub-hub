package evidence

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"

	"subhub/internal/identity"
	"subhub/internal/model"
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

type samples struct {
	stats.AISampleResult
	markers map[string]marker
}

// Reuse the same marker lookup that authorized each origin. Do not re-read a
// potentially replaced output, or retain the full node and rule snapshots.
func readSamples(ctx context.Context, db *stats.DB, scope stats.AIScope, w window, domains []string) (samples, error) {
	lookup := scope.Lookup
	markers := map[string]marker{}
	scope.Lookup = func(id string) (identity.Output, error) {
		o, err := lookup(id)
		if err == nil && id == o.ID {
			markers[id] = marker{o.Device, id == o.LatestID}
		}
		return o, err
	}
	r, err := db.AISamples(ctx, scope, w.from, w.to, domains)
	return samples{r, markers}, err
}

// Regenerating identical content updates the marker's timestamp without
// replacing existing segments. Only the generation recorded at connection
// origin distinguishes a same-version refresh from reuse after rollback.
func (s samples) matches(row stats.AISample, v store.Version, next time.Time, outputs map[string]store.Output) bool {
	m, ok := s.markers[row.Config]
	generated := row.OriginGeneratedAt
	if !row.Verified || !ok || m.device != row.Device || generated.IsZero() {
		return false
	}
	if generated.Before(v.At) || !generated.Before(s.To) || !next.IsZero() && !generated.Before(next) {
		return false
	}
	// A generation in the publication second might still belong to the
	// previous version. Only the current output has an explicit version.
	if generated.Equal(v.At) {
		o := outputs[row.Device]
		return m.latest && o.ConfigVersion == v.Version && o.At.Equal(generated)
	}
	return true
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
