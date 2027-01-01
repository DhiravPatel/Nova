package prm

import "github.com/nova-desktop/nova/internal/core"

func init() {
	// The Log Center judges every source by the thing that writes it: the
	// container, the program, the service or the project of an added file.
	also(map[string]core.Reach{
		"logs.list":            itself(),
		"logs.view":            itself(),
		"logs.entry":           itself(),
		"logs.search":          itself(),
		"logs.format":          itself(),
		"logs.source.set":      itself(),
		"logs.errors":          itself(),
		"logs.errors.get":      itself(),
		"logs.errors.set":      itself(),
		"logs.errors.split":    itself(),
		"logs.errors.tell":     own(),
		"logs.errors.tell.set": own(),
		"logs.views":           itself(),
		"logs.views.open":      itself(),
		"logs.views.versions":  itself(),
		"logs.views.save":      itself(),
		"logs.views.back":      itself(),
		"logs.views.remove":    itself(),
		"logs.views.restore":   itself(),
		"logs.files.find":      itself(),
		"logs.files.look":      itself(),
		"logs.files.add":       itself(),
		"logs.files.change":    itself(),
		"logs.files.remove":    itself(),
		"logs.files.restore":   itself(),
		"logs.storage":         itself(),
		"logs.storage.noisy":   itself(),
		"logs.storage.rule":    itself(),
	})
}
