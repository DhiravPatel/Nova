package dbs

import (
	"bufio"
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/db/dialect"
	"github.com/nova-desktop/nova/internal/db/recipe"
	"github.com/nova-desktop/nova/internal/fault"
	host "github.com/nova-desktop/nova/internal/helper/dbs"
	listen "github.com/nova-desktop/nova/internal/modules/prv/ports"
	"github.com/nova-desktop/nova/internal/modules/scr"
)

func (m *Module) installActions() {
	core.Handle(m.k, core.Action{Name: "databases.offer", Feature: "DBS-03", Risk: core.View}, m.offer)
	core.Handle(m.k, core.Action{Name: "databases.install", Feature: "DBS-03"}, m.install)
	core.Handle(m.k, core.Action{Name: "databases.remove", Feature: "DBS-03", Risk: core.Critical}, m.remove)
	m.k.OnStart(m.abandoned)
}

// ---- What can be installed -------------------------------------------------

type OfferVersion struct {
	Version string `json:"version"`
	Until   string `json:"until"` // "" if the makers name no day
	Ending  bool   `json:"ending"`
}

type OfferKind struct {
	Kind     string         `json:"kind"`
	Name     string         `json:"name"`
	Versions []OfferVersion `json:"versions"` // of containers, the best first
	NeedsMB  int            `json:"needsMB"`
}

type OfferOut struct {
	Engine    string      `json:"engine,omitempty"`
	Kinds     []OfferKind `json:"kinds"`
	Service   []string    `json:"service"`
	FreeMB    int         `json:"freeMB"` // 0 if not known
	TotalMB   int         `json:"totalMB"`
	FreeBytes int64       `json:"freeBytes"`
	// SlowDisk is its speed in bytes a second, if it is a slow one.
	SlowDisk   int64    `json:"slowDisk,omitempty"`
	Extensions []string `json:"extensions"` // of PostgreSQL
}

// extensions belong to PostgreSQL itself, so every image and package has them.
var extensions = []string{"btree_gin", "btree_gist", "citext", "hstore", "pg_trgm", "pgcrypto", "unaccent", "uuid-ossp"}

const slowDisk = 60 << 20

func (m *Module) offer(c *core.Ctx, _ struct{}) (OfferOut, error) {
	out := OfferOut{Kinds: []OfferKind{}, Service: []string{}, Extensions: extensions}
	m.server(c, false)
	m.found.mu.Lock()
	out.Engine, out.Service = m.found.engine, append(out.Service, m.found.service...)
	m.found.mu.Unlock()
	for _, i := range recipe.Images {
		v := OfferVersion{Version: i.Version, Until: i.Until}
		if t, err := time.Parse(time.DateOnly, i.Until); err == nil {
			if m.now().After(t) {
				continue // nothing new begins with a version without repairs
			}
			v.Ending = m.now().Add(endingTime).After(t)
		}
		k := slices.IndexFunc(out.Kinds, func(k OfferKind) bool { return k.Kind == i.Kind })
		if k < 0 {
			k = len(out.Kinds)
			out.Kinds = append(out.Kinds, OfferKind{Kind: i.Kind, Name: i.Name, NeedsMB: i.NeedsMB, Versions: []OfferVersion{}})
		}
		out.Kinds[k].Versions = append(out.Kinds[k].Versions, v)
	}
	// What ends soon comes last, although it may be the newest.
	for _, k := range out.Kinds {
		slices.SortStableFunc(k.Versions, func(a, b OfferVersion) int {
			if a.Ending != b.Ending && a.Ending {
				return 1
			} else if a.Ending != b.Ending {
				return -1
			}
			return 0
		})
	}
	out.TotalMB, out.FreeMB = memory()
	var s syscall.Statfs_t
	if syscall.Statfs(m.k.Dirs.State, &s) == nil {
		out.FreeBytes = int64(s.Bavail) * int64(s.Bsize) //nolint:unconvert // the types differ between systems
	}
	if v := m.disk(); v > 0 && v < slowDisk {
		out.SlowDisk = v
	}
	return out, nil
}

