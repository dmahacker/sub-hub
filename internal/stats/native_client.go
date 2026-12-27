package stats

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	ErrInvalidPage  = fmt.Errorf("%w: invalid minute page", ErrIncompatible)
	nativeProcessID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	nativeMarkerID  = regexp.MustCompile(`^[0-9a-f]{32}$`)
	nativeTimestamp = regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d{1,9})?Z$`)
)

// Minutes reads one sealed page. Only a fully validated page carries a cursor.
func (c *Client) Minutes(ctx context.Context, cur nativeCursor) (nativePage, error) {
	if strings.TrimSpace(strings.TrimPrefix(c.header.Get("Authorization"), "Bearer ")) == "" {
		return nativePage{}, ErrUnauthorized
	}
	path := "/traffic/minutes"
	if cur.Process != "" {
		if !nativeProcessID.MatchString(cur.Process) {
			return nativePage{}, ErrInvalidPage
		}
		path += "?process=" + cur.Process + "&after=" + strconv.FormatUint(cur.After, 10)
	}
	data, err := c.getData(ctx, path, 4<<20)
	if errors.Is(err, ErrTooLarge) {
		return nativePage{}, errors.Join(ErrInvalidPage, ErrTooLarge)
	}
	if err != nil {
		return nativePage{}, err
	}
	page, ok := decodeNativePage(data, cur)
	if err := ctx.Err(); err != nil {
		return nativePage{}, err
	}
	if !ok {
		return nativePage{}, ErrInvalidPage
	}
	return page, nil
}

// Pointers distinguish required zero/empty values from omitted or null fields.
// Keep arrays raw until their bounds can be enforced during decoding.
type wireNativeMinute struct {
	Seq       uint64         `json:"seq"`
	From      string         `json:"from"`
	To        string         `json:"to"`
	CoveredMs *int64         `json:"coveredMs"`
	Gap       *string        `json:"gap"`
	Upload    *int64         `json:"upload"`
	Download  *int64         `json:"download"`
	Rows      jsontext.Value `json:"rows"`
}

type wireNativeRow struct {
	Labels   jsontext.Value `json:"labels"`
	Observed *uint64        `json:"observed"`
	Reason   *string        `json:"reason"`
	Upload   *int64         `json:"upload"`
	Download *int64         `json:"download"`
}

func nativeArray[T any](raw jsontext.Value, limit int) ([]T, bool) {
	d := jsontext.NewDecoder(bytes.NewReader(raw))
	if tok, err := d.ReadToken(); err != nil || tok.Kind() != jsontext.KindBeginArray {
		return nil, false
	}
	var items []T
	for d.PeekKind() != jsontext.KindEndArray {
		var item T
		if len(items) == limit || json.UnmarshalDecode(d, &item, json.RejectUnknownMembers(true)) != nil {
			return nil, false
		}
		items = append(items, item)
	}
	return items, true
}

func decodeNativePage(data []byte, cur nativeCursor) (nativePage, bool) {
	var w struct {
		Version  int            `json:"version"`
		Process  string         `json:"process"`
		Earliest *uint64        `json:"earliest"`
		Latest   *uint64        `json:"latest"`
		Gap      *string        `json:"gap"`
		More     *bool          `json:"more"`
		Minutes  jsontext.Value `json:"minutes"`
	}
	if json.Unmarshal(data, &w, json.RejectUnknownMembers(true)) != nil || w.Version != 1 || !nativeProcessID.MatchString(w.Process) ||
		w.Earliest == nil || w.Latest == nil || w.Gap == nil || w.More == nil {
		return nativePage{}, false
	}
	last := *w.Latest
	// The ledger keeps the last ten buckets; an empty window starts at zero.
	beforeWindow := last - min(last, 10)
	if *w.Earliest != beforeWindow+min(last, 1) {
		return nativePage{}, false
	}
	var gap string
	switch {
	case cur.Process != w.Process:
		if cur.Process != "" {
			gap = "restart"
		}
		cur = nativeCursor{Process: w.Process, After: beforeWindow}
	case last < cur.Latest || last < cur.After:
		return nativePage{}, false
	case cur.After < beforeWindow:
		gap = "expired"
		cur.After, cur.To = beforeWindow, time.Time{}
	}
	cur.Latest = last
	minutes, ok := nativeArray[wireNativeMinute](w.Minutes, 2)
	if !ok || uint64(len(minutes)) > last-cur.After || len(minutes) == 0 && cur.After != last {
		return nativePage{}, false
	}
	page := nativePage{Process: w.Process, Gap: *w.Gap, More: *w.More, Minutes: make([]nativeMinute, 0, len(minutes))}
	for _, bucket := range minutes {
		m, ok := bucket.minute(cur)
		if !ok {
			return nativePage{}, false
		}
		if gap == "" {
			gap = m.Gap
		}
		cur.After, cur.To = m.Seq, m.To
		page.Minutes = append(page.Minutes, m)
	}
	page.Next = cur
	return page, page.Gap == gap && page.More == (cur.After < last)
}

func nativeTime(raw string) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339Nano, raw)
	// Storage uses signed Unix nanoseconds, including for the next cursor.
	return t, err == nil && nativeTimestamp.MatchString(raw) && time.Unix(0, t.UnixNano()).Equal(t)
}

func (w wireNativeMinute) minute(cur nativeCursor) (nativeMinute, bool) {
	from, fromOK := nativeTime(w.From)
	to, toOK := nativeTime(w.To)
	start := from.Truncate(time.Minute)
	boundary := start.Add(time.Minute)
	total, ok := counters(w.Upload, w.Download)
	if !ok || w.Seq != cur.After+1 || !fromOK || !toOK || to.Before(from) || to.After(boundary) ||
		w.CoveredMs == nil || *w.CoveredMs != to.Sub(from).Milliseconds() || w.Gap == nil {
		return nativeMinute{}, false
	}
	// A clock jump may seal even a zero-duration fragment with bytes.
	if *w.Gap == "" {
		if !to.Equal(boundary) || (w.Seq != 1 && !from.Equal(start)) || (!cur.To.IsZero() && !from.Equal(cur.To)) {
			return nativeMinute{}, false
		}
	} else if *w.Gap != "clock" {
		return nativeMinute{}, false
	}
	rows, ok := decodeNativeRows(w.Rows, total)
	return nativeMinute{w.Seq, from, to, *w.CoveredMs, total.Upload, total.Download, *w.Gap, rows}, ok
}

func decodeNativeRows(raw jsontext.Value, left Bytes) ([]nativeRow, bool) {
	rows, ok := nativeArray[wireNativeRow](raw, 1026)
	if !ok {
		return nil, false
	}
	type key struct {
		labels   string
		observed uint64
	}
	seen := make(map[key]bool)
	groups := 0
	out := make([]nativeRow, 0, len(rows))
	for _, w := range rows {
		b, ok := counters(w.Upload, w.Download)
		if !ok || b.Upload > left.Upload || b.Download > left.Download ||
			w.Observed == nil || w.Reason == nil || w.Labels.Kind() != jsontext.KindBeginObject {
			return nil, false
		}
		left.Upload -= b.Upload
		left.Download -= b.Download
		r := nativeRow{Observed: *w.Observed, Reason: *w.Reason, Upload: b.Upload, Download: b.Download}
		k := key{r.Reason, r.Observed}
		switch r.Reason {
		case "":
			groups++
			r.Labels, ok = decodeNativeLabels(w.Labels)
			if groups > 1024 || !ok {
				return nil, false
			}
			// Equivalent label objects may have different member order on the wire.
			canonical, err := json.Marshal(r.Labels)
			if err != nil {
				return nil, false
			}
			k.labels = string(canonical)
		case "overflow", "unsafe":
			if r.Observed != 0 || json.Unmarshal(w.Labels, &struct{}{}, json.RejectUnknownMembers(true)) != nil {
				return nil, false
			}
		default:
			return nil, false
		}
		if seen[k] {
			return nil, false
		}
		seen[k] = true
		out = append(out, r)
	}
	return out, left == (Bytes{})
}

func decodeNativeLabels(raw jsontext.Value) (nativeLabels, bool) {
	var w struct {
		Origin       *uint64        `json:"origin"`
		Marker       *string        `json:"marker"`
		SourceIP     *string        `json:"sourceIP"`
		Host         *string        `json:"host"`
		Rule         *string        `json:"rule"`
		RulePayload  *string        `json:"rulePayload"`
		TerminalType *string        `json:"terminalType"`
		Chain        []string       `json:"chain"`
		GroupTypes   jsontext.Value `json:"groupTypes"`
	}
	if len(raw) > 1024-8 || json.Unmarshal(raw, &w, json.RejectUnknownMembers(true)) != nil ||
		w.Origin == nil || w.Marker == nil || w.SourceIP == nil || w.Host == nil || w.Rule == nil ||
		w.RulePayload == nil || w.TerminalType == nil || w.Chain == nil || len(w.Chain) > 32 {
		return nativeLabels{}, false
	}
	l := nativeLabels{*w.Origin, *w.Marker, *w.SourceIP, *w.Host, *w.Rule, *w.RulePayload, *w.TerminalType, w.Chain, nil}
	for _, name := range l.Chain {
		if !validName(name) || !safeChainName(name) {
			return nativeLabels{}, false
		}
	}
	rule, payload := ruleLabel(l.Rule, l.RulePayload)
	if sourceIP(l.SourceIP) != l.SourceIP || hostname(l.Host) != l.Host || (l.Rule != "" && rule == "") || payload != l.RulePayload ||
		(l.TerminalType != "" && (!validName(l.TerminalType) || !safeChainName(l.TerminalType))) {
		return nativeLabels{}, false
	}
	if l.Origin == 0 {
		return l, l.Marker == "" && w.GroupTypes == nil
	}
	if !nativeMarkerID.MatchString(l.Marker) || l.TerminalType == "" || len(l.Chain) == 0 {
		return nativeLabels{}, false
	}
	if w.GroupTypes != nil && (json.Unmarshal(w.GroupTypes, &l.GroupTypes) != nil || l.GroupTypes == nil) {
		return nativeLabels{}, false
	}
	for _, group := range l.GroupTypes {
		switch group {
		case "Selector", "URLTest", "Fallback", "LoadBalance":
		default:
			return nativeLabels{}, false
		}
	}
	return l, len(l.GroupTypes) == len(l.Chain)-1
}
