package prv

import (
	"context"
	"fmt"
	"hash/fnv"
	"os/user"
	"runtime"
	"slices"
	"strconv"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/mon/procs"
	"github.com/nova-desktop/nova/internal/modules/prv/ports"
	"github.com/nova-desktop/nova/internal/rpc"
)

type Project struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Port is one door as a person may see it.
type Port struct {
	Port      int      `json:"port"`
	Addresses []string `json:"addresses"`
	Only6     bool     `json:"only6"`
	Own       bool     `json:"own"`
	Account   string   `json:"account,omitempty"`
	// Hidden: a program of another person whose name this person may not see.
	Hidden   bool       `json:"hidden"`
	ID       int        `json:"id,omitempty"`
	Start    uint64     `json:"start,omitempty"`
	Started  string     `json:"started,omitempty"`
	Program  string     `json:"program,omitempty"`
	Line     string     `json:"line,omitempty"`
	Certain  bool       `json:"certain"`
	Maybe    []string   `json:"maybe,omitempty"`
	Unit     procs.Unit `json:"unit"`
	Kind     ports.Kind `json:"kind"`
	Forwards int        `json:"forwards,omitempty"`
	Reach    string     `json:"reach"`
	Around   bool       `json:"around"`
	New      bool       `json:"new"`
	Project  *Project   `json:"project,omitempty"`
	// Closed says why no preview is possible: nova, engine, database, outer,
	// foreign. Empty if it is.
	Closed string `json:"closed,omitempty"`
}

type listIn struct {
	Show string `json:"show"` // own (start) or all
	Sort string `json:"sort"` // reach (start), port or program
}

func (in *listIn) check() error {
	if in.Show == "" {
		in.Show = "own"
	}
	if in.Sort == "" {
		in.Sort = "reach"
	}
	if in.Show != "own" && in.Show != "all" {
		return fault.Invalid("show", "Choose own projects or everything.")
	}
	if in.Sort != "reach" && in.Sort != "port" && in.Sort != "program" {
		return fault.Invalid("sort", "Choose port, program or reach.")
	}
	return nil
}

type listOut struct {
	Seq     int64  `json:"seq"`
	Ports   []Port `json:"ports"`
	Others  int    `json:"others"`  // left out of the choice "own"
	Gate    int    `json:"gate"`    // port of the previews, for the tunnel
	Version string `json:"version"` // changes with the content
}

type workerList struct {
	UID     uint32        `json:"uid"`
	Entries []ports.Entry `json:"entries"`
}

// raw asks the person's own worker, and the helper only for programs that the
// worker could not name.
func (m *Module) raw(c *core.Ctx) (workerList, error) {
	l, err := core.Call[workerList](c, c.Worker(), "prv.ports", struct{}{})
	if err != nil {
		return l, err
	}
	if !slices.ContainsFunc(l.Entries, func(e ports.Entry) bool { return !e.Certain }) {
		return l, nil
	}
	more, err := core.Call[[]ports.Entry](c, c.Helper(), "prv.ports", struct{}{})
	if err != nil {
		m.k.Log.Warn("the helper did not list the ports", "err", err)
		return l, nil
	}
	for i, e := range l.Entries {
		if e.Certain {
			continue
		}
		for _, x := range more {
			if x.Certain && x.Port == e.Port && x.UID == e.UID && slices.Equal(x.Inodes, e.Inodes) {
				l.Entries[i] = x
			}
		}
	}
	return l, nil
}

func (m *Module) project(person *core.Person, port int) *Project {
	p, ok := core.Use[Projects](m.k, "prj.ports")
	if !ok || person == nil {
		return nil
	}
	id, name, ok := p.PortOf(port)
	if !ok || !p.MaySee(person, id) {
		return nil
	}
	return &Project{id, name}
}

// covered tells whether the person holds a permission on what uses a port:
// the project if it belongs to one, their own programs, or else everything.
func (m *Module) covered(p *core.Person, permission string, port int, own bool) bool {
	if m.k.Everywhere(p, permission) {
		return true
	}
	if x, ok := core.Use[Projects](m.k, "prj.ports"); ok {
		if id, _, ok := x.PortOf(port); ok {
			return m.k.MayIn(p, permission, id)
		}
	}
	return own && m.k.Allowed(p, permission)
}

// closed is the one decision about who may preview what.
func (m *Module) closed(c *core.Ctx, uid uint32, e ports.Entry) string {
	if r := m.reserved(e.Port); r != "" {
		return r
	}
	if e.Unit.Kind == "nova" {
		return "nova"
	}
	k := ports.KindOf(e.Program, e.Port)
	if k.Class == ports.Engine {
		return "engine"
	}
	if _, ok := ports.Local(e.Addresses, e.Only6); !ok {
		return "outer"
	}
	if !m.covered(c.Person, "previews.open", e.Port, e.UID == uid) {
		return "foreign"
	}
	if e.UID != uid && m.project(c.Person, e.Port) == nil && !c.MayAll("server.power") {
		return "foreign"
	}
	// A program that could be one of several is not shown if one of them is
	// the engine.
	for _, n := range e.Maybe {
		if ports.KindOf(n, 0).Class == ports.Engine {
			return "engine"
		}
	}
	if k.Class == ports.Database {
		return "database"
	}
	return ""
}

