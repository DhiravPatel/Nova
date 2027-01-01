// Package plans is the larger part of the module BKP: plans, targets, the key,
// copies, restoring and its tests. What lies at a target is the matter of the
// package vault, how it gets there of the package carry, and the files of
// people are only touched by the worker of their account.
//
// Rules that hold everywhere here: a plan is only called healthy after its last
// test (BKP-R1); nothing leaves this process unencrypted (BKP-R2); restoring
// sets present data aside (BKP-R5).
package plans

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"hash/fnv"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/carry"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/alr"
	"github.com/nova-desktop/nova/internal/vault"
	work "github.com/nova-desktop/nova/internal/worker/bkp"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

const (
	setKeep    = "bkp.standard-keeping"
	setTest    = "bkp.restore-tests"
	setMissing = "bkp.report-a-missing-backup-after"
	setLoad    = "bkp.load-while-copying"

	plansMax = 50
)

// Project is what this module has to know of a project.
type Project struct {
	ID, Name        string
	Dir             safefs.Name
	Account, Person string
}

// Projects is offered by PRJ as "bkp.projects".
type Projects interface {
	All(ctx context.Context) []Project
	// Sees tells whether the person may know of the project.
	Sees(p *core.Person, id string) bool
	// Describe returns everything besides the files: programs, variables, secrets.
	Describe(ctx context.Context, id string) (json.RawMessage, error)
	// Place finds a free name and folder for a restored project of the person.
	Place(c *core.Ctx, name string) (free string, dir safefs.Name, err error)
	// Recreate adds the project whose files lie in dir. before is the project as
	// it was called in the copy. notes say what is left to do.
	Recreate(c *core.Ctx, before, name string, dir safefs.Name, detail json.RawMessage, old bool) (id string, notes []string, err error)
	// Stop ends its programs. Settle gives it the settings of a copy.
	Stop(c *core.Ctx, id string) error
	Settle(c *core.Ctx, id string, detail json.RawMessage, old bool) (notes []string, err error)
	// Begin prepares and starts it.
	Begin(j *core.Job, id string) (port int, err error)
}

// Module is offered as "backups".
type Module struct {
	k     *core.Kernel
	now   func() time.Time
	idx   *core.Store
	maker string // of this machine, to recognise its provider
	visit func(ctx context.Context, p carry.Place) (carry.Look, error)
	reach func(p carry.Place) vault.Store

	mu       sync.Mutex
	cleaned  map[string]time.Time
	reading  map[string]int // copies that are being read
	active   *core.Job
	sent     time.Time // when waiting copies were tried last
	conds    []alr.Condition
	condErr  error
	ticking  sync.Mutex
	learning sync.Mutex
}

// Register adds the module to Core.
func Register(k *core.Kernel) error {
	_, err := New(k)
	return err
}

// New is Register for tests, which exchange the targets.
func New(k *core.Kernel) (*Module, error) {
	m := &Module{k: k, now: time.Now, maker: maker(), cleaned: map[string]time.Time{}, reading: map[string]int{}}
	m.reach = m.reachPlace
	m.visit = func(ctx context.Context, p carry.Place) (carry.Look, error) {
		return carry.Visit(ctx, m.way(p.Kind), p)
	}
	ctx := context.Background()
	err := errors.Join(
		k.Migrate("BKP.plans", schema),
		k.Setting(core.SettingDef{Key: setKeep, Kind: core.Text, Default: "7 daily, 4 weekly, 6 monthly", Check: func(v any) error { _, err := ParseKeep(v.(string)); return err }}),
		k.Setting(core.SettingDef{Key: setTest, Kind: core.Choice, Default: "month", Options: []string{"week", "month", "quarter"}}),
		k.Setting(core.SettingDef{Key: setMissing, Kind: core.Int, Default: 26, Min: 1, Max: 168, Unit: "hours"}),
		k.Setting(core.SettingDef{Key: setLoad, Kind: core.Choice, Default: "low", Options: []string{"low", "normal", "high"}}),
	)
	if err != nil {
		return nil, err
	}
	if m.idx, err = core.OpenSpare(indexPath(k.Dirs), k.Log); err != nil {
		return nil, err
	}
	if err := m.idx.Migrate(ctx, "BKP.index", indexSchema); err != nil {
		return nil, err
	}
	k.OnClose(m.idx.Close)
	k.EventsNeed("BKP.plans", "backups.read")
	k.Works(core.Work{Kind: "plan", Read: func(context.Context) error { return nil },
		Of: func(ctx context.Context, person string) (out []core.Object, _ error) {
			l, err := m.plans(ctx, `WHERE person = ?`, person)
			for _, p := range l {
				out = append(out, p.object())
			}
			return out, err
		},
		Give: func(tx *sql.Tx, from, to string) error {
			_, err := tx.Exec(`UPDATE bkp_plans SET person = ? WHERE person = ?`, to, from)
			return err
		}})
	k.Provide("backups", m)
	m.actions()
	k.OnStart(func(ctx context.Context) error {
		if err := m.recover(ctx); err != nil {
			return err
		}
		m.watchAll(ctx)
		if a, ok := m.alerts(); ok {
			a.AddSource([]string{alertMissing, alertTest, alertUnusual}, m.conditions)
		}
		k.Every(time.Minute, m.tick)
		return nil
	})
	return m, nil
}

