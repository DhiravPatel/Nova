package prj

import (
	"context"
	"regexp"
	"strings"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/mon/procs"
	"github.com/nova-desktop/nova/internal/modules/run"
	"github.com/nova-desktop/nova/internal/modules/scr"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Labels is offered as "prj.labels": it gives the units of the kernel that
// belong to projects their names.
type Labels struct{ m *Module }

var unitRule = regexp.MustCompile(`nova-part-([a-z0-9]{8,40})-([a-z0-9]+)(?:-([a-z0-9]+))?\.service$`)

func (s Labels) Label(u procs.Unit) (name, project, projectName string, ok bool) {
	if u.Kind != "personal" {
		return "", "", "", false
	}
	x := unitRule.FindStringSubmatch(u.Name)
	if x == nil {
		return "", "", "", false
	}
	s.m.mu.RLock()
	defer s.m.mu.RUnlock()
	p := s.m.all[x[1]]
	if p == nil {
		return "", "", "", false
	}
	if x[2] == "task" {
		return p.Name + ": " + x[3], p.ID, p.Name, true
	}
	if a := p.part(x[2]); a != nil && len(p.Parts) > 1 {
		return p.Name + ": " + a.Name, p.ID, p.Name, true
	}
	return p.Name, p.ID, p.Name, true
}

// Shell is offered as "prj.shell".
type Shell struct{ m *Module }

// ShellOf returns the folder of a project and what its shells need, so that
// they find the right version of the language first (RUN-02).
func (s Shell) ShellOf(c *core.Ctx, project string) (string, map[string]string, error) {
	p, err := s.m.find(c, project)
	if err != nil {
		return "", nil, err
	}
	env := map[string]string{}
	// Secrets are left out: a shell and all its programs would inherit them.
	if plain, _, err := s.m.plain(c, p.ID, scr.Development); err == nil {
		if v, _, err := resolve(plain, nil); err == nil {
			env = v
		}
	}
	if r, ok := core.Use[*run.Module](s.m.k, "run"); ok && c.Person.Account == p.Account {
		if bins := r.Bins(c, p.short()); len(bins) > 0 {
			env["PATH"] = strings.Join(append(bins, "/usr/local/sbin", "/usr/local/bin", "/usr/sbin", "/usr/bin", "/sbin", "/bin"), ":")
		}
	}
	return string(p.Dir), env, nil
}

func (p *Project) short() run.Project {
	return run.Project{ID: p.ID, Name: p.Name, Dir: p.Dir, Account: p.Account, Trusted: p.Trusted}
}

// forRun is offered as "run.projects".
type forRun struct{ m *Module }

func (s forRun) ProjectOf(c *core.Ctx, id string, write bool) (run.Project, error) {
	get := s.m.find
	if write {
		get = s.m.own
	}
	p, err := get(c, id)
	if err != nil {
		return run.Project{}, err
	}
	if c.Person == nil || c.Person.Account != p.Account {
		return run.Project{}, otherAccount(p)
	}
	return p.short(), nil
}

func (s forRun) ByFolder(c *core.Ctx, dir safefs.Name) (run.Project, bool) {
	l := s.m.list(func(p *Project) bool { return p.Dir == dir && c.Person != nil && p.Account == c.Person.Account })
	if len(l) == 0 {
		return run.Project{}, false
	}
	return l[0].short(), true
}

func (s forRun) OfAccount(_ context.Context, account string) ([]run.Project, error) {
	out := []run.Project{}
	for _, p := range s.m.list(func(p *Project) bool { return p.Account == account }) {
		out = append(out, p.short())
	}
	return out, nil
}

// All lists the projects of all accounts, for the daily look at versions and
// packages. Who shows them decides what a person may see.
func (s forRun) All(context.Context) ([]run.Project, error) {
	out := []run.Project{}
	for _, p := range s.m.list(func(*Project) bool { return true }) {
		out = append(out, p.short())
	}
	return out, nil
}

// folders is offered as "prj.folders": the folder of each project by the name
// that container stacks in it carry. Two projects with the same name are both
// left out, because then the name proves nothing.
type folders struct{ m *Module }

var stackRule = regexp.MustCompile(`[^a-z0-9_-]+`)

func (s folders) Folders(context.Context) map[string]string {
	out := map[string]string{}
	for _, p := range s.m.list(func(p *Project) bool { return p.Trusted }) {
		n := strings.TrimLeft(stackRule.ReplaceAllString(strings.ToLower(string(p.Dir.Base())), ""), "_-")
		if _, twice := out[n]; twice {
			out[n] = ""
			continue
		}
		out[n] = string(p.Dir)
	}
	for n, d := range out {
		if n == "" || d == "" {
			delete(out, n)
		}
	}
	return out
}

// search lets people find their projects from everywhere (DSK-04).
func (m *Module) search(c *core.Ctx, q dsk.Query) ([]dsk.Found, error) {
	out := []dsk.Found{}
	for _, p := range m.list(func(p *Project) bool { return m.sees(c.Person, p) }) {
		if q.Project != "" && q.Project != p.ID || q.Text != "" && !strings.Contains(strings.ToLower(p.Name), q.Text) {
			continue
		}
		out = append(out, dsk.Found{Kind: "project", ID: p.ID, Name: p.Name, Place: p.Dir.Display(), State: p.State, Project: p.ID})
		if q.Limit > 0 && len(out) >= q.Limit {
			break
		}
	}
	return out, nil
}

// addresses asks DOM, which offers "dom.names", under which names visitors
// reach a part of a project, or with "" any part.
func (m *Module) addresses(project, part string) []string {
	if d, ok := core.Use[interface {
		NamesOf(project, part string) []string
	}](m.k, "dom.names"); ok {
		return d.NamesOf(project, part)
	}
	return nil
}
