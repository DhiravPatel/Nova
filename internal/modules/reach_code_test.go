package modules

// How the actions of EDT, GIT, RUN and AUD that decide themselves are tried
// (see rest in reach_test.go), and why some of their fields name no object.
func init() {
	const connection = "a connection of somebody else is not found: TestGIT02_T03_T05_KeysAndPeople in git"
	key := M{"address": "git@code.example.org:a/b.git", "kind": "deploy-key"}
	for name, l := range map[string][]try{
		"audit.list":           look,
		"audit.get":            deny(M{"id": "none"}),
		"audit.choices":        same("only the names of people; the rights are tested in the module"),
		"audit.history":        {{in: M{"kind": "project", "id": "@project"}, no: true}},
		"audit.filters":        same("no filter was saved in this test"),
		"audit.filters.save":   {{in: M{"name": "x", "shared": true, "chosen": M{}}, no: true}},
		"audit.filters.remove": deny(M{"id": "none"}),
		"audit.mine":           mine(byPerson),
		"audit.about":          {{in: M{"person": "someone"}, no: true}},

		"editor.helper.install": mine("it installs a program of a fixed list into the own home folder"),
		"editor.outline":        mine("the text is part of the question"),
		"editor.picture":        mine("the picture is part of the question"),
		"editor.style":          mine(byPerson),
		"editor.style.save":     mine(byPerson),

		"git.hosts":        same("nothing is connected in this test; " + connection),
		"git.hosts.begin":  {{in: with(key, "project", "@project"), no: true}, {in: with(key, "dir", "@file"), empty: "the folder only tells the project; without one the key stays with the person"}},
		"git.hosts.test":   deny(M{"id": "none"}),
		"git.hosts.cancel": deny(M{"id": "none"}),
		"git.hosts.remove": deny(M{"id": "none"}),
		"git.hosts.done":   deny(M{"id": "none"}),
	} {
		rest[name] = l
	}
	const branch = "a branch or a commit of this repository"
	for why, l := range map[string][]string{
		relative: {
			"editor.apply files", "editor.check file", "editor.define from", "editor.replace files", "editor.task.save dir",
			"git.asides.bring files", "git.asides.diff path", "git.asides.files path", "git.asides.remove path", "git.conflict path", "git.conflict.relock path", "git.conflict.reopen path", "git.conflict.solve path",
			"git.file.then path", "git.finds.move path", "git.history path", "git.ignore.why path", "git.origin path", "git.undo path", "git.undo.look path", "projects.weaknesses.branch file",
		},
		ofIt: {
			"editor.replace.undo id", "editor.task.follow task", "editor.task.remove task", "editor.task.save task", "editor.task.start task", "editor.task.stop task",
			"git.asides.bring id", "git.asides.diff id", "git.asides.files id", "git.asides.remove id", "git.copies.remove copy",
		},
		branch: {
			"git.branches.compare branch", "git.branches.compare with", "git.branches.remove branches", "git.branches.rename branch", "git.branches.switch branch", "git.branches.switch from",
			"git.combine branch", "git.combine.look branch", "git.copies.create branch", "git.copies.create from",
		},
		"a text, a pattern or a choice": {
			"editor.apply title", "editor.format file", "editor.format tool", "editor.format range", "editor.helper.choose start", "editor.output.read lines", "editor.replace with", "editor.search without", "editor.symbols query",
			"git.conflict.solve take", "git.conflict.solve choices", "git.finds.harmless marks", "git.history author", "git.ignore.look entries", "git.ignore.set add", "git.ignore.set remove", "git.ignore.set recorded",
			"projects.environment.make place", "projects.weaknesses.level dev",
		},
		"runs as the account of the project, as in a terminal": {"editor.task.save command"},
		"a name of the last result of this project": {
			"projects.weaknesses.branch weakness", "projects.weaknesses.branch package", "projects.weaknesses.keep weakness", "projects.weaknesses.keep package", "projects.weaknesses.return weakness", "projects.weaknesses.return package",
		},
	} {
		for _, n := range l {
			inside[n] = why
		}
	}
}

func with(m M, k string, v any) M {
	out := M{k: v}
	for a, b := range m {
		out[a] = b
	}
	return out
}
