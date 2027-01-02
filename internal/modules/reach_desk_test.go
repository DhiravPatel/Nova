package modules

import (
	"slices"
	"testing"

	"github.com/nova-desktop/nova/internal/catalog"
	"github.com/nova-desktop/nova/internal/core/coretest"
	setmod "github.com/nova-desktop/nova/internal/modules/set"
)

// alwaysOn cannot be switched off: the way back, the record, and warnings.
var alwaysOn = []string{"IAM", "PRM", "SET", "DSK", "AUD", "SEC", "ALR", "BKP", "UPD", "INS", "API", "COL", "HLP"}

// TestSET06_EveryModule: whoever adds a module decides whether it can be
// switched off (set/switch.go), or says here that it always stays on.
func TestSET06_EveryModule(t *testing.T) {
	k := coretest.New(t, Register)
	for _, a := range k.Actions() {
		if m := catalog.Features[a.Feature].Module; m != "" && setmod.Switchable(m) == slices.Contains(alwaysOn, m) {
			t.Errorf("%s (%s): add the module %s to internal/modules/set/switch.go or to this list", a.Name, a.Feature, m)
		}
	}
}

// How the actions of DSK and SET that decide themselves are tried (see rest in
// reach_test.go). Both modules also have tests of their own for this.
func init() {
	server := func(more M) M {
		out := M{"area": "server"}
		for k, v := range more {
			out[k] = v
		}
		return out
	}
	for name, l := range map[string][]try{
		"desktop.layouts":        mine(byPerson),
		"desktop.layouts.get":    mine(byPerson),
		"desktop.take":           mine(byPerson),
		"desktop.continue":       mine(byPerson),
		"desktop.picture":        mine(byPerson),
		"desktop.picture.set":    mine(byPerson),
		"desktop.picture.remove": mine(byPerson),
		"desktop.link.send":      mine("it goes to the person who sends it"),
		"desktop.link.look":      mine("it tells only of deletions by the same person, unless they may read the audit log; TestDSK16 in dsk"),
		"settings.back.look":     {{in: server(M{"to": "start", "scope": "all"}), no: true}},
		"settings.back.own":      {{in: server(M{"to": "start", "scope": "all", "mark": "x"}), fails: "INVALID"}},
		"settings.copies":        {{in: server(nil), no: true}},
		"settings.region.get":    mine(byPerson),
	} {
		rest[name] = l
	}
	inside["desktop.workspace.get workspace"] = "the workspace itself is no part of a question for it"
	inside["desktop.workspace.set workspace"] = "parameters of windows; each window asks for its rights when it opens"
}
