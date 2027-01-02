package ctr

import (
	"fmt"
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/compose"
	"github.com/nova-desktop/nova/internal/core"
)

const shopFile = `services:
  web:
    image: nginx:1.27
    environment:
      TOKEN: ${TOKEN}
      MODE: ${MODE:-plain}
  db:
    image: postgres:16
`

func shop(text string, base int) StackIn {
	return StackIn{StackSpec: StackSpec{Engine: api.Docker, Name: "shop", Project: "p1", Files: []compose.File{{Name: "compose.yaml", Text: text}}, Base: base}}
}

func TestCTR21_T01_StartUpdateAndGoBack(t *testing.T) {
	k, _, y := yardOf(t)
	dev := of(k, "Developer", "p1")
	in := shop(shopFile, 0)
	// E2: a value is missing, and NOVA says which one.
	var seen StackChecked
	dev.Do("stacks.check", in, "", &seen)
	if seen.Plan != nil || len(seen.Variables) != 2 || len(seen.Services) != 2 {
		t.Fatalf("%+v", seen)
	}
	if f := dev.Refused("stacks.apply", in, "shop", "CTR-21-E2"); !strings.Contains(f.Message, "TOKEN") {
		t.Error(f.Message)
	}
	secret := k.Plant("token of a stack")
	in.Secrets, in.Values = map[string]string{"TOKEN": secret}, map[string]string{"MODE": "fast"}
	dev.Refused("stacks.apply", in, "", "CONFIRM")
	j := start(k, dev, "stacks.apply", in, "shop")
	good(t, j)
	if r := decode[StackResult](t, j.Result); r.Version != 1 || len(r.Parts) != 2 {
		t.Fatalf("%+v", r)
	}
	w := y.orders[len(y.orders)-1]
	web := w.Stack.Service("web")
	if w.Owner != "p1" || w.Who.Admin || web.Env["TOKEN"] != secret || web.Env["MODE"] != "fast" || fmt.Sprint(web.Hidden) != "[TOKEN]" || w.Key == "" || w.Known {
		t.Errorf("%+v %+v", w.Who, web)
	}

	// The stored version has the text and the open value, and only names of
	// secrets.
	var d StackDetail
	dev.Do("stacks.get", StackRef{Engine: api.Docker, Name: "shop"}, "", &d)
	if d.Current.Files[0].Text != shopFile || d.Current.Values["MODE"] != "fast" || fmt.Sprint(d.Secrets) != "[TOKEN]" || d.Version != 1 || d.Versions[0].Files != nil {
		t.Errorf("%+v", d)
	}

	// Somebody else was faster.
	two := shop(strings.Replace(shopFile, "1.27", "1.28", 1), 0)
	if f := dev.Refused("stacks.apply", two, "shop", "CTR-22-E1"); !strings.Contains(f.Message, "Developer of p1 changed this stack") || fmt.Sprint(f.Data["version"]) != "1" {
		t.Errorf("%+v", f)
	}
	two.Base = 1 // values that were left out stay
	good(t, start(k, dev, "stacks.apply", two, "shop"))
	w = y.orders[len(y.orders)-1]
	if x := w.Stack.Service("web"); x.Image != "nginx:1.28" || x.Env["TOKEN"] != secret || x.Env["MODE"] != "fast" || w.Seals["web"] != "seal-web" || !w.Known {
		t.Errorf("%+v %+v", x, w.Seals)
	}
	back := shop("", 2)
	back.Files, back.From = nil, 1
	good(t, start(k, dev, "stacks.apply", back, "shop"))
	w = y.orders[len(y.orders)-1]
	if x := w.Stack.Service("web"); x.Image != "nginx:1.27" || w.Images["web"] != sum(1) {
		t.Errorf("%+v %+v", x, w.Images)
	}
	dev.Do("stacks.get", StackRef{Engine: api.Docker, Name: "shop"}, "", &d)
	if d.Version != 3 || len(d.Versions) != 3 {
		t.Errorf("%+v", d)
	}
	k.NoLeaks()
}

