package dep

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dbs"
	"github.com/nova-desktop/nova/internal/modules/dom"
	"github.com/nova-desktop/nova/internal/release"
)

type StopIn struct {
	App      string `json:"app"`
	Name     string `json:"name"`
	Env      string `json:"env"`
	Visitors string `json:"visitors,omitempty"` // notice, redirect, nothing
	To       string `json:"to,omitempty"`
}

func (in StopIn) Object() core.Object { return EnvIn{in.App, in.Name, in.Env}.Object() }

type Named struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type TriggerAt struct {
	Env   string `json:"env"`
	Where string `json:"where"`
}

type EndPlan struct {
	Addresses []Named       `json:"addresses"`
	Callers   []Named       `json:"callers"`
	Databases []Named       `json:"databases"`
	Secrets   []Named       `json:"secrets"`
	Kept      release.Usage `json:"kept"`
	Triggers  []TriggerAt   `json:"triggers"`
	Releases  int           `json:"releases"`
}

type DeleteIn struct {
	App       string `json:"app"`
	Name      string `json:"name"`
	Backup    bool   `json:"backup"`
	Visitors  string `json:"visitors"`
	To        string `json:"to,omitempty"`
	Addresses bool   `json:"addresses"`
	Secrets   bool   `json:"secrets"`
	Kept      bool   `json:"kept"`
	Anyway    bool   `json:"anyway,omitempty"`
}

func (in DeleteIn) Object() core.Object { return AppIn{in.App, in.Name}.Object() }

type Deleted struct {
	Removed []string `json:"removed"`
	Stayed  []string `json:"stayed"`
	Copy    string   `json:"copy,omitempty"`
}

func (m *Module) endActions() {
	k := m.k
	core.Handle(k, core.Action{Name: "apps.stop", Feature: "DEP-23", Permission: "apps.deploy", Risk: core.Disrupt, Fresh: core.No}, m.stop)
	core.Handle(k, core.Action{Name: "apps.start", Feature: "DEP-23", Permission: "apps.deploy", Risk: core.Change, Fresh: core.No}, m.startAgain)
	core.Handle(k, core.Action{Name: "apps.end.plan", Feature: "DEP-23", Permission: "apps.delete", Risk: core.View, Fresh: core.No}, func(c *core.Ctx, in AppIn) (EndPlan, error) {
		a, err := m.mine(c, "apps.delete", in.App, "")
		if err != nil {
			return EndPlan{}, err
		}
		return m.endPlan(c, a)
	})
	core.Handle(k, core.Action{Name: "apps.delete", Feature: "DEP-23", Permission: "apps.delete"}, m.remove)
}

func checkVisitors(visitors, to string) error {
	if !slices.Contains([]string{"notice", "redirect", "nothing"}, visitors) {
		return fault.Invalid("visitors", "Choose a notice, a redirect or nothing.")
	}
	if visitors == "redirect" {
		u, err := url.Parse(to)
		if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" || u.User != nil || len(to) > 2000 || strings.ContainsAny(to, " \r\n\"'<>{}$\\") {
			return fault.Invalid("to", "Enter a full address such as https://example.org.")
		}
	}
	return nil
}

