package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/iam"
	"github.com/nova-desktop/nova/internal/modules/iam/iamtest"
)

type projectIn struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (p projectIn) Object() core.Object {
	return core.Object{Kind: "project", ID: p.ID, Name: p.Name}
}

type kit struct {
	*coretest.Kit
	t    *testing.T
	m    *Module
	iam  *iam.Module
	tick atomic.Int64
	hold chan struct{}
	b    *iamtest.Browser
	d    *iamtest.Device
}

func newKit(t *testing.T) *kit {
	t.Helper()
	x := &kit{t: t, hold: make(chan struct{})}
	x.Kit = coretest.New(t, iam.Register, dsk.Register, func(k *core.Kernel) (err error) {
		x.iam, _ = core.Use[*iam.Module](k, "iam")
		x.m, err = register(k)
		x.m.tick = func() time.Duration { return time.Duration(x.tick.Load()) }
		return err
	}, func(k *core.Kernel) error {
		k.Provide("prj.where", places{})
		k.Locate("project", func(_ context.Context, _ *core.Person, o core.Object) ([]core.Object, bool) {
			if o.ID != "shop" && o.ID != "blog" {
				return nil, false
			}
			return []core.Object{{Kind: "project", ID: o.ID, Name: o.ID, Project: o.ID}}, true
		})
		ok := func(*core.Ctx, projectIn) (string, error) { return "done", nil }
		reach := map[string]core.Reach{}
		for n, a := range map[string]core.Action{
			"tst.look": {Permission: "projects.read", Risk: core.View}, "tst.run": {Permission: "projects.run", Risk: core.Change},
			"tst.old":    {Permission: "projects.read", Risk: core.View, Ends: &core.Ending{Version: "2", After: "2028-01-31", Use: "tst.look"}},
			"tst.delete": {Permission: "projects.delete", Risk: core.Destroy},
		} {
			a.Name, a.Feature = n, "PRJ-08"
			core.Handle(k, a, ok)
			reach[n] = core.Reach{Mode: core.ReachAt, At: []string{"project:id"}}
		}
		core.Handle(k, core.Action{Name: "tst.wait", Feature: "PRJ-08", Permission: "projects.read", Risk: core.View}, func(*core.Ctx, projectIn) (string, error) { <-x.hold; return "", nil })
		reach["tst.wait"] = reach["tst.look"]
		k.Retire("tst.restart", core.Ending{Version: "3", Use: "tst.run"})
		for _, a := range k.Actions() {
			if _, ok := reach[a.Name]; !ok {
				reach[a.Name] = core.Reach{Mode: core.ReachItself}
			}
		}
		k.Reaches(reach)
		return nil
	})
	hash, err := x.iam.Digest(t.Context(), passphrase)
	if err != nil {
		t.Fatal(err)
	}
	if err := x.Tx(t.Context(), func(tx *sql.Tx) error {
		_, err1 := tx.Exec(`INSERT INTO iam_identity (id,login,name,state,account,handle,created_at) VALUES ('d','dana','Dana','active','dana',?,?)`, iam.NewHandle(), core.Now())
		_, err2 := x.iam.Give(tx, "d", iam.Right{Grant: core.Grant{Role: "Owner", Scope: core.Scope{Kind: core.ScopeEverything}, By: "test"}})
		_, err3 := tx.Exec(`INSERT INTO iam_password (person,hash,changed_at) VALUES ('d',?,?)`, hash, core.Now())
		return errors.Join(err1, err2, err3)
	}); err != nil {
		t.Fatal(err)
	}
	x.b = iamtest.Tunnel(x.Kernel)
	x.b.Do(t, "iam.password.sign-in", iam.PasswordIn{Login: "dana", Password: passphrase}, nil)
	x.b.Do(t, "iam.confirm", iam.ConfirmIn{Action: "iam.passkey.begin", Password: passphrase}, nil)
	var o struct {
		Flow    string
		Passkey json.RawMessage
	}
	x.b.Do(t, "iam.passkey.begin", nil, &o)
	d, raw := iamtest.Create(t, o.Passkey, x.b.Meta.Origin)
	x.b.Do(t, "iam.passkey.finish", map[string]any{"flow": o.Flow, "name": "Laptop", "passkey": raw}, nil)
	x.d = d
	return x
}

const passphrase = "river candle orbit 77"

type places struct{}

func (places) All() []core.Object {
	return []core.Object{{ID: "shop", Name: "shop"}, {ID: "blog", Name: "blog"}}
}

func (x *kit) token(name string, rights ...iam.TokenRight) *iamtest.Browser {
	x.t.Helper()
	var o struct{ Passkey json.RawMessage }
	x.b.Do(x.t, "iam.confirm.options", iam.ConfirmOptionsIn{Action: "iam.tokens.create"}, &o)
	x.b.Do(x.t, "iam.confirm", iam.ConfirmIn{Action: "iam.tokens.create", Passkey: x.d.Sign(x.t, o.Passkey, x.b.Meta.Origin)}, nil)
	var out iam.TokenMade
	x.b.Do(x.t, "iam.tokens.create", iam.TokenIn{Name: name, Rights: rights, Days: 30}, &out, name)
	return iamtest.Program(x.Kernel, out.Secret, "203.0.113.7")
}

