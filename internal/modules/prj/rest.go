package prj

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/bkp/plans"
	"github.com/nova-desktop/nova/internal/modules/run/follow"
)

// Putting a project to rest and waking it up (PRJ-11). Files, variables,
// secrets and databases stay where they are. Only what runs, rings or holds a
// port goes quiet.

// RestPlan is what the question shows.
type RestPlan struct {
	Project   string    `json:"project"`
	Name      string    `json:"name"`
	Parts     []string  `json:"parts"` // programs that stop
	Ports     []int     `json:"ports"`
	Apps      []RestApp `json:"apps"` // released applications that stop
	Addresses []string  `json:"addresses"`
	// Depends: other projects that use something of this one (PRJ-11-E1), and
	// Uses what this one needs from others.
	Depends []Link `json:"depends"`
	Uses    []Link `json:"uses"`
	Backups bool   `json:"backups"` // a last copy can be made
}

// RestApp is a released application in one environment.
type RestApp struct {
	App  string `json:"app"`
	Name string `json:"name"`
	Env  string `json:"env"`
}

// Link is a dependency between two projects.
type Link struct {
	Name string `json:"name"` // "another project" if the person may not see it
	What string `json:"what"` // database, port, address
	Says string `json:"says"`
}

type RestIn struct {
	Project string `json:"project"`
	Name    string `json:"name"`
	Address string `json:"address,omitempty"` // notice (usual), leave
	// Knowing: the dependencies were read.
	Knowing bool `json:"knowing,omitempty"`
	NoCopy  bool `json:"noCopy,omitempty"`
}

func (in RestIn) Object() core.Object { return NamedIn{Project: in.Project, Name: in.Name}.Object() }

type WakeIn struct {
	Project string `json:"project"`
}

func (in WakeIn) Object() core.Object { return ProjectIn(in).Object() }

// Rested is the result of both jobs.
type Rested struct {
	Project string   `json:"project"`
	Copy    string   `json:"copy,omitempty"`
	Stopped []string `json:"stopped"`
	Ports   []int    `json:"ports"`
	// Notes: no-copy (no target is set up), address (the page could not be
	// changed), app:<name> (could not be started again).
	Notes []string `json:"notes"`
}

func (m *Module) registerRest() {
	k := m.k
	core.Handle(k, core.Action{Name: "projects.rest.look", Feature: "PRJ-11", Risk: core.View}, func(c *core.Ctx, in ProjectIn) (RestPlan, error) {
		p, err := m.find(c, in.Project)
		if err != nil {
			return RestPlan{}, err
		}
		return m.restPlan(c, p)
	})
	core.Handle(k, core.Action{Name: "projects.rest", Feature: "PRJ-11"}, m.rest)
	core.Handle(k, core.Action{Name: "projects.wake", Feature: "PRJ-11", Risk: core.Change, NoConfirm: true}, m.wake)
}

func resting() *fault.Fault {
	return fault.New(409, "PRJ-RESTING", "This project is at rest.", "Wake it up first.")
}

// Resting tells other modules, such as the alerts, that silence is wanted.
func (s Where) Resting(project string) bool {
	s.m.mu.RLock()
	defer s.m.mu.RUnlock()
	p := s.m.all[project]
	return p != nil && p.State == archived
}

func (m *Module) restPlan(c *core.Ctx, p *Project) (out RestPlan, err error) {
	out = RestPlan{Project: p.ID, Name: p.Name, Parts: []string{}, Ports: []int{}, Addresses: append([]string{}, m.addresses(p.ID, "")...), Depends: []Link{}, Uses: []Link{}}
	for _, x := range p.Parts {
		if x.Now != nil && x.Now.Running() {
			out.Parts = append(out.Parts, x.Name)
		}
		if x.Number > 0 {
			out.Ports = append(out.Ports, x.Number)
		}
	}
	if out.Apps, err = m.liveApps(c, c.Token(), p.ID); err != nil {
		return out, err
	}
	_, out.Backups = core.Use[*plans.Module](m.k, "backups")
	out.Depends, out.Uses, err = m.links(c, p)
	return out, err
}

