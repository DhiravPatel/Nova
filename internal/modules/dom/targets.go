package dom

import (
	"context"
	"fmt"
	"maps"
	"net/netip"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/diag"
	"github.com/nova-desktop/nova/internal/entrance"
	"github.com/nova-desktop/nova/internal/fault"
	entry "github.com/nova-desktop/nova/internal/helper/entrance/api"
	"github.com/nova-desktop/nova/internal/modules/ctr"
	"github.com/nova-desktop/nova/internal/modules/dbs"
	"github.com/nova-desktop/nova/internal/modules/prj"
	"github.com/nova-desktop/nova/internal/modules/prv/ports"
)

// Ports is offered by PRJ as "prj.ports".
type Ports interface {
	Of(project string) []prj.Entry
	PortOf(port int) (project, name string, ok bool)
	MaySee(person *core.Person, project string) bool
}

// Projects is offered by PRJ as "dbs.projects".
type Projects interface {
	Seen(p *core.Person) []dbs.Project
	All() []dbs.Project
}

// Containers is offered by CTR as "ctr".
type Containers interface {
	Doors() (list []ctr.Door, sure bool)
	Inner(ctx context.Context, d ctr.Door) (address string, labels map[string]string, err error)
}

type backend struct {
	Address string
	Port    int
}

type doorKey struct {
	name   string
	inside int
}

// nowhere is where a route leads whose target no longer exists. Only root can
// listen there, so visitors get an error and never the program of somebody
// else that has taken over the address.
var nowhere = backend{"127.0.0.1", 1}

// public folders that belong to no project.
var webFolders = []string{"/var/www", "/srv"}

func (m *Module) portsOf() (Ports, bool)       { return core.Use[Ports](m.k, "prj.ports") }
func (m *Module) projectsOf() (Projects, bool) { return core.Use[Projects](m.k, "dbs.projects") }
func (m *Module) containers() (Containers, bool) {
	return core.Use[Containers](m.k, "ctr")
}

// ownPorts are those of NOVA (DOM-R3).
func ownPorts() []int {
	return []int{diag.Port(), diag.PreviewPort(), 8443, 8444, trafficPort()}
}

// trafficPort is where the gate counts requests, the door after the previews.
func trafficPort() int { return diag.PreviewPort() + 1 }

// sees tells whether a person may know of an address.
func (m *Module) sees(p *core.Person, project string) bool {
	if p == nil {
		return project == ""
	}
	if !m.k.MayIn(p, "domains.read", project) {
		return false
	}
	x, ok := m.portsOf()
	return project == "" || !ok || x.MaySee(p, project)
}

func (m *Module) projectName(id string) string {
	if x, ok := m.projectsOf(); ok && id != "" {
		for _, p := range x.All() {
			if p.ID == id {
				return p.Name
			}
		}
	}
	return ""
}

// around is what this server looks like at one moment, for many targets.
type around struct {
	listen map[int][]ports.Listener
	known  bool // the list of listeners could be read
	doors  []ctr.Door
	sure   bool
	names  map[string]string
	envs   map[envKey]envOf
}

func (m *Module) around() *around {
	a := &around{listen: map[int][]ports.Listener{}, names: map[string]string{}, sure: true, envs: m.environments()}
	if l, err := m.table(); err == nil {
		a.known = true
		for _, x := range l {
			a.listen[x.Port] = append(a.listen[x.Port], x)
		}
	}
	if c, ok := m.containers(); ok {
		a.doors, a.sure = c.Doors()
	}
	if x, ok := m.projectsOf(); ok {
		for _, p := range x.All() {
			a.names[p.ID] = p.Name
		}
	}
	return a
}

// door finds a container by its name; a running one comes first, because two
// engines may use the same name.
func (a *around) door(name string) *ctr.Door {
	var hit *ctr.Door
	for i := range a.doors {
		if d := &a.doors[i]; d.Name == name && (hit == nil || d.Running && !hit.Running) {
			hit = d
		}
	}
	return hit
}

func wide(a netip.Addr) bool { return !a.Unmap().IsLoopback() }