func TestCTR21_T02_Failures(t *testing.T) {
	k, _, y := yardOf(t)
	o := k.As("Owner").Confirmed()
	in := shop("services:\n  web:\n    image: nginx\n    portz: [80]\n", 0)
	if f := o.Refused("stacks.apply", in, "shop", "CTR-21-E1"); !strings.HasPrefix(f.Message, "Line 4:") {
		t.Error(f.Message)
	}
	in = shop("services:\n  web:\n    image: nginx\n  db:\n    image: redis\n", 0)
	y.over = func(api.StackIn) api.StackDone {
		return api.StackDone{Parts: []api.PartDone{{Service: "db", State: "running", Seal: "s"}, {Service: "web", State: "failed", Code: "CTR-04-E2", Detail: "no such file"}}}
	}
	f := bad(t, start(k, o, "stacks.apply", in, "shop"), "CTR-21-E3")
	if f.Message != "1 of 2 parts are running. “web” stopped with an error." || fmt.Sprint(f.Data["version"]) != "1" {
		t.Errorf("%+v", f)
	}
	// It exists, so the next wish begins with version 1.
	o.Refused("stacks.apply", in, "shop", "CTR-22-E1")
	in.Base = 1
	y.plan = func(api.StackIn) api.StackPlan {
		return api.StackPlan{Parts: []api.Part{{Service: "web", Action: api.PartSettings, ByHand: true, How: "settings"}}, Networks: []string{}, Volumes: []string{}, Taken: []string{}}
	}
	if f := o.Refused("stacks.apply", in, "shop", "CTR-22-E2"); f.Data["service"] != "web" {
		t.Errorf("%+v", f)
	}
	in.ByHand, y.over = true, nil
	good(t, start(k, o, "stacks.apply", in, "shop"))
	for _, n := range []string{"nova-x", "../x", "A B", strings.Repeat("a", 300)} {
		x := in
		x.Name = n
		if _, err := o.Try("stacks.apply", x, n); err == nil {
			t.Errorf("the name %q was accepted", n)
		}
	}
}

func TestCTR21_T03_ProjectsAndOwners(t *testing.T) {
	k, m, y := yardOf(t)
	text := "services:\n  web:\n    image: nginx\n"
	one, two := of(k, "Developer", "p1"), of(k, "Developer", "p2")
	good(t, start(k, one, "stacks.apply", shop(text, 0), "shop"))
	if _, err := two.Try("stacks.get", StackRef{Engine: api.Docker, Name: "shop"}, ""); err == nil {
		t.Error("a stack of another project was shown")
	}
	// Another project cannot take it over by using its name.
	x := shop(text, 1)
	x.Project = "p2"
	two.Refused("stacks.apply", x, "shop", "CTR-STACK-NAME")
	x.Project = "p1"
	if _, err := two.Try("stacks.apply", x, "shop"); err == nil {
		t.Error("a stack of another project was changed")
	}
	x.Project = ""
	x.Name = "mine"
	if _, err := two.Try("stacks.apply", x, "mine"); err == nil {
		t.Error("a stack of the whole server")
	}
	if _, err := two.Try("stacks.remove", StackRef{Engine: api.Docker, Name: "shop"}, "shop"); err == nil {
		t.Error("a stack of another project was removed")
	}
	y.stacks = []api.StackSeen{{Name: "shop", Files: []string{}, Services: []string{"web"}, Running: 1, All: 1}, {Name: "old", Folder: "/srv/blog", Files: []string{"compose.yaml"}, Services: []string{"x"}}}
	var l stacksOut
	two.Do("stacks.list", struct{}{}, "", &l)
	if len(l.Stacks) != 1 || l.Stacks[0].Name != "old" || l.Stacks[0].Project != "p2" {
		t.Errorf("%+v", l)
	}
	k.As("Viewer").Do("stacks.list", struct{}{}, "", &l)
	if len(l.Stacks) != 2 || l.Stacks[1].Version != 1 {
		t.Errorf("%+v", l)
	}
	k.As("Viewer").Refused("stacks.check", shop(text, 1), "", "NO-PERMISSION")

	// What is removed leaves its volumes and no secret behind.
	j := start(k, one, "stacks.remove", StackRef{Engine: api.Docker, Name: "shop"}, "shop")
	good(t, j)
	if r := decode[api.StackRemoved](t, j.Result); fmt.Sprint(r.Kept) != "[shop_data]" || len(y.gone[0].Volumes) != 0 {
		t.Errorf("%+v", r)
	}
	if rows, err := m.stackRows(t.Context(), ""); err != nil || len(rows) != 0 {
		t.Errorf("%+v %v", rows, err)
	}
}

