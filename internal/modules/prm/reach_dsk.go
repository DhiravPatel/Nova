package prm

import "github.com/nova-desktop/nova/internal/core"

func init() {
	also(map[string]core.Reach{
		"desktop.layouts":        own(),
		"desktop.layouts.get":    own(),
		"desktop.take":           own(),
		"desktop.continue":       own(),
		"desktop.picture":        own(),
		"desktop.picture.set":    own(),
		"desktop.picture.remove": own(),
		"desktop.link.send":      own(),
		// The module asks for the right on the audit log and otherwise tells
		// only of deletions by the same person.
		"desktop.link.look":     itself(),
		"desktop.workspace.get": at("project:project"),
		"desktop.workspace.set": at("project:project"),
	})
}
