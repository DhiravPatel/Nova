package app

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/bkp/plans"
	"github.com/nova-desktop/nova/internal/modules/ctr"
	"github.com/nova-desktop/nova/internal/modules/dom"
	"github.com/nova-desktop/nova/internal/modules/dsk"
)

// What happens with the data (APP-04).
const (
	dataKeep   = "keep"
	dataExport = "export"
	dataDelete = "delete"

	// An export counts as done for a day.
	exportLife = 24 * time.Hour
)

func size(n int64) string {
	switch {
	case n >= 1<<30:
		return strings.Replace(fmt.Sprintf("%.1f GB", float64(n)/(1<<30)), ".0", "", 1)
	case n >= 1<<20:
		return itoa(int(n>>20)) + " MB"
	}
	return itoa(int((n+1023)>>10)) + " KB"
}

type VolumeView struct {
	Key  string `json:"key"`
	Name string `json:"name"`
	Size int64  `json:"size"` // -1: not known
}

// RemoveLook names every part before anything is removed.
type RemoveLook struct {
	Parts      []PartState      `json:"parts"`
	Volumes    []VolumeView     `json:"volumes"`
	Size       int64            `json:"size"`
	Copies     int              `json:"copies"` // from before updates; they go in any case
	Addresses  []dom.AppAddress `json:"addresses"`
	Last       string           `json:"last,omitempty"` // somebody used it
	Secret     bool             `json:"secret"`         // there is one in the project
	Project    string           `json:"project"`
	ProjectToo bool             `json:"projectToo"` // it goes too, because it was made for it
	Neighbours []ctr.Neighbour  `json:"neighbours"`
	// Notice is APP-04-E1.
	Notice   *fault.Fault `json:"notice,omitempty"`
	Export   string       `json:"export,omitempty"` // its own way, in words
	Exported bool         `json:"exported"`         // saved as a file within the last day
	Days     int          `json:"days"`
}

func (m *Module) exported(r *record) bool {
	return r.Exported != "" && m.now().Sub(core.ParseTime(r.Exported)) < exportLife
}

func (m *Module) removeLook(c *core.Ctx, in AppIn) (out RemoveLook, err error) {
	r, err := m.seen(c, in.App, "store.install", ready, unready)
	if err != nil {
		return out, err
	}
	return m.parts(c, r)
}

func (m *Module) parts(c *core.Ctx, r *record) (out RemoveLook, err error) {
	out = RemoveLook{Parts: []PartState{}, Volumes: []VolumeView{}, Copies: len(r.Copies), Addresses: []dom.AppAddress{}, Secret: r.Shown != "", Project: m.projectName(r.Project), Neighbours: []ctr.Neighbour{},
		Export: r.Entry.Export, Exported: m.exported(r), Days: int(keepData.Hours() / 24)}
	x, err := m.ctr()
	if err != nil {
		return out, err
	}
	names := []string{}
	for _, p := range x.AppParts(r.Engine, r.Stack) {
		out.Parts = append(out.Parts, PartState{p.Service, p.Name, p.Status, p.Health, p.Image})
		names = append(names, p.Name)
	}
	sizes, err := x.AppVolumes(c, r.Engine, r.names())
	if err != nil {
		return out, err
	}
	for _, k := range sorted(r.Volumes) {
		v := VolumeView{k, r.Volumes[k], -1}
		if n, ok := sizes[v.Name]; ok {
			v.Size = n
			out.Size += max(n, 0)
		}
		out.Volumes = append(out.Volumes, v)
	}
	if d, derr := m.dom(); derr == nil && len(names) > 0 {
		if out.Addresses, err = d.LeadingTo(c, names); err != nil {
			return out, err
		}
		for _, a := range out.Addresses {
			out.Last = max(out.Last, a.Last)
		}
	}
	n, err := x.AppNeighbours(c, r.Engine, r.Stack)
	if err != nil {
		return out, err
	}
	if out.Neighbours = append(out.Neighbours, n...); len(n) > 0 {
		out.Notice = uses(n)
	}
	out.ProjectToo = m.alone(c, r)
	return out, nil
}

func uses(l []ctr.Neighbour) *fault.Fault {
	f := fault.Spec("APP-04-E1").WithStatus(409).With("neighbours", l)
	names := []string{}
	for _, n := range l {
		names = append(names, "“"+n.Name+"”")
	}
	verb := " uses"
	if len(names) > 1 {
		verb = " use"
	}
	f.Message = strings.Join(names, ", ") + verb + " the database of this application."
	f.Next = "Give it a database of its own first, or remove this application all the same."
	return f
}

