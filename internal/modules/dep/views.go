package dep

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/modules/prj"
	"github.com/nova-desktop/nova/internal/release"
)

// What the interface sees. It is made from the records and never stored.

const comesBack = 7 * 24 * time.Hour // a removed environment can come back

// ReleaseView hides what only this module needs.
type ReleaseView struct {
	ID        string            `json:"id"`
	App       string            `json:"app"`
	Commit    string            `json:"commit,omitempty"`
	Subject   string            `json:"subject,omitempty"`
	Author    string            `json:"author,omitempty"`
	Ref       string            `json:"ref,omitempty"`
	Image     string            `json:"image,omitempty"`
	State     string            `json:"state"`
	Star      bool              `json:"star"`
	Worked    bool              `json:"worked"`
	Size      int64             `json:"size"`
	Files     int               `json:"files"`
	Digest    string            `json:"digest"`
	BuiltMs   int64             `json:"builtMs"`
	CreatedAt string            `json:"createdAt"`
	Plan      release.Plan      `json:"plan"`
	Tools     []release.Runtime `json:"tools"`
}

func (m *Module) showRelease(r *Release, env string) *ReleaseView {
	if r == nil {
		return nil
	}
	tools := r.Tools
	if tools == nil {
		tools = []release.Runtime{}
	}
	return &ReleaseView{r.ID, r.App, r.Commit, r.Subject, r.Author, r.Ref, r.Image, m.stateIn(r, env), r.Star, r.Worked, r.Size, r.Files, r.Digest, r.BuiltMs, r.CreatedAt, filled(r.Plan), tools}
}

// filled has no list that is null in JSON.
func filled(p release.Plan) release.Plan {
	p.Runtimes, p.Steps, p.Kept, p.Assets = some(p.Runtimes), some(p.Steps), some(p.Kept), some(p.Assets)
	return p
}

func some[T any](l []T) []T {
	if l == nil {
		return []T{}
	}
	return l
}

type RunView struct {
	ID         string               `json:"id"`
	App        string               `json:"app"`
	Env        string               `json:"env"`
	EnvLabel   string               `json:"envLabel"`
	Kind       string               `json:"kind"`
	Origin     string               `json:"origin"`
	Person     string               `json:"person,omitempty"`
	Release    *ReleaseView         `json:"release,omitempty"`
	Former     *ReleaseView         `json:"former,omitempty"`
	State      string               `json:"state"`
	Step       string               `json:"step"`
	StartedAt  string               `json:"startedAt"`
	SwitchedAt string               `json:"switchedAt,omitempty"`
	WatchUntil string               `json:"watchUntil,omitempty"`
	EndedAt    string               `json:"endedAt,omitempty"`
	Error      any                  `json:"error,omitempty"`
	Reason     string               `json:"reason,omitempty"`
	AsksReason bool                 `json:"asksReason,omitempty"`
	Skipped    []release.CommitInfo `json:"skipped,omitempty"`
	Copy       string               `json:"dbCopy,omitempty"`
	Warnings   []string             `json:"warnings"`
	Job        string               `json:"job,omitempty"`
	Before     *Signs               `json:"before,omitempty"`
	After      *Signs               `json:"after,omitempty"`
}

type RunDetail struct {
	RunView
	Steps    []Step               `json:"steps"`
	Changes  []release.CommitInfo `json:"changes"`
	Checks   []release.Checked    `json:"checks"`
	Database []release.Change     `json:"database"`
}

// cached looks each release up only once for a list.
type cached map[string]*Release

func (m *Module) from(ctx context.Context, l cached, id string) *Release {
	if id == "" {
		return nil
	}
	if r, ok := l[id]; ok {
		return r
	}
	r, _ := m.release(ctx, id)
	l[id] = r
	return r
}

func (m *Module) showRun(ctx context.Context, l cached, r *Run) *RunView {
	if r == nil {
		return nil
	}
	v := &RunView{ID: r.ID, App: r.App, Env: r.Env, EnvLabel: r.EnvLabel, Kind: r.Kind, Origin: r.Origin, Person: r.Person, Release: m.showRelease(m.from(ctx, l, r.Release), r.Env),
		Former: m.showRelease(m.from(ctx, l, r.Former), r.Env), State: r.State, Step: r.Step, StartedAt: r.StartedAt, SwitchedAt: r.SwitchedAt, WatchUntil: r.WatchUntil, EndedAt: r.EndedAt,
		Reason: r.Reason, AsksReason: r.AsksReason, Skipped: r.Skipped, Copy: r.Copy, Warnings: some(r.Warnings), Job: r.Job, Before: r.Before, After: r.After}
	if r.Error != nil {
		v.Error = r.Error
	}
	return v
}

