package dep

import (
	"context"
	"os"
	"slices"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/release"
)

// Records of runs outlive the results by far (DEP-15).
const (
	recordsLast = 2 * 365 * 24 * time.Hour
	runsMost    = 5000
	builtOnly   = 2 // results that were never switched on
)

type Removable struct {
	Release *ReleaseView `json:"release"`
	Frees   int64        `json:"frees"`
}

type CleanPlan struct {
	Usage     release.Usage `json:"usage"`
	Removable []Removable   `json:"removable"`
	Room      Room          `json:"room"`
}

type CleanIn struct {
	App      string   `json:"app"`
	Releases []string `json:"releases"`
	Store    bool     `json:"store,omitempty"`
}

func (in CleanIn) Object() core.Object { return core.Object{Kind: "app", ID: in.App} }

type Cleaned struct {
	Removed []string `json:"removed"`
	Freed   int64    `json:"freed"`
}

func (m *Module) cleanActions() {
	k := m.k
	core.Handle(k, core.Action{Name: "releases.clean.plan", Feature: "DEP-22", Permission: "apps.manage", Risk: core.View}, func(c *core.Ctx, in AppIn) (out CleanPlan, err error) {
		a, err := m.mine(c, "apps.manage", in.App, "")
		if err != nil {
			return out, err
		}
		at, err := m.placeFor(a.Project)
		if err != nil {
			return out, err
		}
		if out.Usage, err = m.usage(c, a, at.Account); err != nil {
			return out, err
		}
		guarded, err := m.guarded(c, a)
		if err != nil {
			return out, err
		}
		out.Removable = []Removable{}
		l, err := m.releases(c, `WHERE app=? AND state IN ('stored','rejected') ORDER BY created_at`, a.ID)
		if err != nil {
			return out, err
		}
		for _, r := range l {
			if !guarded[r.ID] {
				out.Removable = append(out.Removable, Removable{m.showRelease(r, ""), out.Usage.Releases[r.ID]})
			}
		}
		out.Room = m.roomFor(c, a, "", at)
		return out, nil
	})
	core.Handle(k, core.Action{Name: "releases.clean", Feature: "DEP-22", Permission: "apps.manage"}, func(c *core.Ctx, in CleanIn) (core.JobInfo, error) {
		a, err := m.mine(c, "apps.manage", in.App, "")
		if err != nil {
			return core.JobInfo{}, err
		}
		if len(in.Releases) == 0 && !in.Store || len(in.Releases) > 500 {
			return core.JobInfo{}, fault.Invalid("releases", "Choose what to remove.")
		}
		guarded, err := m.guarded(c, a)
		if err != nil {
			return core.JobInfo{}, err
		}
		var l []*Release
		for _, id := range in.Releases {
			r, err := m.release(c, id)
			if err != nil || r.App != a.ID {
				return core.JobInfo{}, fault.NotFound()
			}
			if guarded[id] {
				return core.JobInfo{}, fault.New(409, "DEP-GUARDED", "One of these releases is live, needed for going back, or has a star.", "Look at the list again.").With("release", id)
			}
			l = append(l, r)
		}
		c.Note("releases", len(l))
		c.Note("store", in.Store)
		return k.Jobs.Start(c, core.JobSpec{Kind: "releases.clean", Title: "Clean up releases of “" + a.Name + "”", Object: a.object(), Locks: []string{"app:" + a.ID + ":files"}}, func(j *core.Job) (any, error) {
			at, err := m.placeFor(a.Project)
			if err != nil {
				return nil, err
			}
			before, err := m.usage(j.Ctx, a, at.Account)
			if err != nil {
				return nil, err
			}
			out := Cleaned{Removed: []string{}}
			for i, r := range l {
				j.Progress(int64(i), int64(len(l)), "releases")
				if err := m.discard(j.Ctx, a, at.Account, r); err != nil {
					return out, err
				}
				out.Removed = append(out.Removed, r.ID)
			}
			if in.Store && a.Plan.Style != release.Container {
				if _, err := core.Call[struct{}](j.Ctx, j.WorkerOf(at.Account), release.OpCache, release.CacheIn{App: a.ID, Do: "clear"}); err != nil {
					return out, err
				}
			}
			after, err := m.usage(j.Ctx, a, at.Account)
			out.Freed = max(0, before.Total+before.Store-after.Total-after.Store)
			m.tell()
			return out, err
		})
	})
}

func (m *Module) usage(c *core.Ctx, a *App, account string) (release.Usage, error) {
	u, err := core.Call[release.Usage](c, c.WorkerOf(account), release.OpUsage, release.AppIn{App: a.ID})
	if err != nil {
		return u, err
	}
	if u.Releases == nil {
		u.Releases = map[string]int64{}
	}
	if u.Kept == nil {
		u.Kept = map[string]int64{}
	}
	if a.Plan.Style == release.Container {
		i, err := core.Call[release.Usage](c, c.Broker(), release.OpImageUsage, release.AppIn{App: a.ID})
		if err != nil {
			return u, err
		}
		for id, n := range i.Releases {
			u.Releases[id] += n
		}
		for e, n := range i.Kept {
			u.Kept[e] += n
		}
		u.Total, u.Store = u.Total+i.Total, u.Store+i.Store
	}
	return u, nil
}

