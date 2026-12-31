package prj

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/bkp/plans"
	"github.com/nova-desktop/nova/internal/modules/run/follow"
	"github.com/nova-desktop/nova/internal/modules/scr"
	"github.com/nova-desktop/nova/internal/worker/prj"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// forCopies is offered as "bkp.projects".
type forCopies struct{ m *Module }

// detail is what a copy holds of a project besides its files. It is closed
// with the key of the copies like everything else there.
type detail struct {
	Format    int                          `json:"format"`
	Name      string                       `json:"name"`
	Source    string                       `json:"source"`
	Origin    string                       `json:"origin"`
	Language  string                       `json:"language"`
	Framework string                       `json:"framework"`
	Trusted   bool                         `json:"trusted"`
	AutoStart bool                         `json:"autoStart"`
	Decided   bool                         `json:"decided"`
	Parts     []prj.Part                   `json:"parts"`
	Variables map[string]map[string]string `json:"variables"` // by environment
	Secrets   []scr.Carried                `json:"secrets"`
}

var environments = []string{scr.Development, scr.Test, scr.Production}

func forCopy(p *Project) plans.Project {
	return plans.Project{ID: p.ID, Name: p.Name, Dir: p.Dir, Account: p.Account, Person: p.Person}
}

func (s forCopies) All(context.Context) []plans.Project {
	out := []plans.Project{}
	for _, p := range s.m.list(func(*Project) bool { return true }) {
		out = append(out, forCopy(p))
	}
	slices.SortFunc(out, func(a, b plans.Project) int { return strings.Compare(a.Name+a.ID, b.Name+b.ID) })
	return out
}

func (s forCopies) Sees(person *core.Person, id string) bool {
	p := s.m.get(id)
	return p != nil && s.m.sees(person, p)
}

func (s forCopies) Describe(ctx context.Context, id string) (json.RawMessage, error) {
	p := s.m.get(id)
	if p == nil {
		return nil, fault.NotFound()
	}
	d := detail{Format: 1, Name: p.Name, Source: p.Source, Origin: p.Origin, Language: p.Language, Framework: p.Framework, Trusted: p.Trusted, AutoStart: p.AutoStart, Decided: p.Decided, Variables: map[string]map[string]string{}, Secrets: []scr.Carried{}}
	for _, x := range p.Parts {
		d.Parts = append(d.Parts, x.Part)
	}
	for _, e := range environments {
		v, _, err := s.m.plain(ctx, id, e)
		if err != nil {
			return nil, err
		}
		d.Variables[e] = v
	}
	if x, ok := core.Use[*scr.Module](s.m.k, "scr"); ok {
		var err error
		if d.Secrets, err = x.Carry(ctx, id); err != nil {
			return nil, err
		}
	}
	return json.Marshal(d)
}

func parse(raw json.RawMessage) (d detail, err error) {
	if err = json.Unmarshal(raw, &d); err != nil {
		return d, fault.Spec("BKP-07-E2")
	}
	if d.Format > 1 {
		return d, fault.New(409, "BKP-NEWER", "These copies were written by a newer version of NOVA.", "Update NOVA first.")
	}
	return d, nil
}

// Place finds a free name and folder for a project of the person.
func (s forCopies) Place(c *core.Ctx, name string) (string, safefs.Name, error) {
	if name = asName(name); !prj.NameRule.MatchString(name) {
		return "", "", fault.Invalid("name", "Use letters, digits and dashes.")
	}
	room, err := core.Call[prj.Room](c, c.Worker(), "prj.room", prj.PlaceIn{Parent: s.m.parent(c)})
	if err != nil {
		return "", "", err
	}
	for n := 1; n < 100; n++ {
		x := name
		if n > 1 {
			end := fmt.Sprintf("-%d", n)
			x = name[:min(len(name), 63-len(end))] + end
		}
		dir := room.Parent.Join(safefs.Name(x))
		if len(s.m.list(func(p *Project) bool { return p.Name == x && p.Account == c.Person.Account || p.Dir == dir })) > 0 {
			continue
		}
		_, err := core.Call[prj.Folder](c, c.Worker(), "prj.look", prj.DirIn{Dir: dir})
		if err == nil {
			continue
		}
		if fault.From(err).Status != 404 {
			return "", "", err
		}
		return x, dir, nil
	}
	return "", "", fault.New(409, "PRJ-NAME-TAKEN", "All similar names are taken.", "Choose another name.")
}

