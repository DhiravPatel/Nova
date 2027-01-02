package prj

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/run/follow"
	"github.com/nova-desktop/nova/internal/worker/prj"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Plan is everything a person should know before deleting.
type Plan struct {
	Project string `json:"project"`
	Name    string `json:"name"`
	// Entry: what is always removed.
	Parts []string `json:"parts"` // programs that are stopped
	Ports []int    `json:"ports"` // reservations that are released
	// Addresses that lead to it. They are disconnected.
	Addresses []string `json:"addresses,omitempty"`
	// Folder can be removed too, if CanFolder.
	Folder    safefs.Name `json:"folder"`
	CanFolder bool        `json:"canFolder"`
	Why       string      `json:"why,omitempty"` // shared, foreign, mounts, account
	With      []string    `json:"with"`          // names of projects that also use the folder
	Bytes     int64       `json:"bytes"`
	Files     int64       `json:"files"`
	Newest    *time.Time  `json:"newest,omitempty"`
	Partial   bool        `json:"partial"`
	Git       *PlanGit    `json:"git,omitempty"`
}

// PlanGit is work that may exist nowhere else.
type PlanGit struct {
	Known   bool `json:"known"`   // false: git could not say it
	Host    bool `json:"host"`    // there is a code host at all
	Unsent  int  `json:"unsent"`  // commits
	Changed int  `json:"changed"` // files without a commit
}

func (m *Module) plan(c *core.Ctx, p *Project) Plan {
	out := Plan{Project: p.ID, Name: p.Name, Parts: []string{}, Ports: []int{}, Folder: p.Dir, With: []string{}, Addresses: m.addresses(p.ID, "")}
	for _, x := range p.Parts {
		if x.Now != nil && x.Now.Running() {
			out.Parts = append(out.Parts, x.Name)
		}
		if x.Number > 0 {
			out.Ports = append(out.Ports, x.Number)
		}
	}
	for _, q := range m.list(func(q *Project) bool { return q.ID != p.ID }) {
		a, b := string(p.Dir)+"/", string(q.Dir)+"/"
		if strings.HasPrefix(a, b) || strings.HasPrefix(b, a) {
			// Only a project inside is lost with this folder.
			if !strings.HasPrefix(b, a) {
				continue
			}
			n := "another project"
			if m.sees(c.Person, q) {
				n = q.Name
			}
			out.With = append(out.With, n)
		}
	}
	if c.Person.Account != p.Account {
		out.Why = "account"
		return out
	}
	w, err := core.Call[prj.Weight](c, c.Worker(), "prj.weigh", prj.DirIn{Dir: p.Dir})
	if err != nil {
		out.Why = "gone"
		if f := fault.From(err); f.Status != 404 {
			out.Why = "unknown"
		}
		return out
	}
	out.Bytes, out.Files, out.Partial = w.Bytes, w.Files, w.Partial
	if !w.Newest.IsZero() {
		out.Newest = &w.Newest
	}
	switch {
	case len(out.With) > 0:
		out.Why = "shared"
	case w.Foreign > 0 || p.ReadOnly:
		out.Why = "foreign"
	case w.Mounts > 0:
		out.Why = "mounts"
	default:
		out.CanFolder = true
	}
	if g, ok := m.gits(); ok {
		if f, err := core.Call[prj.Folder](c, c.Worker(), "prj.look", prj.DirIn{Dir: p.Dir}); err == nil && f.Repo {
			s, err := g.State(c, p.Dir, p.Trusted)
			out.Git = &PlanGit{Known: err == nil, Host: s.Remote != "", Unsent: s.Unsent, Changed: s.Total}
		}
	}
	return out
}

// DeleteIn removes the entry and, if chosen, the folder.
type DeleteIn struct {
	Project string `json:"project"`
	Name    string `json:"name"`
	Folder  bool   `json:"folder,omitempty"`
}

func (in DeleteIn) Object() core.Object { return NamedIn{Project: in.Project, Name: in.Name}.Object() }

// Item is one thing that went or stayed.
type Item struct {
	Kind  string `json:"kind"` // entry, programs, ports, folder
	Name  string `json:"name,omitempty"`
	Bytes int64  `json:"bytes,omitempty"`
	// Error says why it stayed.
	Error *fault.Fault `json:"error,omitempty"`
}

type Gone struct {
	Removed []Item `json:"removed"`
	Stayed  []Item `json:"stayed"`
	// Undo takes the folder out of the trash (files.undo).
	Undo string `json:"undo,omitempty"`
}

func (m *Module) remove(c *core.Ctx, in DeleteIn) (core.JobInfo, error) {
	p, err := m.named(c, NamedIn{Project: in.Project, Name: in.Name})
	if err != nil {
		return core.JobInfo{}, err
	}
	c.Note("folder", in.Folder)
	m.calm(c, p.ID)
	token := c.Token()
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "projects.delete", Title: "Delete “" + p.Name + "”", Object: p.object(), CanStop: true, StopEffect: "What is not removed yet stays.", Locks: []string{"project:" + p.ID}}, func(j *core.Job) (any, error) {
		// The programs run under the account of the project, which may be the
		// one of somebody else.
		owner := j.Ctx
		if j.Person.Account != p.Account {
			var err error
			if owner, err = m.k.ForPerson(j.Ctx, p.Person, "projects.delete", "PRJ-12"); err != nil {
				return nil, err
			}
		}
		j.Step("Stopping its programs")
		out, err := m.away(j.Ctx, owner, p, in.Folder, token)
		if err != nil {
			return nil, err
		}
		_ = j.Record("done", core.Data{"removed": out.Removed, "stayed": out.Stayed})
		return out, nil
	})
}