// alone tells whether the project was made for the application and nothing
// else has moved in since.
func (m *Module) alone(c *core.Ctx, r *record) bool {
	if !r.Made || r.Project == "" {
		return false
	}
	l, err := m.all(c)
	if err != nil || slices.ContainsFunc(l, func(o *record) bool { return o.ID != r.ID && o.Project == r.Project && o.State != kept }) {
		return false
	}
	if d, ok := core.Use[plans.Databases](m.k, "bkp.databases"); ok && slices.ContainsFunc(d.All(c), func(x plans.Database) bool { return x.Project == r.Project }) {
		return false
	}
	if x, err := m.ctr(); err != nil || x.AppCompany(r.Project, r.Engine, r.Stack) {
		return false
	}
	s, err := m.scr()
	if err != nil {
		return false
	}
	for _, env := range []string{"development", "test", "production"} {
		have, err := s.Have(c, r.Project, env)
		if err != nil {
			return false
		}
		for _, x := range have {
			if x.ID != r.Shown {
				return false
			}
		}
	}
	return true
}

type RemoveIn struct {
	App         string `json:"app"`
	Name        string `json:"name"`
	Data        string `json:"data"`
	KeepAddress bool   `json:"keepAddress,omitempty"`
	KeepSecrets bool   `json:"keepSecrets,omitempty"`
	// Anyway: although something else uses its database.
	Anyway bool `json:"anyway,omitempty"`
}

func (in RemoveIn) Object() core.Object { return NamedIn{in.App, in.Name}.Object() }

// Removed says what is gone, and what stayed and why.
type Removed struct {
	Name   string   `json:"name"`
	Gone   []string `json:"gone"`
	Stayed []Stayed `json:"stayed"`
}

type Stayed struct {
	What string `json:"what"` // data, address, secret, project, folder
	Name string `json:"name"`
	Why  string `json:"why"` // wish, shared, failed, trash
	// Until is when NOVA removes it by itself.
	Until string `json:"until,omitempty"`
}

func stayed(what string, names []string) []Stayed {
	out := []Stayed{}
	for _, n := range names {
		out = append(out, Stayed{What: what, Name: n, Why: "failed"})
	}
	return out
}

func (m *Module) remove(c *core.Ctx, in RemoveIn) (none core.JobInfo, err error) {
	r, err := m.named(c, NamedIn{in.App, in.Name}, ready, unready)
	if err != nil {
		return none, err
	}
	if !slices.Contains([]string{dataKeep, dataExport, dataDelete}, in.Data) {
		return none, fault.Invalid("data", "Choose keep, export or delete.")
	}
	if in.Data == dataExport && len(r.Volumes) > 0 && !m.exported(r) {
		return none, fault.New(409, "APP-EXPORT", "The data were not saved as a file yet.", "Save them first. They are removed only after that.")
	}
	x, err := m.ctr()
	if err != nil {
		return none, err
	}
	if !in.Anyway {
		l, err := x.AppNeighbours(c, r.Engine, r.Stack)
		if err != nil {
			return none, err
		}
		if len(l) > 0 {
			return none, uses(l)
		}
	}
	c.Note("data", in.Data)
	c.Note("keepAddress", in.KeepAddress)
	c.Note("keepSecrets", in.KeepSecrets)
	token := c.Token()
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "store.remove", Title: "Remove “" + r.Name + "”", Object: r.object(), Locks: r.locks()}, func(j *core.Job) (any, error) {
		r, err := m.get(j, r.ID)
		if err != nil {
			return nil, err
		}
		was := r.State
		r.State = removing
		if err := m.save(j, r); err != nil {
			return nil, err
		}
		out, err := m.removeRun(j, r, in, token)
		if err != nil {
			if r.State == removing {
				if r.State = unready; len(x.AppParts(r.Engine, r.Stack)) > 0 {
					r.State = was
				}
				r.Problem = fault.From(err)
				_ = m.save(j, r)
			}
			return nil, err
		}
		_ = j.Record("done", core.Data{"gone": out.Gone, "stayed": out.Stayed})
		return out, nil
	})
}

