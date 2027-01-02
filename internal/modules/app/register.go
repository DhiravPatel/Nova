// Package app is the module for the App store (APP): it knows what can be
// installed, and carries out installing, updating and removing through the
// offers of CTR, SCR, PRJ, DOM and BKP. It never talks to the engine itself.
package app

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/compose"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/app/shelf"
	"github.com/nova-desktop/nova/internal/modules/bkp/plans"
	"github.com/nova-desktop/nova/internal/modules/ctr"
	"github.com/nova-desktop/nova/internal/modules/dom"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/prj"
	"github.com/nova-desktop/nova/internal/modules/scr"
)

const (
	kind     = "store-app"
	owner    = "apps" // of the stacks, towards CTR
	stackEnv = "production"

	setUpdates = "app.automatic-updates-of-applications"

	keepData   = 30 * 24 * time.Hour // APP-04
	keepCopies = 7 * 24 * time.Hour  // APP-03
)

// States of an installed application.
const (
	installing = "installing"
	ready      = "ready"
	unready    = "unready"  // installed, but its health check says no
	updating   = "updating" // also while it goes back
	removing   = "removing"
	kept       = "kept" // removed; its data wait for 30 days
)

var steps = []string{`
CREATE TABLE app_installed (id TEXT PRIMARY KEY, project TEXT NOT NULL, state TEXT NOT NULL, data TEXT NOT NULL) STRICT;
CREATE TABLE app_list (id INTEGER PRIMARY KEY CHECK (id = 1), raw TEXT NOT NULL, origin TEXT NOT NULL, at TEXT NOT NULL, person TEXT NOT NULL) STRICT;
CREATE TABLE app_snap (engine TEXT NOT NULL, volume TEXT NOT NULL, PRIMARY KEY (engine, volume)) STRICT;
`}

// Copy is the state before a change: the file and the data of one moment.
type Copy struct {
	ID      string            `json:"id"`
	At      string            `json:"at"`
	Until   string            `json:"until"`
	Version string            `json:"version"`
	Why     string            `json:"why"` // update, back, restore
	Base    string            `json:"base"`
	File    string            `json:"file"`
	Volumes map[string]string `json:"volumes"`
}

// record is one application as it is stored.
type record struct {
	ID      string            `json:"id"`
	Entry   shelf.Entry       `json:"entry"` // as it was when this version came; without versions
	Name    string            `json:"name"`
	Engine  string            `json:"engine"`
	Stack   string            `json:"stack"`
	Project string            `json:"project"`
	Made    bool              `json:"made"` // the project was made for it
	Version string            `json:"version"`
	State   string            `json:"state"`
	Problem *fault.Fault      `json:"problem,omitempty"`
	Port    int               `json:"port"`
	Base    string            `json:"base"` // the file as it was offered
	File    string            `json:"file"` // the file as it runs
	Volumes map[string]string `json:"volumes"`
	// New are volumes of a change that is not finished.
	New     []string `json:"new,omitempty"`
	Address string   `json:"address,omitempty"`
	Host    string   `json:"host,omitempty"`
	Wish    string   `json:"wish,omitempty"` // address for later
	// Opened: the first account exists, so that others may see the page.
	Opened  bool     `json:"opened"`
	Follow  string   `json:"follow"`
	Skipped []string `json:"skipped"`
	Told    string   `json:"told,omitempty"` // version that people know of
	Hoard   string   `json:"hoard,omitempty"`
	Shown   string   `json:"shown,omitempty"` // the secret in the project
	Copies  []Copy   `json:"copies"`
	At      string   `json:"at"`
	By      string   `json:"by"`
	Person  string   `json:"person"`
	// Until is set for a removed one whose data wait.
	Until    string `json:"until,omitempty"`
	Exported string `json:"exported,omitempty"`
}

func (r *record) object() core.Object {
	return core.Object{Kind: kind, ID: r.ID, Name: r.Name, Project: r.Project}
}

func (r *record) locks() []string {
	return []string{kind + ":" + r.ID, "stack:" + r.Engine + "/" + r.Stack}
}

type pass struct {
	app, session, person string
	until                time.Time
}

// Module keeps the store.
type Module struct {
	k   *core.Kernel
	now func() time.Time

	mu     sync.Mutex
	list   *shown
	passes map[string]pass
	key    func() (string, error) // of signed lists
	ports  func() map[int]bool    // in use on this server
	arch   string
}

// Register adds the module to Core.
func Register(k *core.Kernel) error {
	_, err := New(k)
	return err
}

