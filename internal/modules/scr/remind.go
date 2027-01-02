package scr

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/redact"
	work "github.com/nova-desktop/nova/internal/worker/scr"
)

// reminders are the days before the end on which a person is told.
var reminders = []int{30, 7, 1}

func note(s *Secret, severity, title, body string) dsk.Note {
	return dsk.Note{Kind: dsk.KindNews, Module: "SCR", Severity: severity, Need: "secrets.read", Object: s.object(),
		Project: dsk.Project{ID: s.Project, Name: s.ProjectName}, Title: title, Body: body}
}

// tellOwner says that somebody has looked. It is a fact and not an accusation.
func (m *Module) tellOwner(c *core.Ctx, s *Secret, p Place, by *core.Person, reason string) {
	d, ok := core.Use[*dsk.Desk](m.k, "desk")
	to := m.owner(c, s, p)
	if !ok || to == "" || to == by.ID {
		return
	}
	s.ProjectName = p.Name
	n := note(s, dsk.Info, by.Name+" has looked at the secret “"+s.Name+"”.", reason)
	if err := d.Tell(context.WithoutCancel(c), to, n); err != nil {
		m.k.Log.Warn("the owner of a secret was not told", "err", err)
	}
}

// owner is who hears about a secret: its owner, or the person of the project
// if the owner has left. Empty: both are gone, and the members are asked.
func (m *Module) owner(ctx context.Context, s *Secret, p Place) string {
	for _, id := range []string{s.Owner, p.Person} {
		if id == "" {
			continue
		}
		if o, err := m.k.IDs.Person(ctx, id); err == nil && o.State == "active" {
			return id
		}
	}
	return ""
}

// daily reminds of ends, searches for copies once a week and removes files
// whose time is over. It is called every hour, because a server may sleep.
func (m *Module) daily(ctx context.Context) {
	if !m.busy.TryLock() {
		return
	}
	defer m.busy.Unlock()
	if err := m.remind(ctx); err != nil && ctx.Err() == nil {
		m.k.Log.Error("reminders of secrets failed", "err", err)
	}
	if err := m.weekly(ctx); err != nil && ctx.Err() == nil {
		m.k.Log.Warn("the search for copies of secrets failed", "err", err)
	}
	if err := m.tidy(ctx); err != nil && ctx.Err() == nil {
		m.k.Log.Warn("kept environment files were not removed", "err", err)
	}
}

func (m *Module) remind(ctx context.Context) error {
	l, err := m.query(ctx, `WHERE s.ends<>'' AND s.off=0`)
	if err != nil {
		return err
	}
	now := m.now()
	sys := m.k.System(ctx, "secrets.remind", "SCR-08")
	pr, _ := m.projects()
	for _, s := range l {
		left, ok := daysLeft(s.Ends, now)
		if !ok || s.quiet != "" && now.Before(core.ParseTime(s.quiet)) {
			continue
		}
		over := !now.Before(core.ParseTime(s.Ends))
		// step is the reminder that is due: 1 to 3 before the end, 4 after it.
		step := 0
		for i, d := range reminders {
			if left <= d {
				step = i + 1
			}
		}
		if over {
			step = len(reminders) + 1
		}
		if step <= s.told {
			continue
		}
		var p Place
		if pr != nil && s.Project != "" {
			if p, err = pr.Place(sys, s.Project); err != nil {
				continue
			}
		}
		s.ProjectName = p.Name
		uses, err := m.uses(ctx, `WHERE project=? AND env=? AND name=?`, s.Project, s.Env, s.Name)
		if err != nil {
			return err
		}
		names := []string{}
		for _, u := range uses {
			names = append(names, u.target)
		}
		sev, title := dsk.Info, fmt.Sprintf("“%s” ends in %d days.", s.Name, left)
		switch {
		case over:
			sev, title = dsk.Error, "“"+s.Name+"” has run out."
		case left == 0:
			sev, title = dsk.Warning, "“"+s.Name+"” ends before the next working day."
		case left == 1:
			sev, title = dsk.Warning, "“"+s.Name+"” ends tomorrow."
		case left <= 7:
			sev = dsk.Warning
		}
		body := "Change it before programs fail."
		if over {
			body = "Programs that use it fail or will fail soon. Change it now."
		}
		if d, ok := core.Use[*dsk.Desk](m.k, "desk"); ok {
			n := note(s, sev, title, body)
			n.Cause = "scr.ends:" + s.ID
			if to := m.owner(ctx, s, p); to != "" {
				err = d.Tell(ctx, to, n)
			} else if s.Project != "" && p.ID != "" {
				// The owner has left, and so has the person of the project: whoever
				// may see the secrets of this project is asked.
				err = d.TellAll(ctx, n)
			} else {
				n.Need = whole
				err = d.TellAll(ctx, n)
			}
			if err != nil {
				return err
			}
		}
		to := m.owner(ctx, s, p)
		data := core.Data{"ends": s.Ends, "left": left, "uses": names, "env": s.Env}
		if to != "" {
			m.k.EmitTo(to, "secret.expiring", s.object(), data)
		} else {
			m.k.Emit("secret.expiring", s.object(), data)
		}
		if _, err := m.k.Records.Exec(ctx, `UPDATE scr_secrets SET told=? WHERE id=?`, step, s.ID); err != nil {
			return err
		}
	}
	return nil
}

