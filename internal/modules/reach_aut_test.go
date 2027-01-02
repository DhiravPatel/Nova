package modules

// How the actions of SVC, AUT, TRM and RBK that decide themselves are tried
// (see rest in reach_test.go). The modules also have tests of their own.
func init() {
	draft := func(more M) M {
		out := M{"name": "x", "project": "@project", "what": M{"kind": "command", "command": "true", "vars": []any{}}, "when": "0 3 * * *", "zone": "UTC", "missed": "never",
			"limits": M{"seconds": 60, "overlap": "skip", "priority": "normal", "keepDays": 30, "keepMb": 10}}
		for k, v := range more {
			out[k] = v
		}
		return out
	}
	const systemd = "it needs systemd: TestPRM05_Services in svc"
	for name, l := range map[string][]try{
		"automation.list":    look,
		"automation.watch":   mine("it says only that something has changed"),
		"automation.preview": {{in: M{"id": "@schedule", "when": "0 3 * * *", "zone": "UTC"}, empty: "the closest ones are only named if their runs are long"}},
		"automation.sources": {{in: M{"project": "@project"}}},
		"automation.runs":    deny(M{"id": "@schedule", "show": "all"}),
		"automation.save":    {{in: draft(nil), fails: "INVALID"}, {in: draft(M{"id": "@schedule"}), no: true}, {in: draft(M{"id": "@schedule", "project": "%project"}), no: true}},
		"automation.try":     {{in: draft(nil), fails: "INVALID"}, {in: draft(M{"id": "@schedule"}), no: true}},
		"automation.adopt":   mine("it needs the tables of the worker: TestAUT02 in aut"),

		"services.failures":       mine(systemd),
		"services.timers":         mine(systemd),
		"services.timers.preview": mine("it takes a rule of time apart"),
		"services.timers.set":     mine(systemd),
		"services.timers.pause":   mine(systemd),
		"services.try":            deny(M{"project": "@project", "command": "true"}),
		"services.create":         deny(M{"project": "@project", "command": "true", "name": "x", "title": "x", "kind": "person", "restart": "always", "protect": "none"}),

		"snippets.list":     look,
		"snippets.get":      deny(M{"id": "@snippet"}),
		"snippets.suggest":  mine("it takes a command apart that the person typed"),
		"snippets.save":     {{in: M{"id": "@snippet", "name": "x", "visible": "me", "purpose": "x", "command": "true", "blanks": []any{}}, no: true}, {in: M{"name": "x", "visible": "project", "project": "@project", "purpose": "x", "command": "true", "blanks": []any{}}, fails: "INVALID"}},
		"snippets.remove":   deny(M{"id": "@snippet"}),
		"snippets.return":   deny(M{"id": "@snippet"}),
		"snippets.versions": deny(M{"id": "@snippet"}),
		"snippets.restore":  deny(M{"id": "@snippet", "version": 1}),
		"snippets.release":  deny(M{"id": "@snippet"}),
		"snippets.fill":     deny(M{"id": "@snippet", "values": M{}}),
		"snippets.run":      deny(M{"id": "@snippet", "values": M{}, "mark": "x", "place": "new"}),
		"snippets.watch":    mine("it says only that something has changed"),

		"terminal.profiles":     look,
		"terminal.profile.look": deny(M{"id": "@profile", "look": M{}}),
		"terminal.profile.save": {{in: M{"name": "x", "project": "@project"}, no: true}},
		"terminal.share":        {{in: M{"title": "x", "text": "x", "project": "@project", "hours": 1}, no: true}},
		"terminal.shared":       {{in: M{"id": "none"}, fails: "TRM-SHARE-GONE"}},
	} {
		rest[name] = l
	}
	for _, n := range []string{
		"bell", "cover", "history", "history.forget", "history.remember", "output", "paths", "preview", "save", "shares", "unshare",
		"profile.remove", "profile.restore", "profile.return", "profile.versions",
		"remotes", "remote.import", "remote.key.bring", "remote.key.make", "remote.key.remove", "remote.open", "remote.remove", "remote.save", "remote.trust",
	} {
		rest["terminal."+n] = mine(byPerson)
	}
	rest["snippets.runs"], rest["automation.try.log"] = mine(byPerson), mine(byPerson)
	rest["automation.tables"], rest["services.programs"] = mine("what the own account may read"), mine("what runs under the own account")
	for _, n := range []string{"automation.log", "automation.runs.get", "automation.stop"} {
		inside[n+" run"] = ofIt
	}
	inside["services.settings.set seen"] = "the version that the person has seen"
}
