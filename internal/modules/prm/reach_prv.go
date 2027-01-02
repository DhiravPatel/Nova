package prm

import "github.com/nova-desktop/nova/internal/core"

func init() {
	also(map[string]core.Reach{
		"ports.exposed":      itself(), // each port is shown like in ports.list
		"ports.expected.set": server(), // the firewall concerns the whole server

		// The module asks for the right at the port: its project, or a program
		// of the own account (covered in internal/modules/prv).
		"previews.share.look":   itself(),
		"previews.share":        itself(),
		"previews.shares":       itself(),
		"previews.share.end":    itself(),
		"previews.share.extend": itself(),
		// What was shared with all members is meant for everybody who signs in.
		"previews.shared":     own(),
		"previews.share.pass": own(),
		"previews.name.get":   own(), // the public name of the server
		"previews.name.set":   server(),
	})
}