// memory reads what the server has and what is still free, in MB.
func memory() (total, free int) {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0, 0
	}
	defer f.Close()
	for s := bufio.NewScanner(f); s.Scan(); {
		l := strings.Fields(s.Text())
		if len(l) < 2 {
			continue
		}
		n, _ := strconv.Atoi(l[1])
		switch l[0] {
		case "MemTotal:":
			total = n / 1024
		case "MemAvailable:":
			free = n / 1024
		}
	}
	return total, free
}

// disk measures once a day how fast this server writes, with a small file.
func (m *Module) disk() int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.now().Sub(m.speed.at) < 24*time.Hour {
		return m.speed.n
	}
	f, err := os.CreateTemp(m.k.Dirs.Core(), "speed-*")
	if err != nil {
		return 0
	}
	defer os.Remove(f.Name())
	defer f.Close()
	b := make([]byte, 1<<20)
	_, _ = rand.Read(b)
	n, begin := int64(0), time.Now()
	for n < 24<<20 && time.Since(begin) < time.Second {
		if _, err := f.Write(b); err != nil {
			return 0
		}
		if err := f.Sync(); err != nil { // as a database does it
			return 0
		}
		n += int64(len(b))
	}
	m.speed.at, m.speed.n = m.now(), int64(float64(n)/time.Since(begin).Seconds())
	return m.speed.n
}

// ---- Records ---------------------------------------------------------------

// Installed is a database that NOVA set up.
type Installed struct {
	ID, Name, Kind, Project string
	installedDetail
	state  string // installing, ready, left (only its data are still there)
	secret string
	at     string
}

type installedDetail struct {
	How      string `json:"how"` // container, service
	Engine   string `json:"engine,omitempty"`
	Version  string `json:"version"`
	Port     int    `json:"port"`
	Database string `json:"database,omitempty"`
	User     string `json:"user"`
	Unit     string `json:"unit,omitempty"`
}

// admins is the account with all rights, as SCR keeps it.
type adminSecret struct {
	User     string `json:"user"`
	Password string `json:"password"`
}

func (i *Installed) matches(f Found) bool {
	if i.state == "left" {
		return false
	}
	if i.How == "service" {
		return f.Where == "service" && f.marked != "" && f.Kind == i.Kind
	}
	return f.Where == "container" && f.Engine == i.Engine && f.marked == i.Name
}

func (m *Module) installed(ctx context.Context, where string, args ...any) ([]*Installed, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT id, name, kind, project, detail, secret, state, at FROM dbs_installed `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Installed{}
	for rows.Next() {
		i, detail := &Installed{}, ""
		if err := rows.Scan(&i.ID, &i.Name, &i.Kind, &i.Project, &detail, &i.secret, &i.state, &i.at); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(detail), &i.installedDetail); err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

func (m *Module) saveInstalled(ctx context.Context, i *Installed, person string) error {
	b, err := json.Marshal(i.installedDetail)
	if err != nil {
		return err
	}
	_, err = m.k.Records.Exec(ctx, `INSERT INTO dbs_installed VALUES (?1,?2,?3,?4,?5,?6,?7,?8,?9) ON CONFLICT(id) DO UPDATE SET detail=?5, secret=?6, state=?7`,
		i.ID, i.Name, i.Kind, i.Project, string(b), i.secret, i.state, person, core.Now())
	return err
}

func (m *Module) dropInstalled(ctx context.Context, i *Installed) error {
	if i.secret != "" {
		k, err := m.secrets()
		if err != nil {
			return err
		}
		if err := k.Drop(ctx, i.secret); err != nil {
			return err
		}
	}
	_, err := m.k.Records.Exec(ctx, `DELETE FROM dbs_installed WHERE id=?`, i.ID)
	return err
}

// abandoned forgets installations that a restart cut off. The parts that work
// on them take everything back as soon as nobody waits any more.
func (m *Module) abandoned(ctx context.Context) error {
	l, err := m.installed(ctx, `WHERE state='installing'`)
	if err != nil {
		return err
	}
	for _, i := range l {
		if err := m.dropInstalled(ctx, i); err != nil {
			m.k.Log.Warn("an unfinished database is still in the records", "name", i.Name, "err", err)
		}
	}
	return nil
}

func (m *Module) installedOf(ctx context.Context, x *Connection) *Installed {
	if x.Installed == "" {
		return nil
	}
	l, err := m.installed(ctx, `WHERE id=? AND state='ready'`, x.Installed)
	if err != nil || len(l) == 0 {
		return nil
	}
	return l[0]
}

func (m *Module) hasPower(ctx context.Context, x *Connection) bool {
	i := m.installedOf(ctx, x)
	return i != nil && i.secret != ""
}

// admins gives the account with all rights of an installed database. It is
// used only for managing accounts, extensions and whole databases, never for a
// query.
func (m *Module) admins(ctx context.Context, x *Connection) (user, password string, err error) {
	i := m.installedOf(ctx, x)
	if i == nil || i.secret == "" {
		return "", "", fault.NotFound()
	}
	a, err := m.secretOf(ctx, i)
	return a.User, a.Password, err
}

// Left are data of a removed database.
type Left struct {
	Installed string `json:"installed"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	At        string `json:"at"`
}

