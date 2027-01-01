package prm

import "github.com/nova-desktop/nova/internal/core"

// The firewall, SSH and blocks concern the whole server and no project.
func init() {
	also(map[string]core.Reach{
		"security.blocks.add":          server(),
		"security.blocks.list":         server(),
		"security.blocks.never":        server(),
		"security.blocks.release":      server(),
		"security.blocks.watch":        server(),
		"security.changes":             server(),
		"security.confirm":             server(),
		"security.firewall.basis":      server(),
		"security.firewall.basis-plan": server(),
		"security.firewall.get":        server(),
		"security.firewall.plan":       server(),
		"security.firewall.restore":    server(),
		"security.firewall.set":        server(),
		"security.history":             server(),
		"security.keys.add":            server(),
		"security.keys.back":           server(),
		"security.keys.fetch":          server(),
		"security.keys.list":           server(),
		"security.keys.owner":          server(),
		"security.keys.remove":         server(),
		"security.outside.begin":       server(),
		"security.outside.finish":      server(),
		"security.outside.get":         server(),
		"security.ssh.get":             server(),
		"security.ssh.plan":            server(),
		"security.ssh.set":             server(),
		"security.take-back":           server(),
	})
}
