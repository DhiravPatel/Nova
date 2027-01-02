package dom

import (
	"context"
	"database/sql"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/alr"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/mon"
)

// What other modules may use: core.Use[*dom.Module](k, "dom").

// Retarget leads all visitors of one part of a project to another port, in
// one step, and proves it before it returns: the releases use it to switch.
// port 0 goes back to the port that the project has reserved.
func (m *Module) Retarget(c *core.Ctx, project, service string, port int) error {
	if port != 0 {
		if port < 1024 || port > 65535 {
			return fault.Invalid("port", "Enter a port from 1024 to 65535.")
		}
		if err := notOwn(port); err != nil {
			return err
		}
	}
	if m.projectName(project) == "" {
		return fault.NotFound()
	}
	a := m.around()
	if port != 0 && a.known && len(a.listen[port]) == 0 {
		return m.quiet(nil, Target{Kind: "port", Port: port}, Seen{Address: ":" + strconv.Itoa(port)})
	}
	k := project + "/" + service
	if err := m.exchange(c, func(d *draft) error {
		used := false
		for _, r := range d.live() {
			used = used || slices.ContainsFunc(r.Routes, func(q Route) bool { return leadsTo(q, project, service) })
		}
		// Without an address nothing depends on a web server.
		d.loose = d.loose || !used
		if port == 0 {
			delete(d.ports, k)
		} else {
			d.ports[k] = port
		}
		d.step(func(tx *sql.Tx) error {
			if port == 0 {
				_, err := tx.Exec(`DELETE FROM dom_port WHERE project=? AND service=?`, project, service)
				return err
			}
			_, err := tx.Exec(`INSERT INTO dom_port VALUES (?,?,?) ON CONFLICT DO UPDATE SET port=excluded.port`, project, service, port)
			return err
		})
		return nil
	}); err != nil {
		return err
	}
	for _, r := range m.list() {
		if r.State == off {
			continue
		}
		for _, q := range r.Routes {
			if leadsTo(q, project, service) {
				c.EmitFor("route.changed", r.object(), core.Data{"name": r.name(), "path": q.Path, "target": m.label(m.around(), q)})
				break
			}
		}
	}
	return nil
}

func leadsTo(q Route, project, service string) bool {
	return slices.ContainsFunc(q.ways(), func(w Way) bool {
		return w.Target.Kind == app && w.Target.Project == project && (service == "" || w.Target.Service == service)
	})
}

// Notice shows a page instead of the addresses of a project: Resting,
// Maintenance, or "none".
func (m *Module) Notice(c *core.Ctx, project, kind, text string) error {
	if !slices.Contains([]string{none, Resting, Maintenance}, kind) {
		return fault.Invalid("notice", "Choose none, resting or maintenance.")
	}
	var l []*record
	for _, r := range m.list() {
		if r.Project == project && r.State != off {
			l = append(l, r)
		}
	}
	if len(l) == 0 {
		return nil
	}
	if err := m.exchange(c, func(d *draft) error {
		for _, r := range l {
			x, err := d.edit(r.ID)
			if err != nil {
				return err
			}
			x.Notice, x.NoticeText = kind, text
		}
		return nil
	}); err != nil {
		return err
	}
	for _, r := range l {
		c.EmitFor("route.changed", r.object(), core.Data{"name": r.name(), "path": "/", "target": mainLabel(m, r), "notice": kind})
	}
	return nil
}

// Of is one address of a project, for other modules.
type Of struct {
	ID, Name string
	Names    []string
	State    string
	Services []string // parts of the project to which it leads
}

// Shown is a folder whose files the front door hands out.
type Shown struct {
	Folder  string
	Names   []string
	Project string
}

// Folders are all folders of active addresses, for the search for secrets
// that anybody can download (SEC-10).
func (m *Module) Folders() []Shown {
	out := []Shown{}
	for _, r := range m.list() {
		if r.State == off {
			continue
		}
		for _, q := range r.Routes {
			for _, w := range q.ways() {
				if t := w.Target; t.Kind == folder && t.Folder != "" {
					out = append(out, Shown{t.Folder, slices.Clone(r.Names), r.Project})
				}
			}
		}
	}
	return out
}

func (m *Module) Addresses(project string) []Of {
	out := []Of{}
	for _, r := range m.list() {
		x := Of{ID: r.ID, Name: r.name(), Names: slices.Clone(r.Names), State: r.State}
		for _, q := range r.Routes {
			for _, w := range q.ways() {
				if t := w.Target; t.Kind == app && t.Project == project && !slices.Contains(x.Services, t.Service) {
					x.Services = append(x.Services, t.Service)
				}
			}
		}
		if r.State != off && project != "" && (r.Project == project || len(x.Services) > 0) {
			out = append(out, x)
		}
	}
	return out
}

