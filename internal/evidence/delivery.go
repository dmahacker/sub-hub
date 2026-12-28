package evidence

import (
	"errors"
	"time"

	"subhub/internal/store"
)

// The device row describes the last successful output, plus the most recent
// attempt and subscription request. FetchedAt includes HEAD checks; it
// cannot establish that the caller received or adopted the output.
func delivery(o store.Output, v store.Version, next time.Time) string {
	failed := o.Error != "" && !o.CheckedAt.Before(v.At) && (next.IsZero() || o.CheckedAt.Before(next))
	if o.ConfigVersion == v.Version {
		status := "已生成"
		if failed {
			status += "，最近重新生成失败"
		}
		// Both times are stored to second precision, so a tie is inconclusive.
		if o.FetchedAt.After(o.At) {
			return status + "，收到订阅请求（不代表下载或采用）"
		}
		return status + "，未确认订阅请求"
	}
	if failed {
		return "生成失败"
	}
	if !next.IsZero() {
		return "历史生成及订阅请求状态未知"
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