// liveApps asks the Deployment Center in the name of the person, so that only
// what they may see is named.
func (m *Module) liveApps(c *core.Ctx, token, project string) ([]RestApp, error) {
	out := []RestApp{}
	if _, ok := core.Use[applications](m.k, "dep.programs"); !ok || token == "" {
		return out, nil
	}
	res, err := m.k.Do(c, core.Wish{Token: token, Action: "apps.list", Input: json.RawMessage(`{}`), Meta: c.Meta})
	if err != nil {
		if fault.From(err).Status == 403 {
			return out, nil
		}
		return nil, err
	}
	var l struct {
		Apps []struct {
			ID, Name, Project string
			Envs              []struct {
				Name    string
				Live    json.RawMessage
				Stopped bool
			}
		}
	}
	b, err := json.Marshal(res)
	if err == nil {
		err = json.Unmarshal(b, &l)
	}
	for _, a := range l.Apps {
		for _, e := range a.Envs {
			if a.Project == project && len(e.Live) > 0 && string(e.Live) != "null" && !e.Stopped {
				out = append(out, RestApp{a.ID, a.Name, e.Name})
			}
		}
	}
	return out, err
}

var localPort = regexp.MustCompile(`(?i)(?:localhost|127\.0\.0\.1|\[::1\]):(\d{2,5})\b`)

// uses are the places that the values of a project point to: databases as
// host and name, ports of this machine, and names of hosts.
func (m *Module) points(ctx context.Context, project string) (dbs, hosts map[string]bool, ports map[int]bool, err error) {
	dbs, hosts, ports = map[string]bool{}, map[string]bool{}, map[int]bool{}
	l, err := forDatabases{m}.Values(ctx, project)
	if err != nil {
		return nil, nil, nil, err
	}
	for _, v := range l {
		for _, x := range localPort.FindAllStringSubmatch(v.Value, -1) {
			if n, _ := strconv.Atoi(x[1]); n > 0 {
				ports[n] = true
			}
		}
		u, err := url.Parse(strings.TrimSpace(v.Value))
		if err != nil || u.Host == "" {
			continue
		}
		if u.Scheme == "http" || u.Scheme == "https" {
			hosts[strings.ToLower(u.Hostname())] = true
		} else if name := strings.Trim(u.Path, "/"); name != "" {
			h := strings.ToLower(u.Host)
			if u.Hostname() == "localhost" {
				h = "127.0.0.1" + strings.TrimPrefix(u.Host, "localhost")
			}
			dbs[h+"/"+name] = true
		}
	}
	return dbs, hosts, ports, nil
}

// links looks for dependencies in both directions.
func (m *Module) links(c *core.Ctx, p *Project) (depends, uses []Link, err error) {
	depends, uses = []Link{}, []Link{}
	db, hosts, ports, err := m.points(c, p.ID)
	if err != nil {
		return nil, nil, err
	}
	leads := func(q *Project, hosts map[string]bool, ports map[int]bool) string {
		if slices.ContainsFunc(q.Parts, func(x Part) bool { return x.Number > 0 && ports[x.Number] }) {
			return "port"
		}
		if slices.ContainsFunc(m.addresses(q.ID, ""), func(n string) bool { return hosts[strings.ToLower(n)] }) {
			return "address"
		}
		return ""
	}
	for _, q := range m.list(func(q *Project) bool { return q.ID != p.ID }) {
		name, quoted := "another project", "Another project"
		if m.sees(c.Person, q) {
			name, quoted = q.Name, "“"+q.Name+"”"
		}
		qdb, qhosts, qports, err := m.points(c, q.ID)
		if err != nil {
			return nil, nil, err
		}
		for x := range qdb {
			if db[x] {
				depends = append(depends, Link{name, "database", quoted + " uses the database of this project."})
				break
			}
		}
		if x := leads(p, qhosts, qports); x != "" {
			depends = append(depends, Link{name, x, quoted + " calls a program of this project."})
		}
		if x := leads(q, hosts, ports); x != "" {
			uses = append(uses, Link{name, x, "This project calls a program of “" + name + "”."})
		}
	}
	return depends, uses, nil
}

