package dbs

import (
	"cmp"
	"context"
	"net/netip"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/db/recipe"
	"github.com/nova-desktop/nova/internal/fault"
	host "github.com/nova-desktop/nova/internal/helper/dbs"
	work "github.com/nova-desktop/nova/internal/worker/dbs"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

func (m *Module) overviewActions() {
	core.Handle(m.k, core.Action{Name: "databases.overview", Feature: "DBS-01", Risk: core.View}, m.overview)
	core.Handle(m.k, core.Action{Name: "databases.find", Feature: "DBS-01", Risk: core.View}, m.look1)
	core.Handle(m.k, core.Action{Name: "databases.admit", Feature: "DBS-02", Permission: "databases.accounts", Risk: core.Critical, Secret: true}, m.admit)
}

// Found is a database that is there, whether NOVA is connected to it or not.
type Found struct {
	ID          string   `json:"id"`
	Kind        string   `json:"kind"`
	Version     string   `json:"version"`
	Where       string   `json:"where"` // container, service, file
	Name        string   `json:"name"`
	Host        string   `json:"host"` // where NOVA reaches it
	Port        int      `json:"port"`
	Addresses   []string `json:"addresses"`
	Open        bool     `json:"open"` // for every address, not only this server
	Running     bool     `json:"running"`
	Project     string   `json:"project"`
	ProjectName string   `json:"projectName"`
	Bytes       int64    `json:"bytes"` // -1 if not known
	Path        string   `json:"path,omitempty"`
	Engine      string   `json:"engine,omitempty"`
	Container   string   `json:"container,omitempty"`
	BackupCopy  bool     `json:"backupCopy,omitempty"`
	// Connection leads there already.
	Connection string `json:"connection,omitempty"`
	// Installed by NOVA; its id for databases.remove.
	Installed    string   `json:"installed,omitempty"`
	Support      string   `json:"support"`
	SupportUntil string   `json:"supportUntil,omitempty"`
	Access       []Access `json:"access"`

	inner   []string // own addresses in the engine's networks
	inside  int      // port there
	names   []string // by which programs of its project reach it
	folder  string
	label   string // project in the engine
	marked  string // name of an installed one
	cluster string
	disk    string // folder of its data
}

// around is what the server told last, before it is known who asks.
type around struct {
	one     sync.Mutex // only one looks
	mu      sync.Mutex
	at      time.Time
	l       []Found
	partial []string
	engine  string
	service []string         // kinds that can be installed as a service
	files   map[string]files // by person
}

const (
	foundFresh = time.Minute
	findTime   = 3 * time.Second
)

// server returns what runs on this server. Files are not in it, because they
// belong to people.
func (m *Module) server(c *core.Ctx, fresh bool) (l []Found, partial []string) {
	r := &m.found
	r.one.Lock()
	defer r.one.Unlock()
	r.mu.Lock()
	if !fresh && !r.at.IsZero() && m.now().Sub(r.at) < foundFresh {
		defer r.mu.Unlock()
		return slices.Clone(r.l), slices.Clone(r.partial)
	}
	r.mu.Unlock()
	ctx, cancel := context.WithTimeout(c, findTime)
	defer cancel()
	sub := c.With(ctx)
	var wg sync.WaitGroup
	var containers, services []Found
	var engine string
	var offers []string
	var noBroker, noHelper bool
	wg.Go(func() { containers, engine, noBroker = inContainers(sub) })
	wg.Go(func() {
		out, err := core.Call[host.LookOut](sub, sub.Helper(), host.OpLook, struct{}{})
		noHelper = err != nil
		offers = out.Offers
		for _, f := range out.Found {
			services = append(services, asService(f))
		}
	})
	wg.Wait()
	l, partial = append(containers, services...), []string{}
	if noBroker {
		partial = append(partial, "container")
	}
	if noHelper {
		partial = append(partial, "service")
	}
	if c.Err() != nil {
		return l, partial // nobody waits for it, and it is not whole
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.at, r.l, r.partial, r.engine, r.service = m.now(), l, partial, engine, offers
	return slices.Clone(l), slices.Clone(partial)
}

// stale lets the next look ask the server anew.
func (m *Module) stale() {
	m.found.mu.Lock()
	m.found.at = time.Time{}
	m.found.mu.Unlock()
}

func inContainers(c *core.Ctx) (l []Found, engine string, partial bool) {
	es, err := core.Call[[]api.Engine](c, c.Broker(), api.OpLook, struct{}{})
	if err != nil {
		return nil, "", true
	}
	for _, e := range es {
		if e.State != api.Works && e.State != api.Old {
			continue
		}
		found, err := core.Call[[]api.DbFound](c, c.Broker(), api.OpDbLook, api.DbLookIn{Engine: e.Kind})
		if err != nil {
			partial = true
			continue
		}
		// An old engine is only looked at.
		if e.State == api.Works && (engine == "" || e.Kind == "docker") {
			engine = e.Kind
		}
		for _, f := range found {
			l = append(l, asContainer(f))
		}
	}
	return l, engine, partial
}

func loopback(a string) bool {
	x, err := netip.ParseAddr(a)
	return err == nil && x.Unmap().IsLoopback()
}

func asContainer(f api.DbFound) Found {
	x := Found{ID: sourceOf(f.Ref), Kind: f.Kind, Version: f.Version, Where: "container", Name: f.Name, Port: f.Inside, Addresses: []string{}, Running: f.Running, Bytes: -1, Engine: f.Engine, Container: f.ID, Access: []Access{},
		inner: f.Inner, inside: f.Inside, names: []string{f.Name}, folder: f.Folder, label: f.Project, marked: f.Installed}
	if f.Service != "" {
		x.names = append(x.names, f.Service)
	}
	for _, v := range f.Mounts {
		if v.Source != "" && !v.ReadOnly && (x.disk == "" || strings.Contains(v.Target, "/lib/") || v.Target == "/data") {
			x.disk = v.Source
		}
	}
	for _, p := range f.Ports {
		x.Addresses = append(x.Addresses, p.Address)
		x.Open = x.Open || !loopback(p.Address)
	}
	switch {
	case len(f.Ports) > 0:
		x.Host, x.Port = "127.0.0.1", f.Ports[0].Port
		if a, err := netip.ParseAddr(f.Ports[0].Address); err == nil && !a.IsUnspecified() {
			x.Host = a.String()
		}
	case len(f.Inner) > 0:
		x.Host = f.Inner[0]
	}
	return x
}

// sourceOf names a container so that it is found again after it was replaced.
func sourceOf(r api.Ref) string { return "container:" + r.Engine + ":" + r.Name }

func asService(f host.Found) Found {
	x := Found{ID: "service:" + f.Unit, Kind: f.Kind, Version: f.Version, Where: "service", Name: strings.TrimSuffix(f.Unit, ".service"), Port: f.Port, Addresses: append([]string{}, f.Addresses...), Open: f.Open, Running: f.Running,
		Bytes: f.Bytes, Path: f.Data, Access: []Access{}, inside: f.Port, cluster: f.Cluster, disk: f.Data}
	if f.Installed {
		x.marked = f.Kind
	}
	if f.Port > 0 {
		x.Host = "127.0.0.1"
		if len(f.Addresses) > 0 && !slices.ContainsFunc(f.Addresses, func(a string) bool {
			p, err := netip.ParseAddr(a)
			return err != nil || p.IsUnspecified() || p == netip.MustParseAddr("127.0.0.1")
		}) {
			x.Host = f.Addresses[0]
		}
	}
	return x
}

// for people: with projects, connections and access data, and without what a
// person must not know of.
func (m *Module) dressFound(c *core.Ctx, l []Found, mine []*Connection) ([]Found, error) {
	inst, err := m.installed(c, ``)
	if err != nil {
		return nil, err
	}
	seen, all := map[string]Project{}, []Project{}
	access := []Access{}
	if ps, ok := m.projects(); ok {
		all = ps.All()
		for _, p := range ps.Seen(c.Person) {
			seen[p.ID] = p
			v, err := ps.Values(c, p.ID)
			if err != nil {
				m.k.Log.Warn("the variables of a project could not be read", "project", p.ID, "err", err)
				continue
			}
			access = append(access, accessOf(p, v)...)
		}
	}
	out := []Found{}
	for _, f := range l {
		project := ""
		for _, i := range inst {
			if f.marked != "" && i.matches(f) {
				f.Installed, f.Name, project = i.ID, i.Name, i.Project
			}
		}
		for _, p := range all {
			if project == "" && (f.label == p.ID || f.folder != "" && within(p.Dir, f.folder)) {
				project = p.ID
			}
		}
		p, ok := seen[project]
		if project != "" && !ok && slices.ContainsFunc(all, func(q Project) bool { return q.ID == project }) {
			continue
		}
		if project == "" && f.Where != "file" && !m.k.MayAt(c.Person, "databases.read", core.Object{}) {
			continue // it belongs to the server, not to a project
		}
		f.Project, f.ProjectName = p.ID, p.Name
		for _, a := range access {
			if f.reachedBy(a) {
				f.Access = append(f.Access, a)
			}
		}
		for _, x := range mine {
			if x.Restored != "" {
				continue
			}
			if f.Installed != "" && x.Installed == f.Installed || x.Source == f.ID || x.Tunnel == nil && f.at(x.Host, x.Port) {
				f.Connection = x.ID
				break
			}
		}
		f.Support, f.SupportUntil = supported(f.Kind, numberOf(f.Kind, f.Version), m.now())
		out = append(out, f)
	}
	slices.SortStableFunc(out, func(a, b Found) int {
		return cmp.Or(strings.Compare(a.Where, b.Where), strings.Compare(a.Name, b.Name))
	})
	return out, nil
}

func within(dir, p string) bool {
	if dir == "" {
		return false
	}
	r, err := filepath.Rel(dir, p)
	return err == nil && filepath.IsLocal(r)
}

// at tells whether an address on this server leads to it.
func (f Found) at(host string, port int) bool {
	if port == 0 {
		return false
	}
	if f.Port == port && f.Host != "" && samePlace(f.Host, host) {
		return true
	}
	return port == f.inside && slices.Contains(f.inner, host)
}

// reachedBy also knows the names that hold only inside a project.
func (f Found) reachedBy(a Access) bool {
	return f.at(a.Host, a.Port) || f.Project != "" && a.Project == f.Project && a.Port == f.inside && slices.Contains(f.names, a.Host)
}

// numberOf turns "16.4" into the comparable number of db.Hello.
func numberOf(kind, version string) int {
	var n [3]int
	for i, p := range strings.SplitN(version, ".", 3) {
		p, _, _ = strings.Cut(p, "-")
		n[i], _ = strconv.Atoi(p)
	}
	if kind == db.Postgres {
		return n[0]*10000 + n[1]
	}
	return n[0]*10000 + n[1]*100 + n[2]
}

type FindOut struct {
	Found []Found `json:"found"`
	// Partial are the places that did not answer: container, service, file.
	Partial []string `json:"partial"`
}

func (m *Module) look1(c *core.Ctx, _ struct{}) (FindOut, error) { return m.find1(c, true) }

func (m *Module) find1(c *core.Ctx, fresh bool) (FindOut, error) {
	out := FindOut{Found: []Found{}, Partial: []string{}}
	mine, err := m.seen(c, c.Person)
	if err != nil {
		return out, err
	}
	var files []Found
	var noFiles bool
	var wg sync.WaitGroup
	wg.Go(func() { files, noFiles = m.projectFiles(c, fresh) })
	l, partial := m.server(c, fresh)
	wg.Wait()
	if out.Found, err = m.dressFound(c, append(l, files...), mine); err != nil {
		return FindOut{Found: []Found{}, Partial: []string{}}, err
	}
	out.Partial = append(out.Partial, partial...)
	if noFiles {
		out.Partial = append(out.Partial, "file")
	}
	return out, c.Err()
}

type Limits struct {
	Connections int    `json:"connections"`
	Ask         int    `json:"ask"`
	Rows        int    `json:"rows"`
	TimeoutMs   int    `json:"timeoutMs"`
	Hide        string `json:"hide"`
	ExportRows  int    `json:"exportRows"`
}

type ProjectName struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type OverviewOut struct {
	Connections []*Connection `json:"connections"`
	Found       []Found       `json:"found"`
	Partial     []string      `json:"partial"`
	Engine      string        `json:"engine,omitempty"`
	Projects    []ProjectName `json:"projects"`
	Limits      Limits        `json:"limits"`
	// Left are data of removed databases that still take space.
	Left []Left `json:"left"`
}

func (m *Module) overview(c *core.Ctx, _ struct{}) (OverviewOut, error) {
	s := m.k.Settings
	out := OverviewOut{Connections: []*Connection{}, Projects: []ProjectName{}, Left: []Left{},
		Limits: Limits{perDatabase, s.Int(setAsk), s.Int(setRows), s.Int(setTime) * 1000, s.String(setHide), s.Int(setExport)}}
	l, err := m.seen(c, c.Person)
	if err != nil {
		return out, err
	}
	m.lastBackups(c, l)
	out.Connections = append(out.Connections, l...)
	f, err := m.find1(c, false)
	if err != nil {
		return out, err
	}
	out.Found, out.Partial = f.Found, f.Partial
	m.found.mu.Lock()
	out.Engine = m.found.engine
	m.found.mu.Unlock()
	if ps, ok := m.projects(); ok {
		for _, p := range ps.Seen(c.Person) {
			out.Projects = append(out.Projects, ProjectName{p.ID, p.Name})
		}
	}
	out.Left, err = m.left(c)
	return out, err
}

// follow brings a connection to a container up to date: its address inside
// the engine changes whenever it is created anew.
func (m *Module) follow(c *core.Ctx, x *Connection) {
	if x.Source == "" {
		return
	}
	l, _ := m.server(c, false)
	i := slices.IndexFunc(l, func(f Found) bool { return f.ID == x.Source && f.Kind == x.Kind })
	if i >= 0 && l[i].Host != "" {
		x.Host, x.Port = l[i].Host, l[i].Port
	}
}

// behind finds the container behind an address in the engine's own network.
func (m *Module) behind(c *core.Ctx, x *Connection) string {
	if a, err := netip.ParseAddr(x.Host); err != nil || !a.IsPrivate() || x.Tunnel != nil {
		return ""
	}
	l, _ := m.server(c, false)
	for _, f := range l {
		if f.Where == "container" && f.inside == x.Port && slices.Contains(f.inner, x.Host) {
			return f.ID
		}
	}
	return ""
}

// leads tells whether the address in a variable of a project and the one of a
// wish are the same database, also if the variable names it as only programs
// of the project can: "db:5432".
func (m *Module) leads(c *core.Ctx, v parts, project string, x *Connection) bool {
	if v.Port == x.Port && samePlace(v.Host, x.Host) {
		return true
	}
	if x.Tunnel != nil {
		return false
	}
	l, _ := m.server(c, false)
	l, err := m.dressFound(c, l, nil)
	return err == nil && slices.ContainsFunc(l, func(f Found) bool {
		return f.Project == project && f.at(x.Host, x.Port) && f.reachedBy(Access{Project: project, Host: v.Host, Port: v.Port})
	})
}

// ---- An own account through the server (DBS-01-E1) -------------------------

type AdmitIn struct {
	Found   string `json:"found"`
	Rights  string `json:"rights"` // read, write, admin
	Name    string `json:"name"`
	Label   string `json:"label"`
	Project string `json:"project,omitempty"`
	// Database to open; otherwise the largest one.
	Database string `json:"database,omitempty"`
}

func (in AdmitIn) Object() core.Object {
	return core.Object{Kind: "database", ID: in.Found, Name: in.Name, Project: in.Project}
}

func (m *Module) admit(c *core.Ctx, in AdmitIn) (ConnectOut, error) {
	out := ConnectOut{}
	if err := checkName("name", in.Name); err != nil {
		return out, err
	}
	if !c.MayIn("databases.connect", in.Project) {
		return out, fault.Forbidden("databases.connect")
	}
	if !slices.Contains([]string{recipe.Read, recipe.Write, recipe.Admin}, in.Rights) {
		return out, fault.Invalid("rights", "Choose reading, writing or everything.")
	}
	l, _ := m.server(c, true)
	l, err := m.dressFound(c, l, nil)
	if err != nil {
		return out, err
	}
	i := slices.IndexFunc(l, func(f Found) bool { return f.ID == in.Found })
	if i < 0 {
		return out, fault.NotFound()
	}
	f := l[i]
	if f.Where != "service" || f.Kind != db.Postgres && f.Kind != db.MySQL && f.Kind != db.MariaDB {
		return out, fault.New(422, "DBS-NO-ENTRANCE", "NOVA has no local entrance to this database.", "Enter the access data. A container often names them in its settings.")
	}
	if !f.Running || f.Port == 0 {
		return out, fault.New(409, "DBS-STOPPED", "This database does not run, or it opens no port.", "Start its service first.")
	}
	a, err := m.enter(c, f.Kind, f.Port, "nova_"+randomName(8), in.Rights)
	if err != nil {
		return out, err
	}
	c.Note("account", a.User)
	c.Note("rights", in.Rights)
	a.Host = f.Host
	if a.Database = in.Database; a.Database == "" {
		if a.Database, err = m.largest(c, a); err != nil {
			return out, err
		}
	}
	return m.connect(c, ConnectIn{Name: in.Name, Kind: a.Kind, Host: a.Host, Port: a.Port, Database: a.Database, User: a.User, Password: a.Password, TLS: db.Plain, Project: in.Project, Label: in.Label})
}

// enter lets the helper make an account of NOVA through the local entrance.
func (m *Module) enter(c *core.Ctx, kind string, port int, account, rights string) (db.Address, error) {
	pass, err := newPassword()
	if err != nil {
		return db.Address{}, err
	}
	in := host.AdmitIn{Which: host.Which{Kind: kind, Port: port}, Account: account, Rights: rights, Password: pass}
	if kind == db.Postgres {
		in.Password, in.Verifier = "", recipe.Verifier(pass)
	}
	if _, err := core.Call[host.AdmitOut](c, c.Helper(), host.OpAdmit, in); err != nil {
		return db.Address{}, err
	}
	return db.Address{Kind: kind, Host: "127.0.0.1", Port: port, User: account, Password: pass, TLS: db.Plain}, nil
}

// largest is the database that a person most probably means.
func (m *Module) largest(c *core.Ctx, a db.Address) (string, error) {
	ctx, cancel := context.WithTimeout(c, 10*time.Second)
	defer cancel()
	q, usual := `SELECT datname FROM pg_catalog.pg_database WHERE datallowconn AND NOT datistemplate AND datname <> 'postgres' ORDER BY CASE WHEN pg_catalog.has_database_privilege(oid, 'CONNECT') THEN pg_catalog.pg_database_size(oid) ELSE -1 END DESC LIMIT 1`, "postgres"
	if a.Kind != db.Postgres {
		q, usual = `SELECT s.SCHEMA_NAME FROM information_schema.SCHEMATA s LEFT JOIN information_schema.TABLES t ON t.TABLE_SCHEMA = s.SCHEMA_NAME WHERE s.SCHEMA_NAME NOT IN ('mysql','sys','information_schema','performance_schema') GROUP BY 1 ORDER BY COALESCE(SUM(t.DATA_LENGTH), 0) DESC LIMIT 1`, "information_schema"
	}
	a.Database, a.ReadOnly = usual, true
	x := &Connection{settled: settled{Host: a.Host, Database: a.Database}}
	s, err := db.Connect(ctx, m.dial, a)
	if err != nil {
		return "", explain(err, x)
	}
	defer s.Close()
	r, err := s.All(ctx, db.Query{SQL: q, Rows: 1, TimeoutMs: 8000})
	if err != nil {
		return "", explain(err, x)
	}
	if len(r.Rows) == 1 && len(r.Rows[0]) == 1 {
		return r.Rows[0][0].Text, nil
	}
	return usual, nil
}

type files struct {
	at      time.Time
	l       []Found
	partial bool
}

// projectFiles are SQLite files in the folders of projects, as the account of
// the person may see them.
func (m *Module) projectFiles(c *core.Ctx, fresh bool) (l []Found, partial bool) {
	ps, ok := m.projects()
	if !ok {
		return nil, false
	}
	in := work.FindIn{Folders: []safefs.Name{}}
	for _, p := range ps.Seen(c.Person) {
		if p.Dir != "" && len(in.Folders) < 100 {
			in.Folders = append(in.Folders, safefs.Name(p.Dir))
		}
	}
	if len(in.Folders) == 0 {
		return nil, false
	}
	r := &m.found
	r.mu.Lock()
	last, ok := r.files[c.Person.ID]
	r.mu.Unlock()
	if ok && !fresh && m.now().Sub(last.at) < foundFresh {
		return slices.Clone(last.l), last.partial
	}
	ctx, cancel := context.WithTimeout(c, findTime)
	defer cancel()
	out, err := core.Call[work.Found](c.With(ctx), c.Worker(), work.OpFilesFind, in)
	if err != nil {
		return nil, true
	}
	for _, f := range out.Files {
		p := string(f.Path)
		l = append(l, Found{ID: "file:" + p, Kind: db.SQLite, Where: "file", Name: filepath.Base(p), Addresses: []string{}, Running: true, Bytes: f.Size, Path: p, BackupCopy: f.Copy, Access: []Access{}, folder: filepath.Dir(p)})
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.files == nil {
		r.files = map[string]files{}
	}
	for id, f := range r.files { // of people who have gone
		if m.now().Sub(f.at) > foundFresh {
			delete(r.files, id)
		}
	}
	r.files[c.Person.ID] = files{m.now(), l, out.Cut}
	return slices.Clone(l), out.Cut
}
