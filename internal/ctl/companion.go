package ctl

import (
	"strings"

	"github.com/nova-desktop/nova/internal/companion"
)

// companion passes on what is meant for the command-line companion (API-02):
// its own words, and a verb with an object. A word of the console stays one
// unless an object follows: `nova remove` takes NOVA off this server, and
// `nova remove container web` is a call like any other.
func (e *Env) companion(args []string) (code int, mine bool) {
	if len(args) == 0 {
		return 0, false
	}
	first := args[0]
	_, console := commands[first]
	object := len(args) > 1 && !strings.HasPrefix(args[1], "-")
	switch {
	case companion.Own(first):
	case console && !(object && shared[first]):
		return 0, false
	case !console && !object:
		// One unknown word is a mistake, which the help explains.
		return 0, false
	}
	c := companion.Real(e.Version, e.Out, e.ErrOut)
	if c.In = e.In; e.Companion != nil {
		c = e.Companion
	}
	return companion.Run(e, c, args), true
}

// shared are the words of the console that are also verbs of functions, and
// that take no words of their own.
var shared = map[string]bool{"check": true, "update": true, "remove": true, "status": true}
