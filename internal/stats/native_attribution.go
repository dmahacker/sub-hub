package stats

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"time"

	"subhub/internal/identity"
)

// Limit both historical snapshots and lookups (including misses) per page.
const nativeLookupLimit = 16

// The timeline distinguishes native bucket evidence from snapshot detections.
const nativeSegmentPrefix = "native:"

func nativeBatch(instanceID string, page nativePage, lookup Lookup) (Batch, Segment) {
	b := Batch{InstanceID: instanceID}
	cache := make(map[string]identity.Output)
	output := func(marker string) identity.Output {
		if out, ok := cache[marker]; ok {
			return out
		}
		if lookup == nil || marker == "" || len(cache) >= nativeLookupLimit {
			return identity.Output{}
		}
		out, err := lookup(marker)
		if err != nil || out.ID != marker {
			out = identity.Output{}
		}
		cache[marker] = out
		return out
	}

	// Session keys are also filter values across instances. Keep them stable
	// across pages and restarts of the collector, without exposing process IDs.
	key := func(epoch uint64, kind string) string {
		sum := sha256.Sum256(fmt.Appendf(nil, "%s:%s:%d:%s", instanceID, page.Process, epoch, kind))
		return fmt.Sprintf("%s%x", nativeSegmentPrefix, sum[:16])
	}
	var latest Segment
	for _, m := range page.Minutes {
		if m.To.After(m.From) {
			b.Coverage = append(b.Coverage, CoverageSpan{From: m.From, To: m.To})
		}
		start := len(b.Rows)
		observed := make(map[uint64]Segment)
		var last uint64
		for _, row := range m.Rows {
			if row.Upload == 0 && row.Download == 0 {
				continue
			}
			r := nativeTraffic(row, output)
			r.Minute, r.Upload, r.Download = m.From.Truncate(time.Minute), row.Upload, row.Download
			if row.Labels.Origin != 0 {
				// A source is metadata for config filters, not an observation.
				// Its ID distinguishes unverified paths even in a verified epoch.
				r.Origin.ID = key(row.Labels.Origin, "origin:"+r.Origin.Config)
				// The protocol gives no start time for an old connection. Use
				// zero nanoseconds; retention keeps referenced sources alive.
				r.Origin.From, r.Origin.To = time.Unix(0, 0), time.Unix(0, 0)
			}
			s, exists := observed[row.Observed]
			if !exists {
				kind := "observed"
				if row.Observed == 0 {
					// Zero isn't an epoch shared by unrelated unknown minutes.
					kind = fmt.Sprintf("unknown:%d", m.Seq)
				}
				s = Segment{ID: key(row.Observed, kind), State: "unknown", From: m.From, To: m.To, CheckedAt: m.To}
			}
			if row.Observed == row.Labels.Origin && r.Origin.State == "path" {
				s.State, s.Device, s.Config = "path", r.Origin.Device, r.Origin.Config
				s.GeneratedAt, s.LatestAt = r.Origin.GeneratedAt, r.Origin.LatestAt
			}
			observed[row.Observed] = s
			last = max(last, row.Observed)
			b.Rows = append(b.Rows, r)
		}
		if len(observed) != 0 {
			latest = observed[last]
		}
		// A matching path can come after a cross-epoch row in the same
		// minute. Share only observation evidence, never source attribution.
		for _, row := range m.Rows {
			if row.Upload != 0 || row.Download != 0 {
				b.Rows[start].Observed = observed[row.Observed]
				start++
			}
		}
	}
	return b, latest
}

func nativeTraffic(row nativeRow, output func(string) identity.Output) BucketRow {
	if row.Reason != "" {
		return BucketRow{Outbound: string(OutboundUnknown), UnknownReason: row.Reason}
	}
	d := row.Labels
	l := chainLabels(d.Chain)
	l.SourceIP, l.Host = sourceIP(d.SourceIP), hostname(d.Host)
	l.Rule, l.RulePayload = ruleLabel(d.Rule, d.RulePayload)
	// A provider may shadow even the name DIRECT. Only trust the type.
	l.Outbound = OutboundUnknown
	if adapterType(d.TerminalType) == "direct" {
		l.Outbound = OutboundDirect
	}
	r := baseRow(l)
	if d.Origin != 0 {
		r.Origin.State = "unknown"
	}
	terminal := ProxyInfo{Type: d.TerminalType}
	if proxyNode(terminal) {
		r.Outbound, r.UnknownReason, r.Node = string(OutboundProxy), "", l.Candidate
	}
	if d.Origin == 0 || len(l.Chain) != len(d.GroupTypes)+1 {
		return r
	}
	out := output(d.Marker)
	if out.ID == "" {
		return r
	}
	var p proposal
	if l.Outbound == OutboundDirect {
		if l.Chain[0] != "DIRECT" {
			return r
		}
	} else {
		node := out.Nodes[l.Candidate]
		if l.Candidate == "" || !matchesNode(terminal, node) {
			return r
		}
		p.setNode(node)
	}
	// The protocol proves just these static edges, not the complete lists
	// of members, hidden flags or rules checked by snapshot recognition.
	for i, typ := range d.GroupTypes {
		name := l.Chain[i+1]
		g, ok := out.Groups[name]
		if !ok || adapterType(typ) != adapterType(g.Type) || !slices.Contains(g.Members, l.Chain[i]) {
			return r
		}
		switch g.Role {
		case identity.RoleLine:
			if p.line != "" {
				return r
			}
			p.line = name
		case identity.RoleCategory:
			if p.category != "" {
				return r
			}
			p.category = name
		case identity.RoleDefault, identity.RoleFallback:
		default:
			return r
		}
	}
	r.Origin = Segment{State: "path", Config: out.ID, Device: out.DeviceName, GeneratedAt: out.GeneratedAt, LatestAt: out.LatestGeneratedAt}
	r.Category = p.category
	if l.Outbound != OutboundDirect {
		r.Line, r.Provider, r.Node = p.line, p.provider, p.node
	}
	return r
}
