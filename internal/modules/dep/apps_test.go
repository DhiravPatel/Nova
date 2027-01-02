package dep

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/catalog"
	"github.com/nova-desktop/nova/internal/modules/prj"
	"github.com/nova-desktop/nova/internal/release"
)

func (d Looked) variable(n string) *Need {
	for i := range d.Variables {
		if d.Variables[i].Name == n {
			return &d.Variables[i]
		}
	}
	return nil
}

// DEP-01-T01, T09, T10, DEP-02-T04, T07: prepare with what was found, try it,
// and put it away again.
func TestDEP01_Prepare(t *testing.T) {
	b := start(t)
	b.value("MAIL_KEY", "x", "test")
	from := time.Now()
	var l Looked
	b.Dev.Do("apps.look", M{"project": b.project}, "", &l)
	if d := time.Since(from); d > 5*time.Second {
		t.Errorf("looking took %s", d)
	}
	if !l.Look.Repository || len(l.Look.Apps) != 1 || len(l.Look.Apps[0].Choices) == 0 || l.Look.Apps[0].Choices[0].Plan.Style != release.Static {
		t.Fatalf("%+v", l.Look)
	}
	if v := l.variable("MAIL_KEY"); v == nil || v.Envs["test"] != "set" || v.Envs["production"] != "missing" {
		t.Errorf("%+v", l.Variables)
	}
	a := b.app(nil)
	var o StartOut
	b.sure("apps.try", M{"app": a.ID, "name": "Shop"}, "Shop", &o)
	d := b.ended(o)
	if d.State != runDone || d.Kind != kindTrial || d.SwitchedAt != "" || d.Release.State != stored || b.running(a.ID) != 0 {
		t.Errorf("%+v\n%s", d, b.log(d.ID))
	}
	if v := b.get(a.ID); v.State != "ready" || v.Envs[0].Live != nil || v.Envs[0].Last != nil {
		t.Errorf("%+v", v)
	}
	b.Dev.Confirmed().Do("apps.forget", M{"app": a.ID, "name": "Shop"}, "Shop", nil)
	b.Dev.Refused("apps.get", M{"app": a.ID}, "", "NOT-FOUND")

	// DEP-01-T03: the trial build fails.
	p := plan()
	p["steps"] = []M{{"id": "make", "title": "Make it", "command": "npm-x run build"}}
	a = b.app(M{"plan": p})
	b.sure("apps.try", M{"app": a.ID, "name": "Shop"}, "Shop", &o)
	if d = b.ended(o); d.code() != "DEP-01-E2" || d.step("build-make").Cause.Key != "command" {
		t.Errorf("%+v", d)
	}
}

