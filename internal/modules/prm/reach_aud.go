package prm

import "github.com/nova-desktop/nova/internal/core"

func init() {
	// The log judges every entry by its object and the project it was written
	// with. Who sees only a part gets no addresses and no facts about others.
	also(map[string]core.Reach{
		"audit.list":           itself(),
		"audit.get":            itself(),
		"audit.choices":        itself(),
		"audit.history":        itself(),
		"audit.filters":        itself(),
		"audit.filters.save":   itself(),
		"audit.filters.remove": own(),
		"audit.rules":          server(),
		"audit.rules.set":      server(),
		"audit.mine":           own(),
		"audit.about":          itself(),
	})
}