func (m *Module) removeRun(j *core.Job, r *record, in RemoveIn, token string) (out Removed, err error) {
	out = Removed{Name: r.Name, Gone: []string{}, Stayed: []Stayed{}}
	p, err := m.parts(j.Ctx, r)
	if err != nil {
		return out, err
	}
	x, err := m.ctr()
	if err != nil {
		return out, err
	}
	if len(p.Addresses) > 0 {
		j.Step("Releasing the address")
		d, err := m.dom()
		if err != nil {
			return out, err
		}
		for _, a := range p.Addresses {
			if in.KeepAddress {
				out.Stayed = append(out.Stayed, Stayed{What: "address", Name: a.Name, Why: "wish"})
				continue
			}
			if err := d.EndForApp(j.Ctx, a.ID); err != nil {
				return out, err
			}
		}
		if !in.KeepAddress {
			out.Gone = append(out.Gone, "address")
			r.Address, r.Host = "", ""
		}
	}
	j.Step("Removing the program")
	if _, err := x.StackRemove(j, r.Engine, r.Stack, nil); err != nil && fault.From(err).Status != 404 {
		return out, err
	}
	out.Gone = append(out.Gone, "program")
	// Copies from before updates belong to a program that is gone.
	old := slices.Clone(r.New)
	for _, c := range r.Copies {
		for _, v := range c.Volumes {
			old = append(old, v)
		}
	}
	if err := x.AppDrop(j.Ctx, r.Engine, old...); err != nil {
		return out, err
	}
	r.Copies, r.New = []Copy{}, nil
	keep := in.Data == dataKeep && len(r.Volumes) > 0
	if keep {
		until := core.FormatTime(m.now().Add(keepData))
		if err := x.AppKeep(j.Ctx, r.Engine, r.names()...); err != nil {
			return out, err
		}
		r.Until = until
		out.Stayed = append(out.Stayed, Stayed{What: "data", Name: strings.Join(r.names(), ", "), Why: "wish", Until: until})
	} else if len(r.Volumes) > 0 {
		j.Step("Removing the data")
		if err := x.AppDrop(j.Ctx, r.Engine, r.names()...); err != nil {
			return out, err
		}
		out.Gone = append(out.Gone, "data")
	}
	if r.Shown != "" && in.KeepSecrets {
		out.Stayed = append(out.Stayed, Stayed{What: "secret", Name: strings.ToUpper(strings.ReplaceAll(r.Stack, "-", "_")) + "_FIRST_PASSWORD", Why: "wish"})
	} else if r.Shown != "" {
		out.Gone = append(out.Gone, "secret")
	}
	if err := m.dropSecrets(j.Ctx, r, !in.KeepSecrets, !keep); err != nil {
		return out, err
	}
	switch {
	case !r.Made:
	case in.KeepAddress && len(p.Addresses) > 0, in.KeepSecrets && p.Secret:
		out.Stayed = append(out.Stayed, Stayed{What: "project", Name: p.Project, Why: "wish"})
	case !p.ProjectToo:
		out.Stayed = append(out.Stayed, Stayed{What: "project", Name: p.Project, Why: "shared"})
	default:
		j.Step("Removing its project")
		q, err := m.prj()
		if err != nil {
			return out, err
		}
		left, err := q.EndForApp(j.Ctx, r.Project, token)
		switch {
		case err != nil:
			j.Logf("The project stayed: %s", fault.From(err).Message)
			out.Stayed = append(out.Stayed, Stayed{What: "project", Name: p.Project, Why: "failed"})
		default:
			out.Gone = append(out.Gone, "project")
			r.Project = ""
			if left != "" {
				out.Stayed = append(out.Stayed, Stayed{What: "folder", Name: left, Why: "failed"})
			}
		}
	}
	j.EmitFor("app.removed", r.object(), core.Data{"application": r.Entry.Name, "entry": r.Entry.ID, "kept": map[bool]string{true: "data", false: ""}[keep]})
	if !keep {
		return out, m.forget(j, r)
	}
	r.State, r.Problem = kept, nil
	return out, m.save(j, r)
}

// ---- data that wait ------------------------------------------------------------

