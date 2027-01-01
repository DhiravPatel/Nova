package dep

import (
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/prj"
	"github.com/nova-desktop/nova/internal/release"
)

// States of a release (specification 6.7). Where it is live or standby is said
// for each environment by its places.
const (
	building = "building"
	built    = "built"
	checking = "checking"
	live     = "live"
	standby  = "standby"
	stored   = "stored"
	rejected = "rejected"
	removed  = "removed"
)

// Kinds of runs.
const (
	kindRelease   = "release"
	kindBack      = "back"
	kindAutomatic = "automatic" // NOVA goes back by itself
	kindPromote   = "promote"
	kindTrial     = "trial"
	kindRestart   = "restart" // the same release with today's settings
)

// States of a run.
const (
	runWaiting  = "waiting"
	runRunning  = "running"
	runWatching = "watching" // visitors are there, signs are compared
	runDone     = "done"
	runFailed   = "failed"
	runStopped  = "stopped"
	runReversed = "reversed" // was good for a while, then NOVA went back
)

// States of a step.
const (
	stepWaiting = "waiting"
	stepRunning = "running"
	stepDone    = "done"
	stepFailed  = "failed"
	stepSkipped = "skipped"
)

type Health struct {
	Row    int `json:"row"`       // how often in a row
	Within int `json:"withinSec"` // time until healthy
}

type Paused struct {
	On     bool   `json:"on"`
	Reason string `json:"reason"`
	By     string `json:"by,omitempty"`
	At     string `json:"at,omitempty"`
}

type Database struct {
	Step    release.Step `json:"step"`
	When    string       `json:"when"` // before, after the switch
	Copy    bool         `json:"copy"`
	Minutes int          `json:"minutes"`
}

type Keep struct {
	Working int `json:"working"`
	Failed  int `json:"failed"`
}

type Build struct {
	MemoryMB  int      `json:"memoryMB"`
	Minutes   int      `json:"minutes"`
	Variables []string `json:"variables"`
	Packages  bool     `json:"packages"`
}

// Host is the access to a code host. The secret lies in SCR.
type Host struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
	User string `json:"user,omitempty"`
	Kept string `json:"-"`
}

// App is an application as it is described once (DEP-01).
type App struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Project   string          `json:"project"`
	Account   string          `json:"account"`
	Person    string          `json:"person"`
	Plan      release.Plan    `json:"plan"`
	Checks    []release.Check `json:"checks"`
	Health    Health          `json:"health"`
	Paused    *Paused         `json:"checksPaused,omitempty"`
	Database  *Database       `json:"database,omitempty"`
	Test      *release.Step   `json:"test,omitempty"`
	Keep      Keep            `json:"keep"`
	Build     Build           `json:"build"`
	Group     string          `json:"group,omitempty"`
	Order     int             `json:"order,omitempty"`
	Part      string          `json:"part,omitempty"` // of the project, whose secrets it receives too
	Host      *Host           `json:"host,omitempty"`
	HostKept  string          `json:"hostKept,omitempty"`
	CreatedAt string          `json:"createdAt"`
	Envs      []Env           `json:"-"`
}

type Watch struct {
	Minutes int      `json:"minutes"`
	Signs   []string `json:"signs"`
	Then    string   `json:"then"` // back, tell
}

type Trigger struct {
	When     string       `json:"when"` // push, tag, checks
	Branch   string       `json:"branch,omitempty"`
	Tags     string       `json:"tags,omitempty"`
	Paths    []string     `json:"paths"`
	How      string       `json:"how"` // message, ask
	Paused   bool         `json:"paused"`
	SeenAt   string       `json:"seenAt,omitempty"`
	Last     string       `json:"last,omitempty"` // commit that was looked at last
	Problem  *fault.Fault `json:"problem,omitempty"`
	Refused  int          `json:"refused"`
	Refusals []Refusal    `json:"refusals,omitempty"`
	// Hook is the identity in the address for messages; Kept the secret in SCR.
	Hook   string `json:"hook,omitempty"`
	Kept   string `json:"kept,omitempty"`
	AtHost string `json:"atHost,omitempty"` // identity of the message at the host
	Remote string `json:"remote,omitempty"` // of the repository when it was set up
	// Known are the tags that were looked at; the last one was released.
	Known []string `json:"known,omitempty"`
}

// Refusal is a message that did not start anything.
type Refusal struct {
	At  string `json:"at"`
	Why string `json:"why"` // signature, repository, branch
}

type Frozen struct {
	Since string `json:"since"`
	Why   string `json:"why"` // back, automatic, person
	Until string `json:"until,omitempty"`
}

