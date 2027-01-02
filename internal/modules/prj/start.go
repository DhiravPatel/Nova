package prj

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/run/follow"
	"github.com/nova-desktop/nova/internal/modules/scr"
	"github.com/nova-desktop/nova/internal/worker/prj"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
)

// patience is how long a part may take until it answers.
const patience = 90 * time.Second

// StartIn starts all parts or the chosen ones.
type StartIn struct {
	Project string   `json:"project"`
	Parts   []string `json:"parts,omitempty"`
	Mode    string   `json:"mode,omitempty"` // development
	// FreePorts takes another port when the reserved one is in use.
	FreePorts bool `json:"freePorts,omitempty"`
}

func (in StartIn) Object() core.Object { return ProjectIn{in.Project}.Object() }

func (p *Project) chosen(parts []string) error {
	if len(p.Parts) == 0 {
		return fault.New(409, "PRJ-NO-PARTS", "This project has no start entry yet.", "Add one in the settings of the project, for example npm start.")
	}
	for _, x := range parts {
		if p.part(x) == nil {
			return fault.Invalid("parts", "This project has no such part.")
		}
	}
	return nil
}

func (m *Module) start(c *core.Ctx, in StartIn) (core.JobInfo, error) {
	p, _, err := m.running(c, in.Project)
	if err != nil {
		return core.JobInfo{}, err
	}
	switch in.Mode {
	case "", "development":
	default:
		return core.JobInfo{}, fault.Invalid("mode", "NOVA starts projects in development mode.")
	}
	if p.State == archived {
		return core.JobInfo{}, resting()
	}
	// Continuing also makes sense for a project that has nothing to start.
	more := c.Action.Name == "projects.continue"
	if err := p.chosen(in.Parts); err != nil && (!more || len(p.Parts) > 0) {
		return core.JobInfo{}, err
	}
	if !p.Trusted {
		return core.JobInfo{}, notTrusted()
	}
	c.Note("parts", p.names(in.Parts))
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "projects.start", Title: "Start “" + p.Name + "”", Object: p.object(), CanStop: true, StopEffect: "What was started by this is stopped again.", Locks: []string{"project:" + p.ID}}, func(j *core.Job) (any, error) {
		j.Ctx = as(j.Ctx, p)
		asks, err := m.prepare(j, p.ID)
		if err != nil {
			return nil, about(err, p.ID)
		}
		out := Started{Project: p.ID, Asks: asks}
		if len(p.Parts) > 0 {
			if out.Port, err = m.launch(j.Ctx, m.get(p.ID), how{in.Parts, in.FreePorts, j.Step}); err != nil {
				return nil, about(err, p.ID)
			}
		}
		return out, nil
	})
}

func (p *Project) names(parts []string) []string {
	out := []string{}
	for _, x := range p.Parts {
		if len(parts) == 0 || slices.Contains(parts, x.ID) {
			out = append(out, x.ID)
		}
	}
	return out
}

type how struct {
	parts     []string
	freePorts bool
	say       func(string)
}

func (m *Module) busy(id string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.starting[id] != nil
}

// launch starts the parts one after the other. The next one begins only when
// the one before it answers. It returns the port of the first page.
func (m *Module) launch(c *core.Ctx, p *Project, h how) (int, error) {
	if p == nil {
		return 0, fault.NotFound()
	}
	if !p.Trusted {
		return 0, notTrusted()
	}
	if p.State == archived {
		return 0, resting()
	}
	if p.State == creating || p.State == incomplete {
		return 0, fault.New(409, "PRJ-STATE", "This project is not ready yet.", "Finish its open points first.")
	}
	ctx, cancel := context.WithCancel(c)
	defer cancel()
	try := &attempt{cancel}
	m.mu.Lock()
	if m.starting[p.ID] != nil {
		m.mu.Unlock()
		return 0, fault.New(409, "BUSY", "This project is being started right now.", "Wait until it is finished.")
	}
	m.starting[p.ID] = try
	m.mu.Unlock()
	m.tell()
	outer := c
	c = c.With(ctx)
	started := []string{}
	port, err := m.begin(c, p, h, &started)
	if err != nil && ctx.Err() != nil {
		// Stopped by a person: what this attempt has started goes again.
		err = context.Canceled
		if e := m.halt(outer.With(context.WithoutCancel(ctx)), p.ID, started); e != nil {
			m.k.Log.Warn("a stopped start left programs", "project", p.ID, "err", e)
		}
	}
	m.mu.Lock()
	delete(m.starting, p.ID)
	m.mu.Unlock()
	last := outer.With(context.WithoutCancel(ctx))
	if e := m.refresh(last, p.ID); e != nil && err == nil {
		err = e
	}
	if now := m.get(p.ID); now != nil && now.live() {
		m.follow(p.Person, p.Account)
	}
	m.tell()
	if err == nil {
		follow.Tell(c, "project.started", p.object(), core.Data{"parts": p.names(h.parts), "port": port})
	}
	return port, err
}