func (m *Module) stop(c *core.Ctx, in StopIn) (core.JobInfo, error) {
	a, err := m.mine(c, "apps.deploy", in.App, in.Env)
	if err != nil {
		return core.JobInfo{}, err
	}
	if err := named(a, in.Name); err != nil {
		return core.JobInfo{}, err
	}
	in.Visitors = or(in.Visitors, "notice")
	if err := checkVisitors(in.Visitors, in.To); err != nil {
		return core.JobInfo{}, err
	}
	if err := m.free(a.ID, in.Env); err != nil {
		return core.JobInfo{}, err
	}
	c.Note("visitors", in.Visitors)
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "apps.stop", Title: "Stop “" + a.Name + "” in " + a.env(in.Env).Label, Object: m.object(a, in.Env), Locks: []string{lockOf(a.ID, in.Env)}}, func(j *core.Job) (any, error) {
		at, err := m.placeFor(a.Project)
		if err != nil {
			return nil, err
		}
		old := a.env(in.Env)
		// Visitors first, then the program: nobody meets a closed door.
		b, err := m.editEnv(j, a.ID, in.Env, func(e *Env) error { e.Stopped, e.To = in.Visitors, in.To; return nil })
		if err != nil {
			return nil, err
		}
		if err := m.relead(j.Ctx, a.ID, in.Env); err != nil {
			_, back := m.editEnv(j, a.ID, in.Env, func(e *Env) error { e.Stopped, e.To = old.Stopped, old.To; return nil })
			if back != nil {
				m.k.Log.Error("stopping was not taken back", "err", back)
			}
			return nil, err
		}
		if w := m.watchingRun(a.ID, in.Env); w != nil {
			m.watched(j, w, runDone, nil)
		}
		for _, p := range m.placesOf(a.ID, in.Env) {
			if err := m.halt(j.Ctx, b, at.Account, p, time.Duration(old.Finish)*time.Second); err != nil {
				return nil, err
			}
			if p.State != live {
				if err := m.unplace(j, a.ID, in.Env, p.Release); err != nil {
					return nil, err
				}
			}
		}
		return map[string]string{"env": in.Env}, nil
	})
}

func (m *Module) startAgain(c *core.Ctx, in StopIn) (core.JobInfo, error) {
	a, err := m.mine(c, "apps.deploy", in.App, in.Env)
	if err != nil {
		return core.JobInfo{}, err
	}
	if err := m.free(a.ID, in.Env); err != nil {
		return core.JobInfo{}, err
	}
	p := m.place(a.ID, in.Env, live)
	if p == nil {
		return core.JobInfo{}, fault.New(409, "DEP-NOTHING-LIVE", "Nothing is live there yet.", "Release a version first.")
	}
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "apps.start", Title: "Start “" + a.Name + "” in " + a.env(in.Env).Label, Object: m.object(a, in.Env), Locks: []string{lockOf(a.ID, in.Env)}}, func(j *core.Job) (any, error) {
		at, err := m.placeFor(a.Project)
		if err != nil {
			return nil, err
		}
		r, err := m.release(j, p.Release)
		if err != nil {
			return nil, err
		}
		if r.Plan.Style != release.Static {
			j.Step("Starting the program")
			if err := m.wake(j.Ctx, a, *p); err != nil {
				return nil, err
			}
			j.Step("Waiting until it is healthy")
			if err := m.awake(j.Ctx, a, a.env(in.Env), *p, r, at.Account); err != nil {
				return nil, err
			}
		}
		if _, err := m.editEnv(j, a.ID, in.Env, func(e *Env) error { e.Stopped, e.To = "", ""; return nil }); err != nil {
			return nil, err
		}
		return map[string]string{"env": in.Env}, m.relead(j.Ctx, a.ID, in.Env)
	})
}

