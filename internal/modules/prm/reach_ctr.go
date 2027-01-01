package prm

import "github.com/nova-desktop/nova/internal/core"

func init() {
	also(map[string]core.Reach{
		"containers.engine.look":    server(),
		"containers.engine.install": server(),
		"containers.engine.remove":  server(),
		"containers.describe":       itself(), // says what an image says about itself
		"containers.judge":          itself(), // a new one names its project, an existing one itself
		"containers.create":         at("project:project"),
		"containers.plan":           at("container:id"),
		"containers.change":         at("container:id"),
		"containers.change.back":    at("container:id"),
		"containers.kept":           itself(),
		"containers.needs":          at("container:id"),
		"containers.limits":         at("container:id"),
		"containers.limits.back":    at("container:id"),
		"containers.health":         at("container:id"),
		"containers.health.set":     at("container:id"),
		"containers.health.try":     at("container:id"),
		"containers.holds":          at("container:id"),
		"containers.remove":         at("container:targets"),
		"containers.removed":        itself(),
		"containers.save":           at("container:id"),
		"containers.shell.open":     at("container:id"),
		"containers.shell":          own(), // the door belongs to one session
	})
}
