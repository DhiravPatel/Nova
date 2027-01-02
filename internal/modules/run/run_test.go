package run_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/prj"
	. "github.com/nova-desktop/nova/internal/modules/prj/prjtest"
	"github.com/nova-desktop/nova/internal/modules/run"
	"github.com/nova-desktop/nova/internal/ops"
	wrun "github.com/nova-desktop/nova/internal/worker/run"
	"github.com/nova-desktop/nova/internal/worker/run/rt"
)

func TestMain(m *testing.M) { Main(m) }

func project(t *testing.T, trusted bool) (*Bed, string) {
	b := Start(t, Options{})
	t.Cleanup(b.StopAll)
	b.Needs(func(wrun.DirIn) (wrun.NeedsOut, error) {
		return wrun.NeedsOut{Needs: []wrun.Need{{Lang: "node", Name: "Node.js", Wish: "24", Use: "24.1.0", Newer: "24.2.0", Files: []rt.Want{}}},
			Sets: []wrun.Set{{Manager: "npm", Lang: "node", State: "ok", Works: true}, {Manager: "yarn", Lang: "node", State: "missing"}}}, nil
	})
	b.Put("web/index.html", "x")
	var o prj.Imported
	b.Dev.Do("projects.import", M{"source": "folder", "dir": b.Home + "/web", "trusted": trusted}, "", &o)
	return b, o.Projects[0]
}

func TestRUN01_T_UsedVersionStays(t *testing.T) {
	b, id := project(t, true)
	ops.Handle(b.Worker, "run.overview", func(*ops.Call, struct{}) (wrun.Overview, error) {
		return wrun.Overview{Installed: []wrun.Version{{Installed: rt.Installed{Lang: "node", Version: "24.1.0"}, End: "2099-01-01"}, {Installed: rt.Installed{Lang: "node", Version: "99.1.0"}, End: "2099-01-01"}, {Installed: rt.Installed{Lang: "node", Version: "20.1.0"}, End: "2099-01-01"}}, Languages: []wrun.Language{}}, nil
	})
	ops.Handle(b.Worker, "run.discard", func(_ *ops.Call, in wrun.DiscardIn) (wrun.Trashed, error) {
		if in.ID == "node 24.1.0" && len(in.Projects) == 1 && in.Projects[0].Use["node"] == "24.1.0" {
			return wrun.Trashed{}, wrun.InUse("Node.js 24.1.0", wrun.Use{Kind: "project", ID: in.Projects[0].ID, Name: in.Projects[0].Name})
		}
		return wrun.Trashed{Kind: in.Kind, Lang: "node", Version: "20.1.0", Size: 5, Until: "2099-01-01T00:00:00Z"}, nil
	})
	b.Dev.Do("projects.runtimes", M{"project": id}, "", nil)
	var l run.ListOut
	b.Dev.Do("runtimes.list", M{}, "", &l)
	// The end of 20 comes from the calendar, not from the list of downloads.
	if len(l.Installed) != 3 || len(l.Installed[0].Users) != 1 || l.Installed[0].Users[0].Name != "web" || l.Installed[1].EndsSoon || !l.Installed[2].EndsSoon || len(l.Installed[1].Users) != 0 {
		t.Fatalf("%+v", l.Installed)
	}
	f := b.Dev.Refused("runtimes.remove", M{"lang": "node", "version": "24.1.0"}, "", "RUN-06-E1")
	if !strings.Contains(f.Message, "web") {
		t.Error(f.Message)
	}
	b.Dev.Do("runtimes.remove", M{"lang": "node", "version": "20.1.0"}, "", nil)
	b.As("Viewer").Refused("runtimes.remove", M{"lang": "node", "version": "20.1.0"}, "", "NO-PERMISSION")
	b.As("Operator").Refused("runtimes.install", M{"lang": "node", "version": "22.1.0"}, "", "NO-PERMISSION")
	b.Dev.Refused("runtimes.install", M{"lang": "node", "version": ""}, "", "INVALID")
}

func TestRUN03_TrustFirst(t *testing.T) {
	b, id := project(t, false)
	in := M{"project": id, "manager": "npm"}
	b.Dev.Refused("projects.dependencies.install", in, "", "PRJ-NOT-TRUSTED")
	if len(b.Called()) != 0 {
		t.Error("the worker was asked")
	}
	b.Dev.Do("projects.trust", M{"project": id, "trusted": true}, "", nil)
	b.Dev.Refused("projects.dependencies.install", M{"project": id, "manager": "pip"}, "", "INVALID")
	b.Dev.Refused("projects.dependencies.install", M{"project": id, "manager": "npm", "mode": "wild"}, "", "INVALID")
	if _, err := b.Dev.Try("projects.dependencies.install", M{"project": id, "manager": "yarn"}, ""); err == nil {
		t.Error("yarn is not supported")
	}
	b.As("Operator").Refused("projects.dependencies.install", in, "", "NO-PERMISSION")

	var asked kept[wrun.DepsIn]
	b.Deps(func(_ context.Context, in wrun.DepsIn, send func(wrun.DepsMsg) error) error {
		asked.set(in)
		return send(wrun.DepsMsg{Out: &wrun.DepsOut{Manager: "npm", Changed: 7, Ran: []string{}, Asks: []wrun.Script{{Package: "esbuild", Commands: []string{}}}, Weaknesses: []wrun.Weakness{}}})
	})
	j := b.Job(b.Dev, "projects.dependencies.install", in, "")
	var o wrun.DepsOut
	_ = json.Unmarshal(j.Result, &o)
	if got := asked.get(); j.State != "succeeded" || o.Changed != 7 || got.Runtime != "24.1.0" || got.Scripts != "ask" || got.Plan != "" {
		t.Errorf("%+v %+v %+v", j.Error, o, got)
	}
	// The result can be read again later.
	var n run.NeedsOut
	b.Dev.Do("projects.runtimes", M{"project": id}, "", &n)
	if n.Last["npm"].Changed != 7 {
		t.Errorf("%+v", n.Last)
	}
	if _, err := b.Settings.Set(context.Background(), "", "", "run.install-scripts-of-packages", "never"); err != nil {
		t.Fatal(fault.From(err))
	}
	b.Dev.Refused("projects.dependencies.install", M{"project": id, "manager": "npm", "allow": []string{"esbuild"}}, "", "RUN-SCRIPTS-OFF")
}

func TestRUN02_VersionOfAProject(t *testing.T) {
	b, id := project(t, true)
	b.Dev.Do("projects.runtimes.set", M{"project": id, "lang": "node", "version": "24.2.0"}, "", nil)
	if c := b.Called(); len(c) != 1 || c[0] != "set node 24.2.0" {
		t.Error(c)
	}
	b.As("Operator").Refused("projects.runtimes.set", M{"project": id, "lang": "node", "version": "24.2.0"}, "", "NO-PERMISSION")
}
