package trm

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/alr"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/worker/trm"
	"github.com/nova-desktop/nova/internal/worker/trm/keep"
)

// Shells of everybody for administrators (TRM-16), and the bell (TRM-14).

// manage is the right to end the shells of others.
const manage = "people.manage"

type OthersOut struct {
	People []Others `json:"people"`
}

type Others struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// State of the person, for example suspended.
	State  string `json:"state"`
	Shells []Fact `json:"shells"`
	// Silent: their worker did not answer, so there can be more.
	Silent bool `json:"silent,omitempty"`
}

// Fact is what an administrator sees of the shell of somebody else: numbers
// and the name of the program, never a folder, a name or output.
type Fact struct {
	ID        string    `json:"id"`
	Account   string    `json:"account"`
	Program   string    `json:"program"`
	Busy      bool      `json:"busy"`
	Raised    bool      `json:"raised"`
	Remote    bool      `json:"remote"`
	StartedAt time.Time `json:"startedAt"`
	ActiveAt  time.Time `json:"activeAt"`
	Viewers   int       `json:"viewers"`
	Memory    int64     `json:"memory"`
}

type EndOtherIn struct {
	Person string `json:"person"`
	ID     string `json:"id"`
	Name   string `json:"name"`
	How    string `json:"how,omitempty"`
}

func (in EndOtherIn) Object() core.Object {
	return core.Object{Kind: "shell", ID: in.ID, Name: in.Name}
}

type BellIn struct {
	ID string `json:"id"`
	// What to tell; nothing of it switches the bell off.
	Finished bool   `json:"finished,omitempty"`
	Failed   bool   `json:"failed,omitempty"`
	Silent   int    `json:"silent,omitempty"` // seconds
	Text     string `json:"text,omitempty"`
	Where    string `json:"where,omitempty"` // desktop, or channels as well
}

func (m *module) registerTidy() {
	k := m.k
	core.Handle(k, core.Action{Name: "terminal.everyone", Feature: "TRM-16", Permission: manage, Risk: core.View, Fresh: core.No, Sensitive: true}, m.everyone)
	core.Handle(k, core.Action{Name: "terminal.endOther", Feature: "TRM-16", Permission: manage, Risk: core.Disrupt, Fresh: core.No}, m.endOther)
	core.Handle(k, core.Action{Name: "terminal.bell", Feature: "TRM-14"}, m.bell)
}

// as is a context for the shells of somebody. They may have left already.
func (m *module) as(ctx context.Context, person, action, feature string) (*core.Ctx, error) {
	p, err := m.k.IDs.Person(ctx, person)
	if err != nil {
		return nil, err
	}
	c := m.k.System(ctx, action, feature)
	c.Person = p
	return c, nil
}

