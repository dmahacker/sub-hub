package stats

import (
	"strings"
	"testing"
)

func TestDeltaInvalidFrame(t *testing.T) {
	for _, raw := range []string{
		`{`, `null`, `{}`, `{"uploadTotal":0}`, `{"downloadTotal":0}`, `{"uploadTotal":null,"downloadTotal":0}`,
		`{"uploadTotal":-1,"downloadTotal":0}`, `{"uploadTotal":0,"downloadTotal":9223372036854775808}`,
		`{"uploadTotal":"sensitive","downloadTotal":1}`, `{"uploadTotal":0.5,"downloadTotal":1}`,
	} {
		var c Counter
		c.Push(snapshot(t, 0, 0, 0))
		bad, err := DecodeFrame([]byte(raw), sampleTime)
		if err == nil || strings.Contains(err.Error(), "sensitive") {
			t.Fatalf("raw %s: %v", raw, err)
		}
		c.Push(bad)
		checkBaseline(t, c.Push(snapshot(t, 2, 100, 200)))
	}
}

func TestDeltaBadConnections(t *testing.T) {
	var c Counter
	for _, raw := range []string{`{"uploadTotal":0,"downloadTotal":0}`, `{"uploadTotal":0,"downloadTotal":0,"connections":null}`} {
		f, err := DecodeFrame([]byte(raw), sampleTime)
		if err != nil {
			t.Fatal(err)
		}
		checkBaseline(t, c.Push(f))
	}
	good := connectionJSON("good", 1, 1, 2, `[]`)
	i := c.Push(snapshot(t, 2, 5, 10, good, `null`, `123`,
		connectionJSON("dupe", 1, 1, 1, `[]`), connectionJSON("dupe", 2, 1, 1, `[]`),
		connectionJSON("mixed", 1, 1, 1, `[]`), `{"id":"mixed","upload":false}`,
		connectionJSON("", 1, 1, 1, `[]`), connectionJSON("negative", 1, -1, 1, `[]`),
		strings.Replace(good, `"id":"good",`, "", 1),
		strings.Replace(connectionJSON("overflow", 1, 1, 2, `[]`), `"download":2`, `"download":9223372036854775808`, 1),
		strings.Replace(connectionJSON("missing", 1, 1, 2, `[]`), `"upload":1,`, "", 1),
		`{"id":"none","upload":0,"download":0}`, `{"id":"invalid","start":"yesterday","upload":0,"download":0}`,
		`{"id":"zero","start":"0001-01-01T00:00:00Z","upload":0,"download":0}`))
	checkDelta(t, i, Bytes{5, 10})
	if len(i.Present) != 1 || len(i.Rows) != 2 {
		t.Fatal(i)
	}
	for _, row := range i.Rows {
		if row.Key.ID == "good" && row.Bytes == (Bytes{1, 2}) {
			return
		}
	}
	t.Fatal(i)
}

func TestDeltaInnerTracker(t *testing.T) {
	const inner = `{"id":"dns","metadata":{"type":"Inner","network":"udp"},"start":"2026-12-27T10:01:00Z","upload":4,"download":20,"chains":["DIRECT"]}`
	const user = `{"id":"user","metadata":{"type":"TProxy","network":"tcp"},"start":"2026-12-27T10:01:00Z","upload":10,"download":1000,"chains":["shared"]}`
	var c Counter
	c.Push(snapshot(t, 0, 0, 0))
	// Counting Inner would invalidate all download attribution and consume
	// four bytes of the upload residual without causing an upload conflict.
	i := c.Push(snapshot(t, 2, 20, 1000, user, inner))
	checkDelta(t, i, Bytes{20, 1000})
	if i.UploadConflict || i.DownloadConflict || len(i.Present) != 1 || len(i.Rows) != 2 {
		t.Fatal(i)
	}
	if row := i.Rows[0]; row.Key.ID != "user" || row.Bytes != (Bytes{10, 1000}) {
		t.Fatal(row)
	}
	if row := i.Rows[1]; row.Gap != MissingConnection || row.Bytes != (Bytes{Upload: 10}) {
		t.Fatal(row)
	}
}
