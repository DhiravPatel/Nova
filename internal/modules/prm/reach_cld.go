package prm

import "github.com/nova-desktop/nova/internal/core"

// The machine and the firewall at the provider concern the whole server.
func init() {
	also(map[string]core.Reach{
		"cloud.again":              server(),
		"cloud.firewall.back":      server(),
		"cloud.firewall.confirm":   server(),
		"cloud.firewall.take-back": server(),
		"cloud.firewall.get":       server(),
		"cloud.firewall.own":       server(),
		"cloud.firewall.plan":      server(),
		"cloud.firewall.set":       server(),
		"cloud.get":                server(),
		"cloud.link.get":           server(),
		"cloud.link.remove":        server(),
		"cloud.link.set":           server(),
		"cloud.rescue.get":         server(),
		"cloud.rescue.tried":       server(),
	})
}