func on(permission string) iam.TokenRight {
	return iam.TokenRight{Permission: permission, Scope: core.Scope{Kind: core.ScopeProject, ID: "shop"}}
}

var shop = projectIn{"shop", "shop"}

func TestAPI05_T02_TheLimit(t *testing.T) {
	x := newKit(t)
	p, q := x.token("one", on("projects.read")), x.token("two", on("projects.read"))
	for i := range 300 {
		if _, err := p.Try("tst.look", shop); err != nil {
			t.Fatal(i, err)
		}
	}
	f := p.Refused(t, "API-05-E1", "tst.look", shop)
	if f.Message != "Too many requests. Try again in 1 second." || f.Data["wait"] != 1 || f.Status != 429 {
		t.Errorf("%+v", f)
	}
	q.Do(t, "tst.look", shop, nil) // others go on, and so do people
	x.b.Do(t, "tst.look", shop, nil)
	x.tick.Add(int64(time.Second)) // five a second come back
	for range 5 {
		p.Do(t, "tst.look", shop, nil)
	}
	p.Refused(t, "API-05-E1", "tst.look", shop)
}

func TestAPI05_OneFunction(t *testing.T) {
	x := newKit(t)
	p := x.token("one", on("projects.run"), on("projects.read"))
	for range 60 {
		p.Do(t, "tst.run", shop, nil)
	}
	p.Refused(t, "API-05-E1", "tst.run", shop)
	p.Do(t, "tst.look", shop, nil)
}

func TestAPI05_T05_ProgramsThatDoNotListen(t *testing.T) {
	x := newKit(t)
	if _, err := x.Settings.Set(t.Context(), "", "", setRequests, 10); err != nil {
		t.Fatal(err)
	}
	p := x.token("loop", on("projects.read"))
	last := ""
	for range 10 + deafLeast + 1 {
		_, err := p.Try("tst.look", shop)
		if err != nil {
			last = fault.From(err).Code
		}
	}
	if last != "TOKEN-PAUSED" {
		t.Fatal("it goes on:", last)
	}
	var l []iam.TokenOut
	x.b.Do(t, "iam.tokens.list", nil, &l)
	if l[0].State != "paused" || l[0].PausedFor != "limits" {
		t.Errorf("%+v", l[0])
	}
	var notes dsk.NoteList
	x.b.Do(t, "notifications.list", nil, &notes)
	if b, _ := json.Marshal(notes); !strings.Contains(string(b), "“loop” was paused") {
		t.Errorf("%s", b)
	}
}

func TestAPI05_T04_UnderPressure(t *testing.T) {
	x := newKit(t)
	p := x.token("one", on("projects.read"), on("projects.run"))
	over := make(chan struct{}, readAtOnce)
	for range readAtOnce {
		go func() { _, _ = p.Try("tst.wait", shop); over <- struct{}{} }()
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		x.m.mu.Lock()
		n := x.m.reading
		x.m.mu.Unlock()
		if n == readAtOnce {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(n)
		}
		time.Sleep(time.Millisecond)
	}
	p.Refused(t, "API-BUSY", "tst.look", shop) // reading waits before acting does
	p.Do(t, "tst.run", shop, nil)
	x.b.Do(t, "tst.look", shop, nil) // and people are never held up
	close(x.hold)
	for range readAtOnce {
		<-over
	}
	p.Do(t, "tst.look", shop, nil)
}

func TestAPI01_Reference(t *testing.T) {
	x := newKit(t)
	var l Functions
	x.b.Do(t, "api.functions.list", nil, &l)
	have := map[string]Function{}
	for _, f := range l.Functions {
		have[f.Name] = f
	}
	if f := have["tst.old"]; f.State != "ending" || f.Ends.Use != "tst.look" || f.Permission != "projects.read" || !f.May {
		t.Errorf("%+v", f)
	}
	for _, n := range []string{"iam.password.set", "iam.password.sign-in", "desktop.layout.set", "notifications"} {
		if _, ok := have[n]; ok {
			t.Error(n, "is in the reference")
		}
	}
	if len(l.Gone) != 1 || l.Gone[0].Name != "tst.restart" {
		t.Errorf("%+v", l.Gone)
	}
	var d Detail
	x.b.Do(t, "api.functions.get", nameIn{"tst.look"}, &d)
	if d.Picks["id"] != "project" || d.Input.Ref == "" || len(d.Schemas) != 1 {
		b, _ := json.Marshal(d)
		t.Errorf("%s", b)
	}
	x.b.Refused(t, "NOT-FOUND", "api.functions.get", nameIn{"iam.password.set"})
	var o []core.Object
	x.b.Do(t, "api.objects.list", ObjectsIn{Kind: "project", Search: "SH"}, &o)
	if len(o) != 1 || o[0].ID != "shop" {
		t.Errorf("%+v", o)
	}
	p := x.token("one", on("projects.read"))
	p.Do(t, "api.objects.list", ObjectsIn{Kind: "project"}, &o)
	if len(o) != 1 {
		t.Errorf("a token sees what is not its own: %+v", o)
	}
}

