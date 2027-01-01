package svc

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"hash/fnv"
	"slices"
	"strconv"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	helper "github.com/nova-desktop/nova/internal/helper/svc"
	"github.com/nova-desktop/nova/internal/modules/prv/ports"
	"github.com/nova-desktop/nova/internal/modules/svc/units"
	"github.com/nova-desktop/nova/internal/rpc"
)

// Exit is how the last run ended.
type Exit struct {
	Code   int    `json:"code"`
	Signal bool   `json:"signal"` // Code is the number of a signal
	At     string `json:"at,omitempty"`
	Text   string `json:"text"`
	Cause  string `json:"cause"`
}

type Trigger struct {
	Name  string `json:"name"`
	Armed bool   `json:"armed"`
}

type Project struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Service is one service for people. Known is the key of an explanation in the
// interface; Title is what its definition says.
type Service struct {
	Unit     string    `json:"unit"`
	Name     string    `json:"name"`
	Title    string    `json:"title"`
	Known    string    `json:"known,omitempty"`
	Group    string    `json:"group"` // mine, applications, system, personal
	State    string    `json:"state"`
	Since    string    `json:"since,omitempty"`
	Memory   uint64    `json:"memory"`
	Project  *Project  `json:"project,omitempty"`
	Vital    string    `json:"vital,omitempty"` // ssh, network, names, time, core, nova, chosen
	Can      []string  `json:"can"`
	Triggers []Trigger `json:"triggers"`
	Restarts uint32    `json:"restarts"`
	Exit     *Exit     `json:"exit,omitempty"`
	AtStart  string    `json:"atStart,omitempty"` // enabled, disabled, static, ...
	// Mode is how it begins: server, needed or never. Missing: it runs, and
	// would not be there after a restart of the server.
	Mode    string `json:"mode"`
	Missing bool   `json:"missing,omitempty"`
	// Own: NOVA has created it. Seen: its failure is known and does not matter.
	Own  bool `json:"own,omitempty"`
	Seen bool `json:"seen,omitempty"`
}

type listIn struct {
	// Group is mine, applications, system, failed, personal or all. Nothing
	// means mine and failed.
	Group string `json:"group,omitempty"`
	Sort  string `json:"sort,omitempty"` // state (the start), name, memory
}

func (in *listIn) check() error {
	if in.Sort == "" {
		in.Sort = "state"
	}
	if !slices.Contains([]string{"", units.Mine, units.Applications, units.System, units.Failed, units.Personal, "all"}, in.Group) {
		return fault.Invalid("group", "Choose one of the offered groups.")
	}
	if !slices.Contains([]string{"state", "name", "memory"}, in.Sort) {
		return fault.Invalid("sort", "Choose state, name or memory.")
	}
	return nil
}

type listOut struct {
	Seq      int64          `json:"seq,omitempty"`
	Services []Service      `json:"services"`
	Counts   map[string]int `json:"counts"`
	// Changes are the ones of the safety timer, the latest first.
	Changes []Waiting `json:"changes"`
	Now     string    `json:"now"`     // the clock of the server
	Minutes int       `json:"minutes"` // that the safety timer waits, from the settings
	// Personal says why the person's own services are missing.
	Personal *fault.Fault `json:"personal,omitempty"`
}

// placed marks a service that was adopted together with a project (INS-13).
// The mark is only shown; rights follow m.object.
func (m *Module) placed(c *core.Ctx, s *Service) {
	f, ok := core.Use[interface {
		Placed(kind, location string) (core.Object, bool)
	}](m.k, "ins.found")
	if !ok || s.Project != nil {
		return
	}
	if o, ok := f.Placed("services", s.Unit); ok && o.ID != "" && c.Sees(o) {
		s.Project = &Project{o.ID, o.Name}
	}
}

func (m *Module) view(l *look, u *units.Unit) Service {
	s := Service{Unit: u.Name, Name: short(u.Name), Title: u.Description, Known: u.Known(), Group: u.GroupOf(), State: l.state(u), Can: []string{}, Triggers: []Trigger{},
		Restarts: u.Restarts, AtStart: u.FileState, Vital: m.vital(u), Mode: helper.ModeOf(u), Own: m.own(u.Name), Seen: m.marked(u)}
	s.Missing = missing(u, func(n string) bool { return l.armed[n] })
	if s.Title == u.Name {
		s.Title = ""
	}
	if !u.Since.IsZero() {
		s.Since = core.FormatTime(u.Since)
	}
	if u.Main != 0 || s.State == units.Running {
		s.Memory = memory(u)
	}
	if id, name := m.project(u); id != "" {
		s.Project = &Project{id, name}
	}
	for _, n := range u.TriggeredBy {
		s.Triggers = append(s.Triggers, Trigger{n, l.armed[n]})
	}
	if s.State == units.Failed || !u.Ended.IsZero() && s.State != units.Running && u.ExitCode != 0 {
		s.Exit = &Exit{Code: u.ExitCode, Signal: u.ExitSignal, Text: ended(u), Cause: cause(u)}
		if !u.Ended.IsZero() {
			s.Exit.At = core.FormatTime(u.Ended)
		}
	}
	on := s.State == units.Running || s.State == units.Starting || s.State == units.Done
	switch {
	case units.Never(s.Vital) || s.State == units.Masked || u.Load != "loaded":
	case on:
		if u.CanReload && s.State == units.Running {
			s.Can = append(s.Can, "reload")
		}
		s.Can = append(s.Can, "restart")
		if s.Vital == "" {
			s.Can = append(s.Can, "stop")
		}
	default:
		if s.Vital != units.Network {
			s.Can = append(s.Can, "start")
		}
		if s.Vital == "" && slices.ContainsFunc(s.Triggers, func(t Trigger) bool { return t.Armed }) {
			s.Can = append(s.Can, "stop") // that is, what would wake it
		}
	}
	return s
}