type Notice struct {
	Since  string `json:"since"`
	Text   string `json:"text"`
	Until  string `json:"until,omitempty"`
	People bool   `json:"people"`
	Asked  bool   `json:"asked,omitempty"` // the end is over and the person was told
	By     string `json:"by,omitempty"`
}

// Env is a named target of an application (DEP-12).
type Env struct {
	Name     string   `json:"name"`
	Label    string   `json:"label"`
	Colour   string   `json:"colour"`
	Strict   bool     `json:"strict"`
	Values   string   `json:"values"` // which variables of the project
	Data     string   `json:"data"`   // own, copied, shared
	Strategy string   `json:"strategy"`
	Finish   int      `json:"finishSec"`
	Trial    int      `json:"trial"`
	Watch    Watch    `json:"watch"`
	Trigger  *Trigger `json:"trigger,omitempty"`
	Frozen   *Frozen  `json:"frozen,omitempty"`
	Notice   *Notice  `json:"maintenance,omitempty"`
	// Stopped by a person, with what visitors see.
	Stopped string `json:"stopped,omitempty"` // "", notice, redirect, nothing
	To      string `json:"to,omitempty"`      // of the redirect
	Gone    string `json:"gone,omitempty"`    // removed at this time; comes back for 7 days
}

// Place is a release in an environment.
type Place struct {
	App, Env, Release string
	State             string // checking, live, standby
	Port              int
	Settings          prj.Settings
	Since             string
}

// Release is an unchangeable result.
type Release struct {
	ID        string            `json:"id"`
	App       string            `json:"app"`
	Commit    string            `json:"commit,omitempty"`
	Subject   string            `json:"subject,omitempty"`
	Author    string            `json:"author,omitempty"`
	Ref       string            `json:"ref,omitempty"`
	Image     string            `json:"image,omitempty"`
	State     string            `json:"state"`
	Star      bool              `json:"star"`
	Worked    bool              `json:"worked"`
	Size      int64             `json:"size"`
	Files     int               `json:"files"`
	Digest    string            `json:"digest"`
	BuiltMs   int64             `json:"builtMs"`
	CreatedAt string            `json:"createdAt"`
	Plan      release.Plan      `json:"plan"`
	Tools     []release.Runtime `json:"tools"`
	Folder    string            `json:"folder,omitempty"`
	Single    bool              `json:"single,omitempty"`
	Packages  map[string]string `json:"packages,omitempty"`
	Built     map[string]string `json:"built,omitempty"` // fingerprints of the values the build received
	Names     []string          `json:"names,omitempty"` // of variables at the first start
	Dangers   []release.Change  `json:"dangers,omitempty"`
	// Then are the settings of its last start in each environment.
	Then  map[string]prj.Settings `json:"then,omitempty"`
	Email string                  `json:"email,omitempty"`
	Gone  bool                    `json:"gone,omitempty"` // nothing is stored any more
}

type Cause struct {
	N    int64  `json:"n"`
	Key  string `json:"key,omitempty"`
	Text string `json:"text"`
}

type Step struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Kind      string `json:"kind"`
	State     string `json:"state"`
	StartedAt string `json:"startedAt,omitempty"`
	Ms        int64  `json:"ms,omitempty"`
	Lines     int64  `json:"lines"`
	Cut       bool   `json:"cut,omitempty"`
	Cause     *Cause `json:"cause,omitempty"`
}

// Run is one attempt to bring a release to life.
type Run struct {
	ID         string               `json:"id"`
	App        string               `json:"app"`
	Env        string               `json:"env"`
	EnvLabel   string               `json:"envLabel"`
	Kind       string               `json:"kind"`
	Origin     string               `json:"origin"`
	Person     string               `json:"person,omitempty"` // name
	PersonID   string               `json:"personId,omitempty"`
	Release    string               `json:"release,omitempty"`
	Former     string               `json:"former,omitempty"`
	State      string               `json:"state"`
	Step       string               `json:"step,omitempty"`
	StartedAt  string               `json:"startedAt"`
	SwitchedAt string               `json:"switchedAt,omitempty"`
	WatchUntil string               `json:"watchUntil,omitempty"`
	EndedAt    string               `json:"endedAt,omitempty"`
	Error      *fault.Fault         `json:"error,omitempty"`
	Reason     string               `json:"reason,omitempty"`
	AsksReason bool                 `json:"asksReason,omitempty"`
	Skipped    []release.CommitInfo `json:"skipped,omitempty"`
	Copy       string               `json:"dbCopy,omitempty"`
	Changed    []release.Change     `json:"databaseChanged,omitempty"`
	Warnings   []string             `json:"warnings,omitempty"`
	Job        string               `json:"job,omitempty"`
	Steps      []Step               `json:"steps"`
	Changes    []release.CommitInfo `json:"changes"`
	Checks     []release.Checked    `json:"checks"`
	Before     *Signs               `json:"before,omitempty"` // the hour before the switch
	After      *Signs               `json:"after,omitempty"`
	Want       wanted               `json:"want"`
}

