package prm

import "github.com/nova-desktop/nova/internal/core"

// Paths of files in the input of a search or a replacement lie below its
// folder; the worker refuses everything else.
func init() {
	also(map[string]core.Reach{
		"editor.apply":          at("tree*:path"),
		"editor.check":          at("tree*:path"),
		"editor.config.take":    server(),
		"editor.define":         at("tree*:path"),
		"editor.desktop":        at("file:path"),
		"editor.format":         at("tree*:path"),
		"editor.help":           at("tree*:path"),
		"editor.helper.choose":  at("tree*:path"),
		"editor.helper.install": itself(), // only into the own home folder
		"editor.helpers":        at("tree*:path"),
		"editor.outline":        itself(), // the text is part of the question
		"editor.output.read":    at("tree*:path"),
		"editor.picture":        itself(), // nothing of this server
		"editor.place":          at("file:path"),
		"editor.replace":        at("tree*:path"),
		"editor.replace.undo":   at("tree*:path"),
		"editor.replacements":   at("tree*:path"),
		"editor.search":         at("tree*:path"),
		"editor.style":          own(),
		"editor.style.save":     own(),
		"editor.symbols":        at("tree*:path"),
		"editor.task.changes":   at("project:project"),
		"editor.task.follow":    at("project:project"),
		"editor.task.remove":    at("project:project"),
		"editor.task.save":      at("project:project"),
		"editor.task.start":     at("project:project"),
		"editor.task.stop":      at("project:project"),
		"editor.tasks":          at("project:project"),
		"editor.trust":          at("tree*:path"),
	})
}
