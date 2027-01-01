package alr

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dsk"
)

// idle is how long somebody may have taken a critical alert without a sign
// of work until they are asked (ALR-05).
const idle = 30 * time.Minute

func (m *Module) respondActions() {
	act := func(name string) core.Action {
		return core.Action{Name: name, Feature: "ALR-05", Permission: "alerts.respond", Risk: core.Change}
	}
	core.Handle(m.k, act("alerts.take"), func(c *core.Ctx, in alertRef) (*Alert, error) {
		return m.respond(c, in.ID, func(a *Alert) error {
			if a.State == Taken {
				if a.ByID == c.Person.ID {
					return nil
				}
				h := fault.Spec("ALR-05-E1").WithStatus(409).With("by", a.By).With("join", true)
				h.Message = fmt.Sprintf("%s took this %s ago.", a.By, lasted(m.now().Sub(core.ParseTime(a.TakenAt))))
				return h
			}
			a.By, a.ByID, a.TakenAt, a.Reminded, a.Until = c.Person.Name, c.Person.ID, core.FormatTime(m.now()), "", ""
			if a.State == Postponed {
				if err := m.change(c, a, Open, c.Person.Name, ""); err != nil {
					return err
				}
			}
			if err := m.change(c, a, Taken, c.Person.Name, ""); err != nil {
				return err
			}
			c.Emit("alert.acknowledged", core.Data{"note": a.Note})
			told := a.Told
			m.tell(c, a, "taken") // all recipients learn who takes care
			a.Told = told
			return nil
		})
	})
	core.Handle(m.k, act("alerts.join"), func(c *core.Ctx, in alertRef) (*Alert, error) {
		return m.respond(c, in.ID, func(a *Alert) error {
			if a.State != Taken {
				return fault.New(409, "ALR-STATE", "Nobody takes care of this alert at the moment.", "Take it yourself.")
			}
			if a.ByID == c.Person.ID || slices.Contains(a.With, c.Person.Name) {
				return nil
			}
			a.With = append(slices.Clone(a.With), c.Person.Name)
			a.Reminded = core.FormatTime(m.now())
			m.save(c, a)
			m.write(c, a, a.State, a.State, c.Person.Name, "Helps.")
			m.changed()
			return nil
		})
	})
	// The way back: "Give it back" for a taken one, the end of the silence for a
	// postponed one.
	core.Handle(m.k, act("alerts.give-back"), func(c *core.Ctx, in alertRef) (*Alert, error) {
		return m.respond(c, in.ID, func(a *Alert) error {
			if a.State != Taken && a.State != Postponed {
				return fault.New(409, "ALR-STATE", "Nobody has taken or postponed this alert.", "Look at its present state.")
			}
			was := a.State
			a.Until = ""
			a.free()
			if err := m.change(c, a, Open, c.Person.Name, "Given back."); err != nil {
				return err
			}
			if was == Taken {
				m.tell(c, a, "again")
			} else { // the same as before postponing; nobody has to hear of it
				m.save(c, a)
			}
			return nil
		})
	})
	core.Handle(m.k, act("alerts.postpone"), func(c *core.Ctx, in struct {
		ID      string `json:"id"`
		Minutes int    `json:"minutes"`
	}) (*Alert, error) {
		if in.Minutes < 15 || in.Minutes > 7*24*60 {
			return nil, fault.Invalid("minutes", "Choose a time between 15 minutes and 7 days.")
		}
		return m.respond(c, in.ID, func(a *Alert) error {
			if a.State == Taken { // whoever took it may also lay it aside
				a.free()
				if err := m.change(c, a, Open, c.Person.Name, "Given back."); err != nil {
					return err
				}
			}
			a.Until, a.postponedA = core.FormatTime(m.now().Add(time.Duration(in.Minutes)*time.Minute)), a.Value
			c.Note("minutes", in.Minutes)
			return m.change(c, a, Postponed, c.Person.Name, "")
		})
	})
	core.Handle(m.k, act("alerts.note"), func(c *core.Ctx, in struct {
		ID   string `json:"id"`
		Note string `json:"note"`
	}) (*Alert, error) {
		in.Note = strings.TrimSpace(in.Note)
		if n := utf8.RuneCountInString(in.Note); n == 0 || n > 2000 {
			return nil, fault.Invalid("note", "Write between 1 and 2,000 characters.")
		}
		return m.respond(c, in.ID, func(a *Alert) error {
			if a.active() {
				a.Reminded = core.FormatTime(m.now())
			}
			a.Note = in.Note
			m.save(c, a)
			m.write(c, a, a.State, a.State, c.Person.Name, in.Note)
			c.Note("note", in.Note)
			m.changed()
			return nil
		})
	})
	core.Handle(m.k, act("alerts.close"), func(c *core.Ctx, in struct {
		ID   string `json:"id"`
		Note string `json:"note"`
	}) (*Alert, error) {
		in.Note = strings.TrimSpace(in.Note)
		if utf8.RuneCountInString(in.Note) > 2000 {
			return nil, fault.Invalid("note", "Write at most 2,000 characters.")
		}
		return m.respond(c, in.ID, func(a *Alert) error {
			left := a.active()
			if left && in.Note == "" {
				return fault.New(422, "ALR-REASON", "The cause is still there. Say why this alert may be closed anyway.", "Others read your reason. NOVA is silent until the cause is gone or becomes worse.").With("field", "note")
			}
			now := core.FormatTime(m.now())
			if left {
				// The life cycle leads through the other states; all of this is one
				// decision of one person.
				if a.State == Postponed {
					a.Until = ""
					if err := m.change(c, a, Open, c.Person.Name, ""); err != nil {
						return err
					}
				}
				a.postponedA, a.CauseLeft = a.Value, true
				if err := m.change(c, a, Resolved, c.Person.Name, "Closed although the cause is still there."); err != nil {
					return err
				}
			}
			if in.Note != "" {
				a.Note = in.Note
			}
			a.Closed = now
			c.Note("note", in.Note)
			c.Note("causeLeft", left)
			if err := m.change(c, a, Closed, c.Person.Name, in.Note); err != nil {
				return err
			}
			if left {
				m.tell(c, a, "closed")
			}
			return nil
		})
	})
	core.Handle(m.k, act("alerts.step"), m.tookStep)
}

// remindTaker asks the person who took a critical alert and has done nothing
// that NOVA can see.
func (m *Module) remindTaker(ctx context.Context, now time.Time) {
	for _, a := range m.live {
		if a.State != Taken || a.Severity != Critical || a.ByID == "" {
			continue
		}
		since := core.ParseTime(a.TakenAt)
		if t := core.ParseTime(a.Reminded); t.After(since) {
			since = t
		}
		if now.Sub(since) < idle {
			continue
		}
		a.Reminded = core.FormatTime(now)
		m.save(ctx, a)
		d, ok := deskOf(m.k)
		if !ok {
			continue
		}
		who := a.ByID
		n := dsk.Note{Cause: "alr.idle:" + a.ID, Need: "alerts.read", Severity: dsk.Warning, Kind: dsk.KindRequest, Module: "ALR", Title: "Are you still taking care of this?", Body: a.Title + " You took it, and it is still there. Write a note, or give it back.",
			Object: core.Object{Kind: "alert", ID: a.ID, Name: a.Title}, Project: dsk.Project{ID: a.Object.Project}, Actions: []dsk.NoteAction{{Label: "Give it back", Action: "alerts.give-back", Input: map[string]any{"id": a.ID}}}}
		m.after = append(m.after, func() { m.told(d.Tell(ctx, who, n)) })
	}
}