var rank = map[string]int{units.Failed: 0, units.Stopping: 1, units.Starting: 1, units.Running: 2, units.Waits: 3, units.Done: 4, units.Off: 5, units.Masked: 6}

func (m *Module) build(c *core.Ctx, l *look, own []*units.Unit, in listIn) listOut {
	out := listOut{Services: []Service{}, Counts: map[string]int{units.Mine: 0, units.Applications: 0, units.System: 0, units.Failed: 0, units.Personal: 0}, Changes: []Waiting{}, Now: core.Now(), Minutes: m.k.Settings.Int(setMinutes)}
	add := func(s Service) {
		out.Counts[s.Group]++
		if s.State == units.Failed && !s.Seen {
			out.Counts[units.Failed]++
		}
		fits := in.Group == "all" || in.Group == s.Group || (in.Group == "" || in.Group == units.Failed) && s.State == units.Failed || in.Group == "" && s.Group == units.Mine
		if fits {
			out.Services = append(out.Services, s)
		}
	}
	all := c.MayAll("services.read")
	for _, u := range l.units {
		if all || c.MayAt("services.read", m.object(u)) {
			s := m.view(l, u)
			m.placed(c, &s)
			add(s)
		}
	}
	none := &look{}
	for _, u := range own {
		s := m.view(none, u)
		// The own area has other names and no protection. Its services are
		// shown, not controlled.
		s.Group, s.Can, s.Vital, s.Project, s.Missing = units.Personal, []string{}, "", nil, false
		if u.GroupOf() != units.Mine && s.State != units.Running && s.State != units.Failed && u.FileState != "enabled" {
			continue // parts of the system that every account has and nobody uses
		}
		add(s)
	}
	m.mu.Lock()
	now := time.Now()
	for _, w := range m.changes {
		if u := l.units[w.Unit]; !all && (u == nil || !c.MayAt("services.read", m.object(u))) {
			continue
		}
		w.Left = max(0, int(w.until.Sub(now)/time.Second))
		out.Changes = append(out.Changes, w)
	}
	m.mu.Unlock()
	slices.SortFunc(out.Services, func(a, b Service) int {
		first := 0
		switch in.Sort {
		case "state":
			first = rank[a.State] - rank[b.State]
		case "memory":
			first = cmp.Compare(b.Memory, a.Memory)
		}
		return cmp.Or(first, cmp.Compare(a.Name, b.Name), cmp.Compare(a.Group, b.Group))
	})
	return out
}