// recover ends copies that a restart has interrupted.
func (m *Module) recover(ctx context.Context) error {
	l, err := m.copies(ctx, `WHERE c.state='running'`)
	if err != nil {
		return err
	}
	for _, c := range l {
		c.Ended, c.Error = core.FormatTime(m.now()), fault.New(500, "BKP-INTERRUPTED", "NOVA was restarted during this backup.", "What was sent already is used by the next one.")
		if err := errors.Join(m.saveCopy(ctx, c), m.become(ctx, c, damaged)); err != nil {
			return err
		}
	}
	return nil
}

func (m *Module) projects() (Projects, bool) { return core.Use[Projects](m.k, "bkp.projects") }

func (m *Module) cache() string { return filepath.Join(m.k.Dirs.Core(), "copies-lists") }

// server is the identity of this machine, to recognise its own copies.
func (m *Module) server() string {
	b, err := os.ReadFile("/etc/machine-id")
	if err != nil {
		return ""
	}
	h := fnv.New64a() // the identity itself should not be spread
	h.Write([]byte("nova copies "))
	h.Write(b)
	return string(vaultHex(h.Sum(nil)))
}

func vaultHex(b []byte) []byte {
	const d = "0123456789abcdef"
	out := []byte{}
	for _, x := range b {
		out = append(out, d[x>>4], d[x&15])
	}
	return out
}

// ParseKeep reads the form of the setting: "7 daily, 4 weekly, 6 monthly".
func ParseKeep(s string) (k Keep, err error) {
	bad := fault.Invalid("value", "Write it like this: 7 daily, 4 weekly, 6 monthly.")
	k.AtLeast = 3
	for _, part := range strings.Split(s, ",") {
		f := strings.Fields(part)
		if len(f) != 2 {
			return k, bad
		}
		n := 0
		for _, r := range f[0] {
			if r < '0' || r > '9' || n > 1000 {
				return k, bad
			}
			n = n*10 + int(r-'0')
		}
		switch strings.ToLower(f[1]) {
		case "hourly":
			k.Hourly = n
		case "daily":
			k.Daily = n
		case "weekly":
			k.Weekly = n
		case "monthly":
			k.Monthly = n
		case "yearly":
			k.Yearly = n
		default:
			return k, bad
		}
	}
	return k, k.check()
}

// PlanView is a plan with its state.
type PlanView struct {
	Plan
	// Health: untested, healthy, warning, failed, paused.
	Health string `json:"health"`
	// Reasons for anything but healthy: key, no-copy, last-failed, missing,
	// test-failed, test-old, one-place, same-disk, target:<id>, unusual, chosen-missing.
	Reasons  []string `json:"reasons"`
	Last     *Copy    `json:"last,omitempty"`     // the last run
	LastGood *Copy    `json:"lastGood,omitempty"` // the last good copy
	LastTest *Test    `json:"lastTest,omitempty"`
	Copies   int      `json:"copies"`
	Covers   []Cover  `json:"covers"`
}

// Cover is one thing that a plan covers.
type Cover struct {
	Kind    string      `json:"kind"`
	ID      string      `json:"id"`
	Name    string      `json:"name"`
	Dir     safefs.Name `json:"dir,omitempty"`
	Account string      `json:"account,omitempty"`
	Last    string      `json:"last,omitempty"` // time of the last good copy of it
	Also    []string    `json:"also,omitempty"` // names of other plans that cover it, too
}

// Overview is what the window shows.
type Overview struct {
	Plans   []PlanView `json:"plans"`
	Targets []*Target  `json:"targets"`
	Key     *Key       `json:"key,omitempty"`
	Old     []*Key     `json:"old"` // keys that only open older copies
	// Open are projects that no plan covers.
	Open    []Cover `json:"open"`
	Waiting int     `json:"waiting"` // copies that are kept here until a target answers
	Running string  `json:"running,omitempty"`
	// Usual is how long copies of a plan stay that says nothing about it.
	Usual Keep `json:"usual"`
}

