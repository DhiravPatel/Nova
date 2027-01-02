package mon

import (
	"context"
	"math"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/mon/procs"
	"github.com/nova-desktop/nova/internal/rpc"
)

func sortFloats(f []float64) { slices.Sort(f) }

const (
	lookEvery = 2 * time.Second
	// wider is the right to end programs of other accounts. Whoever may
	// restart the whole machine may also end a part of it.
	wider = "server.power"
)

// watch is the shared look at all programs. It only runs while somebody has
// the list open.
type watch struct {
	mu    sync.Mutex
	subs  map[chan struct{}]struct{}
	list  []procs.Program
	units map[string]procs.Unit
	err   error
	at    time.Time
}

func (m *Module) followPrograms() (<-chan struct{}, func()) {
	w := &m.watch
	ch := make(chan struct{}, 1)
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.subs == nil {
		w.subs = map[chan struct{}]struct{}{}
	}
	w.subs[ch] = struct{}{}
	if len(w.subs) == 1 {
		m.k.Go(m.lookAtPrograms)
	} else if !w.at.IsZero() {
		ch <- struct{}{}
	}
	return ch, func() { w.mu.Lock(); delete(w.subs, ch); w.mu.Unlock() }
}

func (m *Module) lookAtPrograms(ctx context.Context) {
	w := &m.watch
	for {
		at := time.Now()
		list, units, err := m.scan.Scan()
		cost := time.Since(at)
		w.mu.Lock()
		w.list, w.units, w.err, w.at = list, units, err, m.now()
		for ch := range w.subs {
			select {
			case ch <- struct{}{}:
			default:
			}
		}
		w.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		// On a machine that is short of time the list becomes slower and
		// not the machine.
		case <-time.After(max(lookEvery, 20*cost)):
		}
		w.mu.Lock()
		if len(w.subs) == 0 {
			w.list, w.units, w.at = nil, nil, time.Time{}
			w.mu.Unlock()
			return
		}
		w.mu.Unlock()
	}
}

type programsIn struct {
	Show string `json:"show"` // own or all
}

// Row of changing values: [id, cpu, memory, read, write, threads].
type programRow [6]Value

type programsOut struct {
	Seq   int64  `json:"seq"`
	Kind  string `json:"kind"` // all: the whole list; change: only what is different
	At    string `json:"at"`
	Total int    `json:"total"` // programs on the whole server
	// Programs that are new or changed more than their numbers.
	Programs []procs.Program `json:"programs"`
	Values   []programRow    `json:"values,omitempty"`
	Gone     []int           `json:"gone,omitempty"`
	Units    []Use           `json:"units"`
	Cores    int             `json:"cores"`
	Memory   uint64          `json:"memory"`
}

func (m *Module) registerPrograms() {
	core.Stream(m.k, core.Action{Name: "mon.programs", Feature: "MON-03"}, m.programs)
	core.Handle(m.k, core.Action{Name: "mon.program.end", Feature: "MON-04", Timeout: 15 * time.Second}, func(c *core.Ctx, in endIn) (endOut, error) {
		if !slices.Contains([]string{procs.Ask, procs.Force, procs.Pause}, in.How) {
			return endOut{}, fault.Invalid("how", "Choose one of the offered ways.")
		}
		return m.act(c, in.target, in.How, in.Children)
	})
	// Weaker than MON-04 as a whole: nothing is interrupted, and it can be
	// taken back.
	core.Handle(m.k, core.Action{Name: "mon.program.priority", Feature: "MON-04", Risk: core.Change, Timeout: 15 * time.Second}, func(c *core.Ctx, in priorityIn) (endOut, error) {
		if !slices.Contains([]string{procs.Lower, procs.Normal, procs.Continue}, in.How) {
			return endOut{}, fault.Invalid("how", "Choose one of the offered ways.")
		}
		return m.act(c, in.target, in.How, in.Children)
	})
}

// own asks the Session Worker for what only the account itself may see.
func (m *Module) own(c *core.Ctx) map[procs.Key]procs.Own {
	ctx, cancel := context.WithTimeout(c, time.Second)
	defer cancel()
	cc := *m.k.System(ctx, c.Action.Name, c.Action.Feature)
	cc.Person = c.Person
	l, err := core.Call[[]procs.Own](&cc, cc.Worker(), OpOwn, struct{}{})
	if err != nil {
		return nil // the list stays useful without it
	}
	out := make(map[procs.Key]procs.Own, len(l))
	for _, o := range l {
		out[o.Key] = o
	}
	return out
}