// personal asks the worker for the services of the person's own area.
func (m *Module) personal(c *core.Ctx) ([]*units.Unit, *fault.Fault) {
	if !m.k.Settings.Bool(setPersonal) {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(c, 5*time.Second)
	defer cancel()
	l, err := core.Call[[]*units.Unit](c.With(ctx), c.Worker(), "svc.personal", struct{}{})
	if err != nil {
		return nil, fault.From(err)
	}
	return l, nil
}

// print is the part of a list that decides whether it is sent again.
func (o listOut) print() string {
	h := fnv.New64a()
	x := o
	x.Now, x.Seq = "", 0
	x.Services = slices.Clone(o.Services)
	for i := range x.Services {
		x.Services[i].Memory >>= 20
	}
	x.Changes = slices.Clone(o.Changes)
	for i := range x.Changes {
		x.Changes[i].Left = 0
	}
	_ = json.NewEncoder(h).Encode(x)
	return strconv.FormatUint(h.Sum64(), 36)
}

type unitIn struct {
	Unit string `json:"unit"`
}

// Effect is what an action does besides its target.
type Effect struct {
	Others []string `json:"others"`          // also stop or start again
	Class  string   `json:"class,omitempty"` // protected because of By
	By     string   `json:"by,omitempty"`
}

type details struct {
	Service
	File      string            `json:"file,omitempty"`
	Account   string            `json:"account,omitempty"`
	Aliases   []string          `json:"aliases"`
	Needs     []string          `json:"needs"`
	NeededBy  []string          `json:"neededBy"`
	Conflicts []string          `json:"conflicts"`
	Ports     []int             `json:"ports"`
	Effects   map[string]Effect `json:"effects"` // of stop, restart and reload
}

var errGone = fault.New(404, "SVC-GONE", "This service does not exist on this server.", "Look at the list again.")

// find examines a service as the helper will. The helper decides; this only
// lets the person know before.
func (m *Module) find(ctx context.Context, name string, actions ...string) (*units.Unit, map[string]units.Effect, error) {
	ctx, cancel := context.WithTimeout(ctx, patient)
	defer cancel()
	b, err := m.open(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer b.Close()
	u, err := b.Resolve(ctx, name)
	if errors.Is(err, units.ErrNoUnit) {
		return nil, nil, errGone
	}
	if err != nil {
		return nil, nil, err
	}
	k := b.Lookup(ctx)
	out := map[string]units.Effect{}
	for _, a := range actions {
		out[a] = units.EffectOf(u, a, k.Unit, units.Judged(k.Unit, m.vital))
	}
	return u, out, units.Silent(k.Err)
}

func only(l []string, keep func(string) bool) []string {
	out := []string{}
	for _, n := range l {
		if keep(n) {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out
}

func (m *Module) details(c *core.Ctx, in unitIn) (out details, err error) {
	l, err := m.present(c)
	if err != nil {
		return out, err
	}
	u, effects, err := m.find(c, in.Unit, "stop", "restart", "reload")
	if err != nil {
		return out, err
	}
	out = details{Service: m.view(l, u), File: u.File, Account: u.Account, Effects: map[string]Effect{}, Ports: []int{}}
	service := func(n string) bool {
		return n != u.Name && l.units[n] != nil && c.MayAt("services.read", m.object(l.units[n]))
	}
	m.placed(c, &out.Service)
	out.Aliases = only(u.Names, func(n string) bool { return n != u.Name })
	out.Needs = only(slices.Concat(u.Requires, u.Wants, u.BindsTo), service)
	out.NeededBy = only(slices.Concat(u.RequiredBy, u.BoundBy, u.ConsistsOf), service)
	out.Conflicts = only(slices.Concat(u.Conflicts, u.ConflictedBy), service)
	for a, e := range effects {
		x := Effect{Others: only(e.Others, func(n string) bool { return l.units[n] == nil || c.MayAt("services.read", m.object(l.units[n])) }), Class: e.Class, By: e.By}
		out.Effects[a] = x
	}
	if out.State == units.Running && c.Can("ports.read") {
		// Extra information; the service is shown without it as well.
		if p, err := core.Call[[]ports.Entry](c, c.Helper(), "prv.ports", struct{}{}); err == nil {
			for _, e := range p {
				if e.Unit.Kind == "service" && (e.Unit.Name == u.Name || e.Unit.Name+".service" == u.Name) && !slices.Contains(out.Ports, e.Port) {
					out.Ports = append(out.Ports, e.Port)
				}
			}
			slices.Sort(out.Ports)
		}
	}
	return out, nil
}

// locate finds the project of a service.
func (m *Module) locate(ctx context.Context, _ *core.Person, o core.Object) ([]core.Object, bool) {
	u, _, err := m.find(ctx, o.ID)
	if err != nil {
		return nil, false
	}
	return []core.Object{m.object(u)}, true
}

func (m *Module) registerRead() {
	m.k.Locate("service", m.locate)
	m.k.Lists("service", func(ctx context.Context) (out []core.Object) {
		l, err := m.present(ctx)
		if err != nil {
			return nil
		}
		for _, u := range l.units {
			out = append(out, m.object(u))
		}
		return out
	})
	see := func(name string) core.Action { return core.Action{Name: name, Feature: "SVC-01"} }
	core.Handle(m.k, see("services.list"), func(c *core.Ctx, in listIn) (listOut, error) {
		if err := in.check(); err != nil {
			return listOut{}, err
		}
		l, err := m.present(c)
		if err != nil {
			return listOut{}, err
		}
		own, missing := m.personal(c)
		out := m.build(c, l, own, in)
		out.Personal = missing
		return out, nil
	})
	core.Handle(m.k, see("services.get"), m.details)
	core.Stream(m.k, see("services.watch"), func(c *core.Ctx, in listIn, s *rpc.Stream) error {
		if err := in.check(); err != nil {
			return err
		}
		defer m.hold()()
		var own []*units.Unit
		var missing *fault.Fault
		asked, print, seq := time.Time{}, "", int64(0)
		t := time.NewTicker(5 * time.Second) // for the memory in use
		defer t.Stop()
		for {
			l, wake := m.next()
			switch {
			case l == nil: // the first look is under way
			case l.err != nil:
				return l.err // the interface connects again by itself
			default:
				if time.Since(asked) > 10*time.Second {
					own, missing = m.personal(c)
					asked = time.Now()
				}
				out := m.build(c, l, own, in)
				out.Personal = missing
				if p := out.print(); p != print {
					print = p
					seq++
					out.Seq = seq
					if err := s.Send(out); err != nil {
						return err
					}
				}
			}
			select {
			case <-c.Done():
				return c.Err()
			case <-wake:
			case <-t.C:
			}
		}
	})
}
