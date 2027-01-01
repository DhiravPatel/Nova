package dbs

import (
	"context"
	"regexp"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/fault"
)

// holdTime is how long a change waits for a decision (DBS-08).
const holdTime = 2 * time.Minute

// window is a query window with a connection of its own.
type window struct {
	id, person, connection string
	s                      *db.Session

	turn sync.Mutex // one text at a time

	mu   sync.Mutex
	used time.Time
	busy bool
	open *openStep
}

// openStep is a change that is not final yet.
type openStep struct {
	Affected int64     `json:"affected"`
	Expected int64     `json:"expected"` // -1 if it could not be counted
	Verb     string    `json:"verb"`
	Targets  []string  `json:"targets"`
	Until    time.Time `json:"until"`
	// Manual was opened by a typed BEGIN, only where changes are free.
	Manual bool `json:"manual"`

	copy  *copyOf
	needs []string // permissions for making it final
	entry *entry
}

func (w *window) unused(now time.Time) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	select {
	case <-w.s.Gone():
		return true
	default:
	}
	return !w.busy && now.Sub(w.used) > windowTime
}

// step returns the open step as long as the database still holds it.
func (w *window) step(now time.Time) *openStep {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.open != nil && now.After(w.open.Until) {
		w.open = nil
	}
	return w.open
}

func (w *window) setStep(o *openStep) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.open = o
}

func (w *window) touch(now time.Time, busy bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.used, w.busy = now, busy
}

var windowRule = regexp.MustCompile(`^[A-Za-z0-9-]{8,64}$`)

// window returns the window of a person, and opens its connection if needed.
func (m *Module) window(c *core.Ctx, x *Connection, id string, open bool) (*window, error) {
	if !windowRule.MatchString(id) {
		return nil, fault.Invalid("window", "This window is not known.")
	}
	key := c.Person.ID + "\x00" + id
	m.mu.Lock()
	w := m.wins[key]
	m.mu.Unlock()
	if w != nil {
		select {
		case <-w.s.Gone():
			m.mu.Lock()
			if m.wins[key] == w {
				delete(m.wins, key)
			}
			m.mu.Unlock()
			lost := w.step(m.now()) != nil
			w = nil
			if lost && !open {
				return nil, explain(&db.Failure{Class: db.FailConnection}, x)
			}
		default:
			if w.connection != x.ID {
				return nil, fault.New(409, "DBS-WINDOW", "This window belongs to another database.", "Open a new query window.")
			}
			return w, nil
		}
	}
	if !open {
		return nil, nil
	}
	s, err := m.open(c, x, false)
	if err != nil {
		return nil, err
	}
	w = &window{id: id, person: c.Person.ID, connection: x.ID, s: s, used: m.now()}
	m.mu.Lock()
	defer m.mu.Unlock()
	if other := m.wins[key]; other != nil {
		s.Close()
		return other, nil
	}
	m.wins[key] = w
	return w, nil
}

type WindowIn struct {
	Connection string `json:"connection"`
	Window     string `json:"window"`
}

func (in WindowIn) Object() core.Object { return OneIn{in.Connection}.Object() }

type OpenView struct {
	Affected int64    `json:"affected"`
	Expected int64    `json:"expected"`
	Differs  bool     `json:"differs"`
	Verb     string   `json:"verb"`
	Targets  []string `json:"targets"`
	Until    string   `json:"until"`
	Manual   bool     `json:"manual"`
	Copied   bool     `json:"copied"` // the old rows are kept for a week
	// Blocks counts connections that wait for this change (DBS-08-E2).
	Blocks int `json:"blocks"`
}

func (o *openStep) view() *OpenView {
	return &OpenView{Affected: o.Affected, Expected: o.Expected, Differs: o.Expected >= 0 && o.Expected != o.Affected, Verb: o.Verb, Targets: o.Targets, Until: core.FormatTime(o.Until), Manual: o.Manual, Copied: o.copy != nil}
}

type WindowOut struct {
	Open *OpenView `json:"open,omitempty"`
}