func (m *Module) left(c *core.Ctx) ([]Left, error) {
	out := []Left{}
	l, err := m.installed(c, `WHERE state='left' ORDER BY name`)
	if err != nil {
		return out, err
	}
	for _, i := range l {
		if m.may(c, i) {
			out = append(out, Left{i.ID, i.Name, i.Kind, i.at})
		}
	}
	return out, nil
}

func (m *Module) may(c *core.Ctx, i *Installed) bool {
	if i.Project == "" {
		return true
	}
	_, err := m.project(c.Person, i.Project)
	return err == nil
}

// ---- Installing ------------------------------------------------------------

type InstallIn struct {
	Kind       string   `json:"kind"`
	Version    string   `json:"version"`
	How        string   `json:"how"` // container, service
	Name       string   `json:"name"`
	Size       string   `json:"size"`
	Project    string   `json:"project,omitempty"`
	Variable   string   `json:"variable,omitempty"`
	Env        string   `json:"env,omitempty"` // for the variable
	Label      string   `json:"label,omitempty"`
	Port       int      `json:"port,omitempty"`
	Extensions []string `json:"extensions"`
}

func (in InstallIn) Object() core.Object {
	return core.Object{Kind: "database", Name: in.Name, Project: in.Project}
}

type InstallDone struct {
	Installed string `json:"installed"`
	// Connection is empty for kinds that NOVA does not open.
	Connection string `json:"connection,omitempty"`
	Variable   string `json:"variable,omitempty"`
	// Notes: not-stored (the variable), extension:<name>, no-connection.
	Notes []string `json:"notes"`
}

