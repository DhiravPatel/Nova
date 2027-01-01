package prm

import "github.com/nova-desktop/nova/internal/core"

func init() {
	also(map[string]core.Reach{
		"upd.channels":      server(),
		"upd.facts.collect": server(),
		"upd.facts.delete":  server(),
		"upd.facts.get":     server(),
		"upd.facts.list":    server(),
		"upd.facts.store":   server(),
		"upd.go-on":         server(),
		"upd.look-back":     server(),
		"upd.repair-check":  server(),
		"upd.restart-part":  server(),
		"upd.safe-mode":     server(),
		"upd.self":          server(),
		"upd.set-channel":   server(),
	})
}