// New is Register for tests.
func New(k *core.Kernel) (*Module, error) {
	m := &Module{k: k, now: time.Now, passes: map[string]pass{}, arch: machine(), ports: listening}
	m.key = m.noticesKey
	err := errors.Join(
		k.Migrate("APP", steps),
		k.Setting(core.SettingDef{Key: setUpdates, Kind: core.Choice, Default: "tell me", Options: []string{"tell me", "small versions"}}),
	)
	if err != nil {
		return nil, err
	}
	if _, err := shelf.Built(); err != nil {
		return nil, err
	}
	k.EventsNeed("APP", "store.browse")
	k.EventsSee("APP", func(p *core.Person, e core.Event) bool { return k.MayAt(p, "store.browse", e.Object) })
	k.Locate(kind, func(ctx context.Context, _ *core.Person, o core.Object) ([]core.Object, bool) {
		r, err := m.get(ctx, o.ID)
		if err != nil {
			return nil, false
		}
		return []core.Object{r.object()}, true
	})
	k.Lists(kind, func(ctx context.Context) []core.Object {
		out := []core.Object{}
		l, _ := m.all(ctx)
		for _, r := range l {
			out = append(out, r.object())
		}
		return out
	})
	m.listActions()
	m.installActions()
	m.updateActions()
	m.removeActions()
	m.dataActions()
	k.Provide("bkp.apps", forBackups{m})
	k.OnStart(func(ctx context.Context) error {
		m.find()
		return m.recover(ctx)
	})
	k.Every(10*time.Minute, m.tend)
	return m, nil
}

// find lets the search of the desktop know the installed applications.
func (m *Module) find() {
	s, ok := core.Use[*dsk.Search](m.k, "search")
	if !ok {
		return
	}
	s.Add(dsk.Finder{Name: "APP", Kinds: []string{kind, "store-entry"}, Permission: "store.browse", Find: func(c *core.Ctx, q dsk.Query) ([]dsk.Found, error) {
		out := []dsk.Found{}
		l, err := m.all(c)
		if err != nil {
			return out, err
		}
		for _, r := range l {
			if r.State != kept && (q.Project == "" || q.Project == r.Project) && c.MayAt("store.browse", r.object()) && matches(q.Text, r.Name, r.Entry.Name) {
				out = append(out, dsk.Found{Kind: kind, ID: r.ID, Name: r.Name, Place: r.Entry.Name, State: r.State, Project: r.Project})
			}
		}
		if q.Text != "" && q.Project == "" {
			x, err := m.shelf(c)
			if err != nil {
				return out, err
			}
			for _, e := range x.Entries {
				if matches(q.Text, append([]string{e.Name}, e.Words...)...) {
					out = append(out, dsk.Found{Kind: "store-entry", ID: e.ID, Name: e.Name, Place: e.Purpose})
				}
			}
		}
		if q.Limit > 0 && len(out) > q.Limit {
			out = out[:q.Limit]
		}
		return out, nil
	}})
}

// ---- records -------------------------------------------------------------------

