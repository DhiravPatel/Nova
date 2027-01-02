package hlp

// What the tests from outside read: they need every module, and the modules
// need this one.

type (
	Library = library
	Builder = builder
)

var (
	Articles  = articles
	Commands  = commands
	Load      = loadLibrary
	Build     = build
	LoadNews  = loadNews
	OwnNumber = (*library).own1
)

func (l *library) Has(code string) bool { _, ok := l.codes[code]; return ok }

// Apps are the applications that explanations name.
func (l *library) Apps() (out []string) {
	for _, m := range l.messages {
		if m.app != "" {
			out = append(out, m.app)
		}
	}
	for _, r := range l.own {
		if r[4] != "-" {
			out = append(out, r[4])
		}
	}
	return out
}

// Texts are all explanations, for a look at their wording.
func (l *library) Texts() (out []string) {
	for _, m := range l.messages {
		out = append(append(out, m.causes...), m.effect, m.next)
	}
	for _, r := range l.own {
		out = append(out, r[1:4]...)
	}
	return out
}