func (m *Module) begin(c *core.Ctx, p *Project, h how, started *[]string) (first int, err error) {
	if err := m.reserve(c, p.ID); err != nil {
		return 0, err
	}
	bins := []string{}
	if r, err := m.runs(); err == nil {
		bins = r.Bins(c, p.short())
	}
	states, err := core.Call[[]prj.State](c, c.Worker(), "prj.states", prj.PartIn{Project: p.ID})
	if err != nil {
		return 0, err
	}
	m.update(c, p.ID, states)
	p = m.get(p.ID)
	if p == nil {
		return 0, fault.NotFound()
	}
	_ = m.change(c, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE prj_projects SET started_by=?, active_at=? WHERE id=?`, c.Person.ID, core.Now(), p.ID)
		return err
	})
	for _, x := range p.Parts {
		if len(h.parts) > 0 && !slices.Contains(h.parts, x.ID) {
			continue
		}
		port := x.Number
		if x.Now == nil || !x.Now.Running() {
			if h.say != nil {
				h.say("Starting " + x.Name)
			}
			port, err = m.begin1(c, p, x, bins, h.freePorts)
			if err != nil {
				return first, err
			}
			*started = append(*started, x.ID)
		}
		m.want(c, p.ID, []string{x.ID}, true)
		s, err := m.await(c, p.ID, x)
		if err != nil {
			return first, err
		}
		if s.Port > 0 {
			port = s.Port
		}
		if first == 0 && x.Port {
			first = port
		}
	}
	return first, nil
}

func (m *Module) begin1(c *core.Ctx, p *Project, x Part, bins []string, other bool) (int, error) {
	in := prj.StartIn{Project: p.ID, Dir: p.Dir, Part: x.Part, Port: x.Number, Path: bins}
	if x.Kind == "" {
		h, err := m.hand(c, p.ID, scr.Development, x.ID)
		if err != nil {
			return 0, err
		}
		in.Hand = h
	}
	for range 3 {
		s, err := core.Call[prj.State](c, c.Worker(), "prj.start", in)
		if err == nil {
			m.replace(p.ID, s)
			return in.Port, nil
		}
		var f *fault.Fault
		if !errors.As(err, &f) || f.Code != "PRJ-04-E1" {
			return 0, err
		}
		if !other {
			return 0, m.explain(c, f, p.ID, x, in.Port)
		}
		if in.Port, err = m.give(c, p.ID, x.ID, 0); err != nil {
			return 0, err
		}
	}
	return 0, errTaken
}

// replace shows one new state at once.
func (m *Module) replace(id string, s prj.State) {
	m.mu.Lock()
	if p := m.all[id]; p != nil {
		if x := p.part(s.Part); x != nil {
			x.Now = &s
		}
	}
	m.mu.Unlock()
	m.tell()
}

// explain says who has the port, as far as this person may know it, and offers
// a free one.
func (m *Module) explain(c *core.Ctx, f *fault.Fault, id string, x Part, port int) error {
	f = f.With("port", port).With("part", x.ID)
	m.mu.RLock()
	var other *Project
	for _, q := range m.all {
		if q.ID == id {
			continue
		}
		for _, y := range q.Parts {
			if y.Now != nil && y.Now.Running() && (y.Number == port || y.Real == port) {
				other = q.clone()
			}
		}
	}
	m.mu.RUnlock()
	if other != nil && m.sees(c.Person, other) {
		f = f.With("project", other.ID).With("name", other.Name)
		f.Message = fmt.Sprintf("Port %d is used by “%s”.", port, other.Name)
	}
	if n, err := m.choose(c, id, x.ID, 0); err == nil {
		f = f.With("free", n)
		f.Next = fmt.Sprintf("Start with port %d instead, or stop the other program.", n)
	}
	return f
}

// await returns when a part answers, or with the reason why it does not.
func (m *Module) await(c *core.Ctx, id string, x Part) (prj.State, error) {
	at := prj.PartIn{Project: id, Part: x.ID}
	end := time.Now().Add(patience)
	for {
		// Short questions, so that every state is on the screen soon and no
		// wish to the worker outlives its time limit.
		s, err := core.Call[prj.State](c, c.Worker(), "prj.wait", prj.WaitIn{PartIn: at, Seconds: 1})
		if err != nil {
			return s, err
		}
		m.replace(id, s)
		switch {
		case s.Phase == unit.Ready:
			return s, nil
		case !s.Running():
			return s, m.fell(c, at, x, s)
		case time.Now().After(end):
			return s, fault.Spec("PRJ-01-E4").With("part", x.ID)
		}
	}
}

// fell explains why a part is over, with its last lines.
func (m *Module) fell(c *core.Ctx, at prj.PartIn, x Part, s prj.State) error {
	f := fault.Spec("PRJ-04-E2").With("part", x.ID).With("code", s.Code).With("reason", s.Reason)
	switch s.Reason {
	case unit.ByCrash:
		f.Message = "“" + x.Name + "” crashed three times in a minute and was stopped."
	case unit.ByMemory:
		f.Message = "“" + x.Name + "” needed more memory than it may have and was stopped."
	case unit.ByStart:
		f.Message = "“" + x.Name + "” could not be started."
	case unit.ByStop:
		return context.Canceled
	default:
		f.Message = "“" + x.Name + "” ended by itself."
	}
	f.Next = "Its last lines show the reason."
	if l, err := core.Call[prj.LogOut](c, c.Worker(), "prj.log-tail", prj.LogIn{PartIn: at, Limit: 20}); err == nil {
		text := []string{}
		for _, y := range l.Lines {
			text = append(text, y.T)
		}
		f = f.With("lines", text)
	}
	return f
}

// halt stops parts in the reverse order; nil means all.
func (m *Module) halt(c *core.Ctx, id string, parts []string) error {
	p := m.get(id)
	if p == nil {
		return nil
	}
	m.want(c, id, parts, false)
	var errs error
	for _, x := range slices.Backward(p.Parts) {
		if parts != nil && !slices.Contains(parts, x.ID) {
			continue
		}
		s, err := core.Call[prj.State](c, c.Worker(), "prj.stop", prj.PartIn{Project: id, Part: x.ID})
		if err != nil {
			errs = errors.Join(errs, err)
			continue
		}
		if s.Phase != "" {
			m.replace(id, s)
		}
	}
	return errors.Join(errs, m.refresh(c, id))
}

// calm ends an attempt to start that is under way, and waits for it.
func (m *Module) calm(ctx context.Context, id string) {
	for range 100 {
		m.mu.RLock()
		a := m.starting[id]
		m.mu.RUnlock()
		if a == nil {
			return
		}
		a.cancel()
		select {
		case <-ctx.Done():
			return
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (m *Module) named(c *core.Ctx, in NamedIn) (*Project, error) {
	p, err := m.find(c, in.Project)
	if err != nil {
		return nil, err
	}
	if in.Name != p.Name {
		return nil, fault.Invalid("name", "The project has another name by now. Look at it again.")
	}
	return p, nil
}

func (m *Module) stop(c *core.Ctx, in NamedIn) (View, error) {
	p, err := m.named(c, in)
	w := c
	if err == nil {
		_, w, err = m.running(c, in.Project)
	}
	if err == nil {
		err = p.chosen(in.Parts)
	}
	if err != nil {
		return View{}, err
	}
	if len(in.Parts) == 0 {
		in.Parts = nil
	}
	c.Note("parts", p.names(in.Parts))
	m.calm(c, p.ID)
	if err := m.halt(w, p.ID, in.Parts); err != nil {
		return View{}, err
	}
	follow.Tell(c, "project.stopped", p.object(), core.Data{"parts": p.names(in.Parts), "reason": "person"})
	return m.view(c, m.get(p.ID)), nil
}

func (m *Module) restart(c *core.Ctx, in NamedIn) (core.JobInfo, error) {
	p, err := m.named(c, in)
	if err == nil {
		_, _, err = m.running(c, in.Project)
	}
	if err == nil {
		err = p.chosen(in.Parts)
	}
	if err != nil {
		return core.JobInfo{}, err
	}
	if p.State == archived {
		return core.JobInfo{}, resting()
	}
	c.Note("parts", p.names(in.Parts))
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "projects.start", Title: "Restart “" + p.Name + "”", Object: p.object(), CanStop: true, StopEffect: "What was started by this is stopped again.", Locks: []string{"project:" + p.ID}}, func(j *core.Job) (any, error) {
		j.Ctx = as(j.Ctx, p)
		j.Step("Stopping")
		if err := m.halt(j.Ctx, p.ID, p.names(in.Parts)); err != nil {
			return nil, err
		}
		asks, err := m.prepare(j, p.ID)
		if err != nil {
			return nil, about(err, p.ID)
		}
		port, err := m.launch(j.Ctx, m.get(p.ID), how{parts: in.Parts, say: j.Step})
		if err != nil {
			return nil, about(err, p.ID)
		}
		return Started{Project: p.ID, Port: port, Asks: asks}, nil
	})
}
