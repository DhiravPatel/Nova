package prm

import "github.com/nova-desktop/nova/internal/core"

func init() {
	also(map[string]core.Reach{
		"files.archive.look": at("file:path"),
		"files.checksum":     at("file:path"),
		"files.compress":     at("tree*:paths", "file:to"),
		"files.extract":      at("file:path", "file:to"),
		// Files of root are never inside a limit.
		"files.elevated.read":     server(),
		"files.elevated.restore":  server(),
		"files.elevated.save":     server(),
		"files.elevated.versions": server(),
		// Favourites and labels: each path is asked about where it is used.
		"files.favourite.add":    itself(),
		"files.favourite.remove": own(),
		"files.favourite.update": itself(),
		"files.label.items":      itself(),
		"files.label.remove":     itself(),
		"files.label.save":       itself(),
		"files.label.set":        itself(),
		"files.labelled":         itself(),
		"files.marks":            itself(),
		"files.owners":           itself(), // names of accounts, as /etc/passwd shows them to everybody
		"files.recent.add":       itself(),
		"files.recent.clear":     own(),
		"files.recent.pause":     own(),
		"files.rights":           at("tree*:paths"),
		"files.rights.back":      itself(),
		"files.rights.history":   itself(),
		"files.rights.plan":      at("tree*:paths"),
		"files.rights.raised":    server(),
		// One more look at the paths happens in the module.
		"files.rights.raised.back": server(),
		"files.search":             at("tree*:path"),
		"files.size":               at("tree*:path"),
	})
}
