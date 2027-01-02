package col

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/rpc"
)

// Presence (COL-01) lives in memory only. A window says which objects it has
// open; that is forgotten when its stream ends, or five minutes after it last
// said so. Nothing about it is stored, recorded or announced as an event.

const (
	present   = "present"
	busy      = "busy"
	invisible = "invisible"

	forget     = 5 * time.Minute
	mostPlaces = 50
	lookEvery  = 2 * time.Second
)

// spot is one window of one person.
type spot struct {
	person string
	open   []core.Object // as the server knows them
	at     time.Time
	live   bool // its stream is open
}

// Here is a person as another one sees them.
type Here struct {
	Person string `json:"person"`
	Name   string `json:"name"`
	State  string `json:"state"`
	Guest  bool   `json:"guest,omitempty"` // an outside helper (COL-07)
	Self   bool   `json:"self,omitempty"`
	// Open are objects that the viewer may see as well.
	Open []core.Object `json:"open"`
	// Changing is what this person changes at this moment.
	Changing []core.Object `json:"changing"`
}

// Around is one message of the stream.
type Around struct {
	Off    bool         `json:"off"` // switched off for this server (COL-01-E1)
	Why    *fault.Fault `json:"why,omitempty"`
	Mine   string       `json:"mine"`
	People []Here       `json:"people"`
}

type WindowIn struct {
	Window string `json:"window"` // made by the browser, for each of its windows
}

type OpenIn struct {
	Window string        `json:"window"`
	Open   []core.Object `json:"open"`
}

type MineIn struct {
	State string `json:"state"`
}

type MineOut struct {
	State  string `json:"state"`
	Before string `json:"before"`
}

func (m *Module) registerPresence() {
	k := m.k
	act := func(name string) core.Action {
		return core.Action{Name: name, Feature: "COL-01", Permission: core.SignedIn, Risk: core.View}
	}
	core.Stream(k, act("presence.watch"), m.watch)
	core.Handle(k, act("presence.open"), m.open)
	set := act("presence.set")
	set.Risk, set.Quiet = core.Change, true
	core.Handle(k, set, func(c *core.Ctx, in MineIn) (out MineOut, err error) {
		if !slices.Contains([]string{present, busy, invisible}, in.State) {
			return out, fault.Invalid("state", "Choose present, busy or invisible.")
		}
		if out.Before, _, err = m.choices(c, c.Person.ID); err != nil {
			return out, err
		}
		out.State = in.State
		_, err = k.Records.Exec(c, `INSERT INTO col_person VALUES (?,?,0) ON CONFLICT DO UPDATE SET state=excluded.state`, c.Person.ID, in.State)
		m.poke()
		return out, err
	})
	k.OnSessionEnd(func(session string) {
		m.mu.Lock()
		for key := range m.here {
			if strings.HasPrefix(key, session+"/") {
				delete(m.here, key)
			}
		}
		m.mu.Unlock()
		m.poke()
	})
}

// choices of a person: how they want to be seen, and the weekly message.
func (m *Module) choices(ctx context.Context, person string) (state string, weekly bool, err error) {
	state = present
	var week int // 0 is off, otherwise 1 or the week of the last message
	err = m.k.DB().QueryRowContext(ctx, `SELECT state, weekly FROM col_person WHERE person=?`, person).Scan(&state, &week)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return state, week != 0, err
}

