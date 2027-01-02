package prm

import "github.com/nova-desktop/nova/internal/core"

func init() {
	// These name objects of any kind. The module finds each one itself, as the
	// server knows it, and asks for the right there.
	also(map[string]core.Reach{
		"presence.watch":   itself(),
		"presence.open":    itself(),
		"presence.set":     own(),
		"comments.list":    itself(),
		"comments.project": at("project:project"),
		"comments.people":  itself(),
		"comments.add":     itself(),
		"comments.edit":    itself(),
		"comments.remove":  itself(),
		"comments.done":    itself(),
		"activity.list":    itself(),
		"activity.weekly":  own(),
		// Shares are found by who asks: the owner, or somebody who was invited.
		"share.people":  itself(),
		"share.start":   own(),
		"share.allow":   own(),
		"share.remove":  own(),
		"share.end":     own(),
		"share.list":    own(),
		"share.watch":   own(),
		"share.attach":  own(),
		"helper.list":   itself(),
		"helper.invite": at("project:project"),
		"helper.change": at("project:project"),
		"helper.end":    at("project:project"),
	})
}
