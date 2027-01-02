package prm

import "github.com/nova-desktop/nova/internal/core"

func init() {
	also(map[string]core.Reach{
		"mon.memory":      server(),
		"mon.disk":        server(),
		"mon.network":     server(),
		"mon.cloud":       server(),
		"mon.cloud.warn":  server(),
		"mon.use":         itself(), // others appear as a sum
		"mon.use.assign":  server(),
		"mon.space.count": itself(), // only projects that the person sees
		"mon.changes":     itself(), // each line asks for its own right
		"mon.checks":      itself(),
		// A new check names its project, and one that exists is looked up.
		"mon.check.save":    itself(),
		"mon.check.try":     itself(),
		"mon.check.get":     at("check:id"),
		"mon.check.run":     at("check:id"),
		"mon.check.pause":   at("check:id"),
		"mon.check.remove":  at("check:id"),
		"mon.check.restore": at("check:id"),
	})
}
