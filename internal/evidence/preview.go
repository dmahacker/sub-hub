package evidence

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"subhub/internal/routing"
	"subhub/internal/stats"
	"subhub/internal/store"
)

type Report struct {
	Manual           bool               `json:"manual"`
	Devices          []string           `json:"devices"`
	Diff             []string           `json:"diff"`
	Routes           []Route            `json:"routes"`
	MatchedDomains   *int               `json:"matchedDomains,omitempty"`
	Conflicts        []routing.Conflict `json:"conflicts,omitempty"`
	UnknownBytes     int64              `json:"unknownBytes"`
	Truncated        bool               `json:"truncated"`
	Coverage         string             `json:"coverage"`
	Warnings         []string           `json:"warnings"`
	observationCount int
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
	r := Report{
		Manual: result.Manual, Devices: result.Devices, Diff: result.Diff,
		Warnings: slices.Clone(result.Warnings), Conflicts: result.Conflicts, Coverage: "仅静态模拟，无可用统计",
	}
	pattern, dynamic := result.DynamicPattern()
	var filter sampleFilter
	index := map[target]int{}
	if dynamic {
		filter.pattern = &pattern
		r.MatchedDomains = new(int)
		r.Routes = []Route{}
	} else {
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
		if len(domains) == 0 {
			return r, nil
		}
		filter.domains = append(slices.Sorted(maps.Keys(domains)), "")
	}
	if !canSample(db, scope) {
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
	s, err := readSamples(ctx, db, st, scope, w, filter)
	if err != nil {
		return Report{}, err
	}
	r.Coverage, r.Truncated = coverage(s.AISampleResult), s.Truncated
	amounts := make([]map[string]int64, len(r.Routes))
	if dynamic {
		amounts = r.observedRoutes(result, s.Rows, index)
	}
	ids := lineIDs(db, cfg)
	unknown := map[string]int64{}
	var observations []string
	for _, row := range s.Rows {
		i, relevant := index[target{row.Device, row.Domain}]
		if !relevant && row.Device != "" && (row.Domain != "" || !slices.Contains(result.Devices, row.Device)) {
			continue
		}
		bucket := unknown
		line := ids[row.Line]
		if relevant && line != "" && s.markers[row.Config].latest && s.matches(row, history[0], time.Time{}) {
			observations = append(observations, fmt.Sprintf("实际观测 %s / %s / %s → %s：%d 字节", row.Instance, row.Device, row.Domain, line, row.Bytes))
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
	if dynamic && len(r.Routes) == 0 {
		r.Warnings = append(r.Warnings, "可用样本中未观测到匹配主机，仅静态模拟")
	} else if len(s.Rows) == 0 {
		r.Warnings = append(r.Warnings, "无相关流量样本，仅静态模拟")
	}
	r.Warnings = append(r.Warnings, "估算仅限可用样本，不代表实际节省")
	r.observationCount = len(observations)
	r.Warnings = append(r.Warnings, observations...)
	return r, nil
}

// LimitSamples is only used for oversized tool responses. Keep the static
// diff, conflicts and totals ahead of per-host routes and observation text.
func (r Report) LimitSamples(limit int) (Report, error) {
	r.Truncated = true
	// Conflict details also appear verbatim as legacy warnings.
	details := make(map[string]bool, len(r.Conflicts))
	for _, conflict := range r.Conflicts {
		details[conflict.Detail] = true
	}
	warnings := r.Warnings[:len(r.Warnings)-r.observationCount]
	r.Warnings = slices.DeleteFunc(slices.Clone(warnings), func(text string) bool { return details[text] })
	r.observationCount = 0
	routes := r.Routes
	r.Routes = routes[:0]
	base, err := json.Marshal(r)
	if err != nil {
		return Report{}, err
	}
	remaining := limit - len(base)
	if remaining < 0 {
		return Report{}, errors.New("静态模拟结果超过工具预算")
	}
	for i, route := range routes {
		data, err := json.Marshal(route)
		if err != nil {
			return Report{}, err
		}
		remaining -= len(data)
		if i > 0 {
			remaining-- // comma between array elements
		}
		if remaining < 0 {
			break
		}
		r.Routes = routes[:i+1]
	}
	return r, nil
}

// Keep one simulation per device and host, with an estimate for each
// observing instance even if the route was shadowed or uncertain.
func (r *Report) observedRoutes(result routing.Result, rows []stats.AISample, index map[target]int) []map[string]int64 {
	hosts := map[string]bool{}
	var amounts []map[string]int64
	for _, row := range rows {
		key := target{row.Device, row.Domain}
		i, seen := index[key]
		if !seen {
			route, ok := result.RouteFor(row.Device, row.Domain)
			if !ok {
				continue
			}
			i = len(r.Routes)
			index[key] = i
			hosts[row.Domain] = true
			r.Routes = append(r.Routes, Route{Route: route})
			amounts = append(amounts, map[string]int64{})
		}
		amounts[i][row.Instance] = 0
	}
	*r.MatchedDomains = len(hosts)
	return amounts
}

func (r *Report) withEstimates(amounts []map[string]int64) {
	if len(r.Routes) == 0 {
		return
	}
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
