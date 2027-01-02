package prm

import "github.com/nova-desktop/nova/internal/core"

func init() {
	app := at("store-app:app")
	also(map[string]core.Reach{
		"store.list":        server(), // looking through the store is a right on the whole server
		"store.entry":       server(),
		"store.installed":   server(),
		"store.list.update": server(),
		"store.list.import": server(),
		"store.install":     at("project:project"), // without one it makes a project, which needs the whole server
		"store.get":         server(),
		"store.retry":       app,
		"store.discard":     app,
		"store.setup.done":  app,
		"store.publish":     app,
		"store.private":     app,
		"store.file":        app,
		"store.file.set":    app,
		"store.update.look": app,
		"store.update":      app,
		"store.update.back": app,
		"store.follow":      app,
		"store.remove.look": app,
		"store.remove":      app,
		"store.kept.back":   app,
		"store.kept.remove": app,
		"store.data":        app,
		"store.data.fetch":  own(), // the pass belongs to one person and session
		"store.copies":      app,
		"store.restore":     app,
	})
}
