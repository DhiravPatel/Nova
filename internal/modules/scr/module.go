// Package scr is the SCR module of Core: one home for passwords, keys and
// tokens, from which they go only to the program that needs them, at the
// moment when it starts.
//
// A value never appears in an event, an audit entry, a log, an address or a
// message (SCR-R1). It leaves this package in three ways only: to a program
// (Hand), to a person who has confirmed the identity (reveal), and to another
// module that keeps its own access data here (Keeper).
package scr

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/iam"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

const (
	setHide     = "scr.hide-shown-values-after"
	setReason   = "scr.reason-for-showing"
	setAge      = "scr.remind-to-change-after"
	setVersions = "scr.versions-kept"

	whole = "server.settings" // needed for secrets of the whole server
)

// Place is a project as this module sees it.
type Place struct {
	ID      string
	Name    string
	Dir     safefs.Name
	Account string
	Person  string // who created it
	// Mine: the acting person has the account of the project.
	Mine bool
}

// Program is a part of a project that can receive secrets.
type Program struct {
	ID      string
	Name    string
	Running bool
	Since   time.Time
}

// Projects is offered by the module PRJ as "scr.projects".
type Projects interface {
	// Place returns a project that the person may see, or "not found".
	Place(c *core.Ctx, id string) (Place, error)
	Places(c *core.Ctx) []Place
	Programs(project string) []Program
	// Restart returns when the program works again, or with the reason.
	Restart(c *core.Ctx, project, program string) error
	// SetPlain stores values that are not secret with the project.
	SetPlain(c *core.Ctx, project, env string, values map[string]string) error
}

// Module is offered as "scr".
type Module struct {
	k   *core.Kernel
	now func() time.Time

	kmu  sync.Mutex
	keys *keys
	busy sync.Mutex // the daily work runs once at a time
}

// Register adds the module to Core.
func Register(k *core.Kernel) error {
	_, err := register(k)
	return err
}

func register(k *core.Kernel) (*Module, error) {
	m := &Module{k: k, now: time.Now}
	err := errors.Join(
		k.Migrate("SCR", steps),
		k.Setting(core.SettingDef{Key: setHide, Kind: core.Int, Default: 30, Min: 10, Max: 120, Unit: "s"}),
		k.Setting(core.SettingDef{Key: setReason, Kind: core.Choice, Default: "production", Options: []string{"never", "production", "always"}}),
		k.Setting(core.SettingDef{Key: setAge, Kind: core.Int, Default: 180, Min: 30, Max: 730, Unit: "days"}),
		k.Setting(core.SettingDef{Key: setVersions, Kind: core.Int, Default: 5, Min: 1, Max: 20}),
	)
	if err != nil {
		return nil, err
	}
	k.Locate("secret", func(ctx context.Context, _ *core.Person, o core.Object) ([]core.Object, bool) {
		l, err := m.query(ctx, `WHERE s.id=?`, o.ID)
		if err != nil || len(l) != 1 {
			return nil, false
		}
		return []core.Object{l[0].object()}, true
	})
	k.Lists("secret", func(ctx context.Context) (out []core.Object) {
		l, err := m.query(ctx, ``)
		if err != nil {
			return nil
		}
		for _, x := range l {
			out = append(out, x.object())
		}
		return out
	})
	k.Provide("scr", m)
	k.On("project.deleted", func(ctx context.Context, e core.Event) {
		if err := m.forget(ctx, e.Object.ID); err != nil {
			k.Log.Error("secrets of a deleted project stayed", "project", e.Object.ID, "err", err)
		}
	})
	m.actions()
	k.OnStart(func(ctx context.Context) error {
		// A change that was cut off waits for a person, who continues it or
		// goes back.
		if _, err := k.Records.Exec(ctx, `UPDATE scr_changes SET state='stopped' WHERE state='running'`); err != nil {
			return err
		}
		k.Every(time.Hour, m.daily)
		return nil
	})
	return m, nil
}

func (m *Module) forget(ctx context.Context, project string) error {
	if project == "" {
		return nil
	}
	return m.k.Tx(ctx, func(tx *sql.Tx) error {
		for _, t := range []string{"scr_secrets", "scr_uses", "scr_searches", "scr_files"} {
			if _, err := tx.Exec(`DELETE FROM `+t+` WHERE project=?`, project); err != nil { //nolint:gosec // the names stand in this file
				return err
			}
		}
		return nil
	})
}

func (m *Module) projects() (Projects, error) {
	p, ok := core.Use[Projects](m.k, "scr.projects")
	if !ok {
		return nil, fault.New(503, "SCR-NO-PROJECTS", "Projects are not available right now.", "Try again in a moment.")
	}
	return p, nil
}

