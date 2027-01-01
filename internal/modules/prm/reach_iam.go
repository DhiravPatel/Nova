package prm

import "github.com/nova-desktop/nova/internal/core"

func init() {
	also(map[string]core.Reach{
		// Tokens belong to one person. What a right of a token may cover is
		// decided in the module, with the rights of the person.
		"iam.companion.allow":  own(),
		"iam.companion.look":   own(),
		"iam.companion.refuse": own(),
		"iam.tokens.check":     own(),
		"iam.tokens.choices":   own(),
		"iam.tokens.create":    own(),
		"iam.tokens.list":      own(),
		"iam.tokens.release":   own(),
		"iam.tokens.replace":   own(),
		"iam.tokens.revoke":    own(),
		// The lock screen and the life of one's own session.
		"iam.active":        own(),
		"iam.display.start": own(),
		"iam.lock":          own(),
		"iam.lock.get":      own(),
		"iam.lock.never":    own(),
		"iam.lock.options":  own(),
		"iam.unlock":        own(),
		"iam.limits.get":    server(),
		"iam.limits.look":   server(),
		"iam.limits.set":    server(),
		// New devices belong to one person.
		"iam.devices.forget": own(),
		"iam.devices.list":   own(),
		"iam.devices.mine":   own(),
		"iam.devices.other":  own(),
		// An emergency is about everybody, and so is a move to a new address.
		// The public half of the move proves itself with its link.
		"iam.emergency.end":         server(),
		"iam.emergency.get":         server(),
		"iam.emergency.release":     server(),
		"iam.emergency.release-all": server(),
		"iam.emergency.start":       server(),
		"iam.move.begin":            itself(),
		"iam.move.finish":           itself(),
		"iam.move.get":              server(),
		"iam.move.invite":           server(),
		"iam.move.look":             itself(),
		"iam.move.mine":             own(),
	})
}
