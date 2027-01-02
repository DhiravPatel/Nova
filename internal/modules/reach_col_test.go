package modules

// How the actions for working together that decide themselves are tried, and
// why some fields name no object. The module has tests of its own for what
// people see of each other (hidden things, rights that are taken away).
func init() {
	b := func(more M) M {
		out := M{"kind": "project", "id": "@project"}
		for k, v := range more {
			out[k] = v
		}
		return out
	}
	const shares = "found only among the shells this person shares or was invited to; TestCOL02 in col tries strangers"
	for name, l := range map[string][]try{
		"presence.watch":  same("nobody else is here; TestCOL01 in col tries it with several people"),
		"presence.open":   {{in: M{"window": "window-one", "open": []M{{"kind": "project", "id": "@project"}}}, empty: "what may not be seen is left out without a word; TestCOL01 in col"}},
		"presence.set":    mine(byPerson),
		"comments.list":   deny(b(nil)),
		"comments.people": deny(b(nil)),
		"comments.add":    deny(b(M{"text": "hello"})),
		"comments.edit":   deny(M{"id": "@comment", "text": "hello"}),
		"comments.remove": deny(M{"id": "@comment"}),
		"comments.done":   deny(M{"id": "@comment", "done": true}),
		"activity.list":   {{empty: "nothing has happened in this test; TestCOL06 in col tries it"}, {in: M{"project": "@project"}, no: true}},
		"activity.weekly": mine(byPerson),
		"helper.list":     same("nobody was invited; TestCOL07 in col tries it"),
		"share.people":    mine("names of people who may share shells, no objects"),
		"share.start":     mine("the shell is looked up among those of the person who asks; TestCOL02 in col"),
		"share.allow":     mine(shares),
		"share.remove":    mine(shares),
		"share.end":       mine(shares),
		"share.list":      mine(shares),
		"share.watch":     mine(shares),
		"share.attach":    mine(shares),
	} {
		rest[name] = l
	}
	for why, l := range map[string][]string{
		"a person; what may be given is decided by the rights of who gives": {"projects.members.set person", "projects.members.remove person"},
		"the name of a role": {"projects.members.set role", "projects.members.remove role"},
		"one of three words": {"helper.invite may", "helper.change may"},
		"an account of the server; prm decides who may choose it": {"helper.invite account"},
		ofIt: {"helper.change id", "helper.end id"},
		"a name of a variable, looked for only in the project": {"projects.variables.earlier name"},
	} {
		for _, n := range l {
			inside[n] = why
		}
	}
}
