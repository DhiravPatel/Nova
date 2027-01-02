package ctr

import (
	"database/sql"
	"encoding/json"
	"slices"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/aut"
)

// Cleaning up (CTR-24). Nothing goes that was not named; the broker looks at
// each thing once more before it removes it.

func (m *Module) registerClean() {
	k := m.k
	core.Handle(k, core.Action{Name: "clean.look", Feature: "CTR-24", Risk: core.View, Fresh: core.No, Timeout: time.Minute}, m.cleanLook)
	core.Handle(k, core.Action{Name: "clean.run", Feature: "CTR-24", Timeout: time.Minute}, m.cleanRun)
	// It asks for the same as clean.run: later it happens without a question.
	core.Handle(k, core.Action{Name: "clean.schedule", Feature: "CTR-24"}, m.cleanSchedule)
	k.Provide("aut.own."+cleanWork, aut.Own(cleaner{m}))
	core.Handle(k, core.Action{Name: "clean.keep", Feature: "CTR-24", Risk: core.Change, Fresh: core.No}, m.cleanKeep)
}

type CleanLookIn struct {
	Engine string `json:"engine"`
	Days   int    `json:"days"`
}

// Spare is a thing that nothing uses, with what NOVA knows about it.
type Spare struct {
	api.Spare
	// Holds is the kind of data in a volume, as far as its files tell.
	Holds string `json:"holds,omitempty"`
	// Data: the volume is not known to be empty.
	Data  bool   `json:"data,omitempty"`
	Label string `json:"label,omitempty"`
	// Mine: a person marked it to stay, and can take that back.
	Mine bool `json:"mine,omitempty"`
}

type cleanLookOut struct {
	Items []Spare `json:"items"`
	Store int64   `json:"store"`
	// Nothing: everything is in use (CTR-24-E1).
	Nothing bool `json:"nothing"`
}

func (m *Module) stays(c *core.Ctx, engine string) (map[string]bool, error) {
	l, err := pairs(c, m.k.DB(), `SELECT engine || ' ' || kind || ' ' || id, person FROM ctr_stay`)
	out := map[string]bool{}
	for k := range l {
		out[k] = true
	}
	return out, err
}

func stayKey(engine, kind, id string) string { return engine + " " + kind + " " + id }

func (m *Module) cleanLook(c *core.Ctx, in CleanLookIn) (out cleanLookOut, err error) {
	out.Items = []Spare{}
	if _, err := m.known(in.Engine); err != nil {
		return out, err
	}
	l, err := core.Call[api.CleanLookOut](c, c.Broker(), api.OpCleanLook, api.CleanLookIn{Engine: in.Engine, Days: in.Days})
	if err != nil {
		return out, err
	}
	stay, err := m.stays(c, in.Engine)
	if err != nil {
		return out, err
	}
	notes, err := m.volumeNotes(c, in.Engine)
	if err != nil {
		return out, err
	}
	out.Store, out.Nothing = l.Store, l.Store == 0
	for _, x := range l.Items {
		s := Spare{Spare: x}
		if stay[stayKey(in.Engine, x.Kind, x.ID)] {
			s.Keep, s.Mine = "marked", true
		}
		if x.Kind == api.CleanVolumes {
			n := notes[x.Name]
			s.Label, s.Data = n.label, n.seen == nil || !n.seen.Empty
			if n.seen != nil {
				s.Holds = n.seen.Kind
			}
		}
		out.Nothing = out.Nothing && s.Keep != ""
		out.Items = append(out.Items, s)
	}
	return out, nil
}

type CleanIn struct {
	Engine string       `json:"engine"`
	Days   int          `json:"days"`
	Items  []api.Choice `json:"items"`
	Store  bool         `json:"store,omitempty"`
	// Data: volumes that hold something may go, too.
	Data bool `json:"data,omitempty"`
}

func (i CleanIn) Object() core.Object {
	return core.Object{Kind: "engine", ID: i.Engine, Name: engineName(i.Engine)}
}

func (m *Module) cleanRun(c *core.Ctx, in CleanIn) (job core.JobInfo, err error) {
	if err := m.usable(in.Engine); err != nil {
		return job, err
	}
	if len(in.Items) == 0 && !in.Store {
		return job, fault.Invalid("items", "Choose what is to go.")
	}
	stay, err := m.stays(c, in.Engine)
	if err != nil {
		return job, err
	}
	notes, err := m.volumeNotes(c, in.Engine)
	if err != nil {
		return job, err
	}
	for _, x := range in.Items {
		if stay[stayKey(in.Engine, x.Kind, x.ID)] {
			return job, fault.New(409, "CTR-CLEAN-KEPT", "“"+x.Name+"” is marked to stay.", "Take the mark away first.").With("name", x.Name)
		}
		if n := notes[x.Name]; x.Kind == api.CleanVolumes && !in.Data && (n.seen == nil || !n.seen.Empty) {
			f := fault.Spec("CTR-18-E2").With("name", x.Name).With("seen", n.seen)
			f.Message = "The volume “" + x.Name + "” is unused but holds data."
			f.Next = "Confirm that its data may be lost, or leave it out."
			return job, f
		}
	}
	c.Note("items", in.Items)
	c.Note("store", in.Store)
	by := "NOVA"
	if c.Person != nil {
		by = c.Person.Name
	}
	return m.job(c, cleanSpec(in), m.cleaning(in, by))
}

