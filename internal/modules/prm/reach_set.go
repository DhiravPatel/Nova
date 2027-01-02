package prm

import "github.com/nova-desktop/nova/internal/core"

func init() {
	// The area in the input decides whether the right on the whole server is
	// needed, so the module asks for it.
	also(map[string]core.Reach{
		"settings.back.look":      itself(),
		"settings.back.own":       own(),
		"settings.back.server":    server(),
		"settings.back.important": server(),
		"settings.copies":         itself(),
		"settings.modules.get":    server(),
		"settings.modules.set":    server(),
		"settings.region.get":     own(),
	})
}