// DEP-01-T06, DEP-02-T05, DEP-08-T06, DEP-11-T06, DEP-22-T05, DEP-04-T06.
func TestDEP01_T06_UnfittingValues(t *testing.T) {
	b := start(t)
	make := func(in M) {
		x := M{"project": b.project, "name": "Bad", "plan": plan(), "checks": health, "env": M{"name": "test"}}
		for k, v := range in {
			x[k] = v
		}
		b.Dev.Refused("apps.create", x, "", "INVALID")
	}
	with := func(k string, v any) M { p := plan(); p[k] = v; return M{"plan": p} }
	for _, in := range []M{with("style", "zip"), with("method", "magic"), with("dir", "../x"), with("start", ""), with("start", "a\nb"), with("runtimes", []M{{"lang": "node", "version": "$(id)"}}),
		{"name": ""}, {"name": "<b>"}, {"env": M{"name": "Prod uction"}}, {"env": M{"name": "try"}}, {"health": M{"row": 11, "withinSec": 60}}, {"health": M{"row": 1, "withinSec": 9}},
		{"checks": []M{{"kind": "hope", "seconds": 5}}}, {"checks": []M{{"kind": "address", "path": "http://169.254.169.254/", "seconds": 5}}}, {"checks": []M{{"kind": "address", "path": "/", "seconds": 0}}},
		{"database": M{"step": M{"id": "m", "command": "x"}, "when": "later", "minutes": 5}}, {"database": M{"step": M{"id": "m", "command": "x"}, "when": "after", "minutes": 241}}} {
		make(in)
	}
	a := b.app(nil)
	b.Dev.Refused("apps.create", M{"project": b.project, "name": "shop", "plan": plan(), "checks": health, "env": M{"name": "test"}}, "", "DEP-NAME-TAKEN")
	for _, in := range []M{{"keep": M{"working": 2, "failed": 0}}, {"keep": M{"working": 51, "failed": 0}}, {"keep": M{"working": 5, "failed": 11}}, {"build": M{"minutes": 121}}, {"build": M{"memoryMB": 5}}, {"build": M{"variables": []string{"a b"}}}} {
		in["app"] = a.ID
		b.Dev.Refused("apps.edit", in, "", "INVALID")
	}
	for _, v := range []M{{"kind": "wish", "value": "x"}, {"kind": "branch", "value": "--upload-pack=id"}, {"kind": "commit", "value": "HEAD"}, {"kind": "branch", "value": "a..b"}, {"kind": "image", "value": "x"}} {
		b.Dev.Confirmed().Refused("releases.start", M{"app": a.ID, "name": "Shop", "env": "test", "version": v}, "Shop", "INVALID")
	}
	b.Dev.Confirmed().Refused("releases.start", M{"app": a.ID, "name": "Shop", "env": "moon", "version": M{"kind": "commit", "value": head(b)}}, "Shop", "NOT-FOUND")
	b.Dev.Confirmed().Refused("releases.start", M{"app": a.ID, "name": "Shoop", "env": "test", "version": M{"kind": "commit", "value": head(b)}}, "Shoop", "DEP-RENAMED")
	b.Dev.Confirmed().Refused("apps.stop", M{"app": a.ID, "name": "Shop", "env": "test", "visitors": "redirect", "to": "javascript:alert(1)"}, "Shop", "INVALID")
}

// DEP-04-T04, T08, DEP-08-T05: the comparison before a release.
func TestDEP04_Preview(t *testing.T) {
	b := start(t)
	a := b.app(nil)
	one := head(b)
	b.release(a, "test", one, nil)
	two := b.version("two", "")
	look := func(v string) (p Preview) {
		from := time.Now()
		b.Dev.Do("releases.preview", M{"app": a.ID, "env": "test", "version": M{"kind": "commit", "value": v}}, "", &p)
		if d := time.Since(from); d > 1500*time.Millisecond {
			t.Errorf("the comparison took %s", d)
		}
		return p
	}
	if p := look(two); len(p.Commits.Commits) != 1 || p.Commits.Commits[0].Subject != "Page two" || p.Built != "" || len(p.Warnings) != 0 {
		t.Errorf("%+v", p)
	}
	b.release(a, "test", two, nil)
	if p := look(one); !contains(p.Warnings, "older") || p.Built == "" {
		t.Errorf("%+v", p)
	}
	var v Versions
	b.Dev.Do("releases.versions", M{"app": a.ID, "fetch": true}, "", &v)
	if len(v.Commits) != 2 || len(v.Releases) != 2 || len(v.Refs) != 1 {
		t.Errorf("%+v", v)
	}
	// DEP-R5: what belongs to no branch of the repository is not fetched.
	b.Dev.Confirmed().Do("releases.start", M{"app": a.ID, "name": "Shop", "env": "test", "version": M{"kind": "commit", "value": strings.Repeat("ab", 20)}}, "Shop", nil)
	b.until("it fails", func() bool { r := b.get(a.ID).Envs[0].Last; return r != nil && r.State == runFailed })
}

