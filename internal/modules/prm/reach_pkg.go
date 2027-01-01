package prm

import "github.com/nova-desktop/nova/internal/core"

func init() {
	also(map[string]core.Reach{
		"packages.automatic":      server(),
		"packages.changes":        server(),
		"packages.finish":         server(),
		"packages.history":        server(),
		"packages.install":        server(),
		"packages.installed":      server(),
		"packages.overview":       server(),
		"packages.preview":        server(),
		"packages.read-key":       server(),
		"packages.refresh":        server(),
		"packages.remove":         server(),
		"packages.renew":          server(),
		"packages.restarts":       server(),
		"packages.run":            server(),
		"packages.search":         server(),
		"packages.source-add":     server(),
		"packages.source-remove":  server(),
		"packages.source-restore": server(),
		"packages.sources":        server(),
		"packages.update":         server(),
		"packages.updates":        server(),
	})
}
