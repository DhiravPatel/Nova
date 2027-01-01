package prv

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/mon/procs"
	"github.com/nova-desktop/nova/internal/modules/prv/ports"
)

// Holder answers "who has this port".
type Holder struct {
	Port int `json:"port"`
	// State is free, waiting (the network still waits for late packets; the
	// port becomes free by itself) or held.
	State  string `json:"state"`
	Holder *Port  `json:"holder,omitempty"`
	// Can is stop (an own program), or why not: system, foreign, nova,
	// unknown.
	Can string `json:"can,omitempty"`
	// Owner is the name of the person behind a foreign program.
	Owner string `json:"owner,omitempty"`
	// Supervisor starts the program again if it ends.
	Supervisor string `json:"supervisor,omitempty"`
	// Earlier: it looks like an earlier start of the same project.
	Earlier bool `json:"earlier"`
	// Suggest is the next port that is free.
	Suggest int          `json:"suggest"`
	Setter  bool         `json:"setter"` // another port can be remembered in the project
	Notice  *fault.Fault `json:"notice,omitempty"`
}

type portIn struct {
	Port    int    `json:"port"`
	Project string `json:"project,omitempty"` // that wants to start
}

func suggest(l []ports.Entry, m *Module, port int) int {
	taken := map[int]bool{}
	for _, e := range l {
		taken[e.Port] = true
	}
	pr, _ := core.Use[Projects](m.k, "prj.ports")
	for p := max(port+1, 1024); p < 65536; p++ {
		if taken[p] || m.reserved(p) != "" {
			continue
		}
		if pr != nil {
			if _, _, ok := pr.PortOf(p); ok {
				continue // reserved by a project that is not running
			}
		}
		return p
	}
	return 0
}

var serviceNames = map[string]string{"web-server": "the web server", "ssh": "the SSH server", "postgres": "PostgreSQL", "mysql": "MySQL", "redis": "Redis", "mongodb": "MongoDB",
	"names": "the name service", "mail": "the mail server", "engine": "the container engine"}

func (m *Module) holder(c *core.Ctx, in portIn) (Holder, *ports.Entry, error) {
	out := Holder{Port: in.Port, State: "free"}
	if in.Port < 1 || in.Port > 65535 {
		return out, nil, fault.Invalid("port", "Enter a port from 1 to 65535.")
	}
	l, err := m.raw(c)
	if err != nil {
		return out, nil, err
	}
	out.Suggest = suggest(l.Entries, m, in.Port)
	if in.Project != "" {
		if p, ok := core.Use[PortSetter](m.k, "prj.ports"); ok && p != nil {
			out.Setter = true
		}
	}
	i := slices.IndexFunc(l.Entries, func(e ports.Entry) bool { return e.Port == in.Port })
	if i < 0 {
		if ports.Leaving(in.Port) {
			out.State = "waiting"
		}
		return out, nil, nil
	}
	e := l.Entries[i]
	v := m.view(c, l.UID, e)
	out.State, out.Holder = "held", &v
	if e.Unit.Kind == "service" || e.Unit.Kind == "personal" {
		out.Supervisor = e.Unit.Name
	}
	switch {
	case !m.covered(c.Person, "projects.run", in.Port, e.UID == l.UID):
		out.Can, out.Supervisor = "foreign", ""
		out.Notice = fault.Spec("PRV-06-E2")
		out.Notice.Message = "This program belongs to another project."
		out.Notice.Next = "Use another port, or ask somebody who looks after it."
	case m.reserved(in.Port) == "nova" || e.Unit.Kind == "nova":
		out.Can = "nova"
	case e.Unit.Kind == "service" || e.Unit.Kind == "system" || e.UID != l.UID && e.UID < 1000 && e.Unit.Kind != "container":
		out.Can = "system"
		name := serviceNames[v.Kind.ID]
		if name == "" {
			name = "the service " + strings.TrimSuffix(e.Unit.Name, ".service")
			if e.Unit.Kind == "system" || e.Unit.Name == "" {
				name = "the system"
			}
		}
		out.Notice = fault.Spec("PRV-06-E1")
		out.Notice.Message = fmt.Sprintf("Port %d belongs to %s.", in.Port, name)
		out.Notice.Next = "Use another port."
	case e.UID != l.UID:
		out.Can = "foreign"
		out.Owner = accountName(e.UID)
		if d, ok := core.Use[interface {
			NameOfAccount(account string) (string, bool)
		}](m.k, "iam"); ok {
			if n, ok := d.NameOfAccount(out.Owner); ok {
				out.Owner = n
			}
		}
		out.Notice = fault.Spec("PRV-06-E2")
		out.Notice.Message = fmt.Sprintf("This program belongs to %s.", out.Owner)
		out.Notice.Next = "Use another port, or ask them to stop it."
	case !e.Certain || e.ID == 0:
		out.Can = "unknown"
	default:
		out.Can = "stop"
		out.Earlier = in.Project != "" && v.Project != nil && v.Project.ID == in.Project
	}
	return out, &e, nil
}

