package evidence

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"subhub/internal/routing"
	"subhub/internal/stats"
	"subhub/internal/store"
)

type Report struct {
	Manual       bool     `json:"manual"`
	Devices      []string `json:"devices"`
	Diff         []string `json:"diff"`
	Routes       []Route  `json:"routes"`
	UnknownBytes int64    `json:"unknownBytes"`
	Truncated    bool     `json:"truncated"`
	Coverage     string   `json:"coverage"`
	Warnings     []string `json:"warnings"`
}

type Route struct {
	routing.Route
	Instance string `json:"instance"`
	Bytes    int64  `json:"bytes"`
}

type target struct{ device, domain string }

// Preview keeps simulated destinations distinct from verified historical paths.
// A row can contribute to at most one estimate or one unknown bucket.
func Preview(ctx context.Context, db *stats.DB, st *store.Store, scope stats.AIScope, now time.Time, result routing.Result) (Report, error) {
	r := Report{Manual: result.Manual, Devices: result.Devices, Diff: result.Diff, Warnings: slices.Clone(result.Warnings), Coverage: "仅静态模拟，无可用统计"}
	index := map[target]int{}
	domains := map[string]bool{}
	for _, route := range result.Routes {
		key := target{route.Device, route.Domain}
		if _, exists := index[key]; exists {
			continue
		}
		index[key] = len(r.Routes)
		domains[route.Domain] = true
		r.Routes = append(r.Routes, Route{Route: route})
	}
	if !canSample(db, scope) || len(domains) == 0 {
		return r, nil
	}
	cfg, version, err := st.Published()
	if err != nil {
		return Report{}, err
	}
	history, err := st.History()
	if err != nil {
		return Report{}, err
	}
	if len(history) == 0 || history[0].Version != version {
		return r, nil
	}
	end := now.UTC().Truncate(time.Minute)
	w := window{end.Add(-time.Duration(scope.Days) * 24 * time.Hour), end}
	s, err := readSamples(ctx, db, scope, w, append(slices.Sorted(maps.Keys(domains)), ""))
	if err != nil {
		return Report{}, err
	}
	r.Coverage, r.Truncated = coverage(s.AISampleResult), s.Truncated
	ids := lineIDs(db, cfg)
	outputs, err := deliveries(st, result.Devices)
	if err != nil {
		return Report{}, err
	}
	unknown := map[string]int64{}
	amounts := make([]map[string]int64, len(r.Routes))
	for _, row := range s.Rows {
		i, relevant := index[target{row.Device, row.Domain}]
		if !relevant && row.Device != "" && (row.Domain != "" || !slices.Contains(result.Devices, row.Device)) {
			continue
		}
		bucket := unknown
		line := ids[row.Line]
		if relevant && line != "" && s.markers[row.Config].latest && s.matches(row, history[0], time.Time{}, outputs) {
			r.Warnings = append(r.Warnings, fmt.Sprintf("实际观测 %s / %s / %s → %s：%d 字节", row.Instance, row.Device, row.Domain, line, row.Bytes))
			route := r.Routes[i]
			if !route.Uncertain && line == route.Before {
				if route.Before == route.After {
					continue
				}
				if amounts[i] == nil {
					amounts[i] = map[string]int64{}
				}
				bucket = amounts[i]
			}
		}
		bucket[row.Instance], err = add(bucket[row.Instance], row.Bytes)
		if err != nil {
			return Report{}, err
		}
	}
	r.withEstimates(amounts)
	r.withUnknown(scope.Instances, unknown)
	if len(s.Rows) == 0 {
		r.Warnings = append(r.Warnings, "无相关流量样本，仅静态模拟")
	}
	r.Warnings = append(r.Warnings, "估算仅限可用样本，不代表实际节省")
	return r, nil
}

func (r *Report) withEstimates(amounts []map[string]int64) {
	static := r.Routes
	r.Routes = nil
	for i, route := range static {
		if len(amounts[i]) == 0 {
			r.Routes = append(r.Routes, route)
		}
		for _, id := range slices.Sorted(maps.Keys(amounts[i])) {
			route.Instance, route.Bytes = id, amounts[i][id]
			r.Routes = append(r.Routes, route)
		}
	}
}

func (r *Report) withUnknown(instances []string, unknown map[string]int64) {
	if len(instances) > 1 {
		r.Warnings = append(r.Warnings, "实例可能级联，不合计改道和未知字节；总未知字节字段不适用")
		for _, id := range slices.Sorted(maps.Keys(unknown)) {
			r.Warnings = append(r.Warnings, fmt.Sprintf("%s 未知 %d 字节", id, unknown[id]))
		}
	} else {
		r.UnknownBytes = unknown[instances[0]]
	}
	if len(unknown) > 0 {
		r.Warnings = append(r.Warnings, "缺域名、未归因、旧成品、路径未核验或与模拟不符、条件不确定的样本列为未知，不计入改道")
	}
}