// Recreate adds the project whose files lie in dir. For names of secrets that
// the project before still has, today's values are taken unless old is set:
// they may have been changed since at the service that issues them.
func (s forCopies) Recreate(c *core.Ctx, before, name string, dir safefs.Name, raw json.RawMessage, old bool) (string, []string, error) {
	m, notes := s.m, []string{}
	d, err := parse(raw)
	if err != nil {
		return "", nil, err
	}
	p := &Project{ID: core.NewID(), Name: name, Dir: dir, Account: c.Person.Account, Person: c.Person.ID, Source: d.Source, Origin: d.Origin, Language: d.Language, Framework: d.Framework,
		State: creating, Missing: "dependencies", Trusted: d.Trusted, Decided: d.Decided, CreatedAt: core.Now(), ActiveAt: core.Now()}
	// It does not start by itself: the project before may be running.
	if err := m.add(c, p, d.Parts); err != nil {
		return "", nil, err
	}
	if q := m.get(before); q != nil && !old {
		if x, ok := core.Use[*scr.Module](m.k, "scr"); ok {
			now, err := x.Carry(c, before)
			if err != nil {
				return p.ID, notes, err
			}
			changed := false
			for i, a := range d.Secrets {
				for _, b := range now {
					if a.Env == b.Env && a.Name == b.Name && a.Value != b.Value {
						d.Secrets[i].Value, d.Secrets[i].Ends, changed = b.Value, b.Ends, true
					}
				}
			}
			if changed {
				notes = append(notes, "secrets-today")
			}
		}
	}
	if err := s.values(c, p.ID, d, true); err != nil {
		return p.ID, notes, err
	}
	miss, err := m.open(c, m.get(p.ID))
	if err != nil {
		miss = "dependencies" // the next start looks again
	}
	state := incomplete
	if miss == "" {
		state = ready
	} else {
		notes = append(notes, "open:"+miss)
	}
	if err := m.become(c, p.ID, state, miss); err != nil {
		return p.ID, notes, err
	}
	follow.Tell(c, "project.created", p.object(), core.Data{"language": p.Language, "framework": p.Framework, "template": "", "folder": p.Dir})
	return p.ID, notes, nil
}

func (s forCopies) values(c *core.Ctx, id string, d detail, secrets bool) error {
	for _, e := range environments {
		now, _, err := s.m.plain(c, id, e)
		if err != nil {
			return err
		}
		set := map[string]*string{}
		for n, v := range d.Variables[e] {
			if x, ok := now[n]; !ok || x != v {
				set[n] = &v
			}
		}
		for n := range now {
			if _, ok := d.Variables[e][n]; !ok {
				set[n] = nil
			}
		}
		if err := s.m.put(c, c.Person.ID, id, e, set); err != nil {
			return err
		}
	}
	x, ok := core.Use[*scr.Module](s.m.k, "scr")
	if !ok {
		return nil
	}
	_, err := x.Bring(c, id, d.Secrets, secrets)
	return err
}

// Stop ends the programs of a project whose folder is about to be exchanged.
func (s forCopies) Stop(c *core.Ctx, id string) error {
	p, err := s.m.own(c, id)
	if err != nil {
		return err
	}
	s.m.calm(c, id)
	if !p.live() {
		return nil
	}
	if err := s.m.halt(c, id, nil); err != nil {
		return err
	}
	if q := s.m.get(id); q != nil && q.live() {
		return fault.New(409, "PRJ-RUNNING", "A program of this project could not be stopped.", "Stop it in the monitor, then try again.")
	}
	return nil
}

// Settle gives a project in place the settings and variables of a copy. Its
// name stays. Secrets are only replaced if old is set; missing ones come back.
func (s forCopies) Settle(c *core.Ctx, id string, raw json.RawMessage, old bool) ([]string, error) {
	m := s.m
	d, err := parse(raw)
	if err != nil {
		return nil, err
	}
	p, err := m.own(c, id)
	if err != nil {
		return nil, err
	}
	if err := m.change(c, func(tx *sql.Tx) error {
		if err := setParts(tx, id, d.Parts); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE prj_projects SET language=?, framework=?, autostart=?, decided=? WHERE id=?`, d.Language, d.Framework, d.AutoStart, d.Decided, id)
		return err
	}); err != nil {
		return nil, err
	}
	if err := s.values(c, id, d, old); err != nil {
		return nil, err
	}
	follow.Tell(c, "project.replaced", p.object(), core.Data{"from": "copy"})
	return s.look(c, id)
}

// look says what stands before the next start: dependencies are never part of
// a copy, because they can be fetched again.
func (s forCopies) look(c *core.Ctx, id string) ([]string, error) {
	miss, err := s.m.open(c, s.m.get(id))
	if err != nil || miss == "" {
		return []string{}, nil //nolint:nilerr // the next start looks again
	}
	return []string{"open:" + miss}, nil
}

// Begin prepares and starts a project within a job.
func (s forCopies) Begin(j *core.Job, id string) (int, error) {
	if _, err := s.m.own(j.Ctx, id); err != nil {
		return 0, err
	}
	if _, err := s.m.prepare(j, id); err != nil {
		return 0, about(err, id)
	}
	p := s.m.get(id)
	if p == nil || len(p.Parts) == 0 {
		return 0, nil
	}
	port, err := s.m.launch(j.Ctx, p, how{say: j.Step, freePorts: true})
	return port, about(err, id)
}
