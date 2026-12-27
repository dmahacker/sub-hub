package stats

type ProxyView struct {
	Proxies map[string]ProxyInfo `json:"proxies"`
}

type ProxyInfo struct {
	Type   string   `json:"type"`
	All    []string `json:"all"`
	Hidden bool     `json:"hidden"`
}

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