func (m *Module) poke() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for ch := range m.ears {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func key(c *core.Ctx, window string) (string, error) {
	if c.Session == nil || window == "" || len(window) > 64 || strings.ContainsAny(window, "/\x00") {
		return "", fault.Invalid("window", "This window has no name.")
	}
	return c.Session.ID + "/" + window, nil
}

// open takes what a window shows. Objects that the person may not see are
// left out without a word, like ones that do not exist.
func (m *Module) open(c *core.Ctx, in OpenIn) (struct{}, error) {
	id, err := key(c, in.Window)
	if err != nil {
		return struct{}{}, err
	}
	if len(in.Open) > mostPlaces {
		return struct{}{}, fault.Invalid("open", "These are too many.")
	}
	if err := m.often("open "+c.Person.ID, 240, time.Minute); err != nil {
		return struct{}{}, err
	}
	list := []core.Object{}
	if m.k.Settings.Bool(setPresence) {
		for _, x := range in.Open {
			o, err := m.locate(c, c.Person, x.Kind, x.ID)
			if err == nil && !slices.ContainsFunc(list, func(y core.Object) bool { return same(o, y) }) {
				list = append(list, o)
			}
		}
	}
	m.mu.Lock()
	s := m.here[id]
	if s == nil || !s.live || s.person != c.Person.ID { // only beside an open stream
		m.mu.Unlock()
		return struct{}{}, nil
	}
	s.open, s.at = list, m.now()
	m.mu.Unlock()
	m.poke()
	return struct{}{}, nil
}

func same(a, b core.Object) bool { return a.Kind == b.Kind && a.ID == b.ID }

func (m *Module) watch(c *core.Ctx, in WindowIn, s *rpc.Stream) error {
	id, err := key(c, in.Window)
	if err != nil {
		return err
	}
	mine := &spot{person: c.Person.ID, at: m.now(), live: true}
	ch := make(chan struct{}, 1)
	m.mu.Lock()
	n := 0
	for k := range m.here {
		if strings.HasPrefix(k, c.Session.ID+"/") {
			n++
		}
	}
	if n >= 50 {
		m.mu.Unlock()
		return fault.New(429, "COL-WINDOWS", "Too many windows are open.", "Close some of them.")
	}
	m.here[id] = mine
	m.ears[ch] = true
	m.mu.Unlock()
	m.poke()
	defer func() {
		m.mu.Lock()
		if m.here[id] == mine {
			delete(m.here, id)
		}
		delete(m.ears, ch)
		m.mu.Unlock()
		m.poke()
	}()
	tick := time.NewTicker(lookEvery)
	defer tick.Stop()
	var last *Around
	for {
		now, err := m.around(c, c.Person.ID)
		if err != nil {
			return err
		}
		if last == nil || !reflect.DeepEqual(*last, now) {
			if err := s.Send(now); err != nil {
				return err
			}
			last = &now
		}
		select {
		case <-c.Done():
			return nil
		case <-tick.C:
		case <-ch:
			select { // many windows at once are one message
			case <-c.Done():
				return nil
			case <-time.After(200 * time.Millisecond):
			}
		}
	}
}

// around is what one person sees of the others, with everybody's rights of
// this moment.
func (m *Module) around(ctx context.Context, viewer string) (out Around, err error) {
	out.People = []Here{}
	me, err := m.k.IDs.Person(ctx, viewer)
	if err != nil {
		return out, err
	}
	if out.Mine, _, err = m.choices(ctx, viewer); err != nil {
		return out, err
	}
	if out.Off = !m.k.Settings.Bool(setPresence); out.Off {
		out.Why = fault.Spec("COL-01-E1")
	}
	open := map[string][]core.Object{}
	m.mu.Lock()
	for _, s := range m.here {
		if !s.live {
			continue
		}
		l := open[s.person] // once, over all devices
		if l == nil {
			l = []core.Object{}
		}
		if m.now().Sub(s.at) < forget {
			for _, o := range s.open {
				if !slices.ContainsFunc(l, func(x core.Object) bool { return same(o, x) }) {
					l = append(l, o)
				}
			}
		}
		open[s.person] = l
	}
	m.mu.Unlock()
	change := m.changes(ctx)
	ids := map[string]bool{}
	for id := range open {
		ids[id] = true
	}
	for id := range change {
		ids[id] = true
	}
	for id := range ids {
		p, err := m.k.IDs.Person(ctx, id)
		if err != nil || p.State != "active" || !m.knows(me, p) {
			continue
		}
		h := Here{Person: p.ID, Name: p.Name, State: present, Self: p.ID == me.ID, Guest: guest(p), Open: []core.Object{}, Changing: m.both(me, p, change[id])}
		if h.State, _, err = m.choices(ctx, id); err != nil {
			return out, err
		}
		// Whoever changes something is seen by those who can see that thing.
		if !h.Self && (out.Off || h.State == invisible) {
			if len(h.Changing) == 0 {
				continue
			}
			h.State = busy
		} else if !out.Off {
			h.Open = m.both(me, p, open[id])
		}
		out.People = append(out.People, h)
	}
	slices.SortFunc(out.People, func(a, b Here) int {
		return strings.Compare(strings.ToLower(a.Name)+a.Person, strings.ToLower(b.Name)+b.Person)
	})
	return out, nil
}

// both keeps the objects that both of them may still see. What was noted may
// be minutes old, rights and places may have changed since.
func (m *Module) both(viewer, p *core.Person, l []core.Object) []core.Object {
	out := []core.Object{}
	for _, o := range l {
		now, ok := m.k.Places(context.Background(), p, core.Object{Kind: o.Kind, ID: o.ID})
		if !ok || !slices.ContainsFunc(now, func(x core.Object) bool { return m.k.Visible(p, x) }) {
			continue
		}
		for _, x := range now {
			if m.k.Visible(viewer, x) {
				o.Name, o.Project = x.Name, x.Project
				out = append(out, o)
				break
			}
		}
	}
	slices.SortFunc(out, func(a, b core.Object) int { return strings.Compare(a.Kind+a.ID, b.Kind+b.ID) })
	return out
}

// guest: everything that this person holds is the role Guest.
func guest(p *core.Person) bool {
	l := p.Rights(time.Now())
	return len(l) > 0 && !slices.ContainsFunc(l, func(g core.Grant) bool { return g.Role != "Guest" && g.Role != "" })
}

// changes are the running jobs that touch production, by person. They come
// from the jobs themselves, so nobody can hide them.
func (m *Module) changes(ctx context.Context) map[string][]core.Object {
	m.mu.Lock()
	fresh := m.now().Sub(m.jobAt) < lookEvery-100*time.Millisecond
	l := m.jobs
	m.mu.Unlock()
	if !fresh {
		var err error
		if l, err = m.k.Jobs.List(ctx, `WHERE ended_at = '' ORDER BY rowid DESC LIMIT 200`); err != nil {
			return nil
		}
		m.mu.Lock()
		m.jobs, m.jobAt = l, m.now()
		m.mu.Unlock()
	}
	all := false
	if look, ok := core.Use[func() core.Data](m.k, "server.look"); ok {
		all = look()["production"] == true
	}
	out := map[string][]core.Object{}
	for _, j := range l {
		if j.EndedAt != "" || j.Person == "" || !placeable[j.Object.Kind] || !all && j.Object.Env != "production" {
			continue
		}
		out[j.Person] = append(out[j.Person], core.Object{Kind: j.Object.Kind, ID: j.Object.ID, Name: j.Object.Name, Project: j.Object.Project})
	}
	return out
}
