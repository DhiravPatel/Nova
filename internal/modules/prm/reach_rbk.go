package prm

import "github.com/nova-desktop/nova/internal/core"

func init() {
	// A snippet of one's own belongs to no project, so the module decides about
	// each one itself.
	also(map[string]core.Reach{
		"snippets.list":     itself(),
		"snippets.get":      itself(),
		"snippets.suggest":  itself(),
		"snippets.save":     itself(),
		"snippets.remove":   itself(),
		"snippets.return":   itself(),
		"snippets.versions": itself(),
		"snippets.restore":  itself(),
		"snippets.release":  itself(),
		"snippets.fill":     itself(),
		"snippets.run":      itself(),
		"snippets.runs":     own(),
		"snippets.watch":    itself(), // says only that something has changed
	})
}