type NoticeView struct {
	Since string `json:"since"`
	Text  string `json:"text"`
	Until string `json:"until,omitempty"`
	Over  bool   `json:"over"`
}

type AddressView struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	State string `json:"state"`
}

type EnvView struct {
	Name        string        `json:"name"`
	Label       string        `json:"label"`
	Colour      string        `json:"colour"`
	Strict      bool          `json:"strict"`
	Values      string        `json:"values"`
	Data        string        `json:"data"`
	Strategy    string        `json:"strategy"`
	Finish      int           `json:"finishSec"`
	Trial       int           `json:"trial"`
	Watch       Watch         `json:"watch"`
	Trigger     *Trigger      `json:"trigger,omitempty"`
	Frozen      *Frozen       `json:"frozen,omitempty"`
	Live        *ReleaseView  `json:"live,omitempty"`
	Standby     *ReleaseView  `json:"standby,omitempty"`
	Now         any           `json:"now,omitempty"`
	Addresses   []AddressView `json:"addresses"`
	Maintenance *NoticeView   `json:"maintenance,omitempty"`
	NoPass      []string      `json:"noPass,omitempty"` // addresses where people of NOVA see a notice as well
	Run         *RunView      `json:"run,omitempty"`
	Last        *RunView      `json:"last,omitempty"`
	Stopped     bool          `json:"stopped"`
}

type RemovedView struct {
	Name  string `json:"name"`
	Label string `json:"label"`
	Until string `json:"until"`
}

type AppView struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Project     string          `json:"project"`
	ProjectName string          `json:"projectName"`
	Folder      string          `json:"folder,omitempty"`
	Account     string          `json:"account"`
	Mine        bool            `json:"mine"`
	Style       string          `json:"style"`
	Plan        release.Plan    `json:"plan"`
	Checks      []release.Check `json:"checks"`
	Health      Health          `json:"health"`
	Paused      *Paused         `json:"checksPaused,omitempty"`
	Database    *Database       `json:"database,omitempty"`
	Test        *release.Step   `json:"test,omitempty"`
	Keep        Keep            `json:"keep"`
	Build       Build           `json:"build"`
	Group       string          `json:"group,omitempty"`
	Order       int             `json:"order,omitempty"`
	State       string          `json:"state"`
	Envs        []EnvView       `json:"envs"`
	Removed     []RemovedView   `json:"removed"`
	Host        *Host           `json:"host,omitempty"`
	CreatedAt   string          `json:"createdAt"`
	Before      json.RawMessage `json:"before,omitempty"`
}

// show is an application as this person may see it.
func (m *Module) show(c *core.Ctx, a *App) *AppView {
	pl, _ := m.placeFor(a.Project)
	l := cached{}
	v := &AppView{ID: a.ID, Name: a.Name, Project: a.Project, ProjectName: pl.Name, Account: pl.Account, Mine: c.Person != nil && pl.Account == c.Person.Account, Style: a.Plan.Style,
		Plan: filled(a.Plan), Checks: some(a.Checks), Health: a.Health, Paused: a.Paused, Database: a.Database, Test: a.Test, Keep: m.keep(a), Build: a.Build, Group: a.Group, Order: a.Order,
		State: "new", Envs: []EnvView{}, Removed: []RemovedView{}, Host: a.Host, CreatedAt: a.CreatedAt}
	if v.Build.Variables = some(v.Build.Variables); v.Mine {
		v.Folder = string(pl.Dir)
	}
	liveOnes, stops := 0, 0
	for _, e := range a.Envs {
		if e.Gone != "" {
			if t := core.ParseTime(e.Gone).Add(comesBack); t.After(m.now()) {
				v.Removed = append(v.Removed, RemovedView{e.Name, e.Label, at(t)})
			}
			continue
		}
		o := m.object(a, e.Name)
		if c.Person != nil && !c.May("apps.read", o) {
			continue
		}
		w := m.showEnv(c, l, a, e)
		if w.Stopped {
			stops++
		} else if w.Live != nil {
			liveOnes++
		}
		v.Envs = append(v.Envs, w)
	}
	switch {
	case liveOnes > 0:
		v.State = "live"
	case stops > 0:
		v.State = "stopped"
	default:
		if n, err := m.releases(c, `WHERE app=? AND state='stored' LIMIT 1`, a.ID); err == nil && len(n) > 0 {
			v.State = "ready"
		}
	}
	return v
}

