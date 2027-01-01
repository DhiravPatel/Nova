package dep

import (
	"context"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/log/logapi"
	logs "github.com/nova-desktop/nova/internal/modules/log"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/rpc"
	worker "github.com/nova-desktop/nova/internal/worker/dep"
)

// forLogs is offered as "logs.releases": the output of applications that run
// as programs, and which release went live when (LOG-05). Containers of
// releases come from the module Containers. An identity is app/environment.
type forLogs struct{ m *Module }

func (f forLogs) LogItems() (out []logs.Item) {
	f.m.mu.RLock()
	l := make([]*App, 0, len(f.m.apps))
	for _, a := range f.m.apps {
		l = append(l, a.clone())
	}
	f.m.mu.RUnlock()
	for _, a := range l {
		if a.Plan.Style == release.Static || a.Plan.Style == release.Container {
			continue
		}
		for _, e := range a.Envs {
			if f.m.place(a.ID, e.Name, live) == nil {
				continue
			}
			out = append(out, logs.Item{Kind: "release", ID: a.ID + "/" + e.Name, Name: a.Name + " (" + e.Name + ")", At: core.Object{Kind: "app", ID: a.ID, Name: a.Name, Project: a.Project, Env: e.Name}, Running: true, Needs: []string{"apps.read"}})
		}
	}
	return out
}

func (f forLogs) program(c *core.Ctx, id string) (logs.Program, error) {
	app, env, _ := strings.Cut(id, "/")
	a := f.m.get(app)
	if a == nil {
		return logs.Program{}, fault.NotFound()
	}
	p := f.m.place(a.ID, env, live)
	if p == nil {
		return logs.Program{}, fault.NotFound()
	}
	at, err := f.m.placeFor(a.Project)
	if err != nil {
		return logs.Program{}, err
	}
	return logs.Program{Object: core.Object{Kind: "app", ID: a.ID, Name: a.Name, Project: a.Project, Env: env}, Name: a.Name + " (" + env + ")", Part: c.WorkerOf(at.Account), ID: worker.OutputOf(release.UnitIn{App: a.ID, Release: p.Release, Env: env})}, nil
}

func (f forLogs) LogSource(c *core.Ctx, id string) (logs.Source, error) {
	p, err := f.program(c, id)
	return p.Source(c), err
}

func (f forLogs) LogSearch(c *core.Ctx, id string, in logs.SearchAsk) (*rpc.Call, error) {
	p, err := f.program(c, id)
	if err != nil {
		return nil, err
	}
	return p.Search(c, in)
}

func (f forLogs) LogAround(c *core.Ctx, id string, in logapi.AroundIn) (logapi.AroundOut, error) {
	p, err := f.program(c, id)
	if err != nil {
		return logapi.AroundOut{}, err
	}
	return p.Around(c, in)
}

// WentLive names the release of a project that went live last before a moment,
// within a day.
func (f forLogs) WentLive(ctx context.Context, project string, before time.Time) (r logs.Release, ok bool) {
	for _, a := range f.m.appsOf(project) {
		l, err := f.m.runsWhere(ctx, `WHERE app=? AND kind<>'trial' AND started_at>=? AND started_at<=? ORDER BY started_at DESC LIMIT 20`, a, at(before.Add(-26*time.Hour)), at(before))
		if err != nil {
			continue
		}
		for _, x := range l {
			t := core.ParseTime(x.SwitchedAt)
			if x.SwitchedAt == "" || t.After(before) || before.Sub(t) > 24*time.Hour || ok && !t.After(core.ParseTime(r.At)) {
				continue
			}
			r, ok = logs.Release{ID: x.Release, App: a, Env: x.Env, At: x.SwitchedAt}, true
			if rel := f.m.from(ctx, cached{}, x.Release); rel != nil {
				r.Title = or(rel.Subject, version(rel))
			}
		}
	}
	return r, ok
}

func (m *Module) appsOf(project string) (out []string) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for id, a := range m.apps {
		if a.Project == project {
			out = append(out, id)
		}
	}
	return out
}
