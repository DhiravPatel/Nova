package prj_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/modules/prj"
	. "github.com/nova-desktop/nova/internal/modules/prj/prjtest"
	"github.com/nova-desktop/nova/internal/modules/prm"
	"github.com/nova-desktop/nova/internal/modules/scr"
)

// A member with another Linux account starts and stops the programs, which
// still run under the account of the project, and changes nothing else.
func TestPRJ07_T01_OtherAccount(t *testing.T) {
	b := start(t, Options{})
	b.Reaches(prm.Reach())
	id := b.static("shop")
	on := core.Scope{Kind: core.ScopeProject, ID: id}
	kim := b.Person(core.Person{ID: "kim", Name: "Kim", Account: "kim", Grants: []core.Grant{{Role: "Developer", Scope: on}}})
	lee := b.Person(core.Person{ID: "lee", Name: "Lee", Account: "lee", Grants: []core.Grant{{Role: "Viewer", Scope: on}}})
	wide := b.Person(core.Person{ID: "ada", Name: "Ada", Account: "ada", Grants: []core.Grant{{Role: "Administrator", Scope: core.Scope{Kind: core.ScopeEverything}}}})
	var v prj.View
	kim.Do("projects.get", M{"project": id}, "", &v)
	if v.Mine || !v.Runs {
		t.Fatalf("%+v", v)
	}
	if j := b.Job(kim, "projects.start", M{"project": id}, ""); j.State != "succeeded" {
		t.Fatalf("%+v", j.Error)
	}
	if v = b.get(id); v.State != "running" {
		t.Fatal(v.State)
	}
	lee.Refused("projects.stop", M{"project": id, "name": "shop"}, "shop", "NO-PERMISSION")
	wide.Refused("projects.stop", M{"project": id, "name": "shop"}, "shop", "PRJ-OTHER-ACCOUNT")
	kim.Refused("projects.edit", M{"project": id, "parts": []any{}}, "", "PRJ-OTHER-ACCOUNT")
	kim.Refused("projects.variables.set", M{"project": id, "envs": []string{"development"}, "name": "A", "value": "b"}, "", "PRJ-OTHER-ACCOUNT")
	kim.Do("projects.stop", M{"project": id, "name": "shop"}, "shop", nil)
	if v = b.get(id); v.State != "ready" {
		t.Error(v.State)
	}
	l, err := b.Audit.Query(context.Background(), `WHERE action = 'projects.stop' AND phase = 'done' ORDER BY seq DESC LIMIT 1`)
	if x, _ := json.Marshal(l); err != nil || len(l) != 1 || l[0].Person != "kim" {
		t.Errorf("%s %v", x, err)
	}
	// The person whose account it is has left.
	if _, err := b.Records.Exec(context.Background(), `UPDATE prj_projects SET person='nobody'`); err != nil {
		t.Fatal(err)
	}
	b.Dev.Do("projects.edit", M{"project": id, "autoStart": true}, "", nil)
	kim.Refused("projects.start", M{"project": id}, "", "PRJ-OTHER-ACCOUNT")
}

// What a guest could know of the secrets is named, never shown.
func TestCOL07_T04_SecretsShown(t *testing.T) {
	b := start(t, Options{})
	id := b.static("shop")
	b.Dev.Do("projects.variables.set", M{"project": id, "name": "API_KEY", "value": "k-93hd83hd", "secret": true}, "", nil)
	x, _ := core.Use[*scr.Module](b.Kernel, "scr")
	if l, err := x.ShownTo(context.Background(), id, "gus", "", false); err != nil || len(l) != 0 {
		t.Error(l, err)
	}
	if l, err := x.ShownTo(context.Background(), id, "gus", "", true); err != nil || len(l) != 1 || l[0].Name != "API_KEY" || l[0].Seen {
		t.Error(l, err)
	}
}