func cleanSpec(in CleanIn) core.JobSpec {
	return core.JobSpec{Kind: "clean.run", Title: "Clean up " + engineName(in.Engine), Object: in.Object(), CanStop: true, StopEffect: "What was removed already is gone. The rest stays.", Locks: []string{"clean:" + in.Engine}}
}

func (m *Module) cleaning(in CleanIn, by string) func(j *core.Job, note core.Data) (any, error) {
	return func(j *core.Job, note core.Data) (any, error) {
		// Settings of containers are kept for 30 days, as with any removal.
		plans := map[string]api.Plan{}
		for _, x := range in.Items {
			if x.Kind == api.CleanContainers {
				if p, err := core.Call[api.PlanOut](j.Ctx, j.Broker(), api.OpPlan, api.PlanIn{Ref: api.Ref{Engine: in.Engine, ID: x.ID, Name: x.Name}, Rules: m.facts(j)}); err == nil {
					plans[x.ID] = p.Plan
				}
			}
		}
		j.Step("Removing what was chosen")
		out, err := core.Call[api.CleanOut](j.Ctx, j.Broker(), api.OpClean, api.CleanIn{Engine: in.Engine, Days: in.Days, Items: in.Items, Store: in.Store})
		if err != nil {
			return nil, err
		}
		counts := map[string]int{}
		names := []core.Data{}
		for _, x := range out.Removed {
			counts[x.Kind]++
			names = append(names, core.Data{"kind": x.Kind, "name": x.Name, "size": x.Size})
			switch x.Kind {
			case api.CleanVolumes:
				m.volumeGone(j.Ctx, VolumeRef{in.Engine, x.Name}, x.Size, "")
			case api.CleanImages:
				j.EmitFor("image.removed", core.Object{Kind: "image", ID: x.ID, Name: x.Name}, core.Data{"name": x.Name, "fingerprint": x.ID, "freed": max(x.Size, 0)})
			}
		}
		if in.Store {
			counts[api.CleanStore] = 1
		}
		kinds := []string{}
		for k := range counts {
			kinds = append(kinds, k)
		}
		slices.Sort(kinds)
		note["removed"], note["stayed"], note["freed"] = names, len(out.Stayed), out.Freed
		if err := m.cleaned(j.Ctx, in.Engine, out.Removed, plans, by); err != nil {
			return out, err
		}
		j.EmitFor("engine.cleaned", in.Object(), core.Data{"kinds": kinds, "counts": counts, "freed": out.Freed})
		m.recount(in.Engine)
		return out, nil
	}
}

func (m *Module) cleaned(c *core.Ctx, engine string, l []api.Spare, plans map[string]api.Plan, by string) error {
	return m.k.Tx(c, func(tx *sql.Tx) error {
		for _, x := range l {
			if _, err := tx.Exec(`DELETE FROM ctr_stay WHERE engine=? AND kind=? AND id=?`, engine, x.Kind, x.ID); err != nil {
				return err
			}
			if x.Kind != api.CleanContainers {
				continue
			}
			project := ""
			if err := tx.QueryRow(`SELECT project FROM ctr_own WHERE container=?`, x.ID).Scan(&project); err != nil && err != sql.ErrNoRows {
				return err
			}
			if p, ok := plans[x.ID]; ok {
				b, _ := json.Marshal(p)
				if _, err := tx.Exec(`INSERT INTO ctr_removed VALUES (?,?,?,?,?,'[]','[]',?,?)`, core.NewID(), engine, x.Name, project, string(b), core.Now(), by); err != nil {
					return err
				}
			}
			for _, q := range []string{`DELETE FROM ctr_own WHERE container=?`, `DELETE FROM ctr_exception WHERE container=?`, `DELETE FROM ctr_limit WHERE container=?`} {
				if _, err := tx.Exec(q, x.ID); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

type KeepIn struct {
	Engine string `json:"engine"`
	api.Choice
	Keep bool `json:"keep"`
}

func (i KeepIn) Object() core.Object {
	return core.Object{Kind: i.Kind, ID: i.ID, Name: i.Name}
}

func (m *Module) cleanKeep(c *core.Ctx, in KeepIn) (none struct{}, err error) {
	if _, err := m.known(in.Engine); err != nil {
		return none, err
	}
	if !slices.Contains([]string{api.CleanContainers, api.CleanImages, api.CleanVolumes, api.CleanNetworks}, in.Kind) || in.ID == "" || len(in.ID) > 300 {
		return none, fault.Invalid("kind", "This cannot be marked.")
	}
	c.Note("keep", in.Keep)
	if !in.Keep {
		return none, m.exec1(c, `DELETE FROM ctr_stay WHERE engine=? AND kind=? AND id=?`, in.Engine, in.Kind, in.ID)
	}
	return none, m.exec1(c, `INSERT OR IGNORE INTO ctr_stay VALUES (?,?,?,?,?)`, in.Engine, in.Kind, in.ID, core.Now(), c.Person.Name)
}