// reach checks that the person may see secrets of a project, or of the whole
// server for "". An unknown project and a hidden one give the same answer.
func (m *Module) reach(c *core.Ctx, project string) (Place, error) {
	if project == "" {
		if !c.MayAll(whole) || !c.MayAll("secrets.read") {
			return Place{}, fault.NotFound()
		}
		return Place{}, nil
	}
	p, err := m.projects()
	if err != nil {
		return Place{}, err
	}
	if !c.MayIn("secrets.read", project) {
		return Place{}, fault.NotFound()
	}
	return p.Place(c, project)
}

// get returns a secret that the person may see.
func (m *Module) get(c *core.Ctx, id string) (*Secret, Place, error) {
	l, err := m.query(c, `WHERE s.id=?`, id)
	if err != nil {
		return nil, Place{}, err
	}
	if len(l) == 0 {
		return nil, Place{}, fault.NotFound()
	}
	p, err := m.reach(c, l[0].Project)
	if err != nil {
		return nil, Place{}, fault.NotFound()
	}
	l[0].ProjectName = p.Name
	return l[0], p, nil
}

// changing is get for actions that name the secret in the confirmation.
func (m *Module) changing(c *core.Ctx, in SecretIn) (*Secret, Place, error) {
	s, p, err := m.get(c, in.Secret)
	if err != nil {
		return nil, p, err
	}
	if in.Name != s.Name && (in.Name != "" || c.Action.Risk >= core.Disrupt) {
		return nil, p, fault.Invalid("name", "This secret has another name. Look at it again.")
	}
	c.Target = s.object()
	c.Note("env", s.Env)
	return s, p, nil
}

// complete adds what is not in the row.
func (m *Module) complete(c *core.Ctx, l []*Secret) error {
	uses, err := m.uses(c, "")
	if err != nil {
		return err
	}
	by := map[[3]string][]use{}
	for _, u := range uses {
		k := [3]string{u.project, u.env, u.name}
		by[k] = append(by[k], u)
	}
	programs := map[string][]Program{}
	names := map[string]string{}
	pr, _ := m.projects()
	now := m.now()
	for _, s := range l {
		if _, ok := programs[s.Project]; !ok && pr != nil && s.Project != "" {
			programs[s.Project] = pr.Programs(s.Project)
		}
		if _, ok := names[s.Owner]; !ok {
			names[s.Owner] = ""
			if p, err := m.k.IDs.Person(c, s.Owner); err == nil {
				names[s.Owner] = p.Name
			}
		}
		s.OwnerName = names[s.Owner]
		for _, u := range by[[3]string{s.Project, s.Env, s.Name}] {
			x := Use{Env: u.env, Kind: u.kind, Target: u.target, Form: u.form, Under: u.under, Name: u.target}
			for _, g := range programs[s.Project] {
				if u.target != g.ID && u.target != Every {
					continue
				}
				if u.target == g.ID {
					x.Name = g.Name
				}
				if g.Running && s.Env == Development {
					x.Running = true
					x.Stale = x.Stale || g.Since.Before(core.ParseTime(s.ChangedAt))
				}
			}
			s.Uses = append(s.Uses, x)
		}
		last := max(s.UsedAt, s.CreatedAt)
		s.Unused = !slices.ContainsFunc(s.Uses, func(u Use) bool { return u.Running }) && now.Sub(core.ParseTime(last)) > 90*24*time.Hour
		s.Old = now.Sub(core.ParseTime(s.ChangedAt)) > time.Duration(m.k.Settings.Int(setAge))*24*time.Hour
		if n, ok := daysLeft(s.Ends, now); ok {
			s.Left = &n
		}
	}
	return nil
}

// ---- inputs and answers ----------------------------------------------------

type ListIn struct {
	Project string `json:"project,omitempty"`
}

type ListOut struct {
	Secrets  []*Secret `json:"secrets"`
	Projects []Scope   `json:"projects"` // where the person may store one
	Server   bool      `json:"server"`   // also for the whole server
}

type Scope struct {
	ID       string        `json:"id"`
	Name     string        `json:"name"`
	Mine     bool          `json:"mine"`
	Programs []ScopeTarget `json:"programs"`
}

type ScopeTarget struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// SecretIn names a secret. Name is what the person confirms.
type SecretIn struct {
	Secret string `json:"secret"`
	Name   string `json:"name,omitempty"`
}