func (m *Module) view(c *core.Ctx, uid uint32, e ports.Entry) Port {
	p := Port{Port: e.Port, Addresses: e.Addresses, Only6: e.Only6, Own: e.UID == uid, Kind: ports.KindOf(e.Program, e.Port), Reach: e.Reach, Around: e.Around,
		Forwards: e.Forwards, Project: m.project(c.Person, e.Port), Closed: m.closed(c, uid, e)}
	personal := e.Unit.Kind == "session" || e.Unit.Kind == "personal" || e.Unit.ID == ""
	p.Hidden = !p.Own && personal && p.Project == nil && !c.MayAll("server.power") || !m.covered(c.Person, "ports.read", e.Port, p.Own)
	if p.Hidden {
		p.Kind = ports.Kind{ID: "program", Class: ports.Other}
		return p
	}
	p.Account, p.ID, p.Start, p.Started, p.Program, p.Line = e.Account, e.ID, e.Start, e.Started, e.Program, e.Line
	p.Certain, p.Maybe, p.Unit = e.Certain, e.Maybe, e.Unit
	return p
}

func doorKey(e ports.Entry) string { return strconv.Itoa(e.Port) + "/" + strconv.Itoa(int(e.UID)) }

const newFor = time.Minute

// notice remembers doors and announces new ones.
func (m *Module) notice(l []ports.Entry) {
	now := m.now()
	m.mu.Lock()
	var fresh []ports.Entry
	there := map[string]bool{}
	for _, e := range l {
		k := doorKey(e)
		there[k] = true
		if _, ok := m.seen[k]; ok {
			continue
		}
		if m.settled {
			m.seen[k] = now
			fresh = append(fresh, e)
		} else {
			m.seen[k] = time.Time{}
		}
	}
	for k := range m.seen {
		if !there[k] {
			delete(m.seen, k)
		}
	}
	m.settled = true
	m.mu.Unlock()
	for _, e := range fresh {
		d := core.Data{"port": e.Port, "reach": e.Reach}
		// The name of a person's own program is not for everybody.
		if e.Unit.Kind == "service" || e.Unit.Kind == "container" {
			d["program"] = e.Program
		}
		o := core.Object{Kind: "port", ID: strconv.Itoa(e.Port), Name: strconv.Itoa(e.Port)}
		if p, ok := core.Use[Projects](m.k, "prj.ports"); ok {
			if id, _, ok := p.PortOf(e.Port); ok {
				o.Project = id
			}
		}
		m.k.Emit("port.opened", o, d)
	}
}

func (m *Module) isNew(e ports.Entry) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	at, ok := m.seen[doorKey(e)]
	return ok && !at.IsZero() && m.now().Sub(at) < newFor
}

func (m *Module) list(c *core.Ctx, in listIn) (out listOut, err error) {
	if err := in.check(); err != nil {
		return out, err
	}
	l, err := m.raw(c)
	if err != nil {
		return out, err
	}
	m.notice(l.Entries)
	out.Ports, out.Gate = []Port{}, m.gate
	h := fnv.New64a()
	for _, e := range l.Entries {
		p := m.view(c, l.UID, e)
		if p.New = m.isNew(e); in.Show == "own" && !p.Own && p.Project == nil {
			out.Others++
			continue
		}
		out.Ports = append(out.Ports, p)
		fmt.Fprint(h, p.Port, p.ID, p.Start, p.Addresses, p.New, p.Project != nil, ";")
	}
	fmt.Fprint(h, out.Others)
	out.Version = strconv.FormatUint(h.Sum64(), 36)
	slices.SortStableFunc(out.Ports, func(a, b Port) int {
		switch {
		case in.Sort == "reach" && a.Reach != b.Reach:
			if ports.Wider(a.Reach, b.Reach) {
				return -1
			}
			return 1
		case in.Sort == "program" && a.Program != b.Program:
			if a.Program < b.Program {
				return -1
			}
			return 1
		}
		return a.Port - b.Port
	})
	return out, nil
}

// fingerprint is cheap: Core reads the kernel's table itself and asks the
// other parts only after a change.
func (m *Module) fingerprint() uint64 {
	l, err := m.table()
	if err != nil {
		return 0
	}
	h := uint64(0)
	for _, x := range l {
		f := fnv.New64a()
		fmt.Fprint(f, x.Port, x.Address, x.UID, x.Inode)
		h += f.Sum64()
	}
	return h
}

func lookEvery() time.Duration {
	if runtime.GOOS != "linux" {
		return 4 * time.Second // development; the look is expensive there
	}
	return time.Second
}

func (m *Module) registerList() {
	core.Handle(m.k, core.Action{Name: "ports.list", Feature: "PRV-01"}, func(c *core.Ctx, in listIn) (listOut, error) { return m.list(c, in) })
	core.Stream(m.k, core.Action{Name: "ports.watch", Feature: "PRV-01"}, func(c *core.Ctx, in listIn, s *rpc.Stream) error {
		if err := in.check(); err != nil {
			return err
		}
		last, version, seq := uint64(0), "", int64(0)
		t := time.NewTicker(lookEvery())
		defer t.Stop()
		var mark time.Time // when "new" marks have to be taken away again
		for {
			if f := m.fingerprint(); f != last || version == "" || !mark.IsZero() && time.Now().After(mark) {
				last = f
				ctx, cancel := context.WithTimeout(c, 20*time.Second)
				out, err := m.list(c.With(ctx), in)
				cancel()
				if err != nil {
					return err
				}
				mark = time.Time{}
				if slices.ContainsFunc(out.Ports, func(p Port) bool { return p.New }) {
					mark = time.Now().Add(newFor + time.Second)
				}
				if out.Version != version {
					version = out.Version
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
			case <-t.C:
			}
		}
	})
}

// accountUID is only used for names in messages.
func accountName(uid uint32) string {
	if u, err := user.LookupId(strconv.Itoa(int(uid))); err == nil {
		return u.Username
	}
	return strconv.Itoa(int(uid))
}
