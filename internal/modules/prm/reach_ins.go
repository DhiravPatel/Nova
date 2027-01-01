package prm

import "github.com/nova-desktop/nova/internal/core"

func init() {
	also(map[string]core.Reach{
		// The search shows things of the whole server.
		"ins.found.adopt":   server(),
		"ins.found.again":   server(),
		"ins.found.ignore":  server(),
		"ins.found.release": server(),
		"ins.found.watch":   server(),
		// The connection is that of the whole server.
		"ins.reach.begin":   server(),
		"ins.reach.check":   server(),
		"ins.reach.close":   server(),
		"ins.reach.confirm": server(),
		"ins.reach.get":     server(),
		"ins.reach.remind":  server(),
		"ins.reach.restore": server(),
		"ins.reach.stop":    server(),
		"ins.reach.try":     server(),
		"ins.reach.tunnel":  server(),
	})
}
