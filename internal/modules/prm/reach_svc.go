package prm

import "github.com/nova-desktop/nova/internal/core"

func init() {
	also(map[string]core.Reach{
		"services.start-mode":     at("service:unit"),
		"services.load":           server(), // reads all definitions again
		"services.explain":        at("service:unit"),
		"services.settings":       at("service:unit"),
		"services.settings.set":   at("service:unit"),
		"services.failures":       itself(),
		"services.mark-seen":      at("service:unit"),
		"services.programs":       own(),
		"services.try":            itself(), // the project that it names, or the whole server
		"services.create":         itself(),
		"services.create-as":      server(),
		"services.remove":         at("service:unit"),
		"services.timers":         itself(),
		"services.timers.preview": itself(),
		// Timers belong to the project of the service that they start, which
		// the module looks up.
		"services.timers.set":   itself(),
		"services.timers.pause": itself(),
		"server.power.look":     server(),
		"server.power.set":      server(),
		"server.power.cancel":   server(),
	})
}
