package stats

// ProxyView intentionally omits selection, history and other dynamic fields:
// a full inspection compares this structure before and after reading rules.
type ProxyView struct {
	Proxies map[string]ProxyInfo `json:"proxies"`
}

type ProxyInfo struct {
	Type   string   `json:"type"`
	All    []string `json:"all"`
	Hidden bool     `json:"hidden"`
}

// RuleView preserves the controller's rule order. A nil slice means unchecked,
// while an empty slice represents a successful check with no rules.
type RuleView struct {
	Rules []RuntimeRule `json:"rules"`
}

type RuntimeRule struct {
	Type    string `json:"type"`
	Payload string `json:"payload"`
	Proxy   string `json:"proxy"`
	Extra   struct {
		Disabled bool `json:"disabled"`
	} `json:"extra"`
}
