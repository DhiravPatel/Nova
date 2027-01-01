package edt

import (
	"context"
	"database/sql"
	"errors"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/run"
)

// The editor works in a folder. If it belongs to a project, the project
// decides whether its files may run something; for every other folder each
// person decides for themselves (EDT-R3).

type PathIn struct {
	Path Name `json:"path"`
}

func (in PathIn) Object() core.Object { return file(in.Path) }

// Place is a folder with what the editor may do in it.
type Place struct {
	Path Name `json:"path"`
	// Project is the project around the folder, if there is one.
	Project string `json:"project,omitempty"`
	Name    string `json:"name,omitempty"`
	// Root is its folder.
	Root    Name `json:"root,omitempty"`
	Trusted bool `json:"trusted"`
	// Never: this server allows no helpers for folders outside of projects.
	Never bool `json:"never,omitempty"`
	// Start is the choice of the person for helpers here: "", always or never.
	Start string `json:"start,omitempty"`

	project *run.Project
}

func (m *module) projects() (run.Projects, bool) { return core.Use[run.Projects](m.k, "run.projects") }

// around finds the project that a path belongs to.
func (m *module) around(c *core.Ctx, p Name) *run.Project {
	at, ok := core.Use[interface {
		Of(path string) (core.Object, bool)
	}](m.k, "prj.where")
	l, ok2 := m.projects()
	if !ok || !ok2 {
		return nil
	}
	o, ok := at.Of(string(p))
	if !ok {
		return nil
	}
	x, err := l.ProjectOf(c, o.ID, false)
	if err != nil {
		return nil // it belongs to somebody else
	}
	return &x
}

func (m *module) place(c *core.Ctx, p Name) (Place, error) {
	out := Place{Path: p}
	if p.CheckPath() != nil {
		return out, fault.Invalid("path", "This path is not valid.")
	}
	if x := m.around(c, p); x != nil {
		out.Project, out.Name, out.Root, out.Trusted, out.project = x.ID, x.Name, x.Dir, x.Trusted, x
	}
	trusted, start := false, ""
	err := m.k.DB().QueryRowContext(c, `SELECT trusted, start FROM edt_places WHERE person=? AND path=?`, c.Person.ID, p.Wire()).Scan(&trusted, &start)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return out, err
	}
	out.Start = start
	if out.project == nil {
		out.Never = m.k.Settings.String(setTrust) == "never"
		out.Trusted = trusted && !out.Never
	}
	return out, nil
}

// trusted returns the place only if its files may run something.
func (m *module) trusted(c *core.Ctx, p Name) (Place, error) {
	x, err := m.place(c, p)
	if err == nil && !x.Trusted {
		f := fault.New(403, "EDT-NOT-TRUSTED", "This folder is not trusted, so nothing of it is run.", "Trust it first if you know where it comes from.").With("path", p.Wire())
		if x.Project != "" {
			f = f.With("project", x.Project)
		}
		err = f
	}
	return x, err
}

// bins are the folders with the language versions of a project.
func (m *module) bins(c *core.Ctx, x Place) []string {
	if x.project == nil {
		return nil
	}
	r, ok := core.Use[interface {
		Bins(c *core.Ctx, p run.Project) []string
	}](m.k, "run")
	if !ok {
		return nil
	}
	return r.Bins(c, *x.project)
}

type TrustIn struct {
	Path    Name `json:"path"`
	Trusted bool `json:"trusted"`
}

func (in TrustIn) Object() core.Object { return file(in.Path) }

type StartChoice struct {
	Path Name `json:"path"`
	// Start: "" as the setting says, always or never.
	Start string `json:"start"`
}

func (in StartChoice) Object() core.Object { return file(in.Path) }

func (m *module) keep(c *core.Ctx, p Name, column string, v any) error {
	q := `INSERT INTO edt_places(person, path, trusted, start, at) VALUES (?,?,?,?,?) ON CONFLICT DO UPDATE SET trusted=excluded.trusted, at=excluded.at`
	trusted, start := any(0), any("")
	if column == "start" {
		q, start = `INSERT INTO edt_places(person, path, trusted, start, at) VALUES (?,?,?,?,?) ON CONFLICT DO UPDATE SET start=excluded.start, at=excluded.at`, v
	} else {
		trusted = v
	}
	_, err := m.k.Records.Exec(context.WithoutCancel(c), q, c.Person.ID, p.Wire(), trusted, start, core.Now())
	return err
}

func (m *module) registerPlaces() {
	core.Handle(m.k, core.Action{Name: "editor.place", Feature: "EDT-01", Permission: "files.read", Risk: core.View}, func(c *core.Ctx, in PathIn) (Place, error) { return m.place(c, in.Path) })
	core.Handle(m.k, core.Action{Name: "editor.trust", Feature: "EDT-06", Permission: "editor.helpers", Risk: core.Change}, func(c *core.Ctx, in TrustIn) (Place, error) {
		x, err := m.place(c, in.Path)
		switch {
		case err != nil:
			return x, err
		case x.project != nil:
			return x, fault.New(409, "EDT-IN-PROJECT", "This folder belongs to the project “"+x.Name+"”.", "Decide about trust in the project.").With("project", x.Project)
		case in.Trusted && x.Never:
			return x, fault.New(403, "EDT-TRUST-NEVER", "On this server only projects can be trusted.", "Import the folder as a project, or change this in the settings.")
		}
		c.Note("trusted", in.Trusted)
		if _, err := core.Call[struct{}](c, c.Worker(), "edit.folder", PathIn{in.Path}); err != nil {
			return x, err
		}
		if err := m.keep(c, in.Path, "trusted", in.Trusted); err != nil {
			return x, err
		}
		return m.place(c, in.Path)
	})
	core.Handle(m.k, core.Action{Name: "editor.helper.choose", Feature: "EDT-06", Permission: "editor.helpers", Risk: core.Change, Quiet: true}, func(c *core.Ctx, in StartChoice) (Place, error) {
		if in.Start != "" && in.Start != "always" && in.Start != "never" {
			return Place{}, fault.Invalid("start", "Choose always, never or nothing.")
		}
		if _, err := m.place(c, in.Path); err != nil {
			return Place{}, err
		}
		if err := m.keep(c, in.Path, "start", in.Start); err != nil {
			return Place{}, err
		}
		return m.place(c, in.Path)
	})
}