// published returns where the engine passes a port of the container on.
func published(d *ctr.Door, inside int) (p api.Port, ok bool) {
	for _, x := range d.Ports {
		if x.Inside == inside && x.Port > 0 && (x.Protocol == "" || x.Protocol == "tcp") {
			if !ok || x.Address == "127.0.0.1" {
				p, ok = x, true
			}
		}
	}
	return p, ok
}

// appPort is where a part of a project answers.
func (m *Module) appPort(project, service string, over map[string]int) (n int, e *prj.Entry) {
	x, ok := m.portsOf()
	if !ok {
		return 0, nil
	}
	for _, y := range x.Of(project) {
		if y.Part == service {
			for _, n = range []int{over[project+"/"+service], y.Live, y.Actual, y.Port} {
				if n > 0 {
					return n, &y
				}
			}
		}
	}
	return 0, nil
}

// resolve turns a target into the place where the web server finds it. sure
// is false if a former answer had to be used.
func (m *Module) resolve(ctx context.Context, a *around, t Target, over map[string]int) backend {
	switch t.Kind {
	case port:
		return m.local(a, t.Port)
	case app:
		if n, _ := m.appPort(t.Project, t.Service, over); n > 0 {
			return m.local(a, n)
		}
	case release: // the first way; the web server gets all of them, see lead
		if s, ok := m.served(nil, envKey{t.App, t.Env}); ok && len(s.Ways) > 0 {
			return m.local(a, s.Ways[0].Port)
		}
	case container:
		k := doorKey{t.Container, t.Port}
		d := a.door(t.Container)
		m.mu.RLock()
		old, had := m.doors[k]
		m.mu.RUnlock()
		if d == nil {
			if had && !a.sure {
				return old // the engine does not answer right now
			}
			return nowhere
		}
		b := nowhere
		if p, ok := published(d, t.Port); ok {
			b = backend{"127.0.0.1", p.Port}
			if ip, err := netip.ParseAddr(p.Address); err == nil && !ip.IsUnspecified() {
				b.Address = ip.String()
			}
		} else if d.Running {
			c, _ := m.containers()
			if ip, _, err := c.Inner(ctx, *d); err == nil && ip != "" {
				b = backend{ip, t.Port}
			} else if err != nil && had {
				return old
			}
		}
		if b != nowhere && b != old {
			m.mu.Lock()
			m.doors[k] = b
			m.mu.Unlock()
			if _, err := m.k.Records.Exec(ctx, `INSERT INTO dom_door VALUES (?,?,?,?) ON CONFLICT DO UPDATE SET address=excluded.address, port=excluded.port`, k.name, k.inside, b.Address, b.Port); err != nil {
				m.k.Log.Warn("the place of a container was not stored", "err", err)
			}
		}
		return b
	}
	return nowhere
}

// local is the inner address on which a port of this server answers.
func (m *Module) local(a *around, n int) backend {
	l := a.listen[n]
	var addrs []string
	only6 := true
	for _, x := range l {
		addrs = append(addrs, x.Address.String())
		only6 = only6 && x.Only6
	}
	if ip, ok := ports.Local(addrs, only6); ok {
		return backend{ip.String(), n}
	}
	return backend{"127.0.0.1", n}
}