// keptBack installs an application again around the data that were kept.
func (m *Module) keptBack(c *core.Ctx, in NamedIn) (none core.JobInfo, err error) {
	r, err := m.waiting(c, in)
	if err != nil {
		return none, err
	}
	x, err := m.ctr()
	if err != nil {
		return none, err
	}
	l, err := m.all(c)
	if err != nil {
		return none, err
	}
	n, err := x.AppVersion(c, r.Engine, r.Stack)
	if err != nil {
		return none, err
	}
	if err := x.AppFresh(c, r.Engine); err != nil {
		return none, err
	}
	if n > 0 || len(x.AppParts(r.Engine, r.Stack)) > 0 || slices.ContainsFunc(l, func(o *record) bool {
		return o.ID != r.ID && o.State != kept && (o.Name == r.Name || o.Stack == r.Stack)
	}) {
		return none, fault.New(409, "APP-NAME", "Something on this server has the name “"+r.Name+"” now.", "Remove that first. The data wait until then.")
	}
	token := c.Token()
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "store.kept.back", Title: "Bring “" + r.Name + "” back with its data", Object: r.object(), Locks: r.locks()}, func(j *core.Job) (any, error) {
		r, err := m.get(j, r.ID)
		if err != nil {
			return nil, err
		}
		was := *r
		made := false
		// The data are never in danger here: what fails leaves them waiting.
		undo := func(err error) (any, error) {
			if _, derr := x.StackRemove(j, r.Engine, r.Stack, nil); derr != nil && fault.From(derr).Status != 404 {
				m.k.Log.Warn("a program stayed after its data did not come back", "app", r.Name, "err", derr)
			}
			if r.Shown != was.Shown {
				_ = m.dropSecrets(j.Ctx, r, true, false)
			}
			if p, perr := m.prj(); made && perr == nil {
				_, _ = p.EndForApp(j.Ctx, r.Project, token)
			}
			if serr := m.save(j, &was); serr != nil {
				return nil, serr
			}
			return nil, err
		}
		if m.projectName(r.Project) == "" {
			p, err := m.prj()
			if err != nil {
				return nil, err
			}
			o, err := p.ForApp(j.Ctx, r.Name, "# "+r.Name+"\n\nThis project belongs to the application "+r.Entry.Name+" from the App store of NOVA.\n")
			if err != nil {
				return nil, err
			}
			r.Project, r.Made, r.Shown, made = o.ID, true, "", true
		}
		if l, err := m.all(j); err != nil {
			return undo(err)
		} else if r.Port = m.port(l, x); r.Port == 0 {
			return undo(fault.New(409, "APP-PORTS", "No port is free for this application.", "Remove applications that nobody needs."))
		}
		if err := m.show(j.Ctx, r); err != nil {
			return undo(err)
		}
		if err := m.apply(j, r, true); err != nil {
			return undo(err)
		}
		r.State, r.Until, r.Problem = ready, "", nil
		if err := m.save(j, r); err != nil {
			return nil, err
		}
		return m.finished(j, r), nil
	})
}

func (m *Module) waiting(c *core.Ctx, in NamedIn) (*record, error) {
	r, err := m.named(c, in)
	if err == nil && r.State != kept {
		return nil, fault.NotFound()
	}
	return r, err
}

func (m *Module) keptRemove(c *core.Ctx, in NamedIn) (struct{}, error) {
	r, err := m.waiting(c, in)
	if err != nil {
		return struct{}{}, err
	}
	c.Note("data", r.names())
	return struct{}{}, m.dropKept(c, r)
}

func (m *Module) dropKept(c *core.Ctx, r *record) error {
	x, err := m.ctr()
	if err != nil {
		return err
	}
	if err := x.AppDrop(c, r.Engine, r.names()...); err != nil {
		return err
	}
	if err := m.dropSecrets(c, r, false, true); err != nil {
		return err
	}
	return m.forget(c, r)
}

// expire lets go of data whose 30 days are over.
func (m *Module) expire(c *core.Ctx, r *record) {
	if err := m.dropKept(c, r); err != nil {
		m.k.Log.Warn("kept data were not removed", "app", r.Name, "err", err)
		return
	}
	if err := m.k.Audit.System(context.WithoutCancel(c), "store.kept.remove", "APP-04", r.object(), core.Data{"data": r.names(), "why": "time"}); err != nil {
		m.k.Log.Warn("removing kept data was not recorded", "app", r.Name, "err", err)
	}
	m.tell(c, dsk.Note{Cause: "store-expired:" + r.ID, Severity: dsk.Info, Title: "The kept data of “" + r.Name + "” are removed", Body: "Their 30 days are over."})
}

func (m *Module) removeActions() {
	k := m.k
	core.Handle(k, core.Action{Name: "store.remove.look", Feature: "APP-04", Permission: "store.install", Risk: core.View, Fresh: core.No, Timeout: 2 * time.Minute}, m.removeLook)
	core.Handle(k, core.Action{Name: "store.remove", Feature: "APP-04", Timeout: 2 * time.Minute}, m.remove)
	core.Handle(k, core.Action{Name: "store.kept.back", Feature: "APP-04", Risk: core.Change, Fresh: core.No}, m.keptBack)
	core.Handle(k, core.Action{Name: "store.kept.remove", Feature: "APP-04", Timeout: 2 * time.Minute}, m.keptRemove)
}
