package stats

import "time"

type ConnectionState uint8

const (
	Existing   ConnectionState = iota // no reliable first delta
	Started                           // started inside this interval
	Continuing                        // same key, monotone counters
	Rebased                           // same key, at least one counter rolled back
)

type Presence struct {
	State  ConnectionState
	Labels Labels
}

type Gap string

const (
	MissingConnection Gap = "missing-connection"
	CountConflict     Gap = "count-conflict"
)

// Delta refers to Present[Key] for connection labels, including unknown
// outbounds. Only a global residual or conflict has a Gap and no key.
type Delta struct {
	Bytes
	Key ConnectionKey
	Gap Gap
}

// Interval has zero From for a baseline. To is always the later frame's UTC
// receive time. Present includes idle connections even when Rows is empty.
type Interval struct {
	From, To                         time.Time
	Total                            Bytes
	UploadConflict, DownloadConflict bool
	Present                          map[ConnectionKey]Presence
	Rows                             []Delta
}

// Counter belongs to one stream and retains no labels or raw frames.
type Counter struct {
	at       time.Time
	total    Bytes
	previous map[ConnectionKey]Bytes
}

func (c *Counter) Reset() { *c = Counter{} }

func (b Bytes) minus(prev Bytes) Bytes {
	return Bytes{b.Upload - prev.Upload, b.Download - prev.Download}
}

func (c *Counter) Push(f Frame) Interval {
	if f.At.IsZero() {
		c.Reset()
		return Interval{}
	}
	i := Interval{To: f.At, Present: make(map[ConnectionKey]Presence, len(f.connections))}
	elapsed := f.At.Sub(c.at)
	if !c.at.IsZero() && elapsed > 0 && elapsed < 10*time.Second && f.total.Upload >= c.total.Upload && f.total.Download >= c.total.Download {
		i.From = c.at
		i.Total = f.total.minus(c.total)
	}
	next := make(map[ConnectionKey]Bytes, len(f.connections))
	for key, conn := range f.connections {
		next[key] = conn.bytes
		state, delta := c.connectionDelta(i.From, i.To, key, conn.bytes)
		i.Present[key] = Presence{state, conn.labels}
		if delta != (Bytes{}) {
			i.Rows = append(i.Rows, Delta{Key: key, Bytes: delta})
		}
	}
	c.at, c.total, c.previous = f.At, f.total, next
	i.reconcile()
	return i
}

func (c *Counter) connectionDelta(from, to time.Time, key ConnectionKey, now Bytes) (ConnectionState, Bytes) {
	if from.IsZero() {
		return Existing, Bytes{}
	}
	if prev, found := c.previous[key]; found {
		if now.Upload < prev.Upload || now.Download < prev.Download {
			return Rebased, Bytes{}
		}
		return Continuing, now.minus(prev)
	}
	if key.Start.After(from) && !key.Start.After(to) {
		return Started, now
	}
	return Existing, Bytes{}
}

func (i *Interval) reconcile() {
	// Spend the remaining budget instead of summing arbitrary int64 counters.
	left := i.Total
	for _, row := range i.Rows {
		if row.Upload > left.Upload {
			i.UploadConflict = true
		} else {
			left.Upload -= row.Upload
		}
		if row.Download > left.Download {
			i.DownloadConflict = true
		} else {
			left.Download -= row.Download
		}
	}
	var conflict Bytes
	if i.UploadConflict {
		left.Upload, conflict.Upload = 0, i.Total.Upload
	}
	if i.DownloadConflict {
		left.Download, conflict.Download = 0, i.Total.Download
	}
	if i.UploadConflict || i.DownloadConflict {
		kept := i.Rows[:0]
		for _, row := range i.Rows {
			if i.UploadConflict {
				row.Upload = 0
			}
			if i.DownloadConflict {
				row.Download = 0
			}
			if row.Bytes != (Bytes{}) {
				kept = append(kept, row)
			}
		}
		i.Rows = kept
	}
	if left != (Bytes{}) {
		i.Rows = append(i.Rows, Delta{Gap: MissingConnection, Bytes: left})
	}
	if conflict != (Bytes{}) {
		i.Rows = append(i.Rows, Delta{Gap: CountConflict, Bytes: conflict})
	}
}