func (m *Module) windowState(c *core.Ctx, in WindowIn) (WindowOut, error) {
	x, err := m.find(c, in.Connection)
	if err != nil {
		return WindowOut{}, err
	}
	w, err := m.window(c, x, in.Window, false)
	if err != nil || w == nil {
		return WindowOut{}, err
	}
	o := w.step(m.now())
	if o == nil {
		return WindowOut{}, nil
	}
	v := o.view()
	v.Blocks = m.blocks(c, x, w)
	return WindowOut{v}, nil
}

// blocks counts who waits for a window. Not knowing it is no failure.
func (m *Module) blocks(c *core.Ctx, x *Connection, w *window) int {
	if x.Kind == db.SQLite {
		return 0
	}
	l, err := m.activity(c, x)
	if err != nil {
		return 0
	}
	behind := map[int64]bool{w.s.Hello.Session: true}
	for grew := true; grew; { // also those who wait for one that waits
		grew = false
		for _, a := range l {
			for _, b := range a.BlockedBy {
				if behind[b] && !behind[a.ID] {
					behind[a.ID], grew = true, true
				}
			}
		}
	}
	return len(behind) - 1
}

type StepIn struct {
	Connection string `json:"connection"`
	Window     string `json:"window"`
	Keep       bool   `json:"keep"`
}

func (in StepIn) Object() core.Object { return OneIn{in.Connection}.Object() }

type StepOut struct {
	Kept bool   `json:"kept"`
	Copy string `json:"copy,omitempty"` // by which it can be taken back later
}

// decide makes an open change final or takes it back.
func (m *Module) decide(c *core.Ctx, in StepIn) (StepOut, error) {
	x, err := m.find(c, in.Connection)
	if err != nil {
		return StepOut{}, err
	}
	w, err := m.window(c, x, in.Window, false)
	if err != nil {
		return StepOut{}, err
	}
	if w == nil {
		return StepOut{}, expired()
	}
	w.turn.Lock()
	defer w.turn.Unlock()
	w.touch(m.now(), true)
	defer func() { w.touch(m.now(), false) }()
	o := w.step(m.now())
	if o == nil {
		return StepOut{}, expired()
	}
	c.Note("statement", o.Verb)
	c.Note("rows", o.Affected)
	if !in.Keep {
		c.Note("decision", "taken back")
		w.setStep(nil)
		if err := w.s.Rollback(c); err != nil {
			w.s.Close() // the database takes it back at the end of the connection
		}
		m.remember(c, o.entry, "back", nil)
		return StepOut{}, nil
	}
	for _, p := range o.needs {
		if !c.MayAt(p, x.place()) {
			return StepOut{}, fault.Forbidden(p)
		}
	}
	c.Note("decision", "kept")
	return m.final(c, x, w, o)
}

// final commits. The copy of the old rows is stored before, so that there is
// never a change without its way back; if the change fails, it is dropped.
func (m *Module) final(c *core.Ctx, x *Connection, w *window, o *openStep) (StepOut, error) {
	out := StepOut{Kept: true}
	if o.copy != nil {
		id, err := m.saveCopy(c, x, o.copy)
		if err != nil {
			return StepOut{}, err // the step stays open; it can still be decided
		}
		out.Copy = id
	}
	w.setStep(nil)
	err := w.s.Commit(c)
	if err != nil {
		if !db.Is(err, db.FailConnection) && out.Copy != "" {
			_ = m.dropCopy(context.WithoutCancel(c), out.Copy)
		}
		if db.Is(err, db.FailConnection) {
			// Nobody can say whether it arrived, so nobody pretends to know.
			f := fault.New(502, "DBS-UNSURE", "The connection was lost while the change was made final.", "Look at the rows: either all of it is there or nothing.")
			m.remember(c, o.entry, "unsure", f)
			return StepOut{}, f
		}
		_ = w.s.Rollback(c)
		err = explain(err, x)
		m.remember(c, o.entry, "failed", err)
		return StepOut{}, err
	}
	m.remember(c, o.entry, "done", nil)
	m.told(c, o)
	return out, nil
}

type WindowCloseIn struct {
	Window string `json:"window"`
}

func (m *Module) windowClose(c *core.Ctx, in WindowCloseIn) (struct{}, error) {
	key := c.Person.ID + "\x00" + in.Window
	m.mu.Lock()
	w := m.wins[key]
	delete(m.wins, key)
	m.mu.Unlock()
	if w != nil {
		w.s.Close()
	}
	return struct{}{}, nil
}
