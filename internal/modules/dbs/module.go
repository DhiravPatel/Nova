// Package dbs is the DBS module of Core: connections to databases, their
// content, safe mode, accounts and health. The connections themselves live in
// other processes (internal/db, docs/decisions/databases.md).
package dbs

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/bkp/plans"
	"github.com/nova-desktop/nova/internal/modules/scr"
	"github.com/nova-desktop/nova/internal/rpc"
)

const (
	setLevel  = "dbs.safety-level-for-production"
	setAsk    = "dbs.rows-without-a-question"
	setTime   = "dbs.time-limit-for-queries"
	setRows   = "dbs.rows-shown"
	setHide   = "dbs.hide-personal-columns"
	setExport = "dbs.export-without-approval"
)

// Labels and safety levels of a connection.
const (
	Production = "production"
	Test       = "test"
	Own        = "own"

	LevelRead  = "read"  // the database itself refuses every change
	LevelCheck = "check" // counted, run in an open step, made final by a person
	LevelFree  = "free"
)

// Project is what this module has to know of a project.
type Project struct {
	ID, Name, Account, Person string
	Dir                       string
}

// Value is a variable of a project that a program would receive. It may be
// secret and stays in Core.
type Value struct{ Env, Name, Value string }

// Projects is offered by PRJ as "dbs.projects".
type Projects interface {
	// Seen are the projects that the person may see.
	Seen(p *core.Person) []Project
	// All are all, for telling what belongs to a project that is hidden.
	All() []Project
	Values(ctx context.Context, project string) ([]Value, error)
	// Store gives a project a variable; secret ones go to the secret store.
	Store(c *core.Ctx, project, env, name, value string) error
}

// Module is offered as "dbs".
type Module struct {
	k    *core.Kernel
	now  func() time.Time
	dial db.Open // to the part that has contact with the network

	mu      sync.Mutex
	pools   map[string]*pool
	files   map[string]*Connection // opened SQLite files, by id; never stored
	wins    map[string]*window
	eye     watched
	results results
	found   around
	speed   struct { // of the disk
		at time.Time
		n  int64
	}
	passes   map[string]filePass  // downloads of copies that were confirmed
	swapping map[string]bool      // databases whose names are being exchanged
	bare     map[string]time.Time // person, connection, table whose columns are uncovered
}

// Register adds the module to Core.
func Register(k *core.Kernel) error {
	_, err := New(k, db.Through(rpc.Unix(db.Socket(k.Dirs))))
	return err
}

// New is Register for tests, which bring their own way to the databases.
func New(k *core.Kernel, dial db.Open) (*Module, error) {
	m := &Module{k: k, now: time.Now, dial: dial, pools: map[string]*pool{}, files: map[string]*Connection{}, wins: map[string]*window{}, bare: map[string]time.Time{}, swapping: map[string]bool{}, passes: map[string]filePass{}, results: results{m: map[string]keptResult{}},
		eye: watched{last: map[string]looked{}, told: map[string]map[string]bool{}}}
	err := errors.Join(
		k.Migrate("DBS", schema),
		k.Volatile.Migrate(context.Background(), "DBS", samples),
		k.Setting(core.SettingDef{Key: setLevel, Kind: core.Choice, Default: LevelCheck, Options: []string{LevelRead, LevelCheck}}),
		k.Setting(core.SettingDef{Key: setAsk, Kind: core.Int, Default: 100, Min: 1, Max: 1_000_000}),
		k.Setting(core.SettingDef{Key: setTime, Kind: core.Int, Default: 30, Min: 1, Max: 3600, Unit: "s"}),
		k.Setting(core.SettingDef{Key: setRows, Kind: core.Int, Default: 1000, Min: 100, Max: db.RowsMax}),
		k.Setting(core.SettingDef{Key: setHide, Kind: core.Choice, Default: "production", Options: []string{"never", "production", "always"}}),
		// 0 asks for every export; -1 is unlimited.
		k.Setting(core.SettingDef{Key: setExport, Kind: core.Int, Default: 100_000, Min: -1, Max: 1_000_000_000}),
	)
	if err != nil {
		return nil, err
	}
	k.Locate("database", m.locate)
	k.Lists("database", func(ctx context.Context) (out []core.Object) {
		l, err := m.query(ctx, `WHERE removed_at=''`)
		if err != nil {
			return nil
		}
		for _, x := range l {
			out = append(out, core.Object{Kind: "database", ID: x.ID, Name: x.Name, Project: x.Project})
		}
		return out
	})
	k.Locate("query", m.locateQuery)
	k.EventsNeed("DBS", "databases.read")
	k.Provide("dbs", m)
	k.Provide("bkp.databases", plans.Databases(forBackups{m}))
	m.connectActions()
	m.browseActions()
	m.queryActions()
	m.healthActions()
	m.savedActions()
	m.editActions()
	m.accountActions()
	m.dataActions()
	m.fileActions()
	m.overviewActions()
	m.installActions()
	m.homeActions()
	m.restoreActions()
	k.On("database.structure-changed", func(ctx context.Context, e core.Event) {
		m.changed(e.Object.ID)
		if err := m.testSaved(ctx, e.Object.ID); err != nil {
			k.Log.Warn("saved queries were not tested", "err", err)
		}
	})
	k.OnStart(func(ctx context.Context) error {
		k.Every(15*time.Second, m.tidy)
		k.Every(sampleEvery, m.sample)
		k.Every(homesEvery, m.endHomes)
		k.Every(time.Hour, func(ctx context.Context) { m.sweepRestored(ctx, false) })
		k.Go(func(ctx context.Context) { m.sweepRestored(ctx, true) })
		return nil
	})
	k.OnClose(func() error { m.closeAll(); return nil })
	return m, nil
}

func (m *Module) projects() (Projects, bool) {
	p, ok := core.Use[Projects](m.k, "dbs.projects")
	return members{p, m.k}, ok
}

// members narrows the projects that a person sees to those whose databases
// they may read: the variables of a project name its accounts.
type members struct {
	Projects
	k *core.Kernel
}

func (s members) Seen(p *core.Person) []Project {
	return slices.DeleteFunc(s.Projects.Seen(p), func(q Project) bool { return !s.k.MayIn(p, "databases.read", q.ID) })
}

func (m *Module) secrets() (*scr.Module, error) {
	s, ok := core.Use[*scr.Module](m.k, "scr")
	if !ok {
		return nil, fault.Unavailable("the store for secrets")
	}
	return s, nil
}

// project returns one that the person may see.
func (m *Module) project(p *core.Person, id string) (Project, error) {
	if x, ok := m.projects(); ok {
		for _, q := range x.Seen(p) {
			if q.ID == id {
				return q, nil
			}
		}
	}
	return Project{}, fault.NotFound()
}