// The narrow token is tried with the code that decides about real requests.
func TestAPI01_T01_Enough(t *testing.T) {
	x := newKit(t)
	in, _ := json.Marshal(shop)
	var e Enough
	x.b.Do(t, "api.enough", EnoughIn{"tst.run", in}, &e)
	if !e.May || len(e.Rights) != 1 || e.Rights[0].Scope.ID != "shop" || e.Sentence != "This needs the right to start and stop projects and their tasks." {
		t.Errorf("%+v", e)
	}
	p := x.token("enough", e.Rights...)
	p.Do(t, "tst.run", shop, nil)
	p.Refused(t, "NO-PERMISSION", "tst.look", shop)
	p.Do(t, "api.enough", EnoughIn{"tst.look", in}, &e)
	if e.May {
		t.Error("the token does not have this right")
	}
}

func TestAPI07_EndingsAndTheirUse(t *testing.T) {
	x := newKit(t)
	p := x.token("Build", on("projects.read"))
	p.Do(t, "tst.old", shop, nil)
	var u []Use
	x.b.Do(t, "api.uses.list", nil, &u)
	if len(u) != 1 || u[0].Name != "Build" || u[0].Person != "Dana" || u[0].State != "ending" {
		t.Errorf("%+v", u)
	}
	f := p.Refused(t, "API-07-E1", "tst.restart", shop)
	if f.Message != "This function ended with version 3. Use “tst.run” instead." {
		t.Error(f.Message)
	}
}

func TestAPI02_CompanionFromOutside(t *testing.T) {
	x := newKit(t)
	p := x.token("one", on("projects.read"))
	p.Meta.Agent = core.Companion + "1.0.0"
	p.Do(t, "tst.look", shop, nil)
	if _, err := x.Settings.Set(t.Context(), "", "", setCompanion, false); err != nil {
		t.Fatal(err)
	}
	p.Refused(t, "API-COMPANION-OFF", "tst.look", shop)
	p.Meta.IP, p.Meta.Host, p.Meta.Public, p.Meta.TLS = iamtest.Tunnel(x.Kernel).Meta.IP, "localhost:8443", false, false
	p.Do(t, "tst.look", shop, nil)
}

// What breaks a program of today is found, and what only adds is not.
func TestAPI07_T01_Compare(t *testing.T) {
	type inner struct {
		A string `json:"a"`
	}
	type before struct {
		Name string            `json:"name"`
		N    int               `json:"n"`
		L    []inner           `json:"l"`
		M    map[string]string `json:"m"`
	}
	type more struct {
		before
		New bool `json:"new"`
	}
	type less struct {
		Name string `json:"name"`
	}
	type sometimes struct {
		Name string            `json:"name,omitempty"`
		N    *int              `json:"n"`
		L    []inner           `json:"l"`
		M    map[string]string `json:"m"`
	}
	old := made(before{}, before{}, "projects.read", core.View)
	for what, c := range map[string]struct {
		now  *Document
		want string
	}{
		"the same":              {made(before{}, before{}, "projects.read", core.View), "[]"},
		"more fields":           {made(more{}, more{}, "projects.read", core.View), "[]"},
		"less in":               {made(less{}, before{}, "projects.read", core.View), "request.input.l is gone"},
		"less out":              {made(before{}, less{}, "projects.read", core.View), "answer.data.m is gone"},
		"sometimes missing":     {made(before{}, sometimes{}, "projects.read", core.View), "answer.data.name is now sometimes missing"},
		"sometimes empty":       {made(before{}, sometimes{}, "projects.read", core.View), "answer.data.n can now be empty"},
		"another right":         {made(before{}, before{}, "projects.edit", core.View), "needs the right projects.edit"},
		"a new question":        {made(before{}, before{}, "projects.read", core.Disrupt), "asks for a confirmation"},
		"a text, not an object": {made(before{}, "", "projects.read", core.View), "is now string and was object"},
		"gone":                  {&Document{}, "tst.it is gone"},
	} {
		got := fmt.Sprint(Compare(old, c.now))
		if c.want == "[]" && got != "[]" || !strings.Contains(got, c.want) {
			t.Errorf("%s: %s", what, got)
		}
		// The same after it was written to a file and read again.
		b, _ := json.Marshal(old)
		back := new(Document)
		if err := json.Unmarshal(b, back); err != nil {
			t.Fatal(err)
		}
		if again := fmt.Sprint(Compare(back, c.now)); again != got {
			t.Errorf("%s: from a file %s", what, again)
		}
	}
}
