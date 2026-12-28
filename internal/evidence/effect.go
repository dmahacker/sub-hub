package evidence

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"subhub/internal/routing"
	"subhub/internal/stats"
	"subhub/internal/store"
)

type effectReport struct {
	Summary string      `json:"summary"`
	Rows    []effectRow `json:"rows"`
}

type effectRow struct {
	Instance string `json:"instance"`
	Device   string `json:"device"`
	Domain   string `json:"domain"`
	Line     string `json:"line"`
	Before   int64  `json:"before"`
	After    int64  `json:"after"`
}

// Effect compares actual origin paths for the two adjacent publications. A
// subscription request or a connection surviving a version change isn't proof.
func Effect(ctx context.Context, db *stats.DB, st *store.Store, scope stats.AIScope, now time.Time, version int64, domains []string) (any, error) {
	return effect(ctx, db, st, scope, now, version, sampleFilter{domains: domains})
}

// EffectForPattern follows observed hosts across both windows, including
// matching hosts first seen after the change was published.
func EffectForPattern(ctx context.Context, db *stats.DB, st *store.Store, scope stats.AIScope, now time.Time, version int64, pattern routing.Pattern) (any, error) {
	return effect(ctx, db, st, scope, now, version, sampleFilter{pattern: &pattern})
}

func effect(ctx context.Context, db *stats.DB, st *store.Store, scope stats.AIScope, now time.Time, version int64, filter sampleFilter) (any, error) {
	history, err := st.History()
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(history, func(v store.Version) bool { return v.Version == version })
	if i < 0 || i+1 >= len(history) {
		return effectReport{Summary: "版本或父版本已过期，无法比较，待观察"}, nil
	}
	v, parent := history[i], history[i+1]
	var next time.Time
	if i > 0 {
		next = history[i-1].At
	}
	before, err := st.ConfigVersion(parent.Version)
	if err != nil {
		return nil, err
	}
	after, err := st.ConfigVersion(v.Version)
	if err != nil {
		return nil, err
	}
	var targets map[string][]string
	if filter.pattern != nil {
		targets, _, _ = changedTargets(before, after, scope.Devices)
	} else {
		targets = effectTargets(before, after, scope.Devices, filter.domains)
		hosts := map[string]bool{}
		for _, names := range targets {
			for _, name := range names {
				hosts[name] = true
			}
		}
		filter.domains = slices.Sorted(maps.Keys(hosts))
	}
	devices := slices.Sorted(maps.Keys(targets))
	outputs, err := deliveries(st, devices)
	if err != nil {
		return nil, err
	}
	var result effectReport
	var summary strings.Builder
	fmt.Fprintf(&summary, "v%d 已发布", v.Version)
	observed := map[string]bool{}
	first := now.Truncate(time.Minute).Add(-time.Duration(scope.Days) * 24 * time.Hour)
	pre, post, ok := comparisonWindows(v.At, parent.At, next, first, now)
	scope.Devices, scope.AllTraffic = devices, false
	if ok && (filter.pattern != nil || len(filter.domains) > 0) && canSample(db, scope) {
		a, err := readSamples(ctx, db, st, scope, pre, filter)
		if err != nil {
			return nil, err
		}
		b, err := readSamples(ctx, db, st, scope, post, filter)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&summary, "；前后各 %d 分钟：前 %s；后 %s", int(pre.to.Sub(pre.from).Minutes()), coverage(a.AISampleResult), coverage(b.AISampleResult))
		if filter.pattern != nil {
			addObservedTargets(targets, a, b)
		}
		beforePaths, err := verifiedPaths(a, targets, lineIDs(db, before), parent, v.At)
		if err != nil {
			return nil, err
		}
		afterPaths, err := verifiedPaths(b, targets, lineIDs(db, after), v, next)
		if err != nil {
			return nil, err
		}
		for p := range afterPaths {
			observed[p.device] = true
		}
		if !a.Truncated && !b.Truncated {
			result.Rows = compare(beforePaths, afterPaths)
			if filter.pattern != nil {
				if n := postOnlyDomains(beforePaths, afterPaths); n > 0 {
					fmt.Fprintf(&summary, "；仅发布后核验到 %d 个域名，无法作前后比较", n)
				}
			}
		}
	}
	for _, id := range devices {
		fmt.Fprintf(&summary, "；%s：%s", id, delivery(outputs[id], v, next))
		if observed[id] {
			summary.WriteString("，已观测到该版本对应路径")
		} else {
			summary.WriteString("，待观察")
		}
	}
	if len(result.Rows) == 0 {
		summary.WriteString("；等长窗口内无充分的可比路径证据，待观察")
	} else {
		summary.WriteString("；仅比较同实例、设备、域名两侧均已核验的样本，不跨实例合计，不推断优化效果")
	}
	result.Summary = summary.String()
	return result, nil
}

type path struct{ instance, device, domain string }

func postOnlyDomains(before, after map[path]map[string]int64) int {
	hosts := make(map[string]bool)
	for p := range after {
		hosts[p.domain] = true
	}
	for p := range before {
		delete(hosts, p.domain)
	}
	return len(hosts)
}

func verifiedPaths(s samples, targets map[string][]string, ids map[string]string, v store.Version, next time.Time) (map[path]map[string]int64, error) {
	paths := map[path]map[string]int64{}
	for _, row := range s.Rows {
		line := ids[row.Line]
		_, targeted := slices.BinarySearch(targets[row.Device], row.Domain)
		if line == "" || !targeted || !s.matches(row, v, next) {
			continue
		}
		p := path{row.Instance, row.Device, row.Domain}
		if paths[p] == nil {
			paths[p] = map[string]int64{}
		}
		amount, err := add(paths[p][line], row.Bytes)
		if err != nil {
			return nil, err
		}
		paths[p][line] = amount
	}
	return paths, nil
}

func compare(before, after map[path]map[string]int64) []effectRow {
	var rows []effectRow
	for p, old := range before {
		now := after[p]
		if len(now) == 0 {
			continue
		}
		lines := maps.Clone(old)
		maps.Copy(lines, now)
		for line := range lines {
			rows = append(rows, effectRow{p.instance, p.device, p.domain, line, old[line], now[line]})
		}
	}
	slices.SortFunc(rows, func(a, b effectRow) int {
		return cmp.Or(cmp.Compare(a.Instance, b.Instance), cmp.Compare(a.Device, b.Device), cmp.Compare(a.Domain, b.Domain), cmp.Compare(a.Line, b.Line))
	})
	return rows
}