func (m *module) everyone(c *core.Ctx, _ struct{}) (OthersOut, error) {
	out := OthersOut{People: []Others{}}
	rows, err := m.k.DB().QueryContext(c, `SELECT DISTINCT person FROM trm_shells WHERE ended_at IS NULL AND person<>?`, c.Person.ID)
	if err != nil {
		return out, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return out, err
		}
		ids = append(ids, id)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return out, err
	}
	for _, id := range ids {
		o, err := m.as(c, id, c.Action.Name, c.Action.Feature)
		if err != nil {
			continue
		}
		p := Others{ID: id, Name: o.Person.Name, State: o.Person.State, Shells: []Fact{}}
		ctx, cancel := context.WithTimeout(c, 3*time.Second)
		o.Context = ctx
		l, err := core.Call[trm.ListOut](o, o.Worker(), "term.list", struct{}{})
		cancel()
		p.Silent = err != nil
		for _, i := range l.Shells {
			if i.State == keep.Running {
				p.Shells = append(p.Shells, Fact{i.ID, i.Account, i.Program, i.Busy, i.Raised != nil, i.Remote != "", i.StartedAt, i.ActiveAt, i.Viewers, i.Memory})
			}
		}
		if p.Silent || len(p.Shells) > 0 {
			out.People = append(out.People, p)
		}
	}
	slices.SortFunc(out.People, func(a, b Others) int { return cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return out, nil
}

func (m *module) endOther(c *core.Ctx, in EndOtherIn) (Fact, error) {
	o, err := m.as(c, in.Person, c.Action.Name, c.Action.Feature)
	if err != nil {
		return Fact{}, fault.NotFound()
	}
	c.Note("person", o.Person.Name)
	c.Note("account", o.Person.Account)
	how := in.How
	if how == "" {
		how = "politely"
	}
	i, err := core.Call[keep.Info](o, o.Worker(), "term.end", trm.EndIn{ID: in.ID, How: how})
	if err == nil && i.State == keep.Ended {
		m.endedBy(c, in.Person, i, c.Person.Name)
	}
	return Fact{ID: in.ID, Program: i.Program, Account: i.Account}, err
}

func (m *module) bell(c *core.Ctx, in BellIn) (keep.Info, error) {
	var b *keep.Bell
	switch in.Where {
	case "", "desktop", "channels":
	default:
		return keep.Info{}, fault.Invalid("where", "Choose the desktop, or also your channels.")
	}
	if in.Finished || in.Failed || in.Silent != 0 || in.Text != "" {
		b = &keep.Bell{Finished: in.Finished, Failed: in.Failed, SilentMs: int64(in.Silent) * 1000, Text: in.Text, Outside: in.Where == "channels"}
	}
	if err := m.mayTouch(c, in.ID); err != nil {
		return keep.Info{}, err
	}
	return core.Call[keep.Info](c, c.Worker(), "term.bell", trm.BellIn{ID: in.ID, Bell: b})
}

// rang tells the person once about each ring.
func (m *module) rang(c *core.Ctx, i keep.Info) {
	r := i.Rang
	if r == nil {
		return
	}
	res, err := m.k.Records.Exec(c, `UPDATE trm_shells SET rang=? WHERE id=? AND person=? AND rang<?`, r.N, i.ID, c.Person.ID, r.N)
	if err != nil {
		m.k.Log.Error("bell of a shell", "err", err)
		return
	}
	if n, _ := res.RowsAffected(); n == 0 || r.Seen {
		return // told already, or the person was looking anyway
	}
	title, sev := ringText(*r)
	m.k.Go(func(ctx context.Context) {
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		t := m.k.System(ctx, "terminal.bell", "TRM-14")
		t.Person = c.Person
		body := ""
		if i.Raised == nil { // what root has written stays in its window
			if o, err := core.Call[trm.TailOut](t, t.Worker(), "term.tail", trm.TailIn{ID: i.ID, Lines: 5}); err == nil && !o.Screen {
				body = net.Text(strings.Join(o.Lines, "\n"))
			}
		}
		if d, ok := core.Use[*dsk.Desk](m.k, "desk"); ok {
			if err := d.Tell(ctx, c.Person.ID, dsk.Note{Kind: dsk.KindNews, Severity: sev, Module: "TRM", Title: title, Body: body, Need: "terminal.use",
				Object: object(i), Project: dsk.Project{ID: i.Project}}); err != nil {
				m.k.Log.Error("bell of a shell", "err", err)
			}
		}
		if a, ok := core.Use[*alr.Module](m.k, "alerts"); ok && r.Outside {
			// Output often holds names and paths that do not belong into a chat.
			if _, err := a.Personal(ctx, c.Person.ID, title, "", sev); err != nil {
				m.k.Log.Error("bell of a shell", "err", err)
			}
		}
	})
}

func ringText(r keep.Rang) (title, severity string) {
	p, d := "“"+r.Program+"”", took(r.Ms)
	switch {
	case r.Why == "failed":
		return fmt.Sprintf("%s ended with the result %d%s.", p, r.Code, d), dsk.Warning
	case r.Why == "silent" && r.Asks:
		return p + " is silent and may be asking a question.", dsk.Info
	case r.Why == "silent":
		return p + " writes nothing any more.", dsk.Info
	case r.Why == "text":
		return p + " wrote the text that you wait for.", dsk.Info
	}
	return p + " has finished" + d + ".", dsk.Info
}

func took(ms int64) string {
	d := time.Duration(ms) * time.Millisecond
	switch {
	case d <= 0:
		return ""
	case d < time.Minute:
		return fmt.Sprintf(" after %d seconds", max(1, int(d.Seconds()+0.5)))
	case d < time.Hour:
		return fmt.Sprintf(" after %d min %d s", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf(" after %d h %d min", int(d.Hours()), int(d.Minutes())%60)
}
