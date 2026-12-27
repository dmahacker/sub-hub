package stats

import "time"

type nativeCursor struct {
	Process       string
	After, Latest uint64
	To            time.Time
}

type nativePage struct {
	Process, Gap string
	More         bool
	Minutes      []nativeMinute
	Next         nativeCursor
}

type nativeMinute struct {
	Seq                         uint64
	From, To                    time.Time
	CoveredMs, Upload, Download int64
	Gap                         string
	Rows                        []nativeRow
}

type nativeRow struct {
	Labels           nativeLabels
	Observed         uint64
	Reason           string
	Upload, Download int64
}

type nativeLabels struct {
	Origin                                                  uint64
	Marker, SourceIP, Host, Rule, RulePayload, TerminalType string
	Chain, GroupTypes                                       []string
}
