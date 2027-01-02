package sto

import (
	"context"
	"slices"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/iam"
	"github.com/nova-desktop/nova/internal/worker/sto/stoapi"
)

const weekly = "sto.weekly-clean-up"

type tidyIn struct {
	Mount Name   `json:"mount,omitempty"` // empty: the fullest disk
	Level string `json:"level"`
}

type tidyOut struct {
	Disk  Disk           `json:"disk"`
	Items []stoapi.Spare `json:"items"`
	// Partly: some folders were not looked at, because it took too long.
	Partly bool `json:"partly,omitempty"`
	// Possible is what can go at this level, Need what has to go until the
	// disk is below the level of the warning. Too little is STO-03-E1.
	Possible int64 `json:"possible"`
	Need     int64 `json:"need"`
	Weekly   bool  `json:"weekly"`
}

type tidyRunIn struct {
	Mount Name     `json:"mount"`
	Level string   `json:"level"`
	IDs   []string `json:"ids"`
}

func (i tidyRunIn) Object() core.Object {
	return core.Object{Kind: "disk", ID: i.Mount.Wire(), Name: i.Mount.Display()}
}

type tidied struct {
	stoapi.Cleaned
	// Gained is what the disk itself says: it was measured again.
	Gained int64 `json:"gained"`
	Free   int64 `json:"free"`
}

// where is what the module PRJ offers as "prj.where".
type where interface {
	Below(path string) map[string]core.Object
}

// tidying registers STO-03. What belongs to other modules (images, runtimes,
// releases) is looked at and removed by them; the interface leads there.
func (m *module) tidying() error {
	k := m.k
	core.Handle(k, core.Action{Name: "disks.cleanup.look", Feature: "STO-03", Risk: core.View, Fresh: core.No, Timeout: 30 * time.Second}, m.tidy)
	core.Handle(k, core.Action{Name: "disks.cleanup.run", Feature: "STO-03"}, m.tidyRun)
	k.Every(time.Hour, m.weekly)
	return k.Setting(core.SettingDef{Key: weekly, Kind: core.Bool, Default: false, Permission: "storage.clean"})
}

func (m *module) projects() []Name {
	out := []Name{}
	if p, ok := core.Use[where](m.k, "prj.where"); ok {
		for at := range p.Below("/") {
			out = append(out, Name(at))
		}
		slices.Sort(out)
	}
	return out
}

func (m *module) tidy(c *core.Ctx, in tidyIn) (*tidyOut, error) {
	if in.Level == "" {
		in.Level = stoapi.Harmless
	}
	if !slices.Contains(stoapi.Levels, in.Level) {
		return nil, unfitting()
	}
	d, _, err := m.disk(c, in.Mount)
	if err != nil {
		return nil, err
	}
	t, err := core.Call[*stoapi.Tidy](c, c.Worker(), stoapi.OpTidy, stoapi.TidyIn{Mount: d.Mount, Level: in.Level, Projects: m.projects()})
	if err != nil {
		return nil, err
	}
	out := &tidyOut{Disk: d, Items: t.Items, Partly: t.Partly, Need: m.need(d), Weekly: m.k.Settings.Bool(weekly)}
	if out.Items == nil {
		out.Items = []stoapi.Spare{}
	}
	for _, x := range out.Items {
		if x.Stays == "" {
			out.Possible += x.Size
		}
	}
	return out, nil
}

func unfitting() error {
	return fault.Invalid("level", "Choose harmless, sensible or thorough.")
}

func (m *module) need(d Disk) int64 {
	if d.ReadOnly || d.Silent {
		return 0
	}
	return max(0, d.Used-(d.Used+d.Free)/100*int64(m.k.Settings.Int("sto.warn-at")))
}

func (m *module) tidyRun(c *core.Ctx, in tidyRunIn) (core.JobInfo, error) {
	if !slices.Contains(stoapi.Levels, in.Level) {
		return core.JobInfo{}, unfitting()
	}
	if len(in.IDs) == 0 {
		return core.JobInfo{}, fault.Invalid("ids", "Choose at least one thing.")
	}
	if _, _, err := m.disk(c, in.Mount); err != nil {
		return core.JobInfo{}, err
	}
	return m.job(c, core.JobSpec{Kind: "disks.cleanup", Title: "Clean up " + in.Mount.Display(), Object: in.Object(), CanStop: true, StopEffect: "What was removed already is gone. The rest stays."}, func(j *core.Job, note core.Data) (any, error) {
		out, err := m.sweep(j.Ctx, in, note)
		if err != nil {
			return nil, err
		}
		j.EmitFor("disk.cleaned", in.Object(), core.Data{"freed": out.Freed, "kinds": kindsOf(out.Done)})
		return out, nil
	})
}