// weekly searches the project folders, one project in each hour, as the person
// to whom the project belongs.
func (m *Module) weekly(ctx context.Context) error {
	pr, err := m.projects()
	if err != nil {
		return nil //nolint:nilerr // without projects there is nothing to search
	}
	var id string
	before := core.FormatTime(m.now().Add(-7 * 24 * time.Hour))
	err = m.k.DB().QueryRowContext(ctx, `SELECT DISTINCT s.project FROM scr_secrets s LEFT JOIN scr_searches f ON f.project=s.project WHERE s.project<>'' AND coalesce(f.at,'')<? ORDER BY coalesce(f.at,'') LIMIT 1`, before).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	// Written first, so that a project that cannot be searched does not stand
	// in the way of the others.
	if err := m.searched(ctx, id, false); err != nil {
		return err
	}
	p, err := pr.Place(m.k.System(ctx, "secrets.search", "SCR-07"), id)
	if err != nil {
		return err
	}
	c, err := m.k.ForPerson(ctx, p.Person, "secrets.search", "SCR-07")
	if err != nil {
		return err
	}
	_, err = m.find(c, p)
	return err
}

func (m *Module) searched(ctx context.Context, project string, complete bool) error {
	_, err := m.k.Records.Exec(ctx, `INSERT INTO scr_searches VALUES (?,?,?) ON CONFLICT DO UPDATE SET at=excluded.at, whole=excluded.whole`, project, core.FormatTime(m.now()), complete)
	return err
}

type SearchIn struct {
	Project string `json:"project"`
}

func (in SearchIn) Object() core.Object {
	return core.Object{Kind: "project", ID: in.Project, Project: in.Project}
}

type SearchOut struct {
	Found int  `json:"found"` // secrets with a copy
	Files int  `json:"files"`
	Whole bool `json:"whole"`
}

func (m *Module) search(c *core.Ctx, in SearchIn) (SearchOut, error) {
	p, err := m.mine(c, in.Project)
	if err != nil {
		return SearchOut{}, err
	}
	return m.find(c, p)
}

// mine is reach for everything that touches files.
func (m *Module) mine(c *core.Ctx, project string) (Place, error) {
	if project == "" {
		return Place{}, fault.Invalid("project", "Choose a project.")
	}
	p, err := m.reach(c, project)
	if err == nil && !p.Mine {
		err = fault.New(403, "SCR-OTHER-ACCOUNT", "The files of this project belong to the account “"+p.Account+"”.", "Only people with this account can read them.")
	}
	return p, err
}

// find looks for the values of a project in its files. The worker receives
// fingerprints and never a value.
func (m *Module) find(c *core.Ctx, p Place) (SearchOut, error) {
	l, err := m.query(c, `WHERE s.project=?`, p.ID)
	if err != nil {
		return SearchOut{}, err
	}
	prints := redact.NewPrints()
	twins := map[string][]*Secret{} // several secrets may have one value
	first := map[string]string{}
	for _, s := range l {
		v, err := m.value(c, s.ID, s.Version)
		if err != nil {
			return SearchOut{}, err
		}
		if first[v] == "" {
			first[v] = s.ID
			prints.Add(s.ID, v)
		}
		twins[first[v]] = append(twins[first[v]], s)
	}
	out, err := core.Call[work.FindOut](c, c.Worker(), "scr.find", work.FindIn{Dir: p.Dir, Prints: *prints})
	if err != nil {
		return SearchOut{}, err
	}
	found := map[string]bool{}
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM scr_copies WHERE secret IN (SELECT id FROM scr_secrets WHERE project=?)`, p.ID); err != nil {
			return err
		}
		for _, x := range out.Copies {
			if len(x.File) > 4096 {
				continue
			}
			for _, s := range twins[x.Kind] {
				found[s.ID] = true
				// The value may have been replaced while the files were read.
				if _, err := tx.Exec(`INSERT INTO scr_copies SELECT id,?,? FROM scr_secrets WHERE id=? AND version=? ON CONFLICT DO NOTHING`, x.File, x.Line, s.ID, s.Version); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return SearchOut{}, err
	}
	return SearchOut{len(found), out.Files, out.Whole}, m.searched(c, p.ID, out.Whole)
}