// Object names it for the record. What does not look like an identity is left
// out: it could be the value itself, put into the wrong field.
func (in SecretIn) Object() core.Object {
	if !identity.MatchString(in.Secret) {
		in.Secret = ""
	}
	return core.Object{Kind: "secret", ID: in.Secret, Name: in.Name}
}

var identity = regexp.MustCompile(`^[a-z2-7]{24}$`)

type Version struct {
	N       int    `json:"n"`
	At      string `json:"at"`
	Person  string `json:"person"`
	Current bool   `json:"current"`
}

type Seen struct {
	Person string `json:"person"`
	At     string `json:"at"`
	Reason string `json:"reason"`
	N      int    `json:"n"`
}

type CopyAt struct {
	File string `json:"file"`
	Line int    `json:"line"`
}

type Detail struct {
	*Secret
	Versions []Version `json:"versions"`
	Seen     []Seen    `json:"seen"`
	Same     []Twin    `json:"same"`
	Files    []CopyAt  `json:"files"`
	// Searched is the time of the last search for copies.
	Searched string  `json:"searched,omitempty"`
	Steps    *Change `json:"steps,omitempty"` // of the last guided change
	// Outside: such a value is usually used elsewhere as well.
	Outside bool `json:"outside"`
	// Hide is how long a shown value stays on the screen.
	Hide   int  `json:"hide"`
	Reason bool `json:"reason"` // a reason is needed for showing
}

type Twin struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Env  string `json:"env"`
}

// ValueIn is a new value: entered or generated.
type ValueIn struct {
	Value    string `json:"value,omitempty"`
	Generate bool   `json:"generate,omitempty"`
	Length   int    `json:"length,omitempty"`
	// Anyway accepts a value that looks like a mistake.
	Anyway bool `json:"anyway,omitempty"`
}

type StoreIn struct {
	ValueIn
	Project string   `json:"project,omitempty"`
	Envs    []string `json:"envs,omitempty"`
	Name    string   `json:"name"`
	Kind    string   `json:"kind,omitempty"`
	Ends    string   `json:"ends,omitempty"`
	Note    string   `json:"note,omitempty"`
	Hidden  bool     `json:"hidden,omitempty"`
	// Replace saves a new version where the name exists.
	Replace bool `json:"replace,omitempty"`
	// Use gives it to programs of the project at once.
	Use []string `json:"use,omitempty"`
}

func (in StoreIn) Object() core.Object {
	return core.Object{Kind: "secret", Name: in.Name, Project: in.Project}
}

// Hints say what is worth a second look. None of them stops anything.
const (
	hintLeaked = "leaked" // on the list of frequent passwords
	hintShared = "shared" // the same value is used in production and elsewhere
	hintEnds   = "ends"   // the end was read from the value
	hintOrigin = "origin" // the service that issues it was recognised
)

type StoreOut struct {
	Secrets []Stored `json:"secrets"`
	Hints   []string `json:"hints"`
}

type Stored struct {
	ID      string `json:"id"`
	Env     string `json:"env"`
	Version int    `json:"version"`
	New     bool   `json:"new"`
}

type WithdrawIn struct {
	Secrets []Stored `json:"secrets"`
}

type EditIn struct {
	SecretIn
	Kind   *string `json:"kind,omitempty"`
	Ends   *string `json:"ends,omitempty"`
	Note   *string `json:"note,omitempty"`
	Hidden *bool   `json:"hidden,omitempty"`
	Off    *bool   `json:"off,omitempty"`
	// Quiet postpones the reminder by days.
	Quiet int `json:"quiet,omitempty"`
}

type AssignIn struct {
	Project string `json:"project"`
	Env     string `json:"env"`
	Name    string `json:"name"`
	Target  string `json:"target"`
	Form    string `json:"form,omitempty"`
	Under   string `json:"under,omitempty"`
	Remove  bool   `json:"remove,omitempty"`
}

func (in AssignIn) Object() core.Object {
	return core.Object{Kind: "secret", Name: in.Name, Project: in.Project}
}

type RevealIn struct {
	SecretIn
	Reason string `json:"reason,omitempty"`
	N      int    `json:"n,omitempty"` // an earlier version
}

type RevealOut struct {
	Value string `json:"value"`
	Hide  int    `json:"hide"` // seconds
}

