package evidence

import (
	"strings"
	"testing"
	"time"

	"subhub/internal/store"
)

func TestDelivery(t *testing.T) {
	at := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	old, later := at.Add(-time.Minute), at.Add(time.Minute)
	for _, tt := range []struct {
		name         string
		output       store.Output
		next         time.Time
		want, reject string
	}{
		{"missing", store.Output{}, time.Time{}, "待生成", "已生成"},
		{"stale fetch", store.Output{ConfigVersion: 2, At: at, FetchedAt: old}, time.Time{}, "已生成", "收到订阅请求"},
		{"ambiguous fetch", store.Output{ConfigVersion: 2, At: at, FetchedAt: at}, time.Time{}, "已生成", "收到订阅请求"},
		{"subscription request including HEAD", store.Output{ConfigVersion: 2, At: at, FetchedAt: later}, time.Time{}, "收到订阅请求", "已拉取"},
		{"failed", store.Output{ConfigVersion: 1, At: old, CheckedAt: at, Error: "secret", FetchedAt: later}, time.Time{}, "生成失败", "收到订阅请求"},
		{"stale failure", store.Output{ConfigVersion: 1, At: old, CheckedAt: old, Error: "secret"}, time.Time{}, "待生成", "生成失败"},
		{"failed later version", store.Output{ConfigVersion: 2, At: at, CheckedAt: later, Error: "secret"}, later, "已生成", "生成失败"},
		{"superseded", store.Output{ConfigVersion: 3, At: later}, later, "未知", "已生成"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := delivery(tt.output, store.Version{Version: 2, At: at}, tt.next)
			if !strings.Contains(got, tt.want) || strings.Contains(got, tt.reject) || strings.Contains(got, "secret") {
				t.Fatalf("delivery = %q", got)
			}
		})
	}
}
