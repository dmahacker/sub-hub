// Package stats reconciles cumulative controller counters with active connections.
package stats

import (
	"encoding/json"
	"errors"
	"strings"
	"time"
)

type Bytes struct {
	Upload, Download int64
}

// ConnectionKey is transient and must never be included in stored aggregates.
type ConnectionKey struct {
	ID    string
	Start time.Time
}

type Frame struct {
	At          time.Time
	total       Bytes
	connections map[ConnectionKey]connection
}

type connection struct {
	bytes  Bytes
	labels Labels
}

type wireConnection struct {
	ID, Start         string
	Upload, Download  *int64
	Metadata          struct{ SourceIP, Host, Type string }
	Rule, RulePayload string
	Chains            []string
}

func counters(up, down *int64) (Bytes, bool) {
	if up == nil || down == nil || *up < 0 || *down < 0 {
		return Bytes{}, false
	}
	return Bytes{*up, *down}, true
}

// DecodeFrame returns a zero Frame on error. Reset the counter before resuming
// the stream; pushing the zero Frame also breaks continuity.
func DecodeFrame(raw []byte, at time.Time) (Frame, error) {
	var wire struct {
		UploadTotal, DownloadTotal *int64
		Connections                []json.RawMessage
	}
	err := json.Unmarshal(raw, &wire)
	total, ok := counters(wire.UploadTotal, wire.DownloadTotal)
	if err != nil || !ok || at.IsZero() {
		return Frame{}, errors.New("invalid connections snapshot")
	}
	f := Frame{At: at.UTC(), total: total, connections: make(map[ConnectionKey]connection)}
	seen := make(map[string]ConnectionKey)
	for _, rawConn := range wire.Connections {
		var w wireConnection
		err := json.Unmarshal(rawConn, &w)
		if !validName(w.ID) {
			continue
		}
		// Reject every occurrence of an ambiguous ID, even if one copy is malformed.
		if prior, duplicate := seen[w.ID]; duplicate {
			delete(f.connections, prior)
			continue
		}
		start, parseErr := time.Parse(time.RFC3339Nano, w.Start)
		key := ConnectionKey{w.ID, start.UTC()}
		seen[w.ID] = key
		// Inner trackers may or may not contribute to the global totals.
		// Leave any counted bytes in the residual rather than guessing.
		if strings.EqualFold(w.Metadata.Type, "Inner") {
			continue
		}
		b, ok := counters(w.Upload, w.Download)
		if err != nil || !ok || parseErr != nil || start.IsZero() {
			continue
		}
		labels := chainLabels(w.Chains)
		labels.SourceIP = sourceIP(w.Metadata.SourceIP)
		labels.Host = hostname(w.Metadata.Host)
		labels.Rule, labels.RulePayload = ruleLabel(w.Rule, w.RulePayload)
		f.connections[key] = connection{b, labels}
	}
	return f, nil
}
