//go:build integration

package main

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"subhub/internal/stats"
)

// Use the real 15-second inspection cadence. A and B expose the same node
// name, but their published snapshots assign it to different providers.
func TestServeStatsIdentitySwitch(t *testing.T) {
	c := newTestController(t, true)
	h, _, _ := startHub(t, t.TempDir())
	const instances = "/api/stats/instances"
	create := `{"name":"home","address":%q,"secret":"test-secret","enabled":true}`
	h.request("POST", instances, fmt.Sprintf(create, c.address), 204)
	h.request("POST", instances, fmt.Sprintf(create, c.address+"/"), 400)
	checked := func(id string, after time.Time) stats.InstanceStatus {
		t.Helper()
		return h.waitInstance(20*time.Second, func(in stats.InstanceStatus) bool {
			i := in.Identity
			return in.Status == "collecting" && in.LastSample != nil && i.Config == id && i.CheckedAt != nil && i.CheckedAt.After(after)
		})
	}
	first := checked("A", time.Time{})
	if first.Identity.State != "old" || first.Identity.Device != "Home" || !first.HasSecret {
		t.Fatal("missing previous output identity or secret indicator")
	}
	// Establish an interval wholly after A's first check, then start a
	// connection which remains open through the switch.
	c.send(h, baseline)
	startA := time.Now().UTC().Format(time.RFC3339Nano)
	long := func(up int) string {
		return fmt.Sprintf(`{"id":"long","start":%q,"upload":%d,"download":0,"chains":["shared"]}`, startA, up)
	}
	frameA := fmt.Sprintf(`{"uploadTotal":15,"downloadTotal":2,"connections":[%s]}`, long(5))
	c.send(h, frameA)
	confirmed := checked("A", *first.Identity.CheckedAt)
	c.useB.Store(true)
	second := checked("B", *confirmed.Identity.CheckedAt)
	if second.Identity.State != "latest" {
		t.Fatal("did not recognize the latest output")
	}
	c.send(h, frameA)
	startB := time.Now().UTC().Format(time.RFC3339Nano)
	c.send(h, fmt.Sprintf(`{"uploadTotal":33,"downloadTotal":2,"connections":[%s,{"id":"new","start":%q,"upload":11,"download":0,"chains":["shared"]}]}`, long(12), startB))
	checked("B", *second.Identity.CheckedAt)
	// Disable joins the collector and commits settled data before we query.
	h.request("PUT", instances+"/"+first.ID, `{"name":"home","enabled":false}`, 204)
	if n := c.streams.Load(); n != 2 {
		t.Fatalf("want one probe and one stream, got %d sockets", n)
	}

	q := stats.Query{
		From: first.LastSample.Truncate(time.Minute), To: time.Now().UTC().Truncate(time.Minute).Add(time.Minute),
		Timezone: "UTC", Instances: []string{first.ID}, GroupBy: "config",
	}
	result := h.statsQuery(q)
	if result.Summary.Total.Upload != 23 || result.Summary.Proxy.Upload != 23 || len(result.Rows) != 2 ||
		result.Rows[0].Key != "A" || result.Rows[0].Upload != 12 || result.Rows[1].Key != "B" || result.Rows[1].Upload != 11 {
		t.Fatalf("wrong origin totals: %+v, %+v", result.Summary, result.Rows)
	}
	var observedB string
	var switching bool
	for _, s := range result.Sessions {
		if s.State == "switching" {
			switching = true
		}
		if s.Config == "B" && s.State == "latest" {
			observedB = s.ID
		}
	}
	if observedB == "" || !switching {
		t.Fatalf("missing switch or B: %+v", result.Sessions)
	}
	q.GroupBy = "provider"
	q.Filters = map[string][]string{"observedSession": {observedB}}
	rows := h.statsQuery(q).Rows
	if len(rows) != 2 || rows[0].Label != "provider-B" || rows[0].Upload != 11 || rows[1].Label != "provider-A" || rows[1].Upload != 7 {
		t.Fatalf("wrong providers while B was active: %+v", rows)
	}
}

func (h hubClient) statsQuery(q stats.Query) stats.Result {
	h.t.Helper()
	body, err := json.Marshal(q)
	if err != nil {
		h.t.Fatal(err)
	}
	var result stats.Result
	if err := json.Unmarshal(h.request("POST", "/api/stats/query", string(body), 200), &result); err != nil {
		h.t.Fatal(err)
	}
	return result
}