func (m *Module) showEnv(c *core.Ctx, l cached, a *App, e Env) EnvView {
	w := EnvView{Name: e.Name, Label: e.Label, Colour: e.Colour, Strict: e.Strict, Values: e.Values, Data: e.Data, Strategy: e.Strategy, Finish: e.Finish, Trial: e.Trial, Watch: e.Watch,
		Frozen: e.Frozen, Addresses: []AddressView{}, Stopped: e.Stopped != ""}
	w.Watch.Signs = some(w.Watch.Signs)
	if e.Trigger != nil {
		t := *e.Trigger
		t.Hook, t.Kept, t.AtHost, t.Remote, t.Known, t.Paths = "", "", "", "", nil, some(t.Paths)
		if t.Last == again {
			t.Last = ""
		}
		w.Trigger = &t
	}
	if p := m.place(a.ID, e.Name, live); p != nil {
		w.Live = m.showRelease(m.from(c, l, p.Release), e.Name)
		if s, ok := m.stateOf(a.ID, e.Name, p.Release); ok {
			s.Ref, s.Unit = "", ""
			w.Now = s
		}
	}
	if p := m.place(a.ID, e.Name, standby); p != nil {
		w.Standby = m.showRelease(m.from(c, l, p.Release), e.Name)
	}
	if d, ok := m.entrance(); ok {
		for _, x := range d.AddressesOf(a.ID, e.Name) {
			w.Addresses = append(w.Addresses, AddressView{x.ID, x.Name, x.State})
		}
		w.NoPass = d.NoPass(c, a.ID, e.Name)
	}
	if n := e.Notice; n != nil {
		w.Maintenance = &NoticeView{n.Since, n.Text, n.Until, n.Until != "" && m.now().After(core.ParseTime(n.Until))}
	}
	if r := m.running(a.ID, e.Name); r != nil {
		w.Run = m.showRun(c, l, r)
	} else if r := m.watchingRun(a.ID, e.Name); r != nil {
		w.Run = m.showRun(c, l, r)
	}
	if rs, err := m.runsWhere(c, `WHERE app=? AND env=? AND kind<>'trial' AND ended_at<>'' ORDER BY started_at DESC LIMIT 1`, a.ID, e.Name); err == nil && len(rs) > 0 {
		w.Last = m.showRun(c, l, rs[0])
	}
	return w
}

func (m *Module) keep(a *App) Keep {
	k := a.Keep
	if k.Working == 0 {
		k.Working = m.k.Settings.Int(setKeep)
	}
	return k
}

// Room is the machine beside what one more version or build needs.
type Room struct {
	MemoryMB   int   `json:"memoryMB"`
	NeedMB     int   `json:"needMB"`
	DiskMB     int64 `json:"diskMB"`
	NeedDiskMB int64 `json:"needDiskMB"`
	Tight      bool  `json:"tight"`
}

func (m *Module) roomFor(c *core.Ctx, a *App, env string, at prj.ReleasePlace) Room {
	need, free, known := m.needed(a, env)
	r := Room{NeedMB: need, MemoryMB: free, NeedDiskMB: m.usual(c, a)}
	if u, err := core.Call[release.Usage](c, c.WorkerOf(at.Account), release.OpUsage, release.AppIn{App: a.ID}); err == nil {
		r.DiskMB = u.Free >> 20
	}
	// Building needs far more than running, and most of it on small machines.
	total, _, _ := m.memory()
	builds := a.Plan.Method != release.Plain && a.Plan.Method != release.Image
	r.Tight = known && (need > free || builds && total < 2000 && slices.ContainsFunc(a.Plan.Runtimes, func(r release.Runtime) bool { return r.Lang == "node" }))
	return r
}