// guarded are releases that nothing may remove: those that run, those before
// them, those with a star and those of a run that is under way.
func (m *Module) guarded(ctx context.Context, a *App) (map[string]bool, error) {
	out := map[string]bool{}
	m.mu.RLock()
	for _, l := range m.places {
		for _, p := range l {
			if p.App == a.ID {
				out[p.Release] = true
			}
		}
	}
	for _, r := range m.runs {
		if r.App == a.ID {
			out[r.Release], out[r.Former] = true, true
		}
	}
	m.mu.RUnlock()
	for _, e := range a.Envs {
		if r := m.backTo(ctx, a, e.Name); r != nil {
			out[r.ID] = true
		}
	}
	l, err := m.releases(ctx, `WHERE app=? AND json_extract(spec,'$.star')=1`, a.ID)
	for _, r := range l {
		out[r.ID] = true
	}
	return out, err
}

// discard removes the files or the image of a release. Its record stays.
func (m *Module) discard(c *core.Ctx, a *App, account string, r *Release) error {
	var err error
	if r.Plan.Style == release.Container {
		if release.ImageRule.MatchString(r.Image) {
			_, err = core.Call[struct{}](c, c.Broker(), release.OpImageRemove, release.ImageRemoveIn{App: a.ID, Release: r.ID, Image: r.Image})
		}
	} else {
		_, err = core.Call[struct{}](c, c.WorkerOf(account), release.OpRemove, release.UnitIn{App: a.ID, Release: r.ID})
	}
	if f := fault.From(err); err != nil && f.Status != 404 {
		return err
	}
	if r.State == stored {
		r.State = removed
	}
	r.Gone = true
	return m.saveRelease(c, r)
}

// cleanUp keeps what is needed for going back and removes the rest, after
// every success. Whoever is guarded does not count.
func (m *Module) cleanUp(c *core.Ctx, app string) {
	a := m.get(app)
	if a == nil {
		return
	}
	at, err := m.placeFor(a.Project)
	if err != nil {
		return
	}
	guarded, err := m.guarded(c, a)
	if err != nil {
		return
	}
	l, err := m.releases(c, `WHERE app=? AND state IN ('stored','rejected') ORDER BY created_at DESC`, a.ID)
	if err != nil {
		return
	}
	k := m.keep(a)
	left := map[string]int{"worked": k.Working, "failed": k.Failed, "built": builtOnly}
	for _, r := range l {
		kind := "built"
		if r.State == rejected {
			kind = "failed"
		} else if r.Worked {
			kind = "worked"
		}
		if left[kind] > 0 {
			left[kind]--
			continue
		}
		if guarded[r.ID] || r.Gone {
			continue
		}
		if err := m.discard(c, a, at.Account, r); err != nil {
			m.k.Log.Warn("an old release was not removed", "app", a.Name, "release", r.ID, "err", err)
			return
		}
	}
	m.tell()
}

// tidy removes records that are too old, and what a removed environment has
// left when nobody can bring it back any more.
func (m *Module) tidy(ctx context.Context) {
	old := at(m.now().Add(-recordsLast))
	for _, a := range m.list(nil) {
		l, err := m.runsWhere(ctx, `WHERE app=? AND ended_at<>'' AND (started_at<? OR id IN (SELECT id FROM dep_runs WHERE app=? ORDER BY started_at DESC LIMIT -1 OFFSET ?))`, a.ID, old, a.ID, runsMost)
		if err != nil {
			continue
		}
		for _, r := range l {
			if _, err := m.k.Records.Exec(ctx, `DELETE FROM dep_runs WHERE id=?`, r.ID); err == nil && release.IDRule.MatchString(r.ID) {
				_ = os.RemoveAll(m.logDir(r.ID))
			}
		}
		for _, e := range a.Envs {
			if e.Gone != "" && m.now().After(core.ParseTime(e.Gone).Add(comesBack)) {
				c := m.k.System(ctx, "releases.tidy", "DEP-12")
				if err := m.purge(c, a, e.Name); err != nil {
					m.k.Log.Warn("a removed environment was not put away", "app", a.Name, "env", e.Name, "err", err)
				}
			}
		}
	}
	if _, err := m.k.Records.Exec(ctx, `DELETE FROM dep_releases WHERE state IN ('removed','rejected') AND created_at<? AND id NOT IN (SELECT release FROM dep_places) AND id NOT IN (SELECT release FROM dep_runs)`, old); err != nil {
		m.k.Log.Warn("old records of releases were not removed", "err", err)
	}
}

// purge ends an environment for good, with the folders that outlived its
// releases.
func (m *Module) purge(c *core.Ctx, a *App, env string) error {
	at, err := m.placeFor(a.Project)
	if err != nil {
		return err
	}
	if err := m.dropPlaces(c, a, at.Account, env); err != nil {
		return err
	}
	if err := m.dropKept(c, a, at.Account, env); err != nil {
		return err
	}
	_, err = m.edit(c, a.ID, func(a *App) error {
		a.Envs = slices.DeleteFunc(a.Envs, func(e Env) bool { return e.Name == env && e.Gone != "" })
		return nil
	})
	return err
}

func (m *Module) dropKept(c *core.Ctx, a *App, account, env string) (err error) {
	if len(a.Plan.Kept) == 0 {
		return nil
	}
	in := release.KeptIn{App: a.ID, Env: env}
	if a.Plan.Style == release.Container {
		_, err = core.Call[struct{}](c, c.Broker(), release.OpVolumes, in)
	} else {
		_, err = core.Call[struct{}](c, c.WorkerOf(account), release.OpKept, in)
	}
	return err
}
