// Package aitext screens free text and display labels shared with AI tools.
package aitext

import "regexp"

// Match links and endpoints as whole tokens, not plain routing domains.
// Credential values can contain spaces, so hide the rest of that clause.
var sensitive = regexp.MustCompile(`(?i)` +
	`(?:(?:[a-z][a-z0-9+.-]*:)?//|[a-z0-9.-]+\.[a-z]{2,}[/?#]|[^\s，。；]+@)[^\s，。；]*|` +
	`(?:\d{1,3}\.){3}\d{1,3}|[a-f0-9:]*::[a-f0-9:]+|(?:[a-f0-9]{1,4}:){3,}[a-f0-9:]*|[a-z0-9.-]+:\d{1,5}\b|` +
	`(?:authorization|bearer|basic|(?:api[-_ ]?)?key|token|password|passwd|pwd|secret|server|密钥|密码|令牌|节点地址|节点口令)["']?(?:\s|[:：=]|是|为)[^\r\n，。；]*|` +
	`\bsk-[a-z0-9_-]+|[a-z0-9_-]{32,}`)

func Sensitive(text string) bool { return sensitive.MatchString(text) }

func Redact(text string) string { return sensitive.ReplaceAllString(text, "[已隐藏]") }
