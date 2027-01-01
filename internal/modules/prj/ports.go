package prj

import (
	"cmp"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/diag"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/prj"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
)

const portsMax = 1000

var rangeRule = regexp.MustCompile(`^\s*(\d{4,5})\s*(?:to|-|–)\s*(\d{4,5})\s*$`)

func parseRange(s string) (from, to int, err error) {
	x := rangeRule.FindStringSubmatch(s)
	if x == nil {
		return 0, 0, fault.Invalid("value", "Write a range such as 3000 to 3999.")
	}
	from, _ = strconv.Atoi(x[1])
	to, _ = strconv.Atoi(x[2])
	if from < 1024 || to > 65535 || to-from < 9 {
		return 0, 0, fault.Invalid("value", "Choose at least ten ports between 1024 and 65535.")
	}
	return from, to, nil
}

// novas are the doors of NOVA itself. No project ever gets them.
func novas() []int {
	return []int{8443, 8444, diag.Port(), diag.PreviewPort()}
}

// usual ports belong to well-known services and are not given out by NOVA.
var usual = []int{1433, 1521, 2049, 2375, 2376, 3128, 3306, 3389, 5432, 5672, 5900, 6379, 6443, 9000, 9090, 9200, 11211, 27017}

// reserve gives each part that listens a port of its own.
func (m *Module) reserve(c *core.Ctx, id string) error {
	p := m.get(id)
	if p == nil {
		return fault.NotFound()
	}
	for _, x := range p.Parts {
		if x.Port && x.Number == 0 {
			if _, err := m.give(c, id, x.ID, 0); err != nil {
				return err
			}
		}
	}
	return nil
}

// give reserves a port: the wanted one, or the first that nobody has reserved
// and nobody uses.
func (m *Module) give(c *core.Ctx, id, part string, want int) (int, error) {
	for range 5 {
		port, err := m.choose(c, id, part, want)
		if err != nil {
			return 0, err
		}
		err = m.change(c, func(tx *sql.Tx) error {
			var n int
			if err := tx.QueryRow(`SELECT count(*) FROM prj_ports`).Scan(&n); err != nil {
				return err
			}
			if n >= portsMax {
				return fault.New(409, "PRJ-PORTS-FULL", "1,000 ports are reserved, and that is the limit.", "Release ports that are not needed any more.")
			}
			// Between choosing and writing somebody else may have been faster.
			var other string
			if err := tx.QueryRow(`SELECT project FROM prj_ports WHERE port=? AND NOT (project=? AND part=?)`, port, id, part).Scan(&other); err == nil {
				return errTaken
			} else if !none(err) {
				return err
			}
			if _, err := tx.Exec(`DELETE FROM prj_ports WHERE project=? AND part=?`, id, part); err != nil {
				return err
			}
			if _, err := tx.Exec(`UPDATE prj_parts SET real_port=0 WHERE project=? AND id=?`, id, part); err != nil {
				return err
			}
			_, err := tx.Exec(`INSERT INTO prj_ports VALUES (?,?,?)`, port, id, part)
			return err
		})
		if errors.Is(err, errTaken) && want == 0 {
			continue
		}
		return port, err
	}
	return 0, errTaken
}

var errTaken = fault.New(409, "PRJ-PORT", "This port was taken a moment ago.", "Try again.")

