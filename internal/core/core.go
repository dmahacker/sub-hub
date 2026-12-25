// Package core is the only package allowed to import mihomo.
package core

import "github.com/metacubex/mihomo/log"

// mihomo prints share links it cannot read, including their credentials.
func init() { log.SetLevel(log.SILENT) }