func (m *Module) rest(c *core.Ctx, in RestIn) (core.JobInfo, error) {
	p, err := m.named(c, NamedIn{Project: in.Project, Name: in.Name})
	if err == nil {
		_, _, err = m.running(c, p0(p))
	}
	if err != nil {
		return core.JobInfo{}, err
	}
	switch {
	case in.Address != "" && in.Address != "notice" && in.Address != "leave":
		return core.JobInfo{}, fault.Invalid("address", "Keep it with a notice, or leave it as it is.")
	case p.State == archived:
		return core.JobInfo{}, resting()
	case p.State == creating || p.State == incomplete:
		return core.JobInfo{}, fault.New(409, "PRJ-STATE", "This project is not ready yet.", "Finish its open points first, or delete it.")
	}
	plan, err := m.restPlan(c, p)
	if err != nil {
		return core.JobInfo{}, err
	}
	if len(plan.Depends) > 0 && !in.Knowing {
		f := fault.Spec("PRJ-11-E1").WithStatus(409).With("depends", plan.Depends)
		f.Message = plan.Depends[0].Says
		return core.JobInfo{}, f
	}
	if in.Address == "" {
		in.Address = "notice"
	}
	stops := slices.Clone(plan.Parts)
	for _, a := range plan.Apps {
		stops = append(stops, a.Name+" ("+a.Env+")")
	}
	c.Note("stopped", stops)
	c.Note("address", in.Address)
	c.Note("copy", !in.NoCopy)
	m.calm(c, p.ID)
	token := c.Token()
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "projects.rest", Title: "Put “" + p.Name + "” to rest", Object: p.object(), CanStop: true, StopEffect: "What has already stopped stays stopped. The project can be started again.", Locks: []string{"project:" + p.ID}}, func(j *core.Job) (any, error) {
		out := Rested{Project: p.ID, Stopped: stops, Ports: plan.Ports, Notes: []string{}}
		if b, ok := core.Use[*plans.Module](m.k, "backups"); ok && !in.NoCopy {
			j.Step("Making a last backup")
			id, made, err := b.Before(j, p.ID, "before the rest of "+p.Name)
			if err != nil {
				return nil, err // nothing was stopped yet
			}
			if out.Copy = id; !made {
				out.Notes = append(out.Notes, "no-copy")
			}
		}
		for _, a := range plan.Apps {
			j.Step("Stopping " + a.Name)
			if err := m.turnApp(j, token, "apps.stop", a); err != nil {
				return nil, err
			}
		}
		if q := m.get(p.ID); q != nil && q.live() {
			j.Step("Stopping its programs")
			if err := m.halt(as(j.Ctx, p), p.ID, nil); err != nil {
				return nil, err
			}
			if q = m.get(p.ID); q != nil && q.live() {
				return nil, fault.New(409, "PRJ-RUNNING", "A program of this project could not be stopped.", "Stop it in the monitor, then try again.")
			}
		}
		if err := j.Err(); err != nil {
			return nil, err
		}
		if in.Address == "notice" && !m.notice(j.Ctx, p.ID, "resting") {
			out.Notes = append(out.Notes, "address")
		}
		apps, _ := json.Marshal(plan.Apps)
		if err := m.change(j, func(tx *sql.Tx) error {
			if _, err := tx.Exec(`UPDATE prj_parts SET wanted=0, real_port=0 WHERE project=?`, p.ID); err != nil {
				return err
			}
			if err := drop(tx, "prj_ports", "project", p.ID); err != nil {
				return err
			}
			_, err := tx.Exec(`INSERT INTO prj_rest VALUES (?,?,?,?,?,?) ON CONFLICT DO UPDATE SET at=excluded.at, by_name=excluded.by_name, address=excluded.address, copy=excluded.copy, apps=excluded.apps`, p.ID, core.Now(), j.Person.Name, in.Address, out.Copy, string(apps))
			return err
		}); err != nil {
			return nil, err
		}
		if err := m.become(j, p.ID, archived, ""); err != nil {
			return nil, err
		}
		follow.Tell(j.Ctx, "project.archived", p.object(), core.Data{"state": "resting", "parts": stops, "ports": plan.Ports})
		return out, nil
	})
}

