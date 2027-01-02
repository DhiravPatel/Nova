package prm

import "github.com/nova-desktop/nova/internal/core"

func init() {
	// Help belongs to nobody's project. What it says about the past of this
	// server it asks for with the rights of the person.
	also(map[string]core.Reach{
		"hlp.state":          own(),
		"hlp.command":        own(),
		"hlp.search":         own(),
		"hlp.contents":       own(),
		"hlp.article":        own(),
		"hlp.error":          itself(),
		"hlp.view.set":       own(),
		"hlp.news":           own(),
		"hlp.news.seen":      own(),
		"hlp.report.prepare": own(),
		"hlp.report.attach":  server(),
	})
}
