package prm

import "github.com/nova-desktop/nova/internal/core"

func init() {
	also(map[string]core.Reach{
		"automation.list":    itself(),
		"automation.watch":   itself(), // says only that something has changed
		"automation.preview": itself(),
		"automation.sources": itself(),
		"automation.runs":    itself(),
		// A new schedule has no identity yet, and one for a project names it.
		"automation.save":      itself(),
		"automation.try":       itself(),
		"automation.adopt":     itself(),
		"automation.get":       at("schedule:id"),
		"automation.pause":     at("schedule:id"),
		"automation.remove":    at("schedule:id"),
		"automation.restore":   at("schedule:id"),
		"automation.give-back": at("schedule:id"),
		"automation.run":       at("schedule:id"),
		"automation.stop":      at("schedule:id"),
		"automation.runs.get":  at("schedule:id"),
		"automation.log":       at("schedule:id"),
		"automation.try.log":   own(),
		"automation.tables":    own(), // what their own account may read
	})
}