// TestStackApplyForOtherModules is the way of the App Store.
func TestStackApplyForOtherModules(t *testing.T) {
	var m *Module
	k, now, y := yardOf(t, func(k *core.Kernel) error {
		core.Handle(k, core.Action{Name: "apps.install", Feature: "APP-02", Permission: "stacks.manage", Risk: core.Change, Fresh: core.No}, func(c *core.Ctx, in StackSpec) (core.JobInfo, error) {
			in.Owner = "apps"
			return k.Jobs.Start(c, core.JobSpec{Kind: "apps.install", Title: "Install"}, func(j *core.Job) (any, error) { return m.StackApply(j, in, StackHow{}) })
		})
		core.Handle(k, core.Action{Name: "apps.remove", Feature: "APP-04", Permission: "stacks.manage", Risk: core.Change, Fresh: core.No}, func(c *core.Ctx, in StackRef) (core.JobInfo, error) {
			return k.Jobs.Start(c, core.JobSpec{Kind: "apps.remove", Title: "Remove"}, func(j *core.Job) (any, error) {
				return m.StackRemove(j, in.Engine, in.Name, []string{"shop_data"})
			})
		})
		return nil
	})
	m = now
	o := k.As("Owner").Confirmed()
	in := shop(shopFile, 0).StackSpec
	in.Secrets = map[string]string{"TOKEN": k.Plant("app")}
	good(t, start(k, o, "apps.install", in, ""))
	// People change it there and not here.
	o.Refused("stacks.apply", shop(shopFile, 1), "shop", "CTR-STACK-OWNER")
	o.Refused("stacks.remove", StackRef{Engine: api.Docker, Name: "shop"}, "shop", "CTR-STACK-OWNER")
	good(t, start(k, o, "apps.remove", StackRef{Engine: api.Docker, Name: "shop"}, ""))
	if fmt.Sprint(y.gone[0].Volumes) != "[shop_data]" {
		t.Errorf("%+v", y.gone)
	}
	k.NoLeaks()
}

func TestCTR17_T01_AccessToRegistries(t *testing.T) {
	k, m, y := yardOf(t)
	dev := k.As("Developer")
	in := RegistryIn{Engine: api.Docker, Address: "https://GHCR.io/team", User: "robot", Password: "wrong", Project: "p1"}
	k.As("Operator").Refused("registries.connect", in, "", "NO-PERMISSION")
	of(k, "Developer", "p1").Refused("registries.connect", in, "", "NO-PERMISSION") // images belong to the whole server
	dev.Refused("registries.connect", in, "", "CTR-17-E1")
	in.Password = k.Plant("registry")
	var r Registry
	dev.Do("registries.connect", in, "", &r)
	if r.Address != "ghcr.io" || r.Project != "p1" {
		t.Errorf("%+v", r)
	}
	// Images belong to the whole server, and so does the list of accesses.
	of(k, "Developer", "p2").Refused("registries.list", struct{}{}, "", "NO-PERMISSION")
	var l registriesOut
	dev.Do("registries.list", struct{}{}, "", &l)
	if len(l.Registries) != 1 || l.Registries[0].Project != "p1" {
		t.Errorf("%+v", l)
	}
	// Only for this registry and only for this project.
	for _, x := range []struct {
		project, image string
		want           bool
	}{{"p1", "ghcr.io/team/app:1", true}, {"p2", "ghcr.io/team/app:1", false}, {"", "ghcr.io/team/app:1", false}, {"p1", "ghcr.io.evil.example/team/app:1", false}, {"p1", "nginx", false}} {
		a, err := m.accessFor(t.Context(), x.project, x.image)
		if err != nil || (a != nil) != x.want {
			t.Errorf("%+v: %+v %v", x, a, err)
		}
	}
	y.hub["ghcr.io/team/app:1"] = sum(1)
	dev.Do("images.look", ImageLookIn{Engine: api.Docker, Image: "ghcr.io/team/app:1", Project: "p1"}, "", nil)
	if len(y.logins) != 1 || y.logins[0].Password != in.Password {
		t.Error("the access was not used")
	}
	for _, a := range []string{"", "a b", "../x", "-x", "x:port", "user@ghcr.io"} {
		in.Address = a
		if _, err := dev.Confirmed().Try("registries.connect", in, ""); err == nil {
			t.Errorf("%q was accepted", a)
		}
	}
	dev.Confirmed().Do("registries.remove", RegistryRef{ID: r.ID, Name: r.Address}, "", nil)
	if a, err := m.accessFor(t.Context(), "p1", "ghcr.io/team/app:1"); a != nil || err != nil {
		t.Errorf("%+v %v", a, err)
	}
	k.NoLeaks()
}
