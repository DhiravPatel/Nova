package core_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/rpc"
)

var (
	all  = core.Scope{Kind: core.ScopeEverything}
	inA  = core.Scope{Kind: core.ScopeProject, ID: "a"}
	inB  = core.Scope{Kind: core.ScopeProject, ID: "b"}
	proA = core.Object{Kind: "project", ID: "a", Name: "a", Project: "a"}
	proB = core.Object{Kind: "project", ID: "b", Name: "b", Project: "b"}
)

func person(g ...core.Grant) *core.Person {
	return &core.Person{ID: "p", Name: "Kim", State: "active", Grants: append([]core.Grant{}, g...)}
}

func TestPRM05_Decide(t *testing.T) {
	k := coretest.New(t)
	app := func(env string) core.Object {
		return core.Object{Kind: "app", ID: "x", Name: "x", Project: "a", Env: env}
	}
	file := func(p string) core.Object { return core.Object{Kind: "file", ID: p} }
	now := time.Now()
	dev := func(s core.Scope) core.Grant { return core.Grant{Role: "Developer", Scope: s} }
	for name, x := range map[string]struct {
		p          *core.Person
		permission string
		o          core.Object
		yes        bool
		rule       string
	}{
		"everything":           {person(dev(all)), "projects.run", proB, true, core.RuleGrant},
		"own project":          {person(dev(inA)), "projects.run", proA, true, core.RuleGrant},
		"other project":        {person(dev(inA)), "projects.run", proB, false, core.RuleOutside},
		"no permission":        {person(dev(all)), "server.power", proA, false, core.RuleNoGrant},
		"no grants":            {person(), "projects.read", proA, false, core.RuleNoGrant},
		"single permission":    {person(core.Grant{Permission: "projects.run", Scope: inB}), "projects.run", proB, true, core.RuleGrant},
		"ended":                {person(core.Grant{Role: "Developer", Scope: inA, Until: now.Add(-time.Millisecond)}), "projects.run", proA, false, core.RuleEnded},
		"exception wins":       {person(core.Grant{Role: "Developer", Scope: all, Except: []core.Scope{inB}}), "projects.run", proB, false, core.RuleExcept},
		"beside an exception":  {person(core.Grant{Role: "Developer", Scope: all, Except: []core.Scope{inB}}), "projects.run", proA, true, core.RuleGrant},
		"another grant helps":  {person(core.Grant{Role: "Developer", Scope: all, Except: []core.Scope{inB}}, dev(inB)), "projects.run", proB, true, core.RuleGrant},
		"any project":          {person(core.Grant{Role: "Developer", Scope: all, Except: []core.Scope{{Kind: core.ScopeProject, ID: core.AnyProject}}}), "projects.run", proA, false, core.RuleExcept},
		"any is no scope":      {person(dev(core.Scope{Kind: core.ScopeProject, ID: core.AnyProject})), "projects.run", proA, false, core.RuleOutside},
		"unreadable":           {person(dev(core.Scope{Kind: "planet", ID: "a"})), "projects.run", proA, false, core.RuleOutside},
		"project without a":    {person(dev(core.Scope{Kind: core.ScopeProject})), "projects.run", core.Object{Kind: "file", ID: "/x"}, false, core.RuleOutside},
		"named environment":    {person(dev(core.Scope{Kind: core.ScopeEnvironment, ID: "x", Env: "test"})), "apps.deploy", app("test"), true, core.RuleGrant},
		"other environment":    {person(dev(core.Scope{Kind: core.ScopeEnvironment, ID: "x", Env: "test"})), "apps.deploy", app("live"), false, core.RuleOutside},
		"whole app from one":   {person(dev(core.Scope{Kind: core.ScopeEnvironment, ID: "x", Env: "test"})), "apps.deploy", app(""), false, core.RuleOutside},
		"look at the app":      {person(dev(core.Scope{Kind: core.ScopeEnvironment, ID: "x", Env: "test"})), "apps.read", app(""), true, core.RuleGrant},
		"folder":               {person(dev(core.Scope{Kind: core.ScopeFolder, ID: "/srv/a"})), "files.write", file("/srv/a/b"), true, core.RuleGrant},
		"beside the folder":    {person(dev(core.Scope{Kind: core.ScopeFolder, ID: "/srv/a"})), "files.write", file("/srv/ab"), false, core.RuleOutside},
		"container":            {person(core.Grant{Permission: "containers.lifecycle", Scope: core.Scope{Kind: core.ScopeContainer, ID: "docker/web"}}), "containers.lifecycle", core.Object{Kind: "container", ID: "docker/web"}, true, core.RuleGrant},
		"raised":               {person(core.Grant{Permission: "services.control", Scope: all, Session: "s", Until: now.Add(time.Minute)}), "services.control", core.Object{}, true, core.RuleRaised},
		"suspended":            {&core.Person{ID: "p", State: "suspended", Roles: []string{"Owner"}}, "projects.read", proA, false, core.RuleState},
		"removed":              {&core.Person{ID: "p", State: "removed", Roles: []string{"Owner"}}, core.SignedIn, proA, false, core.RuleState},
		"nobody":               {nil, core.SignedIn, proA, false, core.RuleConsole},
		"signed in":            {person(), core.SignedIn, proA, true, core.RuleSignedIn},
		"own home":             {person(dev(inA)), "files.write", core.Object{Kind: core.OwnThing, ID: "/home/kim/x"}, true, core.RuleOwn},
		"own home, no writing": {person(core.Grant{Role: "Viewer", Scope: inA}), "files.write", core.Object{Kind: core.OwnThing, ID: "/home/kim/x"}, false, core.RuleNoGrant},
	} {
		d := k.Decide(x.p, x.permission, x.o)
		if d.Allowed != x.yes || d.Rule != x.rule {
			t.Errorf("%s: %+v, expected %v %s", name, d, x.yes, x.rule)
		}
		if (d.Rule == core.RuleGrant || d.Rule == core.RuleOutside || d.Rule == core.RuleExcept) && d.Grant == nil {
			t.Errorf("%s: the grant that decided is missing", name)
		}
	}
}