type releaseIn struct {
	Port int `json:"port"`
	procs.Key
	// Name is the program that the person has seen.
	Name  string `json:"name"`
	Force bool   `json:"force,omitempty"`
}

func (in releaseIn) Object() core.Object {
	return core.Object{Kind: "program", ID: strconv.Itoa(in.ID), Name: in.Name}
}

type released struct {
	State      string `json:"state"`
	Port       string `json:"port"`
	Again      bool   `json:"again"`
	Supervisor string `json:"supervisor,omitempty"`
}

func (m *Module) registerConflict() {
	core.Handle(m.k, core.Action{Name: "ports.holder", Feature: "PRV-06", Risk: core.View, Fresh: core.No}, func(c *core.Ctx, in portIn) (Holder, error) {
		out, _, err := m.holder(c, in)
		return out, err
	})
	core.Handle(m.k, core.Action{Name: "ports.release", Feature: "PRV-06", Timeout: time.Minute}, func(c *core.Ctx, in releaseIn) (out released, err error) {
		h, e, err := m.holder(c, portIn{Port: in.Port})
		if err != nil {
			return out, err
		}
		if e == nil {
			return released{State: "ended", Port: h.State}, nil // it is gone already
		}
		c.Note("port", in.Port)
		c.Note("program", e.Program)
		c.Note("owner", e.Account)
		if h.Notice != nil {
			return out, h.Notice
		}
		if h.Can != "stop" {
			return out, fault.New(409, "PRV-HOLDER-"+strings.ToUpper(h.Can), "NOVA does not stop this program.", "Use another port.")
		}
		if e.ID != in.ID || e.Start != in.Start || e.Program != in.Name {
			return out, fault.New(409, "PRV-HOLDER-CHANGED", "Another program holds the port now.", "Look again who holds it.")
		}
		out, err = core.Call[released](c, c.Worker(), "prv.release", map[string]any{"port": in.Port, "id": in.ID, "start": in.Start, "force": in.Force})
		if err != nil {
			return out, err
		}
		if out.Again {
			out.Supervisor = h.Supervisor
		}
		c.Note("state", out.State)
		return out, nil
	})
	core.Handle(m.k, core.Action{Name: "ports.move", Feature: "PRV-06", Risk: core.Change, Fresh: core.No}, func(c *core.Ctx, in struct {
		Project string `json:"project"`
		From    int    `json:"from"`
		To      int    `json:"to"`
	}) (struct{}, error) {
		p, ok := core.Use[PortSetter](m.k, "prj.ports")
		if !ok {
			return struct{}{}, fault.New(409, "PRV-NO-PROJECT", "The port is set in the program itself.", "Change it in its settings or start line.")
		}
		if in.To < 1024 || in.To > 65535 || m.reserved(in.To) != "" {
			return struct{}{}, fault.Invalid("to", "Enter a port from 1024 to 65535 that is not used by NOVA.")
		}
		return struct{}{}, p.SetPort(c, in.Project, in.From, in.To)
	})
}