// wanted is what the run was asked for; it is enough to continue it.
type wanted struct {
	Version Version `json:"version"`
	Anyway  []string
	Short   bool   `json:"short,omitempty"`    // stop then start for this run only
	Today   bool   `json:"today,omitempty"`    // going back with today's settings
	From    string `json:"from,omitempty"`     // promoted from this environment
	Message string `json:"message,omitempty"`  // of the commit
	Commit  string `json:"resolved,omitempty"` // the exact commit
	// Next are applications of the same group that follow after a success.
	Next []string `json:"next,omitempty"`
	Ref  string   `json:"ref,omitempty"` // branch or tag that brought it
}

func (w wanted) may(warning string) bool { return slices.Contains(w.Anyway, warning) }

type Version struct {
	Kind  string `json:"kind"` // commit, tag, branch, image, release
	Value string `json:"value"`
}

// Signs are what is compared before and after a switch (DEP-09).
type Signs struct {
	Requests int     `json:"requests"`
	Errors   float64 `json:"errors"` // percent
	SlowMs   float64 `json:"ms"`
	Restarts int     `json:"restarts"`
	CheckMs  int64   `json:"checkMs,omitempty"`
}

func (a *App) object() core.Object {
	return core.Object{Kind: "app", ID: a.ID, Name: a.Name, Project: a.Project}
}

func (a *App) clone() *App {
	b := *a
	b.Envs = slices.Clone(a.Envs)
	for i := range b.Envs {
		if t := b.Envs[i].Trigger; t != nil {
			x := *t
			b.Envs[i].Trigger = &x
		}
	}
	return &b
}

func (a *App) env(name string) *Env {
	for i := range a.Envs {
		if a.Envs[i].Name == name && a.Envs[i].Gone == "" {
			return &a.Envs[i]
		}
	}
	return nil
}

// programs are the names under which secrets are assigned to it, the most
// exact one last.
func (a *App) programs() []string {
	if a.Part != "" {
		return []string{a.Part, a.ID}
	}
	return []string{a.ID}
}

func (r *Run) step(id string) *Step {
	for i := range r.Steps {
		if r.Steps[i].ID == id {
			return &r.Steps[i]
		}
	}
	return nil
}

func (r *Run) over() bool { return r.EndedAt != "" }

func (r *Run) clone() *Run {
	q := *r
	q.Steps, q.Checks, q.Warnings = slices.Clone(r.Steps), slices.Clone(r.Checks), slices.Clone(r.Warnings)
	return &q
}

// ---- what people may enter -----------------------------------------------------