// see tells how the server sees a target now. Nothing is opened for that.
func (m *Module) see(a *around, t Target) Seen {
	s := Seen{State: unknown}
	listens := func(n int) {
		s.Address = fmt.Sprintf("127.0.0.1:%d", n)
		if !a.known {
			return
		}
		s.State = silent
		for _, l := range a.listen[n] {
			s.State = answers
			if wide(l.Address) && s.SideDoor == nil {
				s.SideDoor = &SideDoor{l.Address.String(), n, "program"}
			}
		}
	}
	switch t.Kind {
	case app:
		s.Project, s.ProjectName = t.Project, a.names[t.Project]
		s.Label = s.ProjectName
		m.mu.RLock()
		over := maps.Clone(m.ports)
		m.mu.RUnlock()
		n, e := m.appPort(t.Project, t.Service, over)
		if n == 0 {
			s.State = silent
			if s.Label == "" {
				s.Label = "a project that no longer exists"
			}
			return s
		}
		if x, _ := m.portsOf(); len(x.Of(t.Project)) > 1 {
			s.Label += ": " + e.Name
		}
		listens(n)
	case port:
		s.Label = fmt.Sprintf("Port %d", t.Port)
		if x, ok := m.portsOf(); ok {
			if id, name, ok := x.PortOf(t.Port); ok {
				s.Project, s.ProjectName = id, name
			}
		}
		listens(t.Port)
	case container:
		s.Label = fmt.Sprintf("%s:%d", t.Container, t.Port)
		d := a.door(t.Container)
		if d == nil {
			if a.sure {
				s.State = silent
			}
			return s
		}
		s.State = silent
		if d.Running {
			s.State = answers
		}
		if p, ok := published(d, t.Port); ok {
			s.Address = fmt.Sprintf("127.0.0.1:%d", p.Port)
			if ip, err := netip.ParseAddr(p.Address); (err != nil || wide(ip)) && d.Running {
				from := "0.0.0.0"
				if err == nil {
					from = ip.String()
				}
				s.SideDoor = &SideDoor{from, p.Port, "container"}
			}
		}
	case folder:
		s.Label, s.Address = t.Folder, t.Folder
		m.mu.RLock()
		if f, ok := m.folders[t.Folder]; ok {
			s.State = silent
			if f.Readable {
				s.State = answers
			}
		}
		if x, ok := m.shut[t.Folder]; ok {
			s.State, s.Shut = silent, &x
		}
		m.mu.RUnlock()
	case redirect:
		s.Label, s.State = t.To, answers
	case door:
		s.Label, s.State = "NOVA itself", answers
	case release, closed, last:
		m.seeRelease(a, t, &s, listens)
	}
	return s
}

// hide removes what a person may not know of a target.
func (m *Module) hide(p *core.Person, t Target, s Seen) (Target, Seen) {
	if s.Project == "" || m.sees(p, s.Project) {
		return t, s
	}
	s.Project, s.ProjectName, s.SideDoor = "", "", nil
	if t.Kind == app || t.Kind == release {
		t.Project, t.Service, t.App, t.Env, s.Label, s.Address = "", "", "", "", "another project", ""
	}
	return t, s
}

// permitted checks a target that a person has chosen.
func (m *Module) permitted(c *core.Ctx, t *Target) error {
	bad := func(m string) error { return fault.Invalid("target", m) }
	clean := Target{Kind: t.Kind}
	switch t.Kind {
	case app:
		if c.Person != nil && !(m.sees(c.Person, t.Project) && c.MayIn("domains.manage", t.Project)) || t.Project == "" {
			return fault.NotFound()
		}
		if n, _ := m.appPort(t.Project, t.Service, nil); n == 0 {
			return bad("This program has no port, so no visitor can reach it. Give it one in the project.")
		}
		clean.Project, clean.Service = t.Project, t.Service
	case port:
		if t.Port < 1 || t.Port > 65535 {
			return bad("Enter a port from 1 to 65535.")
		}
		if err := notOwn(t.Port); err != nil {
			return err
		}
		if x, ok := m.portsOf(); ok && c.Person != nil {
			id, _, ok := x.PortOf(t.Port)
			if ok && !x.MaySee(c.Person, id) || !c.MayIn("domains.manage", id) {
				return fault.New(403, "DOM-FOREIGN", "This port belongs to a project of somebody else.", "Ask that person, or an administrator.")
			}
		}
		clean.Port = t.Port
	case container:
		if t.Container == "" || len(t.Container) > 200 || t.Port < 1 || t.Port > 65535 {
			return bad("Choose a container and a port inside of it.")
		}
		d := m.around().door(t.Container)
		if d == nil || c.Person != nil && !c.MayIn("domains.manage", d.Place.Project) {
			return bad("There is no container “" + clip(t.Container, 80) + "”.")
		}
		if p, ok := published(d, t.Port); ok {
			if err := notOwn(p.Port); err != nil {
				return err
			}
		}
		clean.Container, clean.Port = t.Container, t.Port
	case folder:
		f := path.Clean(t.Folder)
		if !strings.HasPrefix(t.Folder, "/") || len(f) > 1000 || !slices.ContainsFunc(m.foldersFor(c.Person), func(d string) bool { return within(f, d) }) {
			return bad("Choose a folder of a project that you can see, or one below /var/www or /srv.")
		}
		out, err := core.Call[entry.FolderOut](c, c.Helper(), entry.OpProbe, entry.FolderIn{Folder: f})
		if err != nil {
			return err
		}
		m.mu.Lock()
		if len(m.folders) > 1000 {
			clear(m.folders)
		}
		m.folders[f] = out
		m.mu.Unlock()
		if !out.Readable {
			return unreadable(out)
		}
		clean.Folder, clean.Whole = f, t.Whole
	case release:
		e, ok := m.environments()[envKey{t.App, t.Env}]
		if !ok || c.Person != nil && !(m.sees(c.Person, e.project) && c.MayIn("domains.manage", e.project)) {
			return fault.NotFound()
		}
		clean.App, clean.Env = t.App, t.Env
	case redirect:
		to, err := address(t.To)
		if err != nil {
			return err
		}
		clean.To, clean.Permanent = to, t.Permanent
	default:
		return bad("Choose a release, an application, a container, a port, a folder or a redirect.")
	}
	*t = clean
	return nil
}