func (m *Module) overview(c *core.Ctx, _ struct{}) (Overview, error) {
	o := Overview{Plans: []PlanView{}, Old: []*Key{}, Open: []Cover{}}
	var err error
	if o.Usual, err = ParseKeep(m.k.Settings.String(setKeep)); err != nil {
		return o, err
	}
	if o.Targets, err = m.targets(c, `ORDER BY added_at`); err != nil {
		return o, err
	}
	for i, t := range o.Targets {
		if o.Targets[i], err = m.countTarget(c, t); err != nil {
			return o, err
		}
	}
	keys, err := m.keys(c)
	if err != nil {
		return o, err
	}
	for _, k := range keys {
		if k.RetiredAt == "" {
			o.Key = k
		} else {
			o.Old = append(o.Old, k)
		}
	}
	l, err := m.plans(c, `ORDER BY created_at`)
	if err != nil {
		return o, err
	}
	covered := map[string][]string{}
	for _, p := range l {
		for _, s := range m.sources(c, p) {
			covered[s.kind+s.id] = append(covered[s.kind+s.id], p.Name)
		}
	}
	pr, has := m.projects()
	dbs, hasDB := m.databases()
	targets, key := o.Targets, o.Key
	sees := func(s source) bool {
		if !m.covered(c, "backups.read", s.kind, s.id) {
			return false
		}
		if s.kind == kindDatabase {
			return hasDB && dbs.Sees(c.Person, s.id)
		}
		return s.kind != kindProject || !has || pr.Sees(c.Person, s.id)
	}
	whole := c.MayAll("backups.read")
	if !whole { // where copies lie and which keys there are concerns the server
		o.Targets, o.Old, o.Key = []*Target{}, []*Key{}, nil
	}
	for _, p := range l {
		if !whole && !slices.ContainsFunc(m.sources(c, p), sees) {
			continue
		}
		v, err := m.view(c, p, targets, key)
		if err != nil {
			return o, err
		}
		for _, s := range m.sources(c, p) {
			if !sees(s) {
				continue
			}
			x := Cover{Kind: s.kind, ID: s.id, Name: s.name, Dir: s.folder.Dir, Account: s.folder.Account}
			for _, n := range covered[s.kind+s.id] {
				if n != p.Name {
					x.Also = append(x.Also, n)
				}
			}
			if v.LastGood != nil && slices.ContainsFunc(v.LastGood.Parts, func(q Part) bool { return q.Kind == s.kind && q.ID == s.id && q.Error == nil }) {
				x.Last = v.LastGood.At
			}
			v.Covers = append(v.Covers, x)
		}
		for _, q := range []*Copy{v.Last, v.LastGood} {
			if q != nil {
				q.Parts = m.visible(c, q.Parts)
			}
		}
		if !whole {
			v.limit(sees)
		}
		o.Plans = append(o.Plans, v)
	}
	if has {
		for _, x := range pr.All(c) {
			if s := projectSource(x); len(covered[s.kind+s.id]) == 0 && sees(s) {
				o.Open = append(o.Open, Cover{Kind: s.kind, ID: s.id, Name: s.name, Dir: x.Dir, Account: x.Account})
			}
		}
	}
	if hasDB {
		for _, x := range dbs.All(c) {
			if len(covered[kindDatabase+x.ID]) == 0 && sees(source{kind: kindDatabase, id: x.ID}) {
				o.Open = append(o.Open, Cover{Kind: kindDatabase, ID: x.ID, Name: x.Name})
			}
		}
	}
	m.mu.Lock()
	if m.active != nil {
		o.Running = m.active.Info().ID
	}
	m.mu.Unlock()
	return o, m.k.DB().QueryRowContext(c, `SELECT count(*) FROM bkp_held WHERE target=? AND state='there'`, localID).Scan(&o.Waiting)
}

// visible leaves out what a person may not know of.
func (m *Module) visible(c *core.Ctx, l []Part) []Part {
	pr, ok := m.projects()
	dbs, hasDB := m.databases()
	return slices.DeleteFunc(slices.Clone(l), func(p Part) bool {
		if !m.covered(c, "backups.read", p.Kind, p.ID) {
			return true
		}
		if p.Kind == kindDatabase {
			return !c.MayAll("backups.manage") && (!hasDB || !dbs.Sees(c.Person, p.ID))
		}
		return p.Kind == kindProject && ok && !pr.Sees(c.Person, p.ID) && !c.MayAll("backups.manage")
	})
}

// covered tells whether the person holds a permission on one thing in a copy.
// Folders and the records belong to no project, so they need the whole server.
func (m *Module) covered(c *core.Ctx, permission, kind, id string) bool {
	if c.Person == nil || c.MayAll(permission) {
		return true
	}
	switch kind {
	case kindProject:
		return c.MayIn(permission, id)
	case kindDatabase:
		if l, ok := m.databases(); ok {
			for _, x := range l.All(c) {
				if x.ID == id {
					return x.Project != "" && c.MayIn(permission, x.Project)
				}
			}
		}
	}
	return false
}

// places are the projects that sources belong to. What belongs to none needs
// a right on the whole server.
func (m *Module) places(ctx context.Context, l []source) []core.Object {
	of := map[string]string{}
	if d, ok := m.databases(); ok {
		for _, x := range d.All(ctx) {
			of[x.ID] = x.Project
		}
	}
	out := []core.Object{}
	for _, s := range l {
		o := core.Object{Kind: s.kind, ID: s.id, Name: s.name}
		switch s.kind {
		case kindProject:
			o.Project = s.id
		case kindDatabase:
			o.Project = of[s.id]
		}
		out = append(out, o)
	}
	return out
}