// awake waits until a release that was started again answers.
func (m *Module) awake(c *core.Ctx, a *App, e *Env, p Place, r *Release, account string) error {
	end := time.Now().Add(time.Duration(a.Health.Within) * time.Second)
	for {
		s, err := m.askState(c, a, account, e.Name, r.ID)
		if err != nil {
			return err
		}
		if s.Phase == "ended" {
			return fault.New(422, "DEP-PROGRAM-ENDED", "The program started and then ended by itself.", "Look at its output.").With("code", s.Code).With("reason", s.Reason)
		}
		if why, _ := m.lookOnce(c, a, *e, p); why == "" {
			return nil
		} else if time.Now().After(end) {
			return fault.New(422, "DEP-UNHEALTHY", "The program did not become healthy: "+why+".", "Look at its output.")
		}
		select {
		case <-c.Done():
			return c.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// ---- the end of an application ----------------------------------------------------------------

// connections is offered by DBS as "dbs".
type connections interface {
	OfProject(ctx context.Context, project string) []dbs.Mention
}

func (m *Module) endPlan(c *core.Ctx, a *App) (out EndPlan, err error) {
	out = EndPlan{Addresses: []Named{}, Callers: []Named{}, Databases: []Named{}, Secrets: []Named{}, Triggers: []TriggerAt{}}
	at, err := m.placeFor(a.Project)
	if err != nil {
		return out, err
	}
	d, ok := m.entrance()
	hosts := []string{}
	if ok {
		for _, x := range d.AddressesOf(a.ID, "") {
			out.Addresses = append(out.Addresses, Named{x.ID, x.Name})
			hosts = append(hosts, x.Names...)
		}
	}
	for _, p := range m.allPlaces(a.ID) {
		if p.Port > 0 {
			hosts = append(hosts, "localhost:"+strconv.Itoa(p.Port), "127.0.0.1:"+strconv.Itoa(p.Port))
		}
	}
	if out.Callers, err = m.callers(c, a, hosts); err != nil {
		return out, err
	}
	if x, ok := core.Use[connections](m.k, "dbs"); ok {
		for _, q := range x.OfProject(c, a.Project) {
			out.Databases = append(out.Databases, Named{q.ID, q.Name})
		}
	}
	if s, err := m.secrets(); err == nil {
		l, err := s.OnlyOf(c, a.Project, a.ID)
		if err != nil {
			return out, err
		}
		for _, x := range l {
			out.Secrets = append(out.Secrets, Named{x.ID, x.Name})
		}
	}
	if out.Kept, err = m.usage(c, a, at.Account); err != nil {
		return out, err
	}
	for _, e := range a.Envs {
		if t := e.Trigger; t != nil && e.Gone == "" {
			where := "here"
			if t.AtHost != "" && a.Host != nil {
				where = a.Host.Name
			}
			out.Triggers = append(out.Triggers, TriggerAt{e.Name, where})
		}
	}
	l, err := m.releases(c, `WHERE app=? AND state='stored'`, a.ID)
	out.Releases = len(l)
	return out, err
}

func (m *Module) allPlaces(app string) []Place {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []Place{}
	for _, l := range m.places {
		for _, p := range l {
			if p.App == app {
				out = append(out, p)
			}
		}
	}
	return out
}

// callers are other applications and projects whose variables name one of the
// addresses. What the person may not see is not named, but it counts.
func (m *Module) callers(c *core.Ctx, a *App, hosts []string) ([]Named, error) {
	out := []Named{}
	if len(hosts) == 0 {
		return out, nil
	}
	ps, err := m.projects()
	if err != nil {
		return nil, err
	}
	uses := func(o *App, env string) bool {
		s, err := ps.Now(c, o.Project, env, o.programs())
		if err != nil {
			return false
		}
		for _, v := range s.Values {
			if slices.ContainsFunc(hosts, func(h string) bool { return strings.Contains(strings.ToLower(v), strings.ToLower(h)) }) {
				return true
			}
		}
		return false
	}
	for _, o := range m.list(func(o *App) bool { return o.ID != a.ID && o.Project != a.Project }) {
		if slices.ContainsFunc(o.Envs, func(e Env) bool { return e.Gone == "" && uses(o, e.Values) }) {
			if m.sees(c.Person, o.Project) {
				out = append(out, Named{o.ID, o.Name})
			} else {
				out = append(out, Named{"", "another application"})
			}
		}
	}
	return out, nil
}

func (m *Module) remove(c *core.Ctx, in DeleteIn) (core.JobInfo, error) {
	a, err := m.mine(c, "apps.delete", in.App, "")
	if err != nil {
		return core.JobInfo{}, err
	}
	if err := named(a, in.Name); err != nil {
		return core.JobInfo{}, err
	}
	in.Visitors = or(in.Visitors, "notice")
	if err := checkVisitors(in.Visitors, in.To); err != nil {
		return core.JobInfo{}, err
	}
	locks := []string{"app:" + a.ID + ":files"}
	for _, e := range a.Envs {
		if err := m.free(a.ID, e.Name); err != nil {
			return core.JobInfo{}, err
		}
		locks = append(locks, lockOf(a.ID, e.Name))
	}
	if t := m.trialOf(a.ID); t != nil {
		return core.JobInfo{}, busy(t)
	}
	p, err := m.endPlan(c, a)
	if err != nil {
		return core.JobInfo{}, err
	}
	if len(p.Callers) > 0 && !in.Anyway {
		names := []string{}
		for _, x := range p.Callers {
			names = append(names, x.Name)
		}
		f := fault.Spec("DEP-23-E1").With("apps", names)
		f.Message = "“" + names[0] + "” calls this application."
		return core.JobInfo{}, f
	}
	c.Note("visitors", in.Visitors)
	c.Note("addresses", in.Addresses)
	c.Note("secrets", in.Secrets)
	c.Note("kept", in.Kept)
	c.Note("backup", in.Backup)
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "apps.delete", Title: "Delete “" + a.Name + "”", Object: a.object(), Locks: locks}, func(j *core.Job) (any, error) {
		out := Deleted{Removed: []string{}, Stayed: []string{}}
		if in.Backup {
			j.Step("Making a last copy")
			b, ok := m.copies()
			if !ok {
				return out, noCopy()
			}
			id, set, err := b.Before(j, a.Project, "Before the end of “"+a.Name+"”")
			if err != nil {
				return out, err
			}
			if !set {
				return out, noCopy()
			}
			out.Copy = id
		}
		j.Step("Ending it")
		w, err := m.wipe(j.Ctx, a, wipe{releases: true, kept: in.Kept, secrets: in.Secrets, addresses: in.Addresses, visitors: in.Visitors, to: in.To})
		out.Removed, out.Stayed = w.Removed, w.Stayed
		if err != nil {
			return out, err
		}
		j.EmitFor("app.deleted", a.object(), core.Data{"name": a.Name, "project": a.Project, "removed": out.Removed})
		return out, nil
	})
}

// wipe says what goes together with an application.
type wipe struct {
	releases, kept, secrets, addresses bool
	visitors, to                       string
	gone                               bool // the project no longer exists
}

// dropPlaces stops everything that runs in an environment.
func (m *Module) dropPlaces(c *core.Ctx, a *App, account, env string) error {
	finish := 0
	for _, e := range a.Envs {
		if e.Name == env {
			finish = e.Finish
		}
	}
	for _, p := range m.placesOf(a.ID, env) {
		// Held until the records are gone: they still say that it should run.
		free, err := m.hold(c, p)
		if err != nil {
			return err
		}
		defer free()
		if _, err := m.stopUnit(c, a, account, env, p.Release, time.Duration(finish)*time.Second); err != nil {
			return err
		}
	}
	return m.change(c, func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM dep_places WHERE app=? AND env=?`, a.ID, env)
		return err
	})
}

// lastWord is offered by DOM: what visitors of an address see when nothing is
// behind it any more.
type lastWord interface {
	Farewell(c *core.Ctx, app string, remove bool, last dom.Served) (names []string, err error)
}

// wipe ends an application in the right order: triggers, visitors, programs,
// files, records.
func (m *Module) wipe(c *core.Ctx, a *App, w wipe) (out Deleted, err error) {
	out = Deleted{Removed: []string{}, Stayed: []string{}}
	c = c.With(context.WithoutCancel(c))
	at, err := m.placeFor(a.Project)
	if err != nil && !w.gone {
		return out, err
	}
	if w.gone {
		at.Account = a.Account
	}
	for _, e := range a.Envs {
		if e.Trigger == nil {
			continue
		}
		if err := m.dropHook(c, a, &e); err != nil {
			m.k.Log.Warn("a message address stayed at the code host", "err", err)
			out.Stayed = append(out.Stayed, "trigger:"+e.Name)
		} else {
			out.Removed = append(out.Removed, "trigger:"+e.Name)
		}
	}
	if d, ok := core.Use[lastWord](m.k, "dom"); ok {
		s := dom.Served{Notice: &dom.ServedNotice{Title: a.Name, Text: "This site is no longer available."}}
		switch w.visitors {
		case "redirect":
			s = dom.Served{To: w.to}
		case "nothing":
			s = dom.Served{Closed: true}
		}
		names, err := d.Farewell(c, a.ID, w.addresses, s)
		if err != nil {
			return out, err
		}
		for _, n := range names {
			if w.addresses {
				out.Removed = append(out.Removed, "address:"+n)
			} else {
				out.Stayed = append(out.Stayed, "address:"+n)
			}
		}
	}
	for _, e := range a.Envs {
		if err := m.dropPlaces(c, a, at.Account, e.Name); err != nil && !w.gone {
			return out, err
		}
		if len(a.Plan.Kept) > 0 {
			if !w.kept {
				out.Stayed = append(out.Stayed, "kept:"+e.Name)
			} else if err := m.dropKept(c, a, at.Account, e.Name); err != nil && !w.gone {
				return out, err
			} else {
				out.Removed = append(out.Removed, "kept:"+e.Name)
			}
		}
	}
	l, err := m.releases(c, `WHERE app=? AND state IN ('stored','rejected','building','built')`, a.ID)
	if err != nil {
		return out, err
	}
	n := 0
	for _, r := range l {
		if r.Gone {
			continue
		}
		if err := m.discard(c, a, at.Account, r); err != nil {
			if !w.gone {
				return out, err
			}
			continue
		}
		n++
	}
	out.Removed = append(out.Removed, "releases:"+strconv.Itoa(n))
	if a.Plan.Style != release.Container && !w.gone {
		if _, err := core.Call[struct{}](c, c.WorkerOf(at.Account), release.OpCache, release.CacheIn{App: a.ID, Do: "clear"}); err != nil {
			m.k.Log.Warn("the store of packages was not emptied", "err", err)
		}
	}
	if s, err := m.secrets(); err == nil {
		if a.HostKept != "" {
			if err := s.Drop(c, a.HostKept); err != nil {
				m.k.Log.Warn("the access to a code host was not removed", "err", err)
			}
		}
		if !w.gone {
			names, err := s.Release(c, a.Project, a.ID, w.secrets)
			if err != nil {
				return out, err
			}
			for _, n := range names {
				out.Removed = append(out.Removed, "secret:"+n)
			}
		}
	}
	runs, err := m.runsWhere(c, `WHERE app=?`, a.ID)
	if err != nil {
		return out, err
	}
	if err := m.change(c, func(tx *sql.Tx) error {
		for _, q := range []string{`DELETE FROM dep_places WHERE app=?`, `DELETE FROM dep_runs WHERE app=?`, `DELETE FROM dep_releases WHERE app=?`, `DELETE FROM dep_envs WHERE app=?`, `DELETE FROM dep_apps WHERE id=?`} {
			if _, err := tx.Exec(q, a.ID); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return out, err
	}
	m.mu.Lock()
	for _, r := range runs {
		delete(m.runs, r.ID)
	}
	m.mu.Unlock()
	for _, r := range runs {
		if release.IDRule.MatchString(r.ID) {
			_ = os.RemoveAll(m.logDir(r.ID))
		}
	}
	if x, ok := m.alerts(); ok {
		for _, e := range a.Envs {
			x.Clear(alertRule, m.object(a, e.Name))
		}
	}
	return out, nil
}

// projectGone ends the applications of a deleted project.
func (m *Module) projectGone(ctx context.Context, project string) {
	for _, a := range m.list(func(a *App) bool { return a.Project == project }) {
		c := m.k.System(ctx, "apps.delete", "DEP-23")
		out, err := m.wipe(c, a, wipe{releases: true, kept: true, addresses: false, visitors: "notice", gone: true})
		if err != nil {
			m.k.Log.Error("an application of a deleted project was not ended", "app", a.Name, "err", err)
			continue
		}
		c.EmitFor("app.deleted", a.object(), core.Data{"name": a.Name, "project": a.Project, "removed": out.Removed})
	}
}