var nameRule = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,99}$`)

// ---- actions ---------------------------------------------------------------

func (m *Module) actions() {
	k := m.k
	look := func(name, feature string) core.Action {
		return core.Action{Name: name, Feature: feature, Permission: "secrets.read", Risk: core.View}
	}
	core.Handle(k, look("secrets.list", "SCR-07"), m.list)
	core.Handle(k, look("secrets.get", "SCR-07"), m.detail)
	core.Handle(k, core.Action{Name: "secrets.store", Feature: "SCR-01"}, m.store)
	core.Handle(k, core.Action{Name: "secrets.withdraw", Feature: "SCR-01"}, m.withdraw)
	core.Handle(k, core.Action{Name: "secrets.edit", Feature: "SCR-01"}, m.edit)
	core.Handle(k, core.Action{Name: "secrets.delete", Feature: "SCR-01", Risk: core.Destroy}, m.remove)
	core.Handle(k, core.Action{Name: "secrets.assign", Feature: "SCR-02"}, m.assign)
	core.Handle(k, core.Action{Name: "secrets.reveal", Feature: "SCR-03", Secret: true}, m.reveal)
	core.Handle(k, core.Action{Name: "secrets.rotate", Feature: "SCR-04"}, m.rotate)
	core.Handle(k, core.Action{Name: "secrets.files", Feature: "SCR-05", Permission: "secrets.write", Risk: core.View}, m.files)
	core.Handle(k, core.Action{Name: "secrets.look", Feature: "SCR-05", Permission: "secrets.write", Risk: core.View}, m.look)
	core.Handle(k, core.Action{Name: "secrets.import", Feature: "SCR-05"}, m.take)
	core.Handle(k, core.Action{Name: "secrets.file-back", Feature: "SCR-05"}, m.fileBack)
	core.Handle(k, core.Action{Name: "secrets.search", Feature: "SCR-07", Permission: "secrets.read", Risk: core.Change, Timeout: time.Minute}, m.search)
}

func (m *Module) list(c *core.Ctx, in ListIn) (ListOut, error) {
	out := ListOut{Secrets: []*Secret{}, Projects: []Scope{}, Server: c.MayAll(whole) && c.MayAll("secrets.read")}
	p, err := m.projects()
	if err != nil {
		return out, err
	}
	names := map[string]string{}
	if out.Server {
		names[""] = ""
	}
	for _, x := range p.Places(c) {
		if in.Project != "" && x.ID != in.Project || !c.MayIn("secrets.read", x.ID) {
			continue
		}
		names[x.ID] = x.Name
		s := Scope{ID: x.ID, Name: x.Name, Mine: x.Mine, Programs: []ScopeTarget{}}
		for _, g := range p.Programs(x.ID) {
			s.Programs = append(s.Programs, ScopeTarget{g.ID, g.Name})
		}
		out.Projects = append(out.Projects, s)
	}
	if in.Project != "" {
		if _, ok := names[in.Project]; !ok {
			return out, fault.NotFound()
		}
	}
	l, err := m.query(c, `WHERE ?1='' OR s.project=?1 ORDER BY s.name, s.project, s.env`, in.Project)
	if err != nil {
		return out, err
	}
	for _, s := range l {
		n, ok := names[s.Project]
		if s.ProjectName = n; ok {
			out.Secrets = append(out.Secrets, s)
		}
	}
	return out, m.complete(c, out.Secrets)
}

func (m *Module) needsReason(env string) bool {
	switch m.k.Settings.String(setReason) {
	case "always":
		return true
	case "never":
		return false
	}
	return env == Production || env == ""
}

func (m *Module) detail(c *core.Ctx, in SecretIn) (Detail, error) {
	s, _, err := m.get(c, in.Secret)
	if err != nil {
		return Detail{}, err
	}
	if err := m.complete(c, []*Secret{s}); err != nil {
		return Detail{}, err
	}
	d := Detail{Secret: s, Versions: []Version{}, Seen: []Seen{}, Same: []Twin{}, Files: []CopyAt{}, Hide: m.k.Settings.Int(setHide), Reason: m.needsReason(s.Env), Outside: s.Origin != "" || s.Kind == "token" || s.Kind == "certificate"}
	name := func(id string) string {
		if p, err := m.k.IDs.Person(c, id); err == nil {
			return p.Name
		}
		return ""
	}
	rows, err := m.k.DB().QueryContext(c, `SELECT n, at, person FROM scr_versions WHERE secret=? ORDER BY n DESC`, s.ID)
	if err != nil {
		return d, err
	}
	defer rows.Close()
	for rows.Next() {
		var v Version
		if err := rows.Scan(&v.N, &v.At, &v.Person); err != nil {
			return d, err
		}
		v.Person, v.Current = name(v.Person), v.N == s.Version
		d.Versions = append(d.Versions, v)
	}
	seen, err := m.k.DB().QueryContext(c, `SELECT person, at, reason, n FROM scr_seen WHERE secret=? ORDER BY at DESC LIMIT 100`, s.ID)
	if err != nil {
		return d, err
	}
	defer seen.Close()
	for seen.Next() {
		var v Seen
		if err := seen.Scan(&v.Person, &v.At, &v.Reason, &v.N); err != nil {
			return d, err
		}
		v.Person = name(v.Person)
		d.Seen = append(d.Seen, v)
	}
	files, err := m.k.DB().QueryContext(c, `SELECT file, line FROM scr_copies WHERE secret=? ORDER BY file`, s.ID)
	if err != nil {
		return d, err
	}
	defer files.Close()
	for files.Next() {
		var f CopyAt
		if err := files.Scan(&f.File, &f.Line); err != nil {
			return d, err
		}
		d.Files = append(d.Files, f)
	}
	if err := errors.Join(rows.Err(), seen.Err(), files.Err()); err != nil {
		return d, err
	}
	_ = m.k.DB().QueryRowContext(c, `SELECT at FROM scr_searches WHERE project=?`, s.Project).Scan(&d.Searched)
	twins, err := m.same(c, s)
	if err != nil {
		return d, err
	}
	for _, t := range twins {
		if t.Project == s.Project {
			d.Same = append(d.Same, Twin{t.ID, t.Name, t.Env})
		}
	}
	d.Steps, err = m.lastChange(c, s.ID)
	return d, err
}

// fit checks a new value and returns what is worth a second look.
func (in *ValueIn) fit(kind string) error {
	if in.Generate {
		if in.Value != "" {
			return fault.Invalid("value", "Enter a value or let NOVA generate one.")
		}
		if in.Length == 0 {
			in.Length = 32
		}
		if in.Length < 12 || in.Length > 256 {
			return fault.Invalid("length", "Choose 12 to 256 characters.")
		}
		in.Value = generate(in.Length)
		return nil
	}
	switch {
	case in.Value == "":
		return fault.Invalid("value", "Enter a value or let NOVA generate one.")
	case len(in.Value) > valueMax:
		return fault.Invalid("value", "A value can have up to 64 KB.")
	case strings.ContainsRune(in.Value, 0):
		return fault.Invalid("value", "This value contains a character that no program can receive.")
	case in.Anyway:
	case isExample(in.Value):
		f := fault.Spec("SCR-01-E1")
		f.Message = "This value looks like a placeholder."
		if kind != "token" && kind != "certificate" {
			f.Next = "Let NOVA generate a strong one, or save it anyway."
		}
		return f
	case strings.TrimSpace(in.Value) != in.Value && !strings.Contains(strings.TrimSpace(in.Value), "\n"):
		return fault.New(422, "SCR-SPACES", "There are spaces around this value.", "They usually come from copying. Remove them, or save it anyway.")
	}
	return nil
}

func endOf(s string) (string, error) {
	if s == "" {
		return "", nil
	}
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		if t, err = time.Parse(time.RFC3339, s); err != nil {
			return "", fault.Invalid("ends", "Give a date.")
		}
	}
	if t.Year() < 2000 || t.Year() > 2200 {
		return "", fault.Invalid("ends", "Give a date.")
	}
	return core.FormatTime(t), nil
}

// Store saves a new secret or a new version of one. The caller has checked the
// permission secrets.write.
func (m *Module) Store(c *core.Ctx, in StoreIn) (StoreOut, error) { return m.store(c, in) }

func (m *Module) store(c *core.Ctx, in StoreIn) (StoreOut, error) {
	out := StoreOut{Secrets: []Stored{}, Hints: []string{}}
	p, err := m.reach(c, in.Project)
	if err != nil {
		return out, err
	}
	if !nameRule.MatchString(in.Name) {
		return out, fault.Invalid("name", "Use letters, digits and underscores, and begin with a letter.")
	}
	if in.Project == "" {
		if len(in.Envs) > 0 || len(in.Use) > 0 {
			return out, fault.Invalid("envs", "A secret of the whole server has no environment.")
		}
		in.Envs = []string{""}
	} else if len(in.Envs) == 0 || slices.ContainsFunc(in.Envs, func(e string) bool { return !known(e) }) {
		return out, fault.Invalid("envs", "Choose development, test or production.")
	}
	slices.Sort(in.Envs)
	in.Envs = slices.Compact(in.Envs)
	if in.Kind != "" && !slices.Contains(kinds, in.Kind) {
		return out, fault.Invalid("kind", "Choose one of the known kinds.")
	}
	if len(in.Note) > 2000 {
		return out, fault.Invalid("note", "This text is too long.")
	}
	ends, err := endOf(in.Ends)
	if err != nil {
		return out, err
	}
	if err := in.fit(in.Kind); err != nil {
		return out, err
	}
	if err := m.targets(p, in.Use); err != nil {
		return out, err
	}
	kind, origin, end := recognise(in.Name, in.Value)
	if in.Kind == "" {
		in.Kind = kind
	}
	if ends == "" && !end.IsZero() {
		ends = core.FormatTime(end)
		out.Hints = append(out.Hints, hintEnds)
	}
	if origin != "" {
		out.Hints = append(out.Hints, hintOrigin)
	}
	if in.Kind == "password" && !in.Generate && iam.Leaked(in.Value) {
		out.Hints = append(out.Hints, hintLeaked)
	}
	k, err := m.open(c)
	if err != nil {
		return out, err
	}
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		out.Secrets = out.Secrets[:0]
		for _, env := range in.Envs {
			var id string
			err := tx.QueryRow(`SELECT id FROM scr_secrets WHERE project=? AND env=? AND name=?`, in.Project, env, in.Name).Scan(&id)
			switch {
			case err == nil && !in.Replace:
				return exists(in.Name, env)
			case err == nil:
				if e := m.quiet(tx, id); e != nil {
					return e
				}
				n, e := m.add(tx, k, id, in.Value, c.Person.ID, true)
				if e != nil {
					return e
				}
				if _, e = tx.Exec(`UPDATE scr_secrets SET origin=?, ends=?, off=0 WHERE id=?`, origin, ends, id); e != nil {
					return e
				}
				out.Secrets = append(out.Secrets, Stored{id, env, n, false})
			case errors.Is(err, sql.ErrNoRows):
				s := &Secret{Project: in.Project, Env: env, Name: in.Name, Kind: in.Kind, Origin: origin, Owner: c.Person.ID, Note: strings.TrimSpace(in.Note), Ends: ends, Hidden: in.Hidden}
				if e := m.create(tx, k, s, in.Value, c.Person.ID); e != nil {
					return e
				}
				out.Secrets = append(out.Secrets, Stored{s.ID, env, 1, true})
			default:
				return err
			}
			for _, t := range in.Use {
				if _, err := tx.Exec(`INSERT INTO scr_uses VALUES (?,?,?,?,?,?,?,?,?) ON CONFLICT DO NOTHING`, in.Project, env, in.Name, part, t, "variable", in.Name, core.Now(), c.Person.ID); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return StoreOut{}, err
	}
	if in.Project != "" {
		var n int
		// The same value in production and elsewhere is one copy too many.
		if err := m.k.DB().QueryRowContext(c, `SELECT count(DISTINCT s.env='production') FROM scr_secrets s JOIN scr_versions v ON v.secret=s.id AND v.n=s.version WHERE s.project=? AND v.print=?`, in.Project, k.printOf(in.Value)).Scan(&n); err == nil && n > 1 {
			out.Hints = append(out.Hints, hintShared)
		}
	}
	c.Note("envs", in.Envs)
	c.Note("kind", in.Kind)
	c.Note("generated", in.Generate)
	for _, s := range out.Secrets {
		o := core.Object{Kind: "secret", ID: s.ID, Name: in.Name, Project: in.Project}
		if s.New {
			m.tell(c, "secret.created", o, core.Data{"env": s.Env, "kind": in.Kind})
		}
	}
	if len(in.Use) > 0 {
		m.tell(c, "secret.assigned", core.Object{Kind: "secret", Name: in.Name, Project: in.Project}, core.Data{"programs": in.Use})
	}
	return out, nil
}

// tell announces to the person who acts; a name alone may be too much for
// others.
func (m *Module) tell(c *core.Ctx, name string, o core.Object, d core.Data) {
	if c.Person == nil {
		m.k.Emit(name, o, d)
		return
	}
	m.k.EmitTo(c.Person.ID, name, o, d)
}

// quiet refuses a second change while a guided one is open.
func (m *Module) quiet(tx *sql.Tx, id string) error {
	var n int
	if err := tx.QueryRow(`SELECT count(*) FROM scr_changes WHERE secret=? AND state<>'done'`, id).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return fault.New(409, "SCR-CHANGING", "This secret is being changed right now.", "Finish that change or go back to the old value first.")
	}
	return nil
}

func (m *Module) targets(p Place, use []string) error {
	if len(use) == 0 {
		return nil
	}
	pr, err := m.projects()
	if err != nil {
		return err
	}
	l := pr.Programs(p.ID)
	for _, t := range use {
		if t != Every && !slices.ContainsFunc(l, func(g Program) bool { return g.ID == t }) {
			return fault.Invalid("use", "This project has no such program.")
		}
	}
	return nil
}

// withdraw is the undo of store: it takes back versions that are the latest.
func (m *Module) withdraw(c *core.Ctx, in WithdrawIn) (struct{}, error) {
	if len(in.Secrets) == 0 || len(in.Secrets) > 200 {
		return struct{}{}, fault.Invalid("secrets", "Name what is taken back.")
	}
	gone := []string{}
	for _, x := range in.Secrets {
		s, _, err := m.get(c, x.ID)
		if err != nil {
			return struct{}{}, err
		}
		if s.Version != x.Version {
			return struct{}{}, fault.New(409, "UNDO-LATE", "“"+s.Name+"” has been changed again in the meantime.", "Choose the earlier value in its details.")
		}
		var by string
		if err := m.k.DB().QueryRowContext(c, `SELECT person FROM scr_versions WHERE secret=? AND n=?`, s.ID, s.Version).Scan(&by); err != nil {
			return struct{}{}, err
		}
		if by != c.Person.ID {
			return struct{}{}, fault.NotFound()
		}
		gone = append(gone, s.Name)
	}
	c.Note("names", gone)
	return struct{}{}, m.k.Tx(c, func(tx *sql.Tx) error {
		for _, x := range in.Secrets {
			if err := m.quiet(tx, x.ID); err != nil {
				return err
			}
			var before int
			if err := tx.QueryRow(`SELECT coalesce(max(n),0) FROM scr_versions WHERE secret=? AND n<?`, x.ID, x.Version).Scan(&before); err != nil {
				return err
			}
			if before == 0 {
				if err := drop(tx, x.ID); err != nil {
					return err
				}
				continue
			}
			if err := m.choose(tx, x.ID, before); err != nil {
				return err
			}
			if _, err := tx.Exec(`DELETE FROM scr_versions WHERE secret=? AND n=?`, x.ID, x.Version); err != nil {
				return err
			}
		}
		return nil
	})
}

func drop(tx *sql.Tx, id string) error {
	_, err := tx.Exec(`DELETE FROM scr_uses WHERE (project,env,name) IN (SELECT project,env,name FROM scr_secrets WHERE id=?)`, id)
	if err == nil {
		_, err = tx.Exec(`DELETE FROM scr_secrets WHERE id=?`, id)
	}
	return err
}

func (m *Module) edit(c *core.Ctx, in EditIn) (*Secret, error) {
	s, _, err := m.changing(c, in.SecretIn)
	if err != nil {
		return nil, err
	}
	set := func(column string, v any) {
		if err == nil {
			_, err = m.k.Records.Exec(c, `UPDATE scr_secrets SET `+column+`=? WHERE id=?`, v, s.ID)
		}
	}
	if in.Kind != nil && !slices.Contains(kinds, *in.Kind) {
		return nil, fault.Invalid("kind", "Choose one of the known kinds.")
	}
	if in.Note != nil && len(*in.Note) > 2000 {
		return nil, fault.Invalid("note", "This text is too long.")
	}
	if in.Hidden != nil && !*in.Hidden && s.Hidden {
		return nil, fault.New(409, "SCR-HIDDEN", "This value was stored so that nobody ever sees it.", "Replace it with a new value instead.")
	}
	if in.Quiet < 0 || in.Quiet > 90 {
		return nil, fault.Invalid("quiet", "Postpone by up to 90 days.")
	}
	var ends string
	if in.Ends != nil {
		if ends, err = endOf(*in.Ends); err != nil {
			return nil, err
		}
		set("ends", ends)
		set("told", 0)
	}
	if in.Kind != nil {
		set("kind", *in.Kind)
	}
	if in.Note != nil {
		set("note", strings.TrimSpace(*in.Note))
	}
	if in.Hidden != nil {
		set("hidden", *in.Hidden)
	}
	if in.Off != nil {
		set("off", *in.Off)
		c.Note("off", *in.Off)
	}
	if in.Quiet > 0 {
		set("quiet_until", core.FormatTime(m.now().AddDate(0, 0, in.Quiet)))
	}
	if err != nil {
		return nil, err
	}
	s, _, err = m.get(c, s.ID)
	if err != nil {
		return nil, err
	}
	return s, m.complete(c, []*Secret{s})
}

// remove needs the typed name, which the kernel checks. The list of uses is on
// the screen at that moment (SCR-R4).
func (m *Module) remove(c *core.Ctx, in SecretIn) (struct{}, error) {
	s, _, err := m.changing(c, in)
	if err != nil {
		return struct{}{}, err
	}
	if err := m.complete(c, []*Secret{s}); err != nil {
		return struct{}{}, err
	}
	c.Note("uses", len(s.Uses))
	return struct{}{}, m.k.Tx(c, func(tx *sql.Tx) error {
		if err := m.quiet(tx, s.ID); err != nil {
			return err
		}
		return drop(tx, s.ID)
	})
}

func (m *Module) reveal(c *core.Ctx, in RevealIn) (RevealOut, error) {
	s, p, err := m.changing(c, in.SecretIn)
	if err != nil {
		return RevealOut{}, err
	}
	in.Reason = strings.TrimSpace(in.Reason)
	switch {
	case s.Hidden:
		return RevealOut{}, fault.New(403, "SCR-HIDDEN", "This value was stored so that nobody ever sees it.", "Replace it with a new value instead.")
	case len(in.Reason) > 500:
		return RevealOut{}, fault.Invalid("reason", "Say it in fewer words.")
	case in.Reason == "" && m.needsReason(s.Env):
		return RevealOut{}, fault.Invalid("reason", "Say what you need it for. The owner sees this.")
	}
	if in.N == 0 {
		in.N = s.Version
	}
	v, err := m.value(c, s.ID, in.N)
	if err != nil {
		return RevealOut{}, err
	}
	now := m.now()
	// The place in the list is taken before the value leaves.
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRow(`SELECT count(*) FROM scr_seen WHERE person=? AND at>?`, c.Person.ID, core.FormatTime(now.Add(-time.Hour))).Scan(&n); err != nil {
			return err
		}
		if n >= 10 {
			return fault.New(429, "SCR-OFTEN", "You have looked at ten values within an hour.", "Wait a while. Programs receive their secrets without anyone looking at them.")
		}
		_, err := tx.Exec(`INSERT INTO scr_seen VALUES (?,?,?,?,?)`, s.ID, in.N, c.Person.ID, core.FormatTime(now), in.Reason)
		return err
	})
	if err != nil {
		return RevealOut{}, err
	}
	c.Note("reason", in.Reason)
	c.Note("version", in.N)
	m.tell(c, "secret.revealed", s.object(), core.Data{"person": c.Person.Name, "reason": in.Reason})
	if s.Env == Production || s.Env == "" {
		m.tellOwner(c, s, p, c.Person, in.Reason)
	}
	return RevealOut{v, m.k.Settings.Int(setHide)}, nil
}

func (m *Module) assign(c *core.Ctx, in AssignIn) (struct{}, error) {
	p, err := m.reach(c, in.Project)
	if err != nil {
		return struct{}{}, err
	}
	if in.Project == "" {
		return struct{}{}, fault.Invalid("project", "Choose a project.")
	}
	if !known(in.Env) {
		return struct{}{}, fault.Invalid("env", "Choose development, test or production.")
	}
	c.Note("env", in.Env)
	c.Note("program", in.Target)
	if in.Remove {
		_, err := m.k.Records.Exec(c, `DELETE FROM scr_uses WHERE project=? AND env=? AND name=? AND kind=? AND target=?`, in.Project, in.Env, in.Name, part, in.Target)
		return struct{}{}, err
	}
	if in.Form == "" {
		in.Form = "variable"
	}
	if in.Under == "" {
		in.Under = in.Name
	}
	switch {
	case in.Form != "variable" && in.Form != "file":
		return struct{}{}, fault.Invalid("form", "Hand it over as a variable or as a file in memory.")
	case !unit.EnvName(in.Under):
		return struct{}{}, fault.Invalid("under", "Use letters, digits and underscores.")
	}
	if err := m.targets(p, []string{in.Target}); err != nil {
		return struct{}{}, err
	}
	s, err := m.named(c, in.Project, in.Env, in.Name)
	if err != nil {
		return struct{}{}, err
	}
	if s == nil {
		return struct{}{}, missing(in.Name, in.Env)
	}
	if _, err := m.k.Records.Exec(c, `INSERT INTO scr_uses VALUES (?,?,?,?,?,?,?,?,?) ON CONFLICT DO UPDATE SET form=excluded.form, under=excluded.under, at=excluded.at, person=excluded.person`,
		in.Project, in.Env, in.Name, part, in.Target, in.Form, in.Under, core.Now(), c.Person.ID); err != nil {
		return struct{}{}, err
	}
	m.tell(c, "secret.assigned", s.object(), core.Data{"programs": []string{in.Target}})
	return struct{}{}, nil
}

func missing(name, env string) *fault.Fault {
	f := fault.Spec("SCR-02-E1").With("name", name).With("env", env)
	f.Message = "“" + name + "” has no value in " + env + "."
	f.Next = "Nothing was started. Store a value, or take the secret away from this program."
	return f
}