// limit takes out of a plan what lies outside the rights of a person.
func (v *PlanView) limit(sees func(source) bool) {
	v.Everything, v.Records, v.Folders, v.Targets = false, false, []Folder{}, []string{}
	v.Projects = slices.DeleteFunc(slices.Clone(v.Projects), func(id string) bool { return !sees(source{kind: kindProject, id: id}) })
	v.Databases = slices.DeleteFunc(slices.Clone(v.Databases), func(id string) bool { return !sees(source{kind: kindDatabase, id: id}) })
	v.Reasons = slices.DeleteFunc(v.Reasons, func(s string) bool { return strings.HasPrefix(s, "target:") })
}

func (m *Module) view(ctx context.Context, p *Plan, targets []*Target, key *Key) (PlanView, error) {
	v := PlanView{Plan: *p, Reasons: []string{}, Covers: []Cover{}}
	l, err := m.copies(ctx, `WHERE c.plan=? AND c.state<>'removed' ORDER BY c.at DESC LIMIT 200`, p.ID)
	if err != nil {
		return v, err
	}
	for _, c := range l {
		if v.Last == nil && c.State != running {
			v.Last = c
		}
		if c.good() {
			if v.LastGood == nil {
				v.LastGood = c
			}
			v.Copies++
		}
	}
	t, err := m.tests(ctx, `WHERE plan=? ORDER BY at DESC LIMIT 1`, p.ID)
	if err != nil {
		return v, err
	}
	if len(t) > 0 {
		v.LastTest = &t[0]
	}
	v.Health, v.Reasons = m.health(p, &v, targets, key)
	return v, nil
}

func (m *Module) health(p *Plan, v *PlanView, targets []*Target, key *Key) (string, []string) {
	bad, warn := []string{}, []string{} // never null: the window counts them
	if v.LastGood == nil {
		if v.Last != nil {
			bad = append(bad, "last-failed")
		} else {
			warn = append(warn, "no-copy")
		}
	} else {
		if v.Last != nil && !v.Last.good() {
			warn = append(warn, "last-failed")
		}
		if v.Last != nil && v.Last.Unusual != "" {
			warn = append(warn, "unusual")
		}
		if !p.Paused && m.now().Sub(core.ParseTime(v.LastGood.At)) > time.Duration(p.Missing)*time.Hour+p.period()-24*time.Hour {
			bad = append(bad, "missing")
		}
	}
	if v.LastTest != nil && !v.LastTest.OK {
		bad = append(bad, "test-failed")
	}
	if key == nil || key.ConfirmedAt == "" {
		warn = append(warn, "key")
	}
	places := 0
	for _, id := range p.Targets {
		i := slices.IndexFunc(targets, func(t *Target) bool { return t.ID == id })
		if i < 0 {
			continue
		}
		if targets[i].Error != nil {
			warn = append(warn, "target:"+id)
		}
		if targets[i].Rating.Machine != "no" {
			places++
		}
	}
	if places == 0 {
		warn = append(warn, "same-disk")
	}
	all := append(bad, warn...)
	switch {
	case p.Paused:
		return "paused", all
	case len(bad) > 0:
		return "failed", all
	case v.LastTest == nil:
		return "untested", all // never healthy before the first test (BKP-R1)
	case len(warn) > 0:
		return "warning", all
	}
	return "healthy", []string{}
}

// scan asks the worker how much a folder contains.
func (m *Module) scan(c *core.Ctx, f Folder) (work.ScanOut, error) {
	return core.Call[work.ScanOut](c, c.WorkerOf(f.Account), work.OpScan, work.ScanIn{Dir: f.Dir, Skip: f.Skip, All: f.All})
}

type SuggestIn struct {
	Project string  `json:"project,omitempty"`
	Folder  *Folder `json:"folder,omitempty"`
}

// Size of one thing, with what is left out.
type Size struct {
	Cover
	Bytes     int64         `json:"bytes"`
	Files     int           `json:"files"`
	Left      []work.Left   `json:"left"`
	Databases []safefs.Name `json:"databases"`
	Partial   bool          `json:"partial"`
}

// size measures one thing. The interface asks for each, so that a slow one
// does not hold up the others.
func (m *Module) size(c *core.Ctx, in SuggestIn) (Size, error) {
	var s source
	switch pr, ok := m.projects(); {
	case in.Folder != nil:
		if err := m.mayFolder(c, *in.Folder); err != nil {
			return Size{}, err
		}
		s = source{kind: kindFolder, name: filepath.Base(string(in.Folder.Dir)), folder: *in.Folder}
	case ok && in.Project != "":
		i := slices.IndexFunc(pr.All(c), func(p Project) bool { return p.ID == in.Project })
		if i < 0 || !pr.Sees(c.Person, in.Project) {
			return Size{}, fault.NotFound()
		}
		s = projectSource(pr.All(c)[i])
	default:
		return Size{}, fault.Invalid("project", "Choose a project or a folder.")
	}
	o, err := m.scan(c, s.folder)
	return Size{Cover{Kind: s.kind, ID: s.id, Name: s.name, Dir: s.folder.Dir, Account: s.folder.Account}, o.Bytes, o.Files, o.Left, o.Databases, o.Partial}, err
}