func (m *Module) programs(c *core.Ctx, in programsIn, s *rpc.Stream) error {
	if in.Show == "" {
		in.Show = "own"
	}
	if in.Show != "own" && in.Show != "all" {
		return fault.Invalid("show", "Choose own or all.")
	}
	ch, stop := m.followPrograms()
	defer stop()
	sent := map[int]procs.Program{}
	first := true
	for seq := int64(1); ; seq++ {
		select {
		case <-c.Done():
			return c.Err()
		case <-ch:
		}
		w := &m.watch
		w.mu.Lock()
		list, units, err, at := w.list, w.units, w.err, w.at
		w.mu.Unlock()
		if err != nil {
			return err
		}
		if at.IsZero() {
			continue
		}
		out := programsOut{Seq: seq, Kind: "change", At: core.FormatTime(at), Total: len(list), Programs: []procs.Program{}, Units: []Use{}}
		if r, ok := m.Now(); ok {
			out.Cores, out.Memory = r.Machine.Cores, r.Machine.Memory
		}
		own := m.own(c)
		shown := m.shown(c, units)
		now := make(map[int]procs.Program, len(list))
		use := map[string]*Use{}
		for _, p := range list {
			if in.Show == "own" && p.Account != c.Person.Account || !shown(p) {
				continue
			}
			if o, ok := own[p.Key()]; ok {
				p.File, p.FileGone, p.Read, p.Write, p.Connections = o.File, o.Gone, o.Read, o.Write, o.Connections
			}
			now[p.ID] = p
			u := use[p.Group]
			if u == nil {
				u = &Use{Unit: units[p.Group]}
				use[p.Group] = u
			}
			u.CPU += p.CPU
			u.Memory += p.Memory
			old, ok := sent[p.ID]
			if ok && same(old, p) {
				if old.CPU != p.CPU || far(old.Memory, p.Memory) || old.Read != p.Read || old.Write != p.Write || old.Threads != p.Threads {
					out.Values = append(out.Values, programRow{Value(p.ID), Value(p.CPU), Value(p.Memory), Value(p.Read), Value(p.Write), Value(p.Threads)})
				} else {
					now[p.ID] = old
				}
				continue
			}
			if ok && old.Start != p.Start {
				out.Gone = append(out.Gone, p.ID) // another program with the same number
			}
			out.Programs = append(out.Programs, p)
		}
		for id := range sent {
			if _, ok := now[id]; !ok {
				out.Gone = append(out.Gone, id)
			}
		}
		// The sums of the kernel show what short programs used as well.
		m.mu.RLock()
		for _, u := range m.units.list {
			if x := use[u.ID]; x != nil {
				x.CPU, x.Read, x.Write = math.Max(x.CPU, math.Round(u.CPU*10)/10), u.Read, u.Write
			}
		}
		m.mu.RUnlock()
		for _, u := range use {
			m.label(u)
			out.Units = append(out.Units, *u)
		}
		slices.SortFunc(out.Units, byMemory)
		if first {
			out.Kind, first = "all", false
		}
		sent = now
		if err := s.Send(out); err != nil {
			return err
		}
	}
}

// shown tells which programs a person with limited rights sees: those of their
// own account, and of these no program of a project that they are not in.
func (m *Module) shown(c *core.Ctx, units map[string]procs.Unit) func(procs.Program) bool {
	if c.MayAll("processes.read") {
		return func(procs.Program) bool { return true }
	}
	known := map[string]bool{}
	return func(p procs.Program) bool {
		if c.Person.Account == "" || p.Account != c.Person.Account {
			return false
		}
		ok, seen := known[p.Group]
		if !seen {
			u := Use{Unit: units[p.Group]}
			m.label(&u)
			ok = u.Project == "" || c.MayIn("processes.read", u.Project)
			known[p.Group] = ok
		}
		return ok
	}
}

// same compares everything except the numbers that always move.
func same(a, b procs.Program) bool {
	a.CPU, a.Memory, a.Read, a.Write, a.Threads = b.CPU, b.Memory, b.Read, b.Write, b.Threads
	// Compared as shown; the inner counter is not part of the answer.
	return a.Visible() == b.Visible()
}

func far(a, b uint64) bool {
	d := max(a, b) - min(a, b)
	return d > 64<<10 && d > a/200
}

type target struct {
	ID    int    `json:"id"`
	Start uint64 `json:"start"`
	Name  string `json:"name"`
}

func (t target) Object() core.Object {
	return core.Object{Kind: "program", ID: strconv.Itoa(t.ID), Name: t.Name}
}

type endIn struct {
	target
	How      string `json:"how"`
	Children bool   `json:"children"`
}