// Allowed keeps its meaning "at least somewhere", Everywhere is the opposite.
func TestPRM05_SomewhereAndEverywhere(t *testing.T) {
	k := coretest.New(t)
	limited := person(core.Grant{Role: "Developer", Scope: inA})
	for p, want := range map[string][2]bool{
		"projects.run":      {true, false},
		"files.read":        {true, false},
		"metrics.read":      {false, false}, // only the whole server in this release
		"runtimes.install":  {false, false},
		"projects.create":   {false, false},
		"notifications.own": {false, false},
	} {
		if got := [2]bool{k.Allowed(limited, p), k.Everywhere(limited, p)}; got != want {
			t.Errorf("%s: %v, expected %v", p, got, want)
		}
	}
	// One exception does not take the rest of the server away.
	most := person(core.Grant{Role: "Developer", Scope: all, Except: []core.Scope{inB}})
	if !k.Everywhere(most, "projects.create") || k.Everywhere(most, "projects.run") {
		t.Error("exceptions reach too far, or not far enough")
	}
}

type things struct {
	Project string   `json:"project"`
	Folder  string   `json:"folder"`
	Names   []string `json:"names"`
	Items   []struct {
		ID string `json:"id"`
	} `json:"items"`
}

func bound(k *core.Kernel) error {
	do := func(*core.Ctx, things) (string, error) { return "done", nil }
	for _, n := range []string{"t.at", "t.joined", "t.list", "t.server", "t.unknown"} {
		core.Handle(k, core.Action{Name: n, Feature: "PRJ-05", Permission: "projects.read", Risk: core.View}, do)
	}
	core.Stream(k, core.Action{Name: "t.own", Feature: "PRJ-05", Permission: "projects.read", Risk: core.View}, func(c *core.Ctx, in things, s *rpc.Stream) error {
		if !c.While("projects.read", core.Object{Kind: "project", ID: in.Project, Project: in.Project}) {
			return fault.NotFound()
		}
		_ = s.Send("open")
		<-c.Done()
		return c.Err()
	})
	k.Locate("project", func(_ context.Context, _ *core.Person, o core.Object) ([]core.Object, bool) {
		return []core.Object{{Kind: "project", ID: o.ID, Name: o.ID, Project: o.ID}}, o.ID == "a" || o.ID == "b"
	})
	k.Locate("path", func(_ context.Context, _ *core.Person, o core.Object) ([]core.Object, bool) {
		p, _, _ := strings.Cut(strings.TrimPrefix(o.ID, "/"), "/")
		return []core.Object{{Kind: "file", ID: o.ID, Name: o.ID, Project: p}}, true
	})
	k.Reaches(map[string]core.Reach{"t.at": {Mode: core.ReachAt, At: []string{"project:project"}}, "t.joined": {Mode: core.ReachAt, At: []string{"path:folder/names"}},
		"t.list": {Mode: core.ReachAt, At: []string{"project:items"}}, "t.server": {}, "t.own": {Mode: core.ReachItself}})
	return nil
}