// away removes a project in the right order: programs, reservations, folder,
// entry. What cannot go is named and does not stop the rest.
func (m *Module) away(c, owner *core.Ctx, p *Project, folder bool, token string) (Gone, error) {
	out := Gone{Removed: []Item{}, Stayed: []Item{}}
	if p.live() {
		if err := m.halt(owner, p.ID, nil); err != nil {
			return out, err
		}
		if q := m.get(p.ID); q != nil && q.live() {
			return out, fault.New(409, "PRJ-RUNNING", "A program of this project could not be stopped.", "Stop it in the monitor, then try again.")
		}
		out.Removed = append(out.Removed, Item{Kind: "programs", Name: strings.Join(p.names(nil), ", ")})
	}
	plan := m.plan(c, p)
	if err := c.Err(); err != nil {
		return out, err
	}
	what := Item{Kind: "folder", Name: p.Dir.Display(), Bytes: plan.Bytes}
	switch {
	case !folder:
		out.Stayed = append(out.Stayed, what)
	case !plan.CanFolder:
		if what.Error = whyNot(plan, p); plan.Why != "gone" {
			out.Stayed = append(out.Stayed, what)
		}
	default:
		raw, _ := json.Marshal(map[string]any{"paths": []safefs.Name{p.Dir}})
		res, err := m.k.Do(c, core.Wish{Token: token, Action: "files.trash", Input: raw, Meta: c.Meta})
		if err != nil {
			what.Error = fault.From(err)
			out.Stayed = append(out.Stayed, what)
			break
		}
		var t struct {
			Left []json.RawMessage `json:"left"`
			Undo string            `json:"undo"`
		}
		b, _ := json.Marshal(res)
		_ = json.Unmarshal(b, &t)
		if len(t.Left) > 0 {
			what.Error = fault.Spec("PRJ-12-E2")
			out.Stayed = append(out.Stayed, what)
			break
		}
		out.Undo = t.Undo
		out.Removed = append(out.Removed, what)
	}
	names := []string{}
	if len(plan.Ports) > 0 {
		out.Removed = append(out.Removed, Item{Kind: "ports"})
	}
	for _, x := range out.Removed {
		names = append(names, x.Kind)
	}
	if _, err := core.Call[struct{}](owner, owner.Worker(), "prj.forget", prj.PartIn{Project: p.ID}); err != nil {
		m.k.Log.Warn("the logs of a project stayed", "project", p.ID, "err", err)
	}
	if err := m.erase(c, p, append(names, "entry")); err != nil {
		return out, err
	}
	out.Removed = append(out.Removed, Item{Kind: "entry", Name: p.Name})
	return out, nil
}

func whyNot(plan Plan, p *Project) *fault.Fault {
	switch plan.Why {
	case "shared":
		f := fault.Spec("PRJ-12-E1").With("with", plan.With)
		f.Message = "This folder is also used by “" + strings.Join(plan.With, "”, “") + "”."
		return f
	case "account":
		return otherAccount(p)
	case "mounts":
		return fault.New(409, "PRJ-MOUNT", "Another disk is mounted inside of this folder.", "Detach it first, then move the folder to the trash.")
	case "unknown":
		return fault.New(409, "PRJ-UNREADABLE", "The folder could not be read completely.", "Look at it in the files.")
	}
	return fault.Spec("PRJ-12-E2")
}

// erase removes the record. Others learn it from the event.
func (m *Module) erase(c *core.Ctx, p *Project, parts []string) error {
	err := m.change(c, func(tx *sql.Tx) error {
		// Said explicitly, so that it does not depend on foreign keys.
		return errors.Join(drop(tx, "prj_ready", "project", p.ID), drop(tx, "prj_ready_before", "project", p.ID), drop(tx, "prj_rest", "project", p.ID), drop(tx, "prj_ports", "project", p.ID), drop(tx, "prj_parts", "project", p.ID), drop(tx, "prj_projects", "id", p.ID))
	})
	if err != nil {
		return err
	}
	if parts == nil {
		parts = []string{"entry"}
		_, _ = core.Call[struct{}](c.With(context.WithoutCancel(c)), c.Worker(), "prj.forget", prj.PartIn{Project: p.ID})
	}
	follow.Tell(c, "project.deleted", p.object(), core.Data{"removed": parts})
	if p.Person != c.Person.ID {
		m.k.EmitTo(p.Person, "project.deleted", p.object(), core.Data{"removed": parts, "by": c.Person.Name})
	}
	return nil
}

func drop(tx *sql.Tx, table, column, id string) error {
	// table and column are constants of this file.
	_, err := tx.Exec("DELETE FROM "+table+" WHERE "+column+"=?", id) //nolint:gosec // see above
	return err
}