func notOwn(n int) error {
	if slices.Contains(ownPorts(), n) || n == 80 || n == 443 {
		return fault.New(403, "DOM-OWN", fmt.Sprintf("Port %d belongs to NOVA or to the web server itself, so no address can lead there.", n), "Choose the port of your own program.").With("port", n)
	}
	return nil
}

func within(f, dir string) bool {
	return f == dir || strings.HasPrefix(f, strings.TrimSuffix(dir, "/")+"/")
}

func (m *Module) foldersFor(p *core.Person) []string {
	out := slices.Clone(webFolders)
	if p != nil && !m.k.Everywhere(p, "domains.manage") {
		out = nil // the folders of all web sites
	}
	if x, ok := m.projectsOf(); ok {
		l := x.All()
		if p != nil {
			l = x.Seen(p)
		}
		for _, q := range l {
			out = append(out, q.Dir)
		}
	}
	return out
}

// quiet says that nothing answers, and names the project that reserved the port.
func (m *Module) quiet(p *core.Person, t Target, s Seen) *fault.Fault {
	f := fault.Spec("DOM-02-E1")
	f.Next = "Start the program. Visitors see an error until then."
	switch t.Kind {
	case container:
		f.Message = "The container “" + t.Container + "” is not running."
		f.Next = "Start it. Visitors see an error until then."
		return f
	case app, port, release:
		_, n, _ := strings.Cut(s.Address, ":")
		f.Message = "Nothing answers on port " + n + "."
		if n == "" {
			f.Message = "This program has no port any more."
		}
		if s.Project != "" && m.sees(p, s.Project) {
			f = f.With("project", s.Project).With("name", s.ProjectName)
			f.Next = "The project “" + s.ProjectName + "” has reserved it. Start it; visitors see an error until then."
		}
	case folder:
		f.Message, f.Next = "The web server cannot read the folder “"+t.Folder+"”.", "Look at the rights of the folder."
	}
	return f
}

// ---- domains.targets ---------------------------------------------------------

type AppChoice struct {
	Project     string `json:"project"`
	ProjectName string `json:"projectName"`
	Service     string `json:"service"`
	Port        int    `json:"port"`
	Running     bool   `json:"running"`
	Suggest     string `json:"suggest,omitempty"` // a free name
}
type ContainerChoice struct {
	Name    string `json:"name"`
	Ports   []int  `json:"ports"`
	Project string `json:"project,omitempty"`
}
type PortChoice struct {
	Port    int    `json:"port"`
	Program string `json:"program"`
	Project string `json:"project,omitempty"`
}
type ReleaseChoice struct {
	Environment
	Project     string `json:"project"`
	ProjectName string `json:"projectName"`
	Suggest     string `json:"suggest,omitempty"`
}
type Targets struct {
	Releases   []ReleaseChoice   `json:"releases"`
	Apps       []AppChoice       `json:"apps"`
	Containers []ContainerChoice `json:"containers"`
	Ports      []PortChoice      `json:"ports"`
	Folders    []string          `json:"folders"`
}

