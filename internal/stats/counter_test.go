package stats

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

var sampleTime = time.Date(2026, 12, 27, 10, 0, 59, 0, time.UTC)

func snapshot(t *testing.T, second int, upload, download int64, connections ...string) Frame {
	t.Helper()
	raw := fmt.Sprintf(`{"uploadTotal":%d,"downloadTotal":%d,"connections":[%s]}`, upload, download, strings.Join(connections, ","))
	f, err := DecodeFrame([]byte(raw), sampleTime.Add(time.Duration(second)*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func connectionJSON(id string, start int, upload, download int64, chains string) string {
	at := sampleTime.Add(time.Duration(start) * time.Second)
	return fmt.Sprintf(`{"id":%q,"start":%q,"upload":%d,"download":%d,"chains":%s}`, id, at.Format(time.RFC3339Nano), upload, download, chains)
}

func checkDelta(t *testing.T, i Interval, want Bytes) {
	t.Helper()
	remaining := want
	for _, row := range i.Rows {
		if row.Bytes == (Bytes{}) || row.Upload < 0 || row.Download < 0 || row.Upload > remaining.Upload || row.Download > remaining.Download {
			t.Fatalf("invalid row %+v with %+v remaining", row, remaining)
		}
		remaining.Upload -= row.Upload
		remaining.Download -= row.Download
		_, present := i.Present[row.Key]
		if present != (row.Gap == "") || !present && row.Key != (ConnectionKey{}) {
			t.Fatalf("unexpected connection attribution: %+v", row)
		}
	}
	if !i.From.Before(i.To) || i.From.IsZero() || i.Total != want || remaining != (Bytes{}) {
		t.Fatalf("want %+v, remaining %+v: %+v", want, remaining, i)
	}
}

func checkBaseline(t *testing.T, i Interval) {
	t.Helper()
	if !i.From.IsZero() || i.To.IsZero() || i.Total != (Bytes{}) || len(i.Rows) != 0 || i.UploadConflict || i.DownloadConflict {
		t.Fatalf("expected baseline: %+v", i)
	}
	for _, p := range i.Present {
		if p.State != Existing {
			t.Fatalf("baseline must not claim a new connection: %+v", p)
		}
	}
}

func TestDelta(t *testing.T) {
	var c Counter
	proxy := func(up, down int64) string {
		return connectionJSON("p", -1, up, down, `["自建","中转","高质量","视频 · 默认","视频"]`)
	}
	direct := func(up, down int64) string { return connectionJSON("d", 1, up, down, `["DIRECT","视频"]`) }
	p := ConnectionKey{"p", sampleTime.Add(-time.Second)}
	d := ConnectionKey{"d", sampleTime.Add(time.Second)}
	first := c.Push(snapshot(t, 0, 30, 1000, proxy(5, 100)))
	checkBaseline(t, first)
	if len(first.Present) != 1 || first.To != sampleTime {
		t.Fatal(first)
	}
	i := c.Push(snapshot(t, 2, 40, 1600, proxy(12, 400), direct(3, 200)))
	checkDelta(t, i, Bytes{10, 600})
	if i.From != first.To || i.To != sampleTime.Add(2*time.Second) || i.Present[p].State != Continuing || i.Present[d].State != Started {
		t.Fatal(i)
	}
	// Simulate independent verification of this endpoint as a proxy. A name alone isn't proof.
	confirmed := i.Present[p]
	if confirmed.Labels.Candidate != "自建" || confirmed.Labels.Outbound != OutboundUnknown {
		t.Fatal(confirmed)
	}
	confirmed.Labels.Outbound = OutboundProxy
	i.Present[p] = confirmed
	var proxyBytes, directBytes, missing int64
	for _, row := range i.Rows {
		switch i.Present[row.Key].Labels.Outbound {
		case OutboundProxy:
			proxyBytes += row.Download
		case OutboundDirect:
			directBytes += row.Download
		default:
			if row.Gap != MissingConnection {
				t.Fatal(row)
			}
			missing += row.Download
		}
	}
	if proxyBytes != 300 || directBytes != 200 || missing != 100 || len(i.Rows) != 3 {
		t.Fatal(i)
	}
	i = c.Push(snapshot(t, 4, 45, 1610, proxy(15, 412), direct(5, 200)))
	checkDelta(t, i, Bytes{5, 10})
	if i.UploadConflict || !i.DownloadConflict || len(i.Rows) != 3 {
		t.Fatal(i)
	}
	for _, row := range i.Rows {
		if row.Download != 0 && (row.Download != 10 || row.Gap != CountConflict) {
			t.Fatal(row)
		}
	}
	i = c.Push(snapshot(t, 6, 45, 1610, proxy(15, 412)))
	checkDelta(t, i, Bytes{})
	if len(i.Present) != 1 || i.Present[p].State != Continuing || i.UploadConflict || i.DownloadConflict {
		t.Fatal(i)
	}
	i = c.Push(snapshot(t, 8, 45, 1620, direct(5, 200)))
	checkDelta(t, i, Bytes{0, 10})
	if len(i.Present) != 1 || i.Present[d].State != Existing || len(i.Rows) != 1 || i.Rows[0].Gap != MissingConnection {
		t.Fatal(i)
	}
}

func TestDeltaBreaks(t *testing.T) {
	for _, tc := range []struct {
		name             string
		second           int
		upload, download int64
	}{
		{"backwards", -1, 21, 31}, {"same time", 0, 21, 31}, {"timeout", 10, 21, 31},
		{"upload reset", 2, 19, 31}, {"download reset", 2, 21, 29}, {"reconnect", 2, 20, 10 << 30},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var c Counter
			conn := connectionJSON("p", -2, 1, 1, `[]`)
			c.Push(snapshot(t, 0, 20, 30, conn))
			if tc.name == "reconnect" {
				c.Reset()
			}
			checkBaseline(t, c.Push(snapshot(t, tc.second, tc.upload, tc.download, conn)))
			checkDelta(t, c.Push(snapshot(t, tc.second+2, tc.upload+1, tc.download+2)), Bytes{1, 2})
		})
	}
}

func TestDeltaPresence(t *testing.T) {
	var c Counter
	conn := func(id string, start int, up, down int64) string { return connectionJSON(id, start, up, down, `[]`) }
	c.Push(snapshot(t, 0, 10, 20, conn("p", -1, 2, 3)))
	i := c.Push(snapshot(t, 2, 12, 24, conn("p", -1, 1, 7), conn("equal", 0, 7, 7), conn("future", 5, 1, 1), conn("idle", 2, 0, 0)))
	checkDelta(t, i, Bytes{2, 4})
	if len(i.Rows) != 1 || i.Rows[0].Gap != MissingConnection || len(i.Present) != 4 {
		t.Fatal(i)
	}
	for key, p := range i.Present {
		if p.State != map[string]ConnectionState{"p": Rebased, "equal": Existing, "future": Existing, "idle": Started}[key.ID] {
			t.Fatal(key, p)
		}
	}
	i = c.Push(snapshot(t, 4, 14, 26, conn("p", -1, 2, 7), conn("equal", 0, 8, 7), conn("future", 5, 1, 2), conn("idle", 3, 0, 1)))
	checkDelta(t, i, Bytes{2, 2})
	if len(i.Rows) != 4 || i.Present[ConnectionKey{"idle", sampleTime.Add(3 * time.Second)}].State != Started {
		t.Fatal(i)
	}
}

func TestDeltaOverflow(t *testing.T) {
	var c Counter
	c.Push(snapshot(t, 0, 0, 0))
	i := c.Push(snapshot(t, 2, math.MaxInt64, 0, connectionJSON("a", 1, math.MaxInt64, 1, `[]`), connectionJSON("b", 1, 1, 0, `[]`)))
	checkDelta(t, i, Bytes{math.MaxInt64, 0})
	if !i.UploadConflict || !i.DownloadConflict || len(i.Rows) != 1 || i.Rows[0].Gap != CountConflict {
		t.Fatal(i)
	}
}