var variableRule = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,99}$`)

func (m *Module) install(c *core.Ctx, in InstallIn) (core.JobInfo, error) {
	img, ok := recipe.Find(in.Kind, in.Version)
	if in.How == "service" {
		i := slices.IndexFunc(recipe.Images, func(i recipe.Image) bool { return i.Kind == in.Kind })
		if ok = i >= 0; ok {
			img = recipe.Images[i] // the version is the one of the system
		}
	}
	bad := func(err error) (core.JobInfo, error) { return core.JobInfo{}, err }
	if !ok {
		return bad(fault.Invalid("version", "NOVA does not install this kind and version."))
	}
	if err := recipe.Name(in.Name); err != nil {
		return bad(err)
	}
	if in.Name[0] >= '0' && in.Name[0] <= '9' {
		return bad(fault.Invalid("name", "Begin with a letter."))
	}
	if in.Port != 0 {
		if err := recipe.Port(in.Port); err != nil {
			return bad(err)
		}
	}
	if !slices.Contains([]string{recipe.Small, recipe.Normal, recipe.Large}, in.Size) {
		return bad(fault.Invalid("size", "Choose small, normal or large."))
	}
	if in.Project != "" {
		if _, err := m.project(c.Person, in.Project); err != nil {
			return bad(err)
		}
		if in.Variable != "" && !variableRule.MatchString(in.Variable) {
			return bad(fault.Invalid("variable", "Use letters, digits and underscores."))
		}
	}
	if in.Env = cmp.Or(in.Env, scr.Development); !slices.Contains([]string{scr.Development, scr.Test, scr.Production}, in.Env) {
		return bad(fault.Invalid("env", "Choose development, test or production."))
	}
	if in.Label = cmp.Or(in.Label, m.usualLabel()); !slices.Contains([]string{Production, Test, Own}, in.Label) {
		return bad(fault.Invalid("label", "Choose production, test or own."))
	}
	for _, e := range in.Extensions {
		if in.Kind != recipe.Postgres || !slices.Contains(extensions, e) {
			return bad(fault.Invalid("extensions", "NOVA does not know this extension."))
		}
	}
	m.server(c, true)
	m.found.mu.Lock()
	engine, services := m.found.engine, m.found.service
	m.found.mu.Unlock()
	switch in.How {
	case "container":
		if engine == "" {
			return bad(fault.New(409, "DBS-NO-ENGINE", "No container engine runs on this server.", "Install it as a system service, or start Docker or Podman."))
		}
	case "service":
		if !slices.Contains(services, in.Kind) {
			return bad(fault.New(409, "DBS-NO-SERVICE", "This kind cannot be installed as a system service here.", "A service of this kind is there already, or the system does not offer it. A container works beside it."))
		}
		engine = ""
	default:
		return bad(fault.Invalid("how", "Choose container or system service."))
	}
	l, err := m.installed(c, `WHERE name=?`, in.Name)
	if err != nil {
		return bad(err)
	}
	if len(l) > 0 {
		if l[0].state == "left" {
			return bad(fault.New(409, "DBS-DATA-LEFT", "The data of an earlier database of this name are still here.", "Choose another name, or remove the old data first."))
		}
		return bad(fault.New(409, "DBS-NAME-TAKEN", "There is a database of this name already.", "Choose another name."))
	}
	total, free := memory()
	mb := size(in.Size, img.NeedsMB, total)
	if total > 0 {
		if free < img.NeedsMB {
			f := fault.Spec("DBS-03-E1").With("freeMB", free).With("needsMB", img.NeedsMB)
			f.Message = "This server has " + strconv.Itoa(free) + " MB free. This database needs at least " + strconv.Itoa(img.NeedsMB) + " MB for itself."
			return bad(f)
		}
		mb = max(min(mb, free*3/4), img.NeedsMB) // the application needs some, too
	}
	c.Note("kind", in.Kind)
	c.Note("version", in.Version)
	c.Note("place", in.How)
	c.Target = in.Object()
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "databases.install", Title: "Install the database “" + in.Name + "”", Object: c.Target, CanStop: true, Heavy: true,
		StopEffect: "What was installed so far is removed again.", Locks: []string{"databases.install"}}, func(j *core.Job) (any, error) {
		return m.runInstall(j, in, img, engine, mb)
	})
}

func (m *Module) usualLabel() string {
	if look, ok := core.Use[func() core.Data](m.k, "server.look"); ok {
		if look()["label"] == Production {
			return Production
		}
	}
	return Test
}

// size turns the wish into memory, by the size of the server.
func size(wish string, needs, total int) int {
	if total == 0 {
		total = 2048
	}
	return max(needs, total/map[string]int{recipe.Small: 16, recipe.Normal: 8, recipe.Large: 4}[wish])
}

// inner makes a name that every database takes: shop-2 becomes shop_2.
func inner(name string) string {
	n := strings.ReplaceAll(name, "-", "_")
	n = strings.TrimRight(n[:min(len(n), 27)], "_")
	if recipe.NewDatabase("name", n) != nil || recipe.NewAccount(n) != nil {
		n += "_app"
	}
	return n
}

func randomName(n int) string {
	const letters = "abcdefghijkmnpqrstuvwxyz23456789"
	b := make([]byte, n)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = letters[int(b[i])%len(letters)]
	}
	return string(b)
}

// freePort looks upwards from the usual one.
func freePort(usual int, taken map[int]bool) int {
	l, _ := listen.Scan()
	for _, x := range l {
		taken[x.Port] = true
	}
	for p := usual; p < usual+200; p++ {
		if !taken[p] {
			return p
		}
	}
	return 0
}

func (m *Module) runInstall(j *core.Job, in InstallIn, img recipe.Image, engine string, mb int) (out InstallDone, err error) {
	out.Notes = []string{}
	app, err := newPassword()
	if err != nil {
		return out, err
	}
	all, err := newPassword()
	if err != nil {
		return out, err
	}
	i := &Installed{ID: core.NewID(), Name: in.Name, Kind: in.Kind, Project: in.Project, state: "installing",
		installedDetail: installedDetail{How: in.How, Engine: engine, Version: in.Version, User: inner(in.Name)}}
	named := in.Kind != recipe.Valkey && in.Kind != recipe.Redis
	if named {
		i.Database = i.User
	}
	later := context.WithoutCancel(j)
	ready := false
	defer func() {
		if !ready {
			if derr := m.dropInstalled(later, i); derr != nil {
				m.k.Log.Warn("a failed installation is still in the records", "name", i.Name, "err", derr)
			}
		}
		m.stale()
	}()
	// The passwords are kept before anything runs that needs them.
	if err := m.keepAdmin(j.Ctx, i, adminSecret{img.Admin, all}); err != nil {
		return out, err
	}
	if err := m.saveInstalled(j, i, j.Person.ID); err != nil {
		return out, err
	}
	taken := map[int]bool{}
	l, _ := m.server(j.Ctx, false)
	for _, f := range l {
		taken[f.Port] = true
	}
	for try := 0; ; try++ {
		if i.Port = in.Port; i.Port == 0 {
			if i.Port = freePort(img.Port, taken); i.Port == 0 {
				return out, fault.Spec("DBS-03-E2")
			}
		}
		if in.How == "container" {
			err = m.asContainer(j, in, i, app, all, mb)
		} else {
			err = m.asService(j, in, i, app, all, mb)
		}
		if err == nil {
			break
		}
		if fault.From(err).Code != "DBS-03-E2" || in.Port != 0 || try == 4 {
			return out, err
		}
		taken[i.Port] = true
	}
	undo := func(err error) (InstallDone, error) {
		if rerr := m.takeAway(j.Ctx.With(later), i, true); rerr != nil {
			m.k.Log.Warn("a database was left after a failed installation", "name", i.Name, "err", rerr)
		}
		return out, err
	}
	i.state = "ready"
	if in.How == "service" && relational(in.Kind) {
		// Here the local entrance is the way in; it needs no password.
		a, err := m.enter(j.Ctx, in.Kind, i.Port, "nova_admin", recipe.Admin)
		if err != nil {
			return undo(err)
		}
		if err := m.keepAdmin(j.Ctx, i, adminSecret{a.User, a.Password}); err != nil {
			return undo(err)
		}
	}
	if err := m.saveInstalled(later, i, j.Person.ID); err != nil {
		return undo(err)
	}
	ready, out.Installed = true, i.ID
	m.stale()

	// From here on it runs, and nothing takes it back any more.
	x := &Connection{ID: core.NewID(), Name: in.Name, Project: in.Project, Label: in.Label, Via: "network", State: "unknown", Bytes: -1, person: j.Person.ID,
		settled: settled{Kind: in.Kind, Host: "127.0.0.1", Port: i.Port, Database: i.Database, User: i.User, TLS: db.Plain, Installed: i.ID, Account: "unknown"}}
	c := j.Ctx.With(later)
	if relational(in.Kind) {
		j.Step("Connecting")
		m.level(x)
		s := secret{Password: app}
		if t, terr := m.try(c, x, s); terr != nil || t.Failure != nil {
			out.Notes = append(out.Notes, "no-connection")
		}
		if err := m.add(c, x, s); err != nil {
			return out, err
		}
		out.Connection = x.ID
		for _, e := range in.Extensions {
			if err := m.extend(c, x, e); err != nil {
				m.k.Log.Warn("an extension was not added", "extension", e, "err", err)
				out.Notes = append(out.Notes, "extension:"+e)
			}
		}
	}
	if in.Project != "" && in.Variable != "" {
		j.Step("Giving the address to the project")
		if ps, ok := m.projects(); ok {
			if err := ps.Store(c, in.Project, in.Env, in.Variable, lineOf(in.Kind, i, app)); err == nil {
				out.Variable = in.Variable
			} else {
				m.k.Log.Warn("the address was not given to the project", "err", err)
			}
		}
		if out.Variable == "" {
			out.Notes = append(out.Notes, "not-stored")
		}
	}
	c.EmitFor("database.created", core.Object{Kind: "database", ID: cmp.Or(x.ID, i.ID), Name: in.Name, Project: in.Project}, core.Data{"kind": in.Kind, "version": i.Version, "project": in.Project})
	return out, nil
}

func relational(kind string) bool {
	return kind == db.Postgres || kind == db.MySQL || kind == db.MariaDB
}

func (m *Module) keepAdmin(c *core.Ctx, i *Installed, a adminSecret) error {
	k, err := m.secrets()
	if err != nil {
		return err
	}
	b, err := json.Marshal(a) //nolint:gosec // it goes sealed into the store or only into a checksum
	if err != nil {
		return err
	}
	i.secret, err = k.Keep(c, c.Person.ID, i.secret, "DATABASE_ADMIN_"+strings.ToUpper(i.ID[:8]), "Administrator of the database “"+i.Name+"”", string(b))
	return err
}

// lineOf is the address as programs read it.
func lineOf(kind string, i *Installed, pass string) string {
	at := net.JoinHostPort("127.0.0.1", strconv.Itoa(i.Port))
	switch kind {
	case recipe.Valkey, recipe.Redis:
		return (&url.URL{Scheme: "redis", User: url.UserPassword(i.User, pass), Host: at, Path: "/0"}).String()
	case recipe.MongoDB:
		return (&url.URL{Scheme: "mongodb", User: url.UserPassword(i.User, pass), Host: at, Path: "/" + i.Database}).String()
	}
	return addressLine(&Connection{settled: settled{Kind: kind, Host: "127.0.0.1", Port: i.Port, TLS: db.Plain}}, i.User, pass, i.Database)
}

var steps = map[string]string{
	"pull": "Fetching the image", "create": "Creating the container", "packages": "Installing the packages", "settings": "Setting it up",
	"start": "Starting", "wait": "Waiting until it answers", "account": "Creating the account for the application",
}

// follow1 reads the steps of an installation until its result.
func follow1[T any](j *core.Job, p core.Part, op string, in any, each func(T) bool) error {
	call, err := core.Open(j.Ctx, p, op, in)
	if err != nil {
		return err
	}
	defer call.Close()
	done := false
	for {
		f, err := call.Recv()
		if errors.Is(err, io.EOF) {
			if !done {
				return errors.New("dbs: the installation ended without a result")
			}
			return nil
		}
		if err != nil {
			return err
		}
		var x T
		if err := json.Unmarshal(f.Message, &x); err != nil {
			return err
		}
		done = each(x) || done
	}
}

func (m *Module) asContainer(j *core.Job, in InstallIn, i *Installed, app, all string, mb int) error {
	r, ok := core.Use[interface {
		Facts(ctx context.Context) api.Rules
	}](m.k, "ctr")
	if !ok {
		return fault.Unavailable("The part for containers")
	}
	return follow1(j, j.Broker(), api.OpDbInstall, api.DbInstallIn{Engine: i.Engine, Kind: in.Kind, Version: in.Version, Name: in.Name, Port: i.Port, Size: in.Size, MemoryMB: mb,
		AdminPassword: all, Database: i.Database, User: i.User, Password: app, Project: in.Project, Rules: r.Facts(j)}, func(s api.DbStep) bool {
		if s.Installed != nil {
			i.Version = cmp.Or(s.Installed.Version, i.Version)
			return true
		}
		j.Step(steps[s.Step])
		if s.Total > 0 {
			j.Progress(s.Done, s.Total, "bytes")
		}
		return false
	})
}

func (m *Module) asService(j *core.Job, in InstallIn, i *Installed, app, all string, mb int) error {
	w := host.InstallIn{Kind: in.Kind, Port: i.Port, Size: in.Size, MemoryMB: mb, Database: i.Database, User: i.User, Password: app}
	if i.Database == "" {
		w.AdminPassword = all
	}
	return follow1(j, j.Helper(), host.OpInstall, w, func(s host.Step) bool {
		if s.Installed != nil {
			i.Version, i.Unit = s.Installed.Version, s.Installed.Unit
			return true
		}
		j.Step(steps[s.Step])
		return false
	})
}

func (m *Module) extend(c *core.Ctx, x *Connection, name string) error {
	y := *x
	y.power, y.Level = true, LevelFree
	return m.change(c, &y, func(ctx context.Context, s *db.Session, _ dialect.Dialect) error {
		// name is from the closed list above.
		_, err := s.All(ctx, db.Query{SQL: `CREATE EXTENSION IF NOT EXISTS "` + name + `"`, TimeoutMs: 60_000})
		return err
	})
}

// ---- Removing --------------------------------------------------------------

type RemoveIn struct {
	Connection string `json:"connection,omitempty"`
	Installed  string `json:"installed,omitempty"` // for those without a connection
	Name       string `json:"name"`
	Data       bool   `json:"data"`
}

func (in RemoveIn) Object() core.Object {
	return core.Object{Kind: "database", ID: cmp.Or(in.Connection, in.Installed), Name: in.Name}
}

type RemoveOut struct {
	Data bool `json:"data"`
}

func (m *Module) remove(c *core.Ctx, in RemoveIn) (out RemoveOut, err error) {
	id := in.Installed
	if in.Connection != "" {
		x, err := m.named(c, in.Connection, in.Name)
		if err != nil {
			return out, err
		}
		if id = x.Installed; id == "" {
			return out, fault.New(403, "DBS-NOT-OURS", "NOVA did not install this database, so it does not remove it.", "Remove it where it was created. The connection can be forgotten.")
		}
	}
	l, err := m.installed(c, `WHERE id=? AND state<>'installing'`, id)
	if err != nil {
		return out, err
	}
	if len(l) == 0 || !m.may(c, l[0]) {
		return out, fault.NotFound()
	}
	i := l[0]
	if in.Connection == "" && i.Name != in.Name {
		return out, fault.New(409, "DBS-RENAMED", "This database has another name.", "Look at it again.")
	}
	c.Target = core.Object{Kind: "database", ID: cmp.Or(in.Connection, i.ID), Name: in.Name, Project: i.Project}
	c.Note("data", in.Data)
	conns, err := m.query(c, `WHERE removed_at=''`)
	if err != nil {
		return out, err
	}
	conns = slices.DeleteFunc(conns, func(x *Connection) bool { return x.Installed != i.ID })
	for _, x := range conns {
		m.drop(x.ID)
	}
	// What has begun is finished, also if the browser goes away.
	c = c.With(context.WithoutCancel(c))
	if err := m.takeAway(c, i, in.Data); err != nil {
		return out, err
	}
	m.stale()
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		for _, x := range conns {
			if _, err := tx.Exec(`UPDATE dbs_connections SET removed_at=? WHERE id=?`, core.Now(), x.ID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return out, err
	}
	if out.Data = in.Data; in.Data {
		err = m.dropInstalled(c, i)
	} else {
		i.state = "left"
		err = m.saveInstalled(c, i, c.Person.ID)
	}
	return out, err
}

// takeAway removes the container or the service, and the data only if asked.
func (m *Module) takeAway(c *core.Ctx, i *Installed, data bool) error {
	if i.How == "service" {
		_, err := core.Call[host.RemoveOut](c, c.Helper(), host.OpRemove, host.RemoveIn{Kind: i.Kind, Data: data, Packages: true})
		return err
	}
	// The broker finds the container by its name and its mark.
	in := api.DbRemoveIn{Engine: i.Engine, Name: i.Name, Data: data}
	_, err := core.Call[api.DbRemoved](c, c.Broker(), api.OpDbRemove, in)
	return err
}
