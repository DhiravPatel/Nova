package scr

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
)

// The guided change of a secret (SCR-04): the new value is stored beside the
// old one, every running program receives it one after another and has to work
// before the next one follows. If one does not, all go back to the old value.
// Each step is recorded, so a person can continue after an interruption.

// States of a change and of its steps.
const (
	running = "running"
	stopped = "stopped" // cut off, a person decides
	failed  = "failed"  // the old value is valid again
	done    = "done"
	waiting = "waiting"
	undone  = "undone" // back at the old value
)

type Step struct {
	Program string `json:"program"`
	Name    string `json:"name"`
	State   string `json:"state"`
	Error   string `json:"error,omitempty"`
}

type Change struct {
	Old   int    `json:"old"`
	New   int    `json:"new"`
	State string `json:"state"`
	At    string `json:"at"`
	Steps []Step `json:"steps"`
}

type RotateIn struct {
	SecretIn
	ValueIn
	// How: "" begins with a new value, continue goes on after an interruption,
	// back returns to the old value.
	How string `json:"how,omitempty"`
}

type Rotated struct {
	Secret string `json:"secret"`
	Change Change `json:"change"`
}

func (m *Module) lastChange(ctx context.Context, id string) (*Change, error) {
	var c Change
	var s string
	err := m.k.DB().QueryRowContext(ctx, `SELECT old,new,state,steps,at FROM scr_changes WHERE secret=?`, id).Scan(&c.Old, &c.New, &c.State, &s, &c.At)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &c, json.Unmarshal([]byte(s), &c.Steps)
}

func (m *Module) save(ctx context.Context, id string, c *Change) error {
	b, err := json.Marshal(c.Steps)
	if err != nil {
		return err
	}
	_, err = m.k.Records.Exec(context.WithoutCancel(ctx), `UPDATE scr_changes SET state=?, steps=? WHERE secret=?`, c.State, string(b), id)
	return err
}

func (m *Module) pick(ctx context.Context, id string, n int) error {
	return m.k.Tx(context.WithoutCancel(ctx), func(tx *sql.Tx) error { return m.choose(tx, id, n) })
}

// affected are the running programs that receive the secret.
func (m *Module) affected(c *core.Ctx, s *Secret) ([]Step, error) {
	steps := []Step{}
	if s.Project == "" || s.Env != Development {
		return steps, nil // releases bring their own way of handing over
	}
	uses, err := m.uses(c, `WHERE project=? AND env=? AND name=? AND kind=?`, s.Project, s.Env, s.Name, part)
	if err != nil {
		return nil, err
	}
	p, err := m.projects()
	if err != nil {
		return nil, err
	}
	for _, g := range p.Programs(s.Project) {
		if g.Running && slices.ContainsFunc(uses, func(u use) bool { return u.target == Every || u.target == g.ID }) {
			steps = append(steps, Step{Program: g.ID, Name: g.Name, State: waiting})
		}
	}
	return steps, nil
}

func (m *Module) rotate(c *core.Ctx, in RotateIn) (core.JobInfo, error) {
	none := core.JobInfo{}
	s, p, err := m.changing(c, in.SecretIn)
	if err != nil {
		return none, err
	}
	if s.Project != "" && !p.Mine {
		return none, fault.New(403, "SCR-OTHER-ACCOUNT", "The programs of this project run as the account “"+p.Account+"”.", "Only people with this account can start them again with a new value.")
	}
	last, err := m.lastChange(c, s.ID)
	if err != nil {
		return none, err
	}
	open := last != nil && last.State != done
	switch in.How {
	case "":
		if open && last.State != failed {
			return none, fault.New(409, "SCR-CHANGING", "This secret is being changed right now.", "Finish that change or go back to the old value first.")
		}
		if in.Generate && (s.Origin != "" || s.Kind == "certificate" || s.Kind == "token") {
			f := fault.Spec("SCR-04-E2").With("origin", s.Origin)
			if s.Origin != "" {
				f.Message = "This value is issued by " + s.Origin + "."
			} else {
				f.Message = "This value is issued by another service."
			}
			f.Next = "Create a new one there, leave the old one valid, and enter the new one here."
			return none, f
		}
		if err := in.fit(s.Kind); err != nil {
			return none, err
		}
		k, err := m.open(c)
		if err != nil {
			return none, err
		}
		steps, err := m.affected(c, s)
		if err != nil {
			return none, err
		}
		last = &Change{Old: s.Version, State: running, Steps: steps, At: core.Now()}
		_, origin, end := recognise(s.Name, in.Value)
		err = m.k.Tx(c, func(tx *sql.Tx) error {
			var old, now string
			if err := tx.QueryRow(`SELECT hex(print) FROM scr_versions WHERE secret=? AND n=?`, s.ID, s.Version).Scan(&old); err != nil {
				return err
			}
			if last.New, err = m.add(tx, k, s.ID, in.Value, c.Person.ID, false); err != nil {
				return err
			}
			if err := tx.QueryRow(`SELECT hex(print) FROM scr_versions WHERE secret=? AND n=?`, s.ID, last.New).Scan(&now); err != nil {
				return err
			}
			if old == now {
				return fault.Invalid("value", "This is the value that is used already.")
			}
			ends := ""
			if !end.IsZero() {
				ends = core.FormatTime(end)
			}
			if _, err := tx.Exec(`UPDATE scr_secrets SET origin=?, ends=? WHERE id=?`, origin, ends, s.ID); err != nil {
				return err
			}
			_, err := tx.Exec(`INSERT INTO scr_changes VALUES (?,?,?,?,'[]',?,?) ON CONFLICT DO UPDATE SET old=excluded.old, new=excluded.new, state=excluded.state, steps=excluded.steps, at=excluded.at, person=excluded.person`,
				s.ID, last.Old, last.New, running, last.At, c.Person.ID)
			return err
		})
		if err != nil {
			return none, err
		}
	case "continue":
		if last == nil || last.State != stopped {
			return none, fault.New(409, "SCR-NO-CHANGE", "There is nothing to continue.", "Look at the secret again.")
		}
	case "back":
		if last == nil || last.State == running || last.State == failed {
			return none, fault.New(409, "SCR-NO-CHANGE", "There is no change to take back.", "Look at the secret again.")
		}
		if _, err := m.value(c, s.ID, last.Old); err != nil {
			return none, err
		}
		steps, err := m.affected(c, s)
		if err != nil {
			return none, err
		}
		for i := range steps {
			steps[i].State = done
		}
		last.Steps = steps
	default:
		return none, fault.Invalid("how", "Begin, continue or go back.")
	}
	c.Note("programs", len(last.Steps))
	c.Note("how", in.How)
	last.State = running
	if err := m.save(c, s.ID, last); err != nil {
		return none, err
	}
	locks := []string{"secret:" + s.ID}
	if s.Project != "" {
		locks = append(locks, "project:"+s.Project)
	}
	title := "Change “" + s.Name + "”"
	if in.How == "back" {
		title = "Return “" + s.Name + "” to the old value"
	}
	info, err := m.k.Jobs.Start(c, core.JobSpec{Kind: "secrets.rotate", Title: title, Object: s.object(), Locks: locks}, func(j *core.Job) (any, error) {
		if in.How == "back" {
			return m.goBack(j, s, last, nil)
		}
		return m.carryOut(j, s, last)
	})
	if err != nil {
		last.State = stopped
		_ = m.save(c, s.ID, last)
	}
	return info, err
}