// mayFolder: folders are read with the rights of the person who chooses them.
func (m *Module) mayFolder(c *core.Ctx, f Folder) error {
	if f.Account == "" || f.Account != c.Person.Account {
		return fault.New(403, "BKP-ACCOUNT", "You can only choose folders that your own account can read.", "Ask the person with that account to add it.")
	}
	if !strings.HasPrefix(string(f.Dir), "/") || f.Dir == "/" {
		return fault.Invalid("folders", "Choose a folder.")
	}
	return nil
}

type EstimateIn struct {
	Bytes   int64    `json:"bytes"`
	Keep    Keep     `json:"keep"`
	Targets []string `json:"targets"`
}

type EstimateOut struct {
	First int64 `json:"first"` // bytes of the first copy at a target
	All   int64 `json:"all"`   // after the whole keeping time
	// Seconds of the first copy at the slowest target; 0 if unknown.
	Seconds int64  `json:"seconds"`
	Short   *Short `json:"short,omitempty"`
}

type Short struct {
	Target string `json:"target"`
	Days   int    `json:"days"`
}

// estimate is rough and says so in the interface: contents shrink to two
// thirds, and every day changes about one part in fifty.
func (m *Module) estimate(c *core.Ctx, in EstimateIn) (EstimateOut, error) {
	if err := in.Keep.check(); err != nil {
		return EstimateOut{}, err
	}
	days := int64(in.Keep.span() / (24 * time.Hour))
	kept := int64(in.Keep.Hourly/24 + in.Keep.Daily + in.Keep.Weekly + in.Keep.Monthly + in.Keep.Yearly)
	o := EstimateOut{First: in.Bytes * 2 / 3}
	// Between two monthly copies more has changed than between two daily ones,
	// but not thirty times as much.
	o.All = o.First + o.First*min(days, 3*kept)/50
	for _, id := range in.Targets {
		t, err := m.target(c, id)
		if err != nil {
			return o, err
		}
		if t.Look == nil {
			continue
		}
		if t.Look.Up > 0 {
			o.Seconds = max(o.Seconds, o.First/t.Look.Up)
		}
		if t.Look.Free >= 0 && t.Look.Total > 0 && t.Look.Free < o.All && o.First > 0 {
			d := 0
			if t.Look.Free > o.First {
				d = int((t.Look.Free - o.First) * 50 / o.First)
			}
			if o.Short == nil || d < o.Short.Days {
				o.Short = &Short{t.ID, d}
			}
		}
	}
	return o, nil
}

// PlanIn creates or changes a plan. What is left out keeps its value, or
// starts as the specification says.
type PlanIn struct {
	Plan       string    `json:"plan,omitempty"`
	Name       string    `json:"name,omitempty"`
	Everything *bool     `json:"everything,omitempty"`
	Projects   *[]string `json:"projects,omitempty"`
	Folders    *[]Folder `json:"folders,omitempty"`
	Databases  *[]string `json:"databases,omitempty"`
	Records    *bool     `json:"records,omitempty"`
	Targets    []string  `json:"targets,omitempty"`
	Every      string    `json:"every,omitempty"`
	At         *int      `json:"at,omitempty"`
	Weekday    *int      `json:"weekday,omitempty"`
	Keep       *Keep     `json:"keep,omitempty"`
	Test       string    `json:"test,omitempty"`
	Missing    int       `json:"missing,omitempty"`
	Unusual    int       `json:"unusual,omitempty"`
	Paused     *bool     `json:"paused,omitempty"`
	// Later: the first copy is not made at once.
	Later bool `json:"later,omitempty"`
}

func (in PlanIn) Object() core.Object {
	return core.Object{Kind: "backup-plan", ID: in.Plan, Name: in.Name}
}

type PlanOut struct {
	Plan   *Plan         `json:"plan"`
	Before *Plan         `json:"before,omitempty"` // for the undo
	Job    *core.JobInfo `json:"job,omitempty"`
}