func (m *module) sweep(c *core.Ctx, in tidyRunIn, note core.Data) (*tidied, error) {
	m.stale()
	before, _, err := m.disk(c, in.Mount)
	if err != nil {
		return nil, err
	}
	r, err := core.Call[*stoapi.Cleaned](c, c.Worker(), stoapi.OpTidyRun, stoapi.TidyRunIn{TidyIn: stoapi.TidyIn{Mount: in.Mount, Level: in.Level, Projects: m.projects()}, IDs: in.IDs})
	if err != nil {
		return nil, err
	}
	out := &tidied{Cleaned: *r}
	steps := []core.Data{}
	for _, g := range r.Done {
		steps = append(steps, core.Data{"kind": g.Kind, "path": g.Path, "freed": g.Size})
	}
	note["steps"], note["freed"], note["stayed"] = steps, r.Freed, r.Left
	m.stale()
	if after, _, err := m.disk(c, in.Mount); err == nil {
		out.Gained, out.Free = max(0, before.Used-after.Used), after.Free
	}
	return out, nil
}

func kindsOf(l []stoapi.Gain) []string {
	out := []string{}
	for _, g := range l {
		if !slices.Contains(out, g.Kind) {
			out = append(out, g.Kind)
		}
	}
	return out
}

// weekly empties caches once a week, where a person allowed it. Nothing of a
// later level is ever done without a person.
func (m *module) weekly(ctx context.Context) {
	if !m.k.Settings.Bool(weekly) {
		return
	}
	var last string
	_ = m.k.Volatile.Read().QueryRowContext(ctx, `SELECT coalesce(max(at), '') FROM sto_weekly`).Scan(&last)
	if last != "" && m.now().Sub(core.ParseTime(last)) < 7*24*time.Hour {
		return
	}
	people, ok := core.Use[interface {
		People(context.Context) ([]iam.PersonInfo, error)
	}](m.k, "iam")
	if !ok {
		return
	}
	l, err := people.People(ctx)
	if err != nil {
		m.k.Log.Warn("the weekly clean-up did not begin", "err", err)
		return
	}
	if _, err := m.k.Volatile.Exec(ctx, `INSERT INTO sto_weekly VALUES (?) ON CONFLICT DO NOTHING`, core.FormatTime(m.now())); err != nil {
		m.k.Log.Warn("the weekly clean-up did not begin", "err", err)
		return
	}
	done := map[string]bool{}
	for _, p := range l {
		if p.Account == "" || done[p.Account] {
			continue
		}
		c, err := m.k.ForPerson(ctx, p.ID, "disks.cleanup.week", "STO-03")
		if err != nil || !c.Can("storage.clean") {
			continue
		}
		done[p.Account] = true
		m.weekOf(c)
	}
}

func (m *module) weekOf(c *core.Ctx) {
	f, err := m.read(c)
	if err != nil {
		return
	}
	for _, d := range f.Disks {
		if d.ReadOnly || d.Silent || d.Kind == "memory" || d.Kind == "network" {
			continue
		}
		t, err := core.Call[*stoapi.Tidy](c, c.Worker(), stoapi.OpTidy, stoapi.TidyIn{Mount: d.Mount, Level: stoapi.Harmless, Projects: m.projects()})
		if err != nil {
			continue
		}
		in := tidyRunIn{Mount: d.Mount, Level: stoapi.Harmless}
		for _, x := range t.Items {
			if x.Stays == "" && x.Level == stoapi.Harmless {
				in.IDs = append(in.IDs, x.ID)
			}
		}
		if len(in.IDs) == 0 {
			continue
		}
		note := core.Data{"account": c.Person.Account}
		out, err := m.sweep(c, in, note)
		if err != nil {
			m.k.Log.Warn("the weekly clean-up did not finish", "err", err)
			continue
		}
		_ = m.k.Audit.System(c, "disks.cleanup.week", "STO-03", in.Object(), note)
		m.k.Emit("disk.cleaned", in.Object(), core.Data{"freed": out.Freed, "kinds": kindsOf(out.Done)})
	}
}