func ofProject(x Ports, port int) bool {
	if x == nil {
		return false
	}
	_, _, ok := x.PortOf(port)
	return ok
}

func (m *Module) targets(c *core.Ctx, _ struct{}) (Targets, error) {
	out := Targets{Releases: []ReleaseChoice{}, Apps: []AppChoice{}, Containers: []ContainerChoice{}, Ports: []PortChoice{}, Folders: []string{}}
	a := m.around()
	taken := map[int]bool{}
	for _, n := range append(ownPorts(), 80, 443) {
		taken[n] = true
	}
	x, hasPorts := m.portsOf()
	if ps, ok := m.projectsOf(); ok && hasPorts {
		for _, p := range ps.Seen(c.Person) {
			for _, e := range x.Of(p.ID) {
				n := e.Port
				if e.Actual > 0 {
					n = e.Actual
				}
				taken[n] = true
				one := AppChoice{Project: p.ID, ProjectName: p.Name, Service: e.Part, Port: n, Running: e.Running}
				if l := m.suggest(c.Person, p.Name, ""); len(l) > 0 {
					one.Suggest = l[0]
				}
				out.Apps = append(out.Apps, one)
			}
			out.Folders = append(out.Folders, p.Dir)
			if y, ok := m.releases(); ok {
				for _, e := range y.Environments(p.ID) {
					one := ReleaseChoice{Environment: e, Project: p.ID, ProjectName: p.Name}
					if l := m.suggest(c.Person, e.Name, ""); len(l) > 0 {
						one.Suggest = l[0]
					}
					out.Releases = append(out.Releases, one)
				}
			}
		}
	}
	all := c.MayAll("domains.manage")
	if all {
		out.Folders = append(out.Folders, webFolders...)
	}
	if c.Can("containers.read") {
		for _, d := range a.doors {
			if !c.MayIn("containers.read", d.Place.Project) {
				continue
			}
			l := []int{}
			for _, p := range d.Ports {
				taken[p.Port] = true
				if (p.Protocol == "" || p.Protocol == "tcp") && !slices.Contains(l, p.Inside) {
					l = append(l, p.Inside)
				}
			}
			slices.Sort(l)
			out.Containers = append(out.Containers, ContainerChoice{d.Name, l, d.Project})
		}
		slices.SortFunc(out.Containers, func(a, b ContainerChoice) int { return strings.Compare(a.Name, b.Name) })
	}
	for n := range a.listen {
		if taken[n] || !all && !ofProject(x, n) {
			continue
		}
		p := PortChoice{Port: n}
		if k := ports.KindOf("", n); k.Class == ports.Database || k.Class == ports.Remote || k.Class == ports.System || k.Class == ports.Engine {
			continue // no web page answers there
		} else if k.ID != "program" {
			p.Program = k.ID
		}
		if hasPorts {
			if id, name, ok := x.PortOf(n); ok {
				if !x.MaySee(c.Person, id) {
					continue
				}
				p.Project, p.Program = id, name
			}
		}
		out.Ports = append(out.Ports, p)
	}
	slices.SortFunc(out.Ports, func(a, b PortChoice) int { return a.Port - b.Port })
	return out, nil
}

// rules for the check of a state in Core. The helper has its own.
func (m *Module) rules() entrance.Rules {
	return entrance.Rules{OwnPorts: ownPorts(), Folders: m.foldersFor(nil)}
}

// notes a change of what this server looks like and corrects the entrance
// soon. Many events in a row are one correction.
func (m *Module) stir() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

const settleTime = 300 * time.Millisecond