func (m *Module) setPlan(c *core.Ctx, in PlanIn) (PlanOut, error) {
	out := PlanOut{}
	all, err := m.plans(c, ``)
	if err != nil {
		return out, err
	}
	p := &Plan{ID: core.NewID(), Person: c.Person.ID, CreatedAt: core.FormatTime(m.now()), Projects: []string{}, Folders: []Folder{}, Databases: []string{}, Every: "day", At: m.quiet(), Test: m.k.Settings.String(setTest), Unusual: 50}
	if in.Plan != "" {
		if p, err = m.plan(c, in.Plan); err != nil {
			return out, err
		}
		q := *p
		out.Before = &q
	} else {
		if len(all) >= plansMax {
			return out, fault.New(409, "BKP-PLANS", "A server can have up to 50 plans.", "Change one of them instead.")
		}
		if p.Keep, err = ParseKeep(m.k.Settings.String(setKeep)); err != nil {
			return out, err
		}
		if in.Everything == nil && in.Projects == nil && in.Folders == nil && in.Databases == nil && in.Records == nil {
			p.Everything, p.Records = true, true
		}
	}
	if in.Name = strings.TrimSpace(in.Name); in.Name != "" {
		p.Name = in.Name
	}
	if p.Name == "" {
		p.Name = "Everything important"
	}
	set(&p.Everything, in.Everything)
	set(&p.Projects, in.Projects)
	set(&p.Databases, in.Databases)
	set(&p.Records, in.Records)
	set(&p.At, in.At)
	set(&p.Weekday, in.Weekday)
	if in.Keep != nil && *in.Keep != p.Keep && in.Plan != "" {
		o, err := m.keepLook(c, KeepIn{Plan: p.ID, Keep: *in.Keep})
		if err != nil {
			return out, err
		}
		if len(o.Less) > 0 {
			// Losing copies is its own action with a confirmation.
			return out, fault.New(409, "BKP-KEEP-LESS", "With these keeping times, copies would be removed that stay now.", "Look at which ones, then confirm it.").With("copies", o.Less)
		}
	}
	set(&p.Keep, in.Keep)
	set(&p.Paused, in.Paused)
	if in.Folders != nil {
		for _, f := range *in.Folders {
			had := slices.ContainsFunc(p.Folders, func(o Folder) bool { return o.Account == f.Account && o.Dir == f.Dir })
			if !had {
				if err := m.mayFolder(c, f); err != nil {
					return out, err
				}
			}
		}
		p.Folders = *in.Folders
	}
	if in.Targets != nil {
		p.Targets = in.Targets
	}
	every := p.Every
	if in.Every != "" {
		p.Every = in.Every
	}
	if in.Test != "" {
		p.Test = in.Test
	}
	if in.Unusual != 0 {
		p.Unusual = in.Unusual
	}
	if in.Missing != 0 {
		p.Missing = in.Missing
	} else if p.Missing == 0 || in.Every != "" && in.Every != every {
		// The setting is meant for daily plans.
		p.Missing = max(2, m.k.Settings.Int(setMissing)-24+int(p.period().Hours()))
	}
	if err := m.checkPlan(c, p, all); err != nil {
		return out, err
	}
	if _, _, err := m.open(c, ""); err != nil {
		return out, fault.New(409, "BKP-NO-KEY", "The copies need a key first.", "Create the key and keep its words outside of this server.")
	}
	now := m.now()
	p.NextAt = core.FormatTime(p.next(now))
	if out.Before == nil {
		p.toldAt = ""
	} else if p.Test != out.Before.Test {
		if t := p.testAfter(now); p.NextTest != "" && (t.IsZero() || t.Before(core.ParseTime(p.NextTest))) {
			p.NextTest = stamp(t)
		}
	}
	if err := m.savePlan(c, p); err != nil {
		return out, err
	}
	out.Plan = p
	c.Target = p.object()
	c.Note("before", out.Before)
	c.Note("after", p)
	m.k.Emit("backup.plan-changed", p.object(), core.Data{"everything": p.Everything, "projects": p.Projects, "targets": p.Targets})
	if out.Before == nil && !in.Later && !p.Paused {
		// A plan that begins "tonight" is forgotten when it fails.
		i, err := m.start(c, m.wishOf(c, p, "person"))
		if err != nil {
			m.k.Log.Info("the first copy of a plan begins later", "err", err)
			p.NextAt = core.FormatTime(now)
			return out, m.savePlan(c, p)
		}
		out.Job = &i
	}
	return out, nil
}

func set[T any](to *T, v *T) {
	if v != nil {
		*to = *v
	}
}

// quiet is a time at night that differs from server to server, so that not all
// of them send at the same minute.
func (m *Module) quiet() int {
	h := fnv.New32a()
	h.Write([]byte(hostName()))
	return 2*60 + 30 + int(h.Sum32()%120)
}

func (m *Module) wishOf(ctx context.Context, p *Plan, why string) wish {
	return wish{plan: p, sources: m.sources(ctx, p), targets: p.Targets, why: why}
}

