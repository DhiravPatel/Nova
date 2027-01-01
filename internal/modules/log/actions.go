package logs

import "github.com/nova-desktop/nova/internal/core"

const (
	setKeep = "log.keep-logs"
	setSize = "log.size-for-each-source"
)

func (m *Module) register() {
	k := m.k
	read := func(name, feature string) core.Action {
		return core.Action{Name: name, Feature: feature, Permission: "logs.read", Risk: core.View}
	}
	change := func(name, feature, permission string) core.Action {
		return core.Action{Name: name, Feature: feature, Permission: permission, Risk: core.Change}
	}
	core.Handle(k, read("logs.list", "LOG-01"), m.list)
	core.Stream(k, read("logs.view", "LOG-01"), m.view)
	core.Handle(k, read("logs.entry", "LOG-01"), m.entry)
	core.Stream(k, read("logs.search", "LOG-03"), m.search)
	core.Handle(k, read("logs.format", "LOG-04"), m.format)
	core.Handle(k, change("logs.source.set", "LOG-04", "logs.manage"), m.set)

	core.Handle(k, read("logs.errors", "LOG-05"), m.errors)
	core.Handle(k, read("logs.errors.get", "LOG-05"), m.errorGet)
	core.Handle(k, change("logs.errors.set", "LOG-05", "logs.read"), m.errorSet)
	core.Handle(k, change("logs.errors.split", "LOG-05", "logs.read"), m.errorSplit)
	core.Handle(k, read("logs.errors.tell", "LOG-05"), m.tell)
	core.Handle(k, change("logs.errors.tell.set", "LOG-05", "logs.read"), m.tellSet)

	core.Handle(k, read("logs.views", "LOG-06"), m.views)
	core.Handle(k, read("logs.views.open", "LOG-06"), m.viewOpen)
	core.Handle(k, read("logs.views.versions", "LOG-06"), m.viewVersions)
	core.Handle(k, change("logs.views.save", "LOG-06", "logs.read"), m.viewSave)
	core.Handle(k, change("logs.views.back", "LOG-06", "logs.read"), m.viewBack)
	core.Handle(k, change("logs.views.remove", "LOG-06", "logs.read"), m.viewRemove)
	core.Handle(k, change("logs.views.restore", "LOG-06", "logs.read"), m.viewRestore)

	seen := func(name string) core.Action {
		return core.Action{Name: name, Feature: "LOG-07", Permission: "logs.manage", Risk: core.View}
	}
	core.Handle(k, seen("logs.files.find"), m.filesFind)
	core.Handle(k, seen("logs.files.look"), m.filesLook)
	core.Handle(k, change("logs.files.add", "LOG-07", "logs.manage"), m.filesAdd)
	core.Handle(k, change("logs.files.change", "LOG-07", "logs.manage"), m.filesChange)
	core.Handle(k, change("logs.files.remove", "LOG-07", "logs.manage"), m.filesRemove)
	core.Handle(k, change("logs.files.restore", "LOG-07", "logs.manage"), m.filesRestore)

	core.Handle(k, core.Action{Name: "logs.storage", Feature: "LOG-08", Permission: "logs.manage", Risk: core.View}, m.storage)
	core.Handle(k, core.Action{Name: "logs.storage.noisy", Feature: "LOG-08", Permission: "logs.manage", Risk: core.View}, m.noisy)
	core.Handle(k, core.Action{Name: "logs.storage.rule", Feature: "LOG-08", Permission: "logs.manage", Risk: core.View}, m.rule)
}