func (m *Module) query(ctx context.Context, where string, args ...any) ([]*record, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT data FROM app_installed `+where, args...) //nolint:gosec // constants of this package
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*record
	for rows.Next() {
		var b string
		if err := rows.Scan(&b); err != nil {
			return nil, err
		}
		r := &record{}
		if err := json.Unmarshal([]byte(b), r); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b *record) int { return compareNames(a.Name, b.Name, a.ID, b.ID) })
	return out, rows.Err()
}

func (m *Module) all(ctx context.Context) ([]*record, error) { return m.query(ctx, ``) }

func (m *Module) get(ctx context.Context, id string) (*record, error) {
	l, err := m.query(ctx, `WHERE id=?`, id)
	if err != nil {
		return nil, err
	}
	if len(l) == 0 {
		return nil, fault.NotFound()
	}
	return l[0], nil
}

// save goes on when the person has stopped the job: what is on the server has
// to be in the records.
func (m *Module) save(ctx context.Context, r *record) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = m.k.Records.Exec(context.WithoutCancel(ctx), `INSERT INTO app_installed VALUES (?,?,?,?) ON CONFLICT(id) DO UPDATE SET project=excluded.project, state=excluded.state, data=excluded.data`, r.ID, r.Project, r.State, string(b))
	return err
}

func (m *Module) forget(ctx context.Context, r *record) error {
	_, err := m.k.Records.Exec(context.WithoutCancel(ctx), `DELETE FROM app_installed WHERE id=?`, r.ID)
	return err
}

// NamedIn names an application, with the name that the person confirmed.
type NamedIn struct {
	App  string `json:"app"`
	Name string `json:"name"`
}

func (in NamedIn) Object() core.Object { return core.Object{Kind: kind, ID: in.App, Name: in.Name} }

type AppIn struct {
	App string `json:"app"`
}

func (in AppIn) Object() core.Object { return core.Object{Kind: kind, ID: in.App} }

// seen finds an application for a person, in one of the given states.
func (m *Module) seen(c *core.Ctx, id, permission string, states ...string) (*record, error) {
	r, err := m.get(c, id)
	if err != nil {
		return nil, err
	}
	if c.Person != nil && !c.MayAt(permission, r.object()) {
		return nil, fault.NotFound()
	}
	c.Target = r.object()
	if len(states) > 0 && !slices.Contains(states, r.State) {
		if r.State == kept {
			return nil, fault.NotFound()
		}
		return nil, fault.New(409, "APP-BUSY", "Something is being done with “"+r.Name+"” at the moment.", "Wait until it is finished. The jobs show how far it is.").With("state", r.State)
	}
	return r, nil
}

func (m *Module) named(c *core.Ctx, in NamedIn, states ...string) (*record, error) {
	r, err := m.seen(c, in.App, "store.install", states...)
	if err == nil && r.Name != in.Name {
		return nil, fault.Invalid("name", "This is not the name of the application.")
	}
	return r, err
}

// ---- the others ------------------------------------------------------------------

func (m *Module) ctr() (*ctr.Module, error) {
	x, ok := core.Use[*ctr.Module](m.k, "ctr")
	if !ok {
		return nil, fault.Unavailable("Containers")
	}
	return x, nil
}

func (m *Module) scr() (*scr.Module, error) {
	x, ok := core.Use[*scr.Module](m.k, "scr")
	if !ok {
		return nil, fault.Unavailable("Secrets")
	}
	return x, nil
}

func (m *Module) dom() (*dom.Module, error) {
	x, ok := core.Use[*dom.Module](m.k, "dom")
	if !ok {
		return nil, fault.Unavailable("Domains")
	}
	return x, nil
}

func (m *Module) prj() (projects, error) {
	x, ok := core.Use[projects](m.k, "prj")
	if !ok {
		return nil, fault.Unavailable("Projects")
	}
	return x, nil
}

type projects interface {
	ForApp(c *core.Ctx, name, text string) (core.Object, error)
	EndForApp(c *core.Ctx, id, token string) (string, error)
}

func (m *Module) bkp() (*plans.Module, bool) { return core.Use[*plans.Module](m.k, "backups") }

func (m *Module) projectName(id string) string {
	if w, ok := core.Use[prj.Where](m.k, "prj.where"); ok {
		for _, o := range w.All() {
			if o.ID == id {
				return o.Name
			}
		}
	}
	return ""
}

func (m *Module) tell(ctx context.Context, n dsk.Note) {
	d, ok := core.Use[*dsk.Desk](m.k, "desk")
	if !ok {
		return
	}
	n.Need, n.Module, n.Kind = "store.install", "APP", dsk.KindNews
	if err := d.TellAll(ctx, n); err != nil {
		m.k.Log.Warn("a message about an application was not given", "err", err)
	}
}

// overlay is the small second file that NOVA writes: it gives the page a port
// of this server, which nobody reaches from outside, and names the volumes.
func (r *record) overlay() string {
	b := "# Written by the App store of NOVA. The first file is the one of the application.\nservices:\n  " + r.Entry.Web.Service + ":\n    ports:\n      - \"127.0.0.1:" +
		itoa(r.Port) + ":" + itoa(r.Entry.Web.Port) + "\"\n"
	if len(r.Volumes) > 0 {
		b += "volumes:\n"
		for _, k := range sorted(r.Volumes) {
			b += "  " + k + ":\n    name: " + r.Volumes[k] + "\n"
		}
	}
	return b
}

func (r *record) files() []compose.File {
	return []compose.File{{Name: "compose.yaml", Text: r.File}, {Name: "nova.yaml", Text: r.overlay()}}
}

// url is the address under which people open it.
func (r *record) url() (url, host string) {
	if r.Host != "" {
		return "https://" + r.Host, r.Host
	}
	return "http://localhost:" + itoa(r.Port), "localhost"
}
