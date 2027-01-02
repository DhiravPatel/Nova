package prm

import "github.com/nova-desktop/nova/internal/core"

// Everything about one repository asks for its project, or for its folder. A
// connection with a code host belongs to a person or to a project; the module
// decides itself and hides those of others.
func init() {
	lines := map[string]core.Reach{
		"git.hosts":        itself(),
		"git.hosts.begin":  itself("project:project"),
		"git.hosts.test":   itself(),
		"git.hosts.cancel": itself(),
		"git.hosts.remove": itself(),
		"git.hosts.done":   itself(),
	}
	for _, n := range []string{
		"git.init", "git.branches", "git.branches.compare", "git.branches.switch", "git.branches.rename", "git.branches.remove", "git.copies.create", "git.copies.remove",
		"git.combine.look", "git.combine", "git.combine.finish", "git.combine.cancel", "git.conflict", "git.conflict.solve", "git.conflict.reopen", "git.conflict.relock",
		"git.asides", "git.asides.files", "git.asides.diff", "git.asides.put", "git.asides.bring", "git.asides.remove",
		"git.origin", "git.origin.skip", "git.file.then", "git.deepen", "git.undo.look", "git.undo", "git.formers",
		"git.ignore.look", "git.ignore.why", "git.ignore.set", "git.finds", "git.finds.scan", "git.finds.harmless", "git.finds.move",
	} {
		lines[n] = at("project:project", "file:dir")
	}
	also(lines)
}
