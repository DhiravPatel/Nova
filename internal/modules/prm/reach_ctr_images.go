package prm

import "github.com/nova-desktop/nova/internal/core"

// Images, volumes, networks and stacks have their project only in the records
// of the module, so it decides itself and hides what a person may not see.
// What changes an image or cleans up touches the whole server.
func init() {
	also(map[string]core.Reach{
		"images.list":        itself(),
		"images.look":        itself(), // names a project, or needs the server
		"images.pull":        server(),
		"images.layers":      server(),
		"images.name":        server(),
		"images.push":        server(),
		"images.remove":      server(),
		"images.build.look":  at("project:project"),
		"images.build":       at("project:project"),
		"images.newer":       itself(),
		"images.newer.check": server(),
		"images.follow":      at("container:id"),
		"images.update":      at("container:targets"),
		"images.update.back": at("container:id"),
		"images.updates":     itself(),

		"registries.list":    itself(),
		"registries.connect": server(),
		"registries.found":   itself(),
		"registries.take":    server(),
		"registries.remove":  itself(),

		"volumes.list":         itself(),
		"volumes.create":       at("project:project"),
		"volumes.label":        itself(),
		"volumes.copy":         itself(),
		"volumes.copies":       itself(),
		"volumes.backup":       itself(),
		"volumes.restore":      itself(),
		"volumes.remove":       itself(),
		"volumes.files":        itself(),
		"volumes.files.change": itself(),
		"volumes.files.read":   itself(),
		"volumes.files.text":   itself(),
		"volumes.files.write":  itself(),
		"volumes.close":        itself(),

		"networks.list":   itself(),
		"networks.create": at("project:project"),
		"networks.remove": itself(),
		"networks.join":   itself(),
		"networks.leave":  itself(),
		"networks.test":   at("container:from"),

		"stacks.list":        itself(),
		"stacks.get":         itself(),
		"stacks.check":       itself(),
		"stacks.files":       at("project:project"),
		"stacks.apply":       itself(),
		"stacks.apply.risky": server(),
		"stacks.remove":      itself(),

		"clean.look":     server(),
		"clean.run":      server(),
		"clean.schedule": server(),
		"clean.keep":     server(),
	})
}
