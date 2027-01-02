package prm

import "github.com/nova-desktop/nova/internal/core"

func init() {
	also(map[string]core.Reach{
		"network.get":         server(),
		"network.path":        server(),
		"network.places":      itself(), // each container asks for its own right
		"network.test":        server(), // the container is looked up besides
		"network.test.long":   server(),
		"network.talks":       server(),
		"network.talks.watch": server(),
	})
}
