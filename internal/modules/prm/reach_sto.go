package prm

import "github.com/nova-desktop/nova/internal/core"

// Disks belong to the whole server, never to one project.
func init() {
	also(map[string]core.Reach{
		"disks.add":          server(),
		"disks.cleanup.look": server(),
		"disks.cleanup.run":  server(),
		"disks.devices":      server(),
		"disks.grow":         server(),
		"disks.mount":        server(),
		"disks.swap":         server(),
		"disks.unmount":      server(),
	})
}