func (m *Module) choose(c *core.Ctx, id, part string, want int) (int, error) {
	if want == 0 {
		from, to, err := parseRange(m.k.Settings.String(setRange))
		if err != nil {
			return 0, err
		}
		l := []int{}
		own := novas()
		m.mu.RLock()
		for n := from; n <= to; n++ {
			if m.holder(n) == nil && !slices.Contains(usual, n) && !slices.Contains(own, n) {
				l = append(l, n)
			}
		}
		m.mu.RUnlock()
		out, err := core.Call[prj.FreeOut](c, c.Worker(), "prj.free-port", prj.PortsIn{Ports: l[:min(len(l), 2000)]})
		if err != nil {
			return 0, err
		}
		if out.Port == 0 {
			return 0, fault.New(409, "PRJ-PORTS-FULL", fmt.Sprintf("No port from %d to %d is free.", from, to), "Release ports that are not needed, or choose a larger range in the settings.")
		}
		return out.Port, nil
	}
	switch {
	case want > 0 && want < 1024:
		return 0, fault.New(409, "PRJ-PORT-LOW", "Ports below 1024 need special rights on Linux, and programs of projects do not get them.", "Choose a port from 1024 on. A public address leads visitors to it.")
	case want < 0 || want > 65535:
		return 0, fault.Invalid("port", "Choose a port from 1024 to 65535.")
	case slices.Contains(novas(), want):
		return 0, fault.Spec("PRJ-14-E1").With("port", want).With("mine", false)
	}
	m.mu.RLock()
	h := m.holder(want)
	if h != nil {
		h = h.clone()
	}
	m.mu.RUnlock()
	if h != nil && h.ID != id {
		f := fault.Spec("PRJ-14-E1").With("port", want)
		name := "another project"
		if m.sees(c.Person, h) {
			name = "“" + h.Name + "”"
			f = f.With("project", h.ID).With("name", h.Name)
		}
		f.Message = fmt.Sprintf("Port %d belongs to %s, which is stopped.", want, name)
		if h.live() {
			f.Message = fmt.Sprintf("Port %d is used by %s.", want, name)
		}
		return 0, f
	}
	if h != nil {
		return want, nil
	}
	l, err := core.Call[[]prj.Taken](c, c.Worker(), "prj.ports", prj.PortsIn{Ports: []int{want}})
	if err != nil {
		return 0, err
	}
	if len(l) > 0 {
		f := fault.Spec("PRJ-14-E1").With("port", want).With("program", l[0].Program)
		f.Message = fmt.Sprintf("Port %d is used by %s.", want, cmp.Or(quoted(l[0].Program), "another program"))
		return 0, f
	}
	return want, nil
}

func quoted(s string) string {
	if s == "" {
		return ""
	}
	return "“" + s + "”"
}

// holder finds the project of a port; the lock is held by the caller.
func (m *Module) holder(port int) *Project {
	for _, p := range m.all {
		for _, x := range p.Parts {
			if x.Number == port || x.Real == port || x.Now != nil && x.Now.Running() && slices.ContainsFunc(x.Now.Listen, func(l unit.Listen) bool { return l.Port == port }) {
				return p
			}
		}
	}
	return nil
}

// Ports is offered as "prj.ports".
type Ports struct{ m *Module }

// PortOf names the project that uses or has reserved a port. It answers from
// memory.
func (s Ports) PortOf(port int) (project, name string, ok bool) {
	s.m.mu.RLock()
	p := s.m.holder(port)
	s.m.mu.RUnlock()
	if p != nil {
		return p.ID, p.Name, true
	}
	// A release of one of the projects.
	if d, ok := core.Use[interface {
		PortOf(port int) (app, project string, ok bool)
	}](s.m.k, "dep"); ok {
		if app, project, ok := d.PortOf(port); ok {
			return project, app, true
		}
	}
	return "", "", false
}

// MaySee tells whether a person has access to a project.
func (s Ports) MaySee(person *core.Person, project string) bool {
	p := s.m.get(project)
	return p != nil && s.m.sees(person, p)
}

// SetPort gives a project another port. It counts from the next start.
func (s Ports) SetPort(c *core.Ctx, project string, from, to int) error {
	p, err := s.m.own(c, project)
	if err != nil {
		return err
	}
	for _, x := range p.Parts {
		if x.Number == from || x.Real == from {
			_, err := s.m.give(c, project, x.ID, to)
			return err
		}
	}
	return fault.New(409, "PRJ-PORT-UNKNOWN", fmt.Sprintf("Port %d does not belong to this project.", from), "Look at its ports again.")
}

// Entry is one port of a project.
type Entry struct {
	Port    int    `json:"port"`
	Part    string `json:"part"`
	Name    string `json:"name"`
	Running bool   `json:"running"`
	Open    bool   `json:"open"` // listens to more than this server
	Actual  int    `json:"actual,omitempty"`
	// Live is where the program answers right now, also after another port was
	// reserved for its next start. 0 if it does not run.
	Live int `json:"-"`
}

// Of lists the ports of a project.
func (s Ports) Of(project string) []Entry {
	out := []Entry{}
	p := s.m.get(project)
	if p == nil {
		return out
	}
	for _, x := range p.Parts {
		if x.Number == 0 {
			continue
		}
		e := Entry{Port: x.Number, Part: x.ID, Name: x.Name, Actual: x.Real}
		if x.Now != nil && x.Now.Running() {
			e.Running, e.Live = true, x.Now.Port
			e.Open = slices.ContainsFunc(x.Now.Listen, func(l unit.Listen) bool { return l.Open })
		}
		out = append(out, e)
	}
	return out
}