var (
	nameRule = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N} ._-]{0,59}$`)
	colours  = []string{"graphite", "blue", "teal", "green", "amber", "orange", "red", "magenta"}
	signs    = []string{"checks", "restarts", "errors", "slow"}
)

func (a *App) check() error {
	if !nameRule.MatchString(a.Name) {
		return fault.Invalid("name", "Use letters, digits, spaces, dots and dashes, at most 60.")
	}
	if err := a.Plan.Check(); err != nil {
		return err
	}
	if len(a.Checks) > 10 {
		return fault.Invalid("checks", "Ten checks are enough.")
	}
	for _, c := range a.Checks {
		if err := c.Check(); err != nil {
			return err
		}
		if a.Plan.Style == release.Static && c.Kind != "address" {
			return fault.Invalid("checks", "Static files can only be checked by an address.")
		}
	}
	switch {
	case a.Health.Row < 1 || a.Health.Row > 10:
		return fault.Invalid("health", "Choose 1 to 10 times in a row.")
	case a.Health.Within < 10 || a.Health.Within > 900:
		return fault.Invalid("health", "Choose 10 seconds to 15 minutes.")
	case a.Keep.Working != 0 && (a.Keep.Working < 3 || a.Keep.Working > 50):
		return fault.Invalid("keep", "Keep 3 to 50 working releases.")
	case a.Keep.Failed < 0 || a.Keep.Failed > 10:
		return fault.Invalid("keep", "Keep 0 to 10 failed releases.")
	case a.Build.MemoryMB != 0 && (a.Build.MemoryMB < 128 || a.Build.MemoryMB > 1<<20):
		return fault.Invalid("build", "Give a build at least 128 MB.")
	case a.Build.Minutes < 0 || a.Build.Minutes > 120:
		return fault.Invalid("build", "Choose 1 to 120 minutes.")
	case len(a.Build.Variables) > 100 || slices.ContainsFunc(a.Build.Variables, func(n string) bool { return !release.Variable(n) }):
		return fault.Invalid("build", "These are not names of variables.")
	case a.Group != "" && !nameRule.MatchString(a.Group):
		return fault.Invalid("group", "Use letters, digits, spaces, dots and dashes.")
	}
	if a.Paused != nil && a.Paused.On && strings.TrimSpace(a.Paused.Reason) == "" {
		return fault.Invalid("checksPaused", "Write why the checks are paused.")
	}
	if t := a.Test; t != nil {
		if err := t.Check(); err != nil {
			return err
		}
		if a.Plan.Style == release.Static {
			return fault.Invalid("test", "There is no program in which tests could run.")
		}
	}
	return a.Database.check(a.Plan)
}

func (d *Database) check(p release.Plan) error {
	if d == nil {
		return nil
	}
	if err := d.Step.Check(); err != nil {
		return err
	}
	switch {
	case p.Style == release.Static:
		return fault.Invalid("database", "Static files have no database steps.")
	case d.When != "before" && d.When != "after":
		return fault.Invalid("when", "Choose before or after the switch.")
	case d.Minutes < 1 || d.Minutes > 240:
		return fault.Invalid("minutes", "Choose 1 to 240 minutes.")
	}
	return nil
}

func (e *Env) check() error {
	switch {
	case !release.EnvRule.MatchString(e.Name):
		return fault.Invalid("env", "Use small letters, digits and dashes, at most 20.")
	case !nameRule.MatchString(e.Label):
		return fault.Invalid("label", "Give the environment a short name.")
	case !slices.Contains(colours, e.Colour):
		return fault.Invalid("colour", "Choose one of the offered colours.")
	case !slices.Contains([]string{"development", "test", "production"}, e.Values):
		return fault.Invalid("values", "Choose development, test or production.")
	case !slices.Contains([]string{"own", "copied", "shared"}, e.Data):
		return fault.Invalid("data", "Choose own, copied or shared.")
	case e.Strategy != "beside" && e.Strategy != "stop":
		return fault.Invalid("strategy", "Choose side by side, or stop then start.")
	case e.Finish < 0 || e.Finish > 300:
		return fault.Invalid("finishSec", "Choose 0 to 300 seconds.")
	case e.Trial < 0 || e.Trial > 50:
		return fault.Invalid("trial", "Choose 0 to 50 percent.")
	case e.Trial > 0 && e.Strategy != "beside":
		return fault.Invalid("trial", "Trying with some visitors needs both versions side by side.")
	case e.Watch.Minutes < 1 || e.Watch.Minutes > 60:
		return fault.Invalid("watch", "Choose 1 to 60 minutes.")
	case e.Watch.Then != "back" && e.Watch.Then != "tell":
		return fault.Invalid("watch", "Choose to go back, or only to be told.")
	case slices.ContainsFunc(e.Watch.Signs, func(s string) bool { return !slices.Contains(signs, s) }):
		return fault.Invalid("watch", "Choose failed checks, restarts, errors or slow answers.")
	}
	return nil
}

func (m *Module) newEnv(name, label, colour string) Env {
	strict := name == "production"
	e := Env{Name: name, Label: label, Colour: colour, Strict: strict, Values: "test", Data: "own", Strategy: "beside", Finish: 30,
		Watch: Watch{Minutes: m.k.Settings.Int(setWatch), Signs: []string{"checks", "restarts"}, Then: "tell"}}
	if strict {
		e.Values = "production"
	}
	if on := m.k.Settings.String(setBack); on == "on" || on == "production" && strict {
		e.Watch.Then = "back"
	}
	if e.Label == "" {
		e.Label = strings.ToUpper(name[:1]) + name[1:]
	}
	if e.Colour == "" {
		e.Colour = map[bool]string{true: "red", false: "blue"}[strict]
	}
	return e
}

// ---- in memory -------------------------------------------------------------------

func placeKey(app, env string) string { return app + "/" + env }

// at is the time of a state change as the records keep it.
func at(t time.Time) string { return core.FormatTime(t) }

func (m *Module) get(id string) *App {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if a := m.apps[id]; a != nil {
		return a.clone()
	}
	return nil
}

func (m *Module) list(keep func(*App) bool) []*App {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []*App{}
	for _, id := range slices.Sorted(maps.Keys(m.apps)) {
		if a := m.apps[id]; keep == nil || keep(a) {
			out = append(out, a.clone())
		}
	}
	slices.SortStableFunc(out, func(a, b *App) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return out
}

// place returns the live or standby release of an environment.
func (m *Module) place(app, env, state string) *Place {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, p := range m.places[placeKey(app, env)] {
		if p.State == state {
			q := p
			return &q
		}
	}
	return nil
}

func (m *Module) placesOf(app, env string) []Place {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return slices.Clone(m.places[placeKey(app, env)])
}