// DEP-01-T04, DEP-10-T05: applications that belong together.
func TestDEP10_T05_Group(t *testing.T) {
	b := start(t)
	a := b.app(nil)
	c := b.app(M{"name": "Admin"})
	for i, id := range []string{a.ID, c.ID} {
		b.Dev.Do("apps.edit", M{"app": id, "group": "shop", "order": i + 1}, "", nil)
	}
	b.release(a, "test", head(b), M{"group": true})
	b.until("the other follows", func() bool { return strings.HasPrefix(b.visit(c, "test"), "one") })
	b.until("it is recorded", func() bool { r := b.get(c.ID).Envs[0].Run; return r != nil && r.State == runWatching })
	b.release(a, "test", b.version("two", ""), M{"group": true})
	b.until("the other follows", func() bool { return strings.HasPrefix(b.visit(c, "test"), "two") })
	b.until("it is recorded", func() bool { r := b.get(c.ID).Envs[0].Run; return r != nil && r.State == runWatching })
	var o StartOut
	b.sure("releases.back", M{"app": a.ID, "name": "Shop", "env": "test", "group": true}, "Shop", &o)
	b.ended(o)
	b.until("both are back", func() bool {
		return strings.HasPrefix(b.visit(c, "test"), "one") && strings.HasPrefix(b.visit(a, "test"), "one")
	})
}

// DEP-23-T02, T03: who else uses it, and the end of its project.
func TestDEP23_T02_Callers(t *testing.T) {
	b := start(t)
	a := b.app(nil)
	b.release(a, "test", head(b), nil)
	b.Put("other/index.html", "x")
	b.Dev.Do("projects.import", M{"source": "folder", "dir": b.Home + "/other", "trusted": true}, "", nil)
	var l prj.ListOut
	b.Dev.Do("projects.list", M{}, "", &l)
	other := ""
	for _, p := range l.Projects {
		if p.ID != b.project {
			other = p.ID
		}
	}
	b.Dev.Do("projects.variables.set", M{"project": other, "name": "SHOP_URL", "value": "https://test.example.org/api", "envs": []string{"test"}}, "", nil)
	b.Dev.Do("apps.create", M{"project": other, "name": "admin", "plan": plan(), "checks": health, "env": M{"name": "test"}}, "", nil)
	in := M{"app": a.ID, "name": "Shop", "backup": false, "visitors": "nothing", "addresses": true, "secrets": false, "kept": false}
	f := b.As("Administrator").Confirmed().Refused("apps.delete", in, "Shop", "DEP-23-E1")
	if f.Message != "“admin” calls this application." {
		t.Error(f.Message)
	}
	var p EndPlan
	b.As("Administrator").Do("apps.end.plan", M{"app": a.ID}, "", &p)
	if len(p.Addresses) != 1 || len(p.Callers) != 1 || p.Releases != 1 {
		t.Errorf("%+v", p)
	}
	b.m.projectGone(t.Context(), b.project)
	if b.m.get(a.ID) != nil || b.running(a.ID) != 0 {
		t.Error("the application outlived its project")
	}
}

// What is wrong with the whole server is said before the first strict release,
// only to people who may see it and only if it was really looked at.
func TestSEC01_TheServerBeforeAStrictRelease(t *testing.T) {
	b := start(t)
	a := b.env(b.app(nil), M{"env": "production", "new": true})
	var found int
	var known bool
	b.Provide("sec.critical", func(context.Context) (int, bool) { return found, known })
	point := func(role, env string) string {
		b.T.Helper()
		var o PointsOut
		b.As(role).Do("apps.ready", M{"app": a.ID, "env": env}, "", &o)
		for _, p := range o.Points {
			if p.ID == "server" {
				return fmt.Sprint(p.State, " ", p.Required, " ", p.Data["count"])
			}
		}
		return ""
	}
	if s := point("Owner", "production"); s != "" {
		t.Errorf("nothing was checked, but: %s", s)
	}
	found, known = 2, true
	if s := point("Owner", "production"); s != "warning false 2" {
		t.Errorf("two critical findings: %q", s)
	}
	if s := point("Owner", "test"); s != "" {
		t.Errorf("test is not strict: %s", s)
	}
	for _, role := range []string{"Viewer", "Operator", "Developer", "Administrator"} {
		if s := point(role, "production"); (s != "") != catalog.RoleHas(role, "security.read") {
			t.Errorf("%s sees %q", role, s)
		}
	}
	found = 0
	if s := point("Owner", "production"); s != "ok false 0" {
		t.Errorf("nothing critical: %q", s)
	}
}