// PRM05-T01, T02: the server looks at the object that an input names, and what
// lies outside looks like something that does not exist.
func TestPRM05_T01_T02_TheInputDecides(t *testing.T) {
	k := coretest.New(t, bound)
	c := k.Person(core.Person{ID: "kim", Name: "Kim", Grants: []core.Grant{{Role: "Developer", Scope: inA}}})
	type M = map[string]any
	for _, x := range []struct {
		action string
		in     any
		code   string
	}{
		{"t.at", M{"project": "a"}, ""},
		{"t.at", M{"project": "b"}, "NOT-FOUND"},
		{"t.at", M{"project": "gone"}, "NOT-FOUND"},
		{"t.at", M{}, "NOT-FOUND"},
		{"t.at", M{"PROJECT": "b"}, "NOT-FOUND"}, // another spelling is the same field
		{"t.joined", M{"folder": "/a", "names": []string{"x", "y"}}, ""},
		{"t.joined", M{"folder": "/b", "names": []string{"x"}}, "NOT-FOUND"},
		{"t.list", M{"items": []M{{"id": "a"}}}, ""},
		{"t.list", M{"items": []M{{"id": "a"}, {"id": "b"}}}, "NOT-FOUND"},
		{"t.server", M{"project": "a"}, "NO-PERMISSION"},
		{"t.unknown", M{"project": "a"}, "NO-PERMISSION"}, // nobody thought about it
	} {
		if x.code == "" {
			c.Do(x.action, x.in, "", nil)
			continue
		}
		c.Refused(x.action, x.in, "", x.code)
	}
	// The answer is the same for what does not exist and for what is not theirs.
	one, two := c.Refused("t.at", M{"project": "b"}, "", "NOT-FOUND"), c.Refused("t.at", M{"project": "gone"}, "", "NOT-FOUND")
	x, _ := json.Marshal(one)
	y, _ := json.Marshal(two)
	if string(x) != string(y) {
		t.Errorf("%s\n%s", x, y)
	}
}

// PRM06-T02: a right ends to the second, also in a stream that stays open, and
// also if the action as such is still allowed somewhere else.
func TestPRM06_T02_StreamsEndOnTime(t *testing.T) {
	k := coretest.New(t, bound)
	until := time.Now().Add(700 * time.Millisecond)
	c := k.Person(core.Person{ID: "kim", Name: "Kim", Grants: []core.Grant{{Role: "Developer", Scope: inA, Until: until}, {Role: "Developer", Scope: inB}}})
	s := c.Stream("t.own", map[string]string{"project": "a"})
	other := c.Stream("t.own", map[string]string{"project": "b"})
	for _, x := range []*rpc.Call{s, other} {
		if _, err := x.Recv(); err != nil {
			t.Fatal(err)
		}
	}
	_, err := s.Recv()
	if late := time.Since(until); fault.From(err).Code != "WITHDRAWN" || late < 0 || late > time.Second {
		t.Fatal(err, late)
	}
	c.Refused("t.at", map[string]string{"project": "a"}, "", "NOT-FOUND")
	c.Do("t.at", map[string]string{"project": "b"}, "", nil)
	// The other one goes on until its right is taken away.
	at := time.Now()
	k.Person(core.Person{ID: "kim", Name: "Kim", Grants: []core.Grant{{Role: "Developer", Scope: inA}}})
	if _, err := other.Recv(); fault.From(err).Code != "WITHDRAWN" || time.Since(at) > time.Second {
		t.Fatal(err, time.Since(at))
	}
}

func BenchmarkPRM05_Decide(b *testing.B) {
	k := coretest.New(b)
	var l []core.Grant
	for _, id := range []string{"c", "d", "e", "f", "g", "h", "i", "a"} {
		l = append(l, core.Grant{Role: "Developer", Scope: core.Scope{Kind: core.ScopeProject, ID: id}})
	}
	p := person(l...)
	for b.Loop() {
		if !k.Decide(p, "projects.run", proA).Allowed {
			b.Fatal()
		}
	}
}
