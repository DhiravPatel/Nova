package modules

import (
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
)

// How the actions of IAM and API that decide themselves are tried (see rest in
// reach_test.go).
func init() {
	ownToken := mine("a token is looked for only among those of the person who asks; for somebody else’s the right people.manage is asked: tokens_test.go in iam")
	ownDevice := mine("a device is looked for only among those of the person who asks: news_test.go in iam")
	link := mine("the secret of the link decides, and it belongs to one person: move_test.go in iam")
	waits := mine("the code names a companion that waits and belongs to nobody yet: companion_test.go in iam")
	scoped := func(id string) M {
		return M{"name": "Build", "days": 7, "networks": []string{}, "rights": []M{{"permission": "projects.read", "scope": M{"kind": "project", "id": id}}}}
	}
	for name, l := range map[string][]try{
		"api.about":            {{empty: "it describes NOVA, not this server"}},
		"api.describe":         {{empty: "it describes NOVA, not this server"}},
		"api.functions.list":   {{empty: "it describes NOVA, not this server"}},
		"api.functions.get":    {{in: M{"name": "projects.get"}, empty: "it describes NOVA, not this server"}},
		"api.objects.list":     {{in: M{"kind": "project"}, want: "shop"}},
		"api.enough":           {{in: M{"action": "projects.get", "input": M{"project": "@project"}}, empty: "it only names the right"}},
		"api.uses.list":        {{empty: "nobody has used anything yet; the list is narrowed to the person: api_test.go"}},
		"iam.companion.allow":  mine("the code names a companion that waits; it gets rights of the person who allows it: companion_test.go in iam"),
		"iam.companion.look":   waits,
		"iam.companion.refuse": waits,
		"iam.devices.list":     ownDevice,
		"iam.devices.forget":   ownDevice,
		"iam.devices.mine":     ownDevice,
		"iam.devices.other":    ownDevice,
		"iam.move.begin":       link,
		"iam.move.finish":      link,
		"iam.move.look":        link,
		"iam.tokens.check": {
			{in: scoped("@project"), fails: "INVALID"},
			{in: scoped("%project"), want: `"tooWide":[]`, empty: "it only says which right is too wide"},
		},
		"iam.tokens.choices": {{want: "shop", empty: "somebody with a grant on everything sees the rest: the test below"}},
		"iam.tokens.create":  mine("the same check as iam.tokens.check, which is tried here"),
		"iam.tokens.list":    ownToken,
		"iam.tokens.release": ownToken,
		"iam.tokens.replace": ownToken,
		"iam.tokens.revoke":  ownToken,
	} {
		rest[name] = l
	}
	for _, name := range []string{"iam.active", "iam.display.start", "iam.lock", "iam.lock.get", "iam.lock.never", "iam.lock.options", "iam.move.mine", "iam.unlock"} {
		rest[name] = mine(byPerson)
	}
}

// TestIAM12_PlacesAreThoseOfThePerson: the choices for a token name only what
// the person may see, and there is something to hide.
func TestIAM12_PlacesAreThoseOfThePerson(t *testing.T) {
	x := newLand(t)
	all := x.Person(core.Person{ID: "two", Name: "Two", Account: coretest.Account, Grants: []core.Grant{{ID: "h", Role: "Owner", Scope: core.Scope{Kind: core.ScopeEverything}}}})
	for _, c := range []struct {
		who  coretest.Caller
		want bool
	}{{x.one(), false}, {all, true}} {
		out, err := c.who.Try("iam.tokens.choices", M{}, "")
		if s := string(out); err != nil || !strings.Contains(s, "shop") || strings.Contains(s, mark) != c.want {
			t.Errorf("%v, expected the other project: %v: %.300s", err, c.want, s)
		}
	}
}
