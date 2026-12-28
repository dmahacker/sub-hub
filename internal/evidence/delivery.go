package evidence

import (
	"errors"
	"time"

	"subhub/internal/store"
)

// The device row describes the last successful output, plus the most recent
// attempt and fetch. It is not a delivery log. A failed attempt may leave an
// older version available and a fetch of that version must not count here.
func delivery(o store.Output, v store.Version, next time.Time) string {
	failed := o.Error != "" && !o.CheckedAt.Before(v.At) && (next.IsZero() || o.CheckedAt.Before(next))
	if o.ConfigVersion == v.Version {
		status := "已生成"
		if failed {
			status += "，最近重新生成失败"
		}
		// Both times are stored to second precision, so a tie is inconclusive.
		if o.FetchedAt.After(o.At) {
			return status + "，已拉取（不代表采用）"
		}
		return status + "，未确认拉取"
	}
	if failed {
		return "生成失败"
	}
	if !next.IsZero() {
		return "历史生成及拉取状态未知"
	}
	return "待生成"
}

func deliveries(st *store.Store, devices []string) (map[string]store.Output, error) {
	out := make(map[string]store.Output, len(devices))
	for _, id := range devices {
		o, err := st.Output(id)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
		o.Content, o.Notes = nil, nil
		out[id] = o
	}
	return out, nil
}