func (m *Module) carryOut(j *core.Job, s *Secret, ch *Change) (any, error) {
	pr, err := m.projects()
	if err != nil && len(ch.Steps) > 0 {
		return nil, err
	}
	if err := m.pick(j, s.ID, ch.New); err != nil {
		return nil, err
	}
	for i := range ch.Steps {
		x := &ch.Steps[i]
		if x.State == done {
			continue
		}
		j.Step("Starting " + x.Name + " with the new value")
		j.Progress(int64(i), int64(len(ch.Steps)), "steps")
		err := pr.Restart(j.Ctx, s.Project, x.Program)
		if err != nil {
			x.State, x.Error = failed, fault.From(err).Message
			f := fault.Spec("SCR-04-E1").With("program", x.Program).With("cause", fault.From(err).Code)
			f.Message = "“" + x.Name + "” does not work with the new value. " + x.Error
			f.Next = "The old value is valid again. Correct the cause, then change it again."
			return m.goBack(j, s, ch, f)
		}
		x.State = done
		if err := m.save(j, s.ID, ch); err != nil {
			return nil, err
		}
	}
	j.Progress(int64(len(ch.Steps)), int64(len(ch.Steps)), "steps")
	ch.State = done
	if err := m.save(j, s.ID, ch); err != nil {
		return nil, err
	}
	names := []string{}
	for _, x := range ch.Steps {
		names = append(names, x.Program)
	}
	m.tell(j.Ctx, "secret.rotated", s.object(), core.Data{"uses": names, "result": "changed"})
	return Rotated{s.ID, *ch}, nil
}

// goBack makes the old value the present one and starts again what already had
// the new one.
func (m *Module) goBack(j *core.Job, s *Secret, ch *Change, cause *fault.Fault) (any, error) {
	if err := m.pick(j, s.ID, ch.Old); err != nil {
		return nil, err
	}
	var bad []string
	if pr, err := m.projects(); err == nil {
		for i := len(ch.Steps) - 1; i >= 0; i-- {
			x := &ch.Steps[i]
			if x.State == waiting {
				continue
			}
			j.Step("Starting " + x.Name + " with the old value")
			if err := pr.Restart(j.Ctx, s.Project, x.Program); err != nil {
				bad = append(bad, x.Name)
				x.Error = fault.From(err).Message
				continue
			}
			if x.State == done {
				x.State = undone
			}
		}
	}
	ch.State = failed
	if err := m.save(j, s.ID, ch); err != nil {
		return nil, err
	}
	m.tell(j.Ctx, "secret.rotated", s.object(), core.Data{"uses": len(ch.Steps), "result": "returned"})
	if cause != nil {
		if len(bad) > 0 {
			cause.Next = "The old value is valid again, but not every program works with it either. Look at their logs."
			return nil, cause.With("notStarted", bad)
		}
		return nil, cause
	}
	if len(bad) > 0 {
		return nil, fault.New(409, "SCR-BACK", "The old value is valid again, but “"+bad[0]+"” does not start.", "Look at its log.").With("notStarted", bad)
	}
	return Rotated{s.ID, *ch}, nil
}