type priorityIn struct {
	target
	How      string `json:"how"`
	Children bool   `json:"children"`
}

type endOut struct {
	procs.Result
	Unit *Use `json:"unit,omitempty"`
	// Notice explains an effect that a person would not expect.
	Notice *fault.Fault `json:"notice,omitempty"`
}

func (m *Module) act(c *core.Ctx, t target, how string, children bool) (endOut, error) {
	var out endOut
	list, units, err := m.scan.Scan()
	if err != nil {
		return out, err
	}
	i := slices.IndexFunc(list, func(p procs.Program) bool { return p.ID == t.ID && p.Start == t.Start && p.Name == t.Name })
	if i < 0 {
		return out, fault.Spec("MON-03-E1").WithStatus(404)
	}
	p := list[i]
	u := Use{Unit: units[p.Group]}
	m.label(&u)
	out.Unit = &u
	c.Target.Project = u.Project
	c.Note("way", how)
	c.Note("account", p.Account)
	mine := c.Person.Account != "" && p.Account == c.Person.Account
	if !mine && !c.MayAll(wider) {
		return out, fault.Forbidden(wider)
	}
	// Programs of a project belong to it, also under the person's own account.
	if u.Project != "" && !c.MayIn(c.Action.Permission, u.Project) {
		return out, fault.Spec("MON-03-E1").WithStatus(404)
	}
	part := c.Helper()
	// Only root may raise a priority again, even that of an own program.
	if mine && how != procs.Normal {
		part = c.Worker()
	}
	before := m.now()
	out.Result, err = core.Call[procs.Result](c, part, OpAct, procs.Act{Key: p.Key(), UID: p.UID, How: how, Children: children})
	if err != nil {
		return out, err
	}
	c.Note("result", out.State)
	c.Note("programs", out.Count)
	switch {
	case out.State == "waiting-for-disk":
		out.Notice = fault.Spec("MON-04-E2")
	case out.State == "ended":
		d := core.Data{"way": how, "account": p.Account}
		if u.Project != "" {
			d["project"] = u.ProjectName
		}
		c.Emit("process.ended", d)
		if u.Kind == "service" || u.Kind == "container" || u.Kind == "personal" {
			if m.startsAgain(c, p, before) {
				c.Note("again", u.Name)
				out.Notice = fault.Spec("MON-04-E1")
			}
		}
	}
	return out, nil
}

// startsAgain looks for a new program with the same name in the same service.
func (m *Module) startsAgain(c *core.Ctx, old procs.Program, since time.Time) bool {
	for range 4 {
		select {
		case <-c.Done():
			return false
		case <-time.After(300 * time.Millisecond):
		}
		list, _, err := m.scan.Scan()
		if err != nil {
			return false
		}
		for _, p := range list {
			if p.Group == old.Group && p.Name == old.Name && !core.ParseTime(p.Started).Before(since.Add(-100*time.Millisecond)) {
				return true
			}
		}
	}
	return false
}

// Operations of the Session Worker and of the Privileged Helper.
const (
	OpOwn = "mon.own"
	OpAct = "mon.program"
)

// Running is a program of an account, for the module that looks at what a
// person leaves behind (PRM-09).
type Running struct {
	procs.Key
	UID         uint32
	Name        string
	Project     string
	ProjectName string
}

// Running lists the programs of an account. NOVA's own ones are left out.
func (m *Module) Running(account string) ([]Running, error) {
	list, units, err := m.scan.Scan()
	if err != nil {
		return nil, err
	}
	out := []Running{}
	for _, p := range list {
		if account == "" || p.Account != account || p.Vital {
			continue
		}
		u := Use{Unit: units[p.Group]}
		m.label(&u)
		out = append(out, Running{Key: p.Key(), UID: p.UID, Name: p.Name, Project: u.Project, ProjectName: u.ProjectName})
	}
	return out, nil
}

// Stop asks a program of another account to end, and ends it if it does not
// listen, as an open shell never does. It says whether the program is gone.
func (m *Module) Stop(c *core.Ctx, r Running) (gone bool, err error) {
	for _, how := range []string{procs.Ask, procs.Force} {
		var res procs.Result
		res, err = core.Call[procs.Result](c, c.Helper(), OpAct, procs.Act{Key: r.Key, UID: r.UID, How: how})
		if fault.From(err) != nil && fault.From(err).Status == 404 {
			return true, nil // it has ended meanwhile, perhaps with its parent
		}
		if err != nil {
			return false, err
		}
		if res.State == "ended" || res.State == "gone" {
			return true, nil
		}
	}
	return false, nil
}
