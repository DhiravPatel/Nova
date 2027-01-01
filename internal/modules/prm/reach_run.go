package prm

import "github.com/nova-desktop/nova/internal/core"

func init() {
	also(map[string]core.Reach{
		"projects.environment.make":   at("project:project"),
		"projects.environment.remove": at("project:project"),
		"projects.runtimes.trial":     at("project:project"),
		"projects.support":            at("project:project"),
		"projects.support.later":      at("project:project"),
		"projects.support.warn":       at("project:project"),
		"projects.weaknesses":         at("project:project"),
		"projects.weaknesses.branch":  at("project:project"),
		"projects.weaknesses.check":   at("project:project"),
		"projects.weaknesses.keep":    at("project:project"),
		"projects.weaknesses.level":   at("project:project"),
		"projects.weaknesses.return":  at("project:project"),
		"runtimes.calendar.date":      server(),
		"runtimes.calendar.import":    server(),
		"runtimes.calendar.update":    server(),
		"runtimes.support":            server(),
		"runtimes.trash.empty":        server(),
		"runtimes.trash.return":       server(),
		"runtimes.unused":             server(),
		"runtimes.unused.remove":      server(),
	})
}
