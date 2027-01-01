package prm

import "github.com/nova-desktop/nova/internal/core"

func init() {
	also(map[string]core.Reach{
		"alerts.join":      at("alert:id"),
		"alerts.give-back": at("alert:id"),
		"alerts.note":      at("alert:id"),
		"alerts.step":      at("alert:id"),
		// Own rules and quiet times may belong to one project; the module finds
		// out to which, because a browser could name another one.
		"alerts.choices":       itself(),
		"alerts.own.preview":   itself(),
		"alerts.own.save":      itself(),
		"alerts.own.remove":    itself(),
		"alerts.own.versions":  itself(),
		"alerts.own.restore":   itself(),
		"alerts.own.test":      itself(),
		"alerts.windows":       itself(),
		"alerts.window.set":    itself(),
		"alerts.window.extend": itself(),
		"alerts.window.end":    itself(),
		"alerts.floods.set":    server(),
		"alerts.report":        server(),
		"alerts.life":          server(),
		"alerts.life.set":      server(),
		"alerts.life.off":      server(),
		"alerts.life.try":      server(),
		"alerts.life.confirm":  server(),
	})
}