func p0(p *Project) string {
	if p == nil {
		return ""
	}
	return p.ID
}

// notice changes what visitors see. The rest of a project does not fail
// because a web server does not follow; it is named instead.
func (m *Module) notice(c *core.Ctx, project, kind string) bool {
	d, ok := core.Use[interface {
		Notice(c *core.Ctx, project, kind, text string) error
	}](m.k, "dom")
	if !ok {
		return true
	}
	if err := d.Notice(c, project, kind, ""); err != nil {
		m.k.Log.Warn("the addresses of a project did not follow", "project", project, "err", err)
		return false
	}
	return true
}

// turnApp stops or starts a released application with the rights of the
// person, and waits for it.
func (m *Module) turnApp(j *core.Job, token, action string, a RestApp) error {
	in, _ := json.Marshal(map[string]string{"app": a.App, "name": a.Name, "env": a.Env})
	res, err := m.k.Do(j, core.Wish{Token: token, Action: action, Input: in, Confirm: core.Confirm{Object: a.Name}, Meta: j.Meta})
	if err != nil {
		return err
	}
	info, ok := res.(core.JobInfo)
	if !ok {
		return nil
	}
	for {
		i, err := m.k.Jobs.Get(j, info.ID)
		if err != nil {
			return err
		}
		if i.EndedAt != "" {
			if i.Error != nil {
				return i.Error
			}
			return nil
		}
		select {
		case <-j.Done():
			return j.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func (m *Module) wake(c *core.Ctx, in WakeIn) (core.JobInfo, error) {
	p, _, err := m.running(c, in.Project)
	if err != nil {
		return core.JobInfo{}, err
	}
	if p.State != archived {
		return core.JobInfo{}, fault.New(409, "PRJ-AWAKE", "This project is not at rest.", "Look at it again.")
	}
	token := c.Token()
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "projects.wake", Title: "Wake “" + p.Name + "” up", Object: p.object(), Locks: []string{"project:" + p.ID}}, func(j *core.Job) (any, error) {
		j.Ctx = as(j.Ctx, p) // before anything reads it in the background
		out := Rested{Project: p.ID, Stopped: []string{}, Ports: []int{}, Notes: []string{}}
		var address, raw string
		if err := m.k.DB().QueryRowContext(j, `SELECT address, apps FROM prj_rest WHERE project=?`, p.ID).Scan(&address, &raw); err != nil && !none(err) {
			return nil, err
		}
		apps := []RestApp{}
		_ = json.Unmarshal([]byte(raw), &apps)
		if err := m.become(j, p.ID, ready, ""); err != nil {
			return nil, err
		}
		if address == "notice" && !m.notice(j.Ctx, p.ID, "none") {
			out.Notes = append(out.Notes, "address")
		}
		for _, a := range apps {
			j.Step("Starting " + a.Name)
			if err := m.turnApp(j, token, "apps.start", a); err != nil {
				m.k.Log.Warn("an application of a woken project did not start", "app", a.App, "err", err)
				out.Notes = append(out.Notes, "app:"+a.Name)
			}
		}
		if _, err := m.k.Records.Exec(j, `DELETE FROM prj_rest WHERE project=?`, p.ID); err != nil {
			return nil, err
		}
		follow.Tell(j.Ctx, "project.archived", p.object(), core.Data{"state": "awake", "parts": []string{}, "ports": []int{}})
		if len(p.Parts) > 0 && p.Trusted {
			j.Step("Starting its programs")
			if _, err := m.prepare(j, p.ID); err != nil {
				return nil, about(err, p.ID)
			}
			if _, err := m.launch(j.Ctx, m.get(p.ID), how{say: j.Step, freePorts: true}); err != nil {
				return nil, about(err, p.ID)
			}
		}
		m.soon(p.ID)
		return out, nil
	})
}