func (m *Module) checkPlan(c *core.Ctx, p *Plan, all []*Plan) error {
	if !nameRule.MatchString(p.Name) {
		return fault.Invalid("name", "Enter a name with up to 60 characters.")
	}
	for _, o := range all {
		if o.ID != p.ID && strings.EqualFold(o.Name, p.Name) {
			return fault.New(409, "BKP-NAME", "There is already a plan with this name.", "Choose another name.")
		}
	}
	if len(p.Folders) > 100 || len(p.Projects) > 1000 || len(p.Databases) > 1000 {
		return fault.Invalid("folders", "These are too many for one plan.")
	}
	if pr, ok := m.projects(); ok && !p.Everything {
		l := pr.All(c)
		for _, id := range p.Projects {
			if !slices.ContainsFunc(l, func(x Project) bool { return x.ID == id }) {
				p.Projects = slices.DeleteFunc(slices.Clone(p.Projects), func(x string) bool { return x == id })
			}
		}
	}
	if d, ok := m.databases(); ok {
		// Without any answer nothing is known, and a plan must not lose what it
		// copies because of that.
		if l := d.All(c); len(l) > 0 {
			p.Databases = slices.DeleteFunc(slices.Clone(p.Databases), func(id string) bool {
				return !slices.ContainsFunc(l, func(x Database) bool { return x.ID == id })
			})
		}
	}
	if p.Databases == nil {
		p.Databases = []string{}
	}
	if !p.Everything && !p.Records && len(p.Projects) == 0 && len(p.Folders) == 0 && len(p.Databases) == 0 {
		return fault.Invalid("projects", "Choose what is copied.")
	}
	slices.Sort(p.Targets)
	p.Targets = slices.Compact(p.Targets)
	if len(p.Targets) == 0 {
		return fault.Spec("BKP-01-E1")
	}
	if !slices.Contains([]string{"hour", "day", "week"}, p.Every) {
		return fault.Invalid("every", "Choose hourly, daily or weekly.")
	}
	if p.At < 0 || p.At >= 24*60 || p.Weekday < 0 || p.Weekday > 6 {
		return fault.Invalid("at", "Choose a time of the day.")
	}
	if !slices.Contains([]string{"week", "month", "quarter", "never"}, p.Test) {
		return fault.Invalid("test", "Choose weekly, monthly or quarterly.")
	}
	if p.Missing < 1 || p.Missing > 24*31 {
		return fault.Invalid("missing", "Choose between 1 hour and 31 days.")
	}
	if p.Unusual < 10 || p.Unusual > 100 {
		return fault.Invalid("unusual", "Choose between 10 and 100 percent.")
	}
	if err := p.Keep.check(); err != nil {
		return err
	}
	for _, id := range p.Targets {
		t, err := m.target(c, id)
		if err != nil {
			return err
		}
		if t.Expires > 0 && time.Duration(t.Expires)*24*time.Hour < p.Keep.span()+7*24*time.Hour {
			return fault.New(422, "BKP-EXPIRES", "The target “"+t.Name+"” deletes everything after "+itoa(t.Expires)+" days, which is earlier than this plan needs.", "Choose shorter keeping times, or a longer time at the storage.").With("target", t.ID)
		}
	}
	return nil
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

type NamedPlanIn struct {
	Plan string `json:"plan"`
	Name string `json:"name,omitempty"`
}

func (in NamedPlanIn) Object() core.Object {
	return core.Object{Kind: "backup-plan", ID: in.Plan, Name: in.Name}
}

// removePlan deletes the plan; its copies stay until their end.
func (m *Module) removePlan(c *core.Ctx, in NamedPlanIn) (*Plan, error) {
	p, err := m.plan(c, in.Plan)
	if err != nil {
		return nil, err
	}
	c.Target = p.object()
	c.Note("before", p)
	l, err := m.copies(c, `WHERE c.plan=? AND c.state IN ('complete','tested')`, p.ID)
	if err != nil {
		return nil, err
	}
	// Without the plan nothing decides about them any more, so each gets a date.
	for _, x := range l {
		if x.Until == "" {
			x.Until = core.FormatTime(core.ParseTime(x.At).Add(p.Keep.span()))
			if err := m.saveCopy(c, x); err != nil {
				return nil, err
			}
		}
	}
	m.k.Emit("backup.plan-changed", p.object(), core.Data{"removed": true})
	return p, m.exec(c, `DELETE FROM bkp_plans WHERE id=?`, p.ID)
}

// putPlanBack is the undo of removePlan and setPlan.
func (m *Module) putPlanBack(c *core.Ctx, in struct {
	Plan Plan `json:"plan"`
}) (struct{}, error) {
	none := struct{}{}
	p := in.Plan
	all, err := m.plans(c, ``)
	if err != nil {
		return none, err
	}
	if p.ID == "" || len(p.ID) != 24 || len(all) >= plansMax {
		return none, fault.Invalid("plan", "This plan cannot be put back.")
	}
	for _, f := range p.Folders {
		known := false
		if o, err := m.plan(c, p.ID); err == nil {
			known = slices.ContainsFunc(o.Folders, func(x Folder) bool { return x.Account == f.Account && x.Dir == f.Dir })
		}
		if !known {
			if err := m.mayFolder(c, f); err != nil {
				return none, err
			}
		}
	}
	if err := m.checkPlan(c, &p, all); err != nil {
		return none, err
	}
	p.Person, p.NextAt = c.Person.ID, core.FormatTime(p.next(m.now()))
	if core.ParseTime(p.CreatedAt).IsZero() {
		p.CreatedAt = core.FormatTime(m.now())
	}
	c.Target = p.object()
	c.Note("after", p)
	m.k.Emit("backup.plan-changed", p.object(), core.Data{"everything": p.Everything, "projects": p.Projects, "targets": p.Targets})
	return none, m.savePlan(c, &p)
}

// RunIn starts a copy now (BKP-05).
type RunIn struct {
	Plan    string `json:"plan,omitempty"`
	Project string `json:"project,omitempty"`
	Note    string `json:"note,omitempty"`
	Until   string `json:"until,omitempty"` // a date; 30 days if empty and no plan is chosen
}

func (in RunIn) Object() core.Object {
	if in.Plan != "" {
		return core.Object{Kind: "backup-plan", ID: in.Plan}
	}
	return core.Object{Kind: "project", ID: in.Project, Project: in.Project}
}

func (m *Module) runNow(c *core.Ctx, in RunIn) (core.JobInfo, error) {
	none := core.JobInfo{}
	if len(in.Note) > 200 {
		return none, fault.Invalid("note", "Use up to 200 characters.")
	}
	w := wish{why: "person", note: strings.TrimSpace(in.Note), person: c.Person.ID}
	if in.Until != "" {
		t, err := time.Parse(time.DateOnly, in.Until)
		if err != nil || !t.After(m.now()) || t.After(m.now().AddDate(10, 0, 0)) {
			return none, fault.Invalid("until", "Choose a date within the next ten years.")
		}
		w.until = core.FormatTime(t.AddDate(0, 0, 1))
	}
	if in.Plan != "" {
		p, err := m.plan(c, in.Plan)
		if err != nil {
			return none, err
		}
		x := m.wishOf(c, p, "person")
		x.note, x.until, x.person = w.note, w.until, w.person
		w = x
	} else {
		s, err := m.oneProject(c, in.Project)
		if err != nil {
			return none, err
		}
		w.sources = m.withDatabases(c, []source{s})
		if w.targets, err = m.usual(c, in.Project); err != nil {
			return none, err
		}
		if w.until == "" {
			w.until = core.FormatTime(m.now().AddDate(0, 0, 30))
		}
	}
	c.Note("note", w.note)
	return m.start(c, w)
}

func (m *Module) oneProject(c *core.Ctx, id string) (source, error) {
	if pr, ok := m.projects(); ok {
		for _, x := range pr.All(c) {
			if x.ID == id && (c.Person == nil || pr.Sees(c.Person, id)) {
				return projectSource(x), nil
			}
		}
	}
	return source{}, fault.NotFound()
}

// usual are the targets of the plans that cover a project, or the first one.
func (m *Module) usual(ctx context.Context, project string) ([]string, error) {
	l, err := m.plans(ctx, ``)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, p := range l {
		if p.Everything || slices.Contains(p.Projects, project) {
			out = append(out, p.Targets...)
		}
	}
	if len(out) == 0 {
		ts, err := m.targets(ctx, `ORDER BY added_at LIMIT 1`)
		if err != nil {
			return nil, err
		}
		if len(ts) == 0 {
			return nil, fault.Spec("BKP-01-E1")
		}
		out = []string{ts[0].ID}
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// Before makes a copy of a project before a risky step of another module and
// waits for it. ok is false if no target is set up at all.
func (m *Module) Before(j *core.Job, project, note string) (copyID string, ok bool, err error) {
	s, err := m.oneProject(m.k.System(j, "backups.run", "BKP-05"), project)
	if err != nil {
		return "", false, err
	}
	ts, err := m.usual(j, project)
	if f := fault.From(err); err != nil && f.Code == "BKP-01-E1" {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if _, _, err := m.open(j, ""); err != nil {
		return "", false, nil //nolint:nilerr // without a key backups are not set up
	}
	o, err := m.run(j, wish{sources: m.withDatabases(j, []source{s}), targets: ts, why: "before", note: note, until: core.FormatTime(m.now().AddDate(0, 0, 30)), person: j.Person.ID})
	if err != nil {
		return "", true, err
	}
	return o.(*Copy).ID, true, nil
}

// Last tells other modules when a project was copied and tested last, for the
// project home and the readiness list.
func (m *Module) Last(ctx context.Context, project string) (last, test string, covered bool, err error) {
	l, err := m.plans(ctx, ``)
	if err != nil {
		return "", "", false, err
	}
	for _, p := range l {
		covered = covered || p.Everything || slices.Contains(p.Projects, project)
	}
	cs, err := m.copies(ctx, `WHERE c.state IN ('complete','tested') ORDER BY c.at DESC LIMIT 500`)
	if err != nil {
		return "", "", covered, err
	}
	for _, c := range cs {
		if slices.ContainsFunc(c.Parts, func(p Part) bool { return p.Kind == kindProject && p.ID == project && p.Error == nil }) {
			if last == "" {
				last = c.At
			}
			if c.Tested != "" && c.Tested > test {
				test = c.Tested
			}
		}
	}
	return last, test, covered, nil
}