// Unproven names the addresses of a project whose visitors have no valid
// certificate at this moment, for the readiness list (PRJ-13).
func (m *Module) Unproven(project string) []string {
	out := []string{}
	for _, a := range m.Addresses(project) {
		r := m.get(a.ID)
		if r == nil || r.Shield != "" { // a protective service answers visitors
			continue
		}
		m.mu.RLock()
		q := m.certs[r.Certificate]
		good := q != nil && q.good(m.now()) && q.fits(r.Names)
		m.mu.RUnlock()
		if !good {
			out = append(out, a.Name)
		}
	}
	return out
}

// namesOf is offered as "dom.names", which PRJ asks for its lists.
type namesOf struct{ m *Module }

// NamesOf returns the names that lead to a project, or to one part of it.
func (n namesOf) NamesOf(project, part string) []string {
	out := []string{}
	for _, a := range n.m.Addresses(project) {
		if part == "" || slices.Contains(a.Services, part) {
			out = append(out, shown(a.Name))
		}
	}
	return out
}

// ---- search, monitor, alerts --------------------------------------------------------

func (m *Module) find(c *core.Ctx, q dsk.Query) ([]dsk.Found, error) {
	out := []dsk.Found{}
	for _, r := range m.list() {
		if r.State == off || q.Project != "" && r.Project != q.Project || !m.sees(c.Person, r.Project) {
			continue
		}
		if !slices.ContainsFunc(r.Names, func(n string) bool { return strings.Contains(n, q.Text) || strings.Contains(shown(n), q.Text) }) {
			continue
		}
		out = append(out, dsk.Found{Kind: "address", ID: r.ID, Name: shown(r.name()), State: r.State, Project: m.projectName(r.Project)})
		if q.Limit > 0 && len(out) >= q.Limit {
			break
		}
	}
	return out, nil
}

// late tells whether a certificate needs a person: two thirds of its time
// are over and the attempts fail.
func late(q *cert, now time.Time) bool {
	if q.issued() && q.brief() {
		return q.Attempts >= 2 || core.ParseTime(q.End).Sub(now) < 48*time.Hour
	}
	return q.issued() && q.Attempts > 0 && (q.State == failed || q.State == expired) && q.used(now) >= 100.0*2/3
}

func (m *Module) conditions(context.Context) ([]alr.Condition, error) {
	out := []alr.Condition{}
	now := m.now()
	for _, r := range m.list() {
		q := m.certOf(r)
		if r.State == off || !late(q, now) {
			continue
		}
		x := alr.Condition{Rule: "certificate-ends-soon", Object: r.object(), Value: min(100, q.used(now)), Since: core.ParseTime(q.Start)}
		if q.Problem != nil {
			x.Detail = q.Problem.Message
		}
		out = append(out, x)
	}
	return out, nil
}

func (m *Module) troubles(context.Context) []mon.Finding {
	out := []mon.Finding{}
	now := m.now()
	for _, r := range m.list() {
		if q := m.certOf(r); r.State != off && late(q, now) {
			f := mon.Finding{State: "warning", Reason: "certificate-ends-soon", Object: r.object(), Since: core.ParseTime(r.Since)}
			if !q.good(now) {
				f.State = "critical"
			}
			out = append(out, f)
		}
	}
	return out
}

// ---- housekeeping ----------------------------------------------------------------------

const offLife = 30 * 24 * time.Hour

func (m *Module) tidyUp(ctx context.Context) {
	c := m.k.System(ctx, "domains.settle", "DOM-01")
	now := m.now()
	// A project may have been deleted while the web server could not be reached.
	if x, ok := m.projectsOf(); ok {
		known := map[string]bool{}
		for _, p := range x.All() {
			known[p.ID] = true
		}
		gone := map[string]bool{}
		for _, r := range m.list() {
			if r.Project != "" && r.State != off && !known[r.Project] {
				gone[r.Project] = true
			}
		}
		for id := range gone {
			if err := m.release(c, id); err != nil {
				m.k.Log.Warn("the addresses of a deleted project were not released", "project", id, "err", err)
			}
		}
	}
	if err := m.remember(c, func(d *draft) error {
		for id, r := range d.all {
			// A file that was taken over still waits for its way back.
			if r.State == off && r.File == "" && now.Sub(core.ParseTime(r.Since)) > offLife {
				d.drop(id)
			}
		}
		// Of the certificates that were replaced, only the way back stays.
		need := map[string]bool{}
		for _, r := range d.all {
			need[r.Certificate] = true
			if q := d.certs[r.Certificate]; q != nil {
				if f := d.certs[q.Former]; f.good(now) {
					need[q.Former] = true
				}
			}
		}
		for id, q := range d.certs {
			if need[id] {
				continue
			}
			delete(d.certs, id)
			d.step(func(tx *sql.Tx) error {
				_, err := tx.Exec(`DELETE FROM dom_certificate WHERE id=?`, id)
				return err
			})
			if q.issued() {
				d.keys = append(d.keys, id)
			}
		}
		return nil
	}); err != nil && ctx.Err() == nil {
		m.k.Log.Warn("old addresses were not removed", "err", err)
	}
	m.tidyTraffic(ctx)
}
