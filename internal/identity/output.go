// Package identity describes the observable parts of a generated subscription.
package identity

import (
	"strings"
	"time"
)

const MarkerPrefix = "subhub-meta-"

// Output contains labels, never the rendered YAML, node parameters or link tokens.
// LatestID and LatestGeneratedAt are resolved at lookup, not frozen at publication.
type Output struct {
	ID, Device, ContentKey string
	GeneratedAt            time.Time
	LatestID               string    `json:"-"`
	LatestGeneratedAt      time.Time `json:"-"`
	DeviceName             string
	Nodes                  map[string]Node // keyed by the name exposed by /proxies
	Groups                 map[string]Group
	Rules                  []Rule
}

type Node struct {
	Name, Source, SourceName string
	Type                     string // normalized proxy protocol; absent on legacy snapshots
	Own                      bool
}

// NodeType maps Mihomo YAML protocols to the type exposed by /proxies.
func NodeType(name string) string {
	t := strings.ToLower(name)
	switch t {
	case "ss":
		return "shadowsocks"
	case "ssr":
		return "shadowsocksr"
	case "gost-relay":
		return "gostrelay"
	}
	return t
}

const (
	RoleLine     = "line"
	RoleCategory = "category"
	RoleDefault  = "default"
	RoleFallback = "fallback"
)

type Group struct {
	Role, Type string
	Members    []string
	Hidden     bool
}

// Rule uses the names and payloads returned by /rules, in evaluation order.
type Rule struct {
	Type, Payload, Proxy string
}
