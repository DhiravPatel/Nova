package prj_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/modules/prj"
	. "github.com/nova-desktop/nova/internal/modules/prj/prjtest"
	"github.com/nova-desktop/nova/internal/modules/prm"
)

func TestPRJ11_T01_T02_T08_RestAndWake(t *testing.T) {
	b := start(t, Options{})
	b.Reaches(prm.Reach())
	id, blog := b.static("shop"), b.static("blog")
	if j := b.Job(b.Dev, "projects.start", M{"project": id}, ""); j.State != "succeeded" {
		t.Fatalf("%+v", j.Error)
	}
	rest := func(more M) M {
		in := M{"project": id, "name": "shop"}
		for k, v := range more {
			in[k] = v
		}
		return in
	}
	for _, x := range []M{{"address": "sell"}, {"address": "Notice"}} {
		b.Dev.Refused("projects.rest", rest(x), "shop", "INVALID")
	}
	b.Dev.Refused("projects.rest", rest(nil), "", "CONFIRM")
	b.As("Operator").Refused("projects.rest", rest(nil), "shop", "NO-PERMISSION")
	b.Dev.Refused("projects.wake", M{"project": id}, "", "PRJ-AWAKE")

	// The other one uses the same database.
	for _, p := range []string{id, blog} {
		b.Dev.Do("projects.variables.set", M{"project": p, "name": "STORE", "value": "postgres://db.internal:5432/orders"}, "", nil)
	}
	f := b.Dev.Refused("projects.rest", rest(nil), "shop", "PRJ-11-E1")
	if f.Message != "“blog” uses the database of this project." {
		t.Error(f.Message)
	}
	one := b.Person(core.Person{ID: "one", Name: "One", Account: coretest.Account, Grants: []core.Grant{{Role: "Developer", Scope: core.Scope{Kind: core.ScopeProject, ID: id}}}})
	if f := one.Refused("projects.rest", rest(nil), "shop", "PRJ-11-E1"); strings.Contains(f.Message, "blog") {
		t.Error("tells a hidden name", f.Message)
	} else if x, _ := json.Marshal(f.Data); strings.Contains(string(x), "blog") {
		t.Errorf("tells a hidden name: %s", x)
	}
	j := b.Job(b.Dev, "projects.rest", rest(M{"knowing": true}), "shop")
	if j.State != "succeeded" {
		t.Fatalf("%+v", j.Error)
	}
	v := b.get(id)
	if v.State != "archived" || len(v.Ports) != 0 || v.Parts[0].Wanted {
		t.Fatalf("%+v", v)
	}
	w, _ := core.Use[prj.Where](b.Kernel, "prj.where")
	r, _ := core.Use[prj.ForReleases](b.Kernel, "prj.releases")
	if x, _ := r.Get(id); !w.Resting(id) || !x.ReadOnly {
		t.Error("others do not learn that it rests")
	}
	b.Dev.Refused("projects.start", M{"project": id}, "", "PRJ-RESTING")
	b.Dev.Refused("projects.rest", rest(M{"knowing": true}), "shop", "PRJ-RESTING")
	if j := b.Job(b.Dev, "projects.wake", M{"project": id}, ""); j.State != "succeeded" {
		t.Fatalf("%+v", j.Error)
	}
	if v = b.get(id); v.State != "running" || len(v.Ports) != 1 {
		t.Fatalf("%+v", v)
	}
	// Deleting one at rest works as well.
	b.Job(b.Dev, "projects.rest", rest(M{"knowing": true}), "shop")
	if j := b.Job(b.As("Administrator").Confirmed(), "projects.delete", M{"project": id, "name": "shop"}, "shop"); j.State != "succeeded" {
		t.Errorf("%+v", j.Error)
	}
}

func TestPRJ13_T01_T03_T04_Readiness(t *testing.T) {
	b := start(t, Options{})
	b.Reaches(prm.Reach())
	id := b.static("shop")
	look := func() (r prj.ReadinessOut) {
		b.Dev.Do("projects.readiness", M{"project": id}, "", &r)
		return r
	}
	state := func(r prj.ReadinessOut, point string) string {
		for _, p := range r.Points {
			if p.ID == point {
				if p.Decided != nil {
					return p.Decided.As
				}
				return p.State
			}
		}
		return ""
	}
	r := look()
	if r.Level != "public" || r.Own || r.Ready || state(r, "address") != "open" || state(r, "secrets") != "ok" || state(r, "limits") != "" {
		t.Fatalf("%+v", r)
	}
	b.Dev.Do("projects.readiness.level", M{"project": id, "level": "important"}, "", &r)
	if !r.Own || state(r, "limits") == "" && len(b.get(id).Parts) > 0 && b.get(id).Parts[0].Kind != "static" {
		t.Errorf("%+v", r)
	}
	b.Dev.Refused("projects.readiness.level", M{"project": id, "level": "huge"}, "", "INVALID")
	for _, x := range []M{{"point": "address", "as": "elsewhere"}, {"point": "nothing", "as": "elsewhere", "note": "because"}, {"point": "address", "as": "done", "note": "because"}, {"point": "address", "as": "elsewhere", "note": "a\x1b[2Jb"}} {
		x["project"] = id
		b.Dev.Refused("projects.readiness.decide", x, "", "INVALID")
	}
	b.As("Viewer").Refused("projects.readiness.decide", M{"project": id, "point": "address", "as": "elsewhere", "note": "An outside proxy"}, "", "NO-PERMISSION")
	b.Dev.Do("projects.readiness.decide", M{"project": id, "point": "address", "as": "elsewhere", "note": "An outside proxy"}, "", &r)
	if state(r, "address") != "elsewhere" {
		t.Errorf("%+v", r)
	}
	r = prj.ReadinessOut{}
	b.Dev.Do("projects.readiness.decide", M{"project": id, "point": "address"}, "", &r)
	if state(r, "address") != "open" {
		t.Errorf("%+v", r)
	}
	guest := b.Person(core.Person{ID: "g", Name: "Guest", Grants: []core.Grant{{Role: "Guest", Scope: core.Scope{Kind: core.ScopeProject, ID: id}}}})
	guest.Do("projects.readiness", M{"project": id}, "", &r)
	if !r.Brief || len(r.Points) != 0 {
		t.Errorf("a guest learns %+v", r)
	}
	f, _ := core.Use[func(context.Context, string) (string, []string, error)](b.Kernel, "prj.readiness")
	if level, open, err := f(context.Background(), id); err != nil || level != "important" || !slices.Contains(open, "address") {
		t.Error(level, open, err)
	}
}
