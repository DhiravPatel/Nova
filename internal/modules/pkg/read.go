package pkg

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/pkg/pkgapi"
	"github.com/nova-desktop/nova/internal/modules/mon/procs"
)

// Use is something that runs here and uses a package.
type Use struct {
	pkgapi.User
	Title       string `json:"title"`
	Project     string `json:"project,omitempty"`
	ProjectName string `json:"projectName,omitempty"`
}

type labels interface {
	Label(u procs.Unit) (name, project, projectName string, ok bool)
}

// named gives users the names that people know. Parts of a project that the
// person may not see stay without the name of the project.
func (m *Module) named(c *core.Ctx, l []pkgapi.User) []Use {
	out := []Use{}
	lab, _ := core.Use[labels](m.k, "prj.labels")
	for _, u := range l {
		x := Use{User: u, Title: strings.TrimSuffix(strings.TrimSuffix(u.Name, ".service"), ".scope")}
		if lab != nil && u.Kind == "personal" {
			if name, id, project, ok := lab.Label(procs.Unit{ID: "personal:" + u.Name, Kind: "personal", Name: u.Name}); ok {
				if c.MayIn("projects.read", id) {
					x.Title, x.Project, x.ProjectName = name, id, project
				} else {
					x.Title = "An application of somebody else"
				}
			}
		}
		if !slices.ContainsFunc(out, func(y Use) bool { return y.Kind == x.Kind && y.Title == x.Title }) {
			out = append(out, x)
		}
	}
	return out
}

func quietSources(all int, l []pkgapi.Silent) *fault.Fault {
	if len(l) == 0 {
		return nil
	}
	f := fault.Spec("PKG-01-E2").With("all", all).With("silent", len(l))
	f.Message = fmt.Sprintf("%d of %d package sources do not answer.", len(l), all)
	if len(l) == 1 {
		f.Message = fmt.Sprintf("One of %d package sources does not answer.", all)
	}
	return f
}

// Overview is the head of the page.
type Overview struct {
	pkgapi.State
	// Lists is PKG-03-E1, Quiet PKG-01-E2, AutoProblem PKG-05-E1 and Unfinished
	// PKG-04-E2.
	Lists       *fault.Fault    `json:"lists,omitempty"`
	Quiet       *fault.Fault    `json:"quiet,omitempty"`
	AutoProblem *fault.Fault    `json:"autoProblem,omitempty"`
	Unfinished  *fault.Fault    `json:"unfinished,omitempty"`
	Silent      []pkgapi.Silent `json:"silent"`
	// Due is the moment since when the server needs a restart.
	Due string `json:"due,omitempty"`
	// Run is the present or the last change.
	Run *RunInfo `json:"run,omitempty"`
	Job string   `json:"job,omitempty"` // of the present one
}

func (m *Module) overview(c *core.Ctx, _ struct{}) (Overview, error) {
	m.settle(c)
	l, err := look(c, pkgapi.LookIn{What: pkgapi.LookState})
	if err != nil {
		return Overview{}, err
	}
	out := Overview{State: *l.State, Silent: m.silent(c), Due: m.fact(c, factDue)}
	lists(&out.Auto.Skips, &out.Auto.Last, &out.Half)
	if t := m.moment(c, factRefreshed); t.After(out.ListsAt) {
		out.ListsAt = t
	}
	if len(out.Silent) > 0 { // part of the lists is older than the last attempt
		if t := m.moment(c, factRefreshed); !t.IsZero() {
			out.ListsAt = t
		}
		out.Quiet = quietSources(max(len(out.Silent), m.sources(c)), out.Silent)
	}
	if days := int(m.now().Sub(out.ListsAt).Hours() / 24); days >= 2 && !out.ListsAt.IsZero() {
		f := fault.Spec("PKG-03-E1").With("days", days)
		f.Message = fmt.Sprintf("The lists are %d days old, because the sources do not answer.", days)
		if len(out.Silent) == 0 && m.fact(c, factTried) == "" {
			f.Message = fmt.Sprintf("The lists are %d days old.", days)
			f.Next = "Check for updates now."
		}
		out.Lists = f
	}
	if out.Auto.Failed != "" {
		f := fault.Spec("PKG-05-E1").With("cause", out.Auto.Failed)
		why := map[string]string{"disk": "the disk is full", "sources": "the sources did not answer", "interrupted": "an earlier installation was not finished"}[out.Auto.Failed]
		if why == "" {
			why = "the package manager reported an error"
		}
		f.Message = "The last automatic updates failed: " + why + "."
		out.AutoProblem = f
	}
	if out.Cut || len(out.Half) > 0 {
		out.Unfinished = fault.Spec("PKG-04-E2").With("packages", out.Half)
	}
	if r, err := pkgapi.Load(m.k.Dirs); err == nil && r != nil {
		out.Run = m.info(c, r)
		if r.Result == "" && !r.Dead(m.k.Dirs) {
			out.Job = m.jobOf(c)
		}
	}
	return out, nil
}

func (m *Module) sources(ctx context.Context) int {
	n := 0
	_, _ = fmt.Sscan(m.fact(ctx, "sources"), &n)
	return n
}

func (m *Module) jobOf(ctx context.Context) string {
	l, err := m.k.Jobs.List(ctx, `WHERE kind=? AND ended_at='' ORDER BY started_at DESC LIMIT 1`, jobKind)
	if err != nil || len(l) == 0 {
		return ""
	}
	return l[0].ID
}

func lists(l ...*[]string) {
	for _, x := range l {
		if *x == nil {
			*x = []string{}
		}
	}
}

// Update is one newer package with what it means here.
type Update struct {
	pkgapi.Update
	Uses []Use `json:"uses"`
	// Attacked: a hole that it closes is being used by attackers.
	Attacked bool `json:"attacked"`
	// Server: it only works after a restart of the server.
	Server bool `json:"server"`
}

type Updates struct {
	List     []Update `json:"list"`
	Security int      `json:"security"`
	Size     int64    `json:"size"`
	// Projects that use one of them, for the choice “by project”.
	Projects []core.Object `json:"projects"`
}

type updatesIn struct {
	Show    string `json:"show"` // security, all or project
	Project string `json:"project,omitempty"`
}

// central are packages that only a restart of the machine renews everywhere.
func central(name string) bool {
	for _, n := range []string{"libc6", "glibc", "systemd", "dbus", "dbus-broker", "linux-firmware"} {
		if name == n {
			return true
		}
	}
	return pkgapi.Kernel(name)
}

func (m *Module) listUpdates(c *core.Ctx, in updatesIn) (Updates, error) {
	out := Updates{List: []Update{}, Projects: []core.Object{}}
	if in.Show == "" {
		in.Show = "security"
	}
	if !slices.Contains([]string{"security", "all", "project"}, in.Show) || (in.Show == "project") != (in.Project != "") {
		return out, fault.Invalid("show", "Choose security, all or a project.")
	}
	if in.Project != "" && !c.MayIn("projects.read", in.Project) {
		return out, fault.NotFound()
	}
	l, err := m.fresh(c)
	if err != nil {
		return out, err
	}
	names := []string{}
	for _, u := range l {
		names = append(names, u.Name)
	}
	uses := map[string][]pkgapi.User{}
	if len(names) > 0 {
		r, err := look(c, pkgapi.LookIn{What: pkgapi.LookRunning, Names: names})
		if err != nil {
			return out, err
		}
		if r.Running != nil {
			uses = r.Running.Users
			m.seen(c, r.Running)
		}
	}
	open := m.attacked(c)
	for _, u := range l {
		u.Users = nil
		x := Update{Update: u, Uses: m.named(c, uses[u.Name]), Attacked: open[u.Name], Server: central(u.Name)}
		x.Update.Users = []pkgapi.User{}
		if u.Kind == pkgapi.Security {
			out.Security++
		}
		mine := false
		for _, p := range x.Uses {
			if p.Project == "" {
				continue
			}
			mine = mine || p.Project == in.Project
			if !slices.ContainsFunc(out.Projects, func(o core.Object) bool { return o.ID == p.Project }) {
				out.Projects = append(out.Projects, core.Object{Kind: "project", ID: p.Project, Name: p.ProjectName})
			}
		}
		if in.Show == "security" && u.Kind != pkgapi.Security || in.Show == "project" && !mine {
			continue
		}
		out.Size += u.Size
		out.List = append(out.List, x)
	}
	// What is attacked comes first, then security, then the rest (PKG-R1).
	weight := func(u Update) int {
		n := slices.Index([]string{pkgapi.Security, pkgapi.Repair, pkgapi.Version}, u.Kind) * 10
		if u.Attacked {
			n -= 100
		}
		return n + slices.Index(order, u.Severity)
	}
	slices.SortStableFunc(out.List, func(a, b Update) int {
		if x := weight(a) - weight(b); x != 0 {
			return x
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out, nil
}

type nameIn struct {
	Name string `json:"name"`
}

type searchIn struct {
	Text string `json:"text"`
	From string `json:"from,omitempty"` // system (from the start) or all
}

// Found is a hit with advice.
type Found struct {
	pkgapi.Found
	// Newer: an own module offers newer versions: runtimes, containers or
	// databases.
	Newer string `json:"newer,omitempty"`
}

type Results struct {
	List []Found `json:"list"`
	// Foreign are hits that the choice of the source hides.
	Foreign int           `json:"foreign"`
	Quiet   *fault.Fault  `json:"quiet,omitempty"`
	ListsAt string        `json:"listsAt,omitempty"`
	Words   []core.Object `json:"-"`
}

func (m *Module) search(c *core.Ctx, in searchIn) (Results, error) {
	out := Results{List: []Found{}}
	in.Text = strings.TrimSpace(in.Text)
	if n := len([]rune(in.Text)); n < 2 || n > 100 || strings.ContainsFunc(in.Text, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune(" +-._:/", r)
	}) {
		return out, fault.Invalid("text", "Enter a name, a purpose or a command, with at least 2 characters.")
	}
	if in.From == "" {
		in.From = "system"
	}
	if in.From != "system" && in.From != "all" {
		return out, fault.Invalid("from", "Choose the sources of the system or all.")
	}
	words := strings.Fields(strings.ToLower(in.Text))
	for i, w := range words {
		words[i] = strings.TrimLeft(w, "-")
	}
	words = slices.DeleteFunc(words, func(s string) bool { return s == "" })
	if len(words) == 0 || len(words) > 8 {
		return out, fault.Invalid("text", "Enter one to eight words.")
	}
	l, err := look(c, pkgapi.LookIn{What: pkgapi.LookSearch, Words: words, Names: byWords(words)})
	if err != nil {
		return out, err
	}
	for _, f := range l.Found {
		if f.Foreign && in.From == "system" {
			out.Foreign++
			continue
		}
		out.List = append(out.List, Found{f, newer(f.Name)})
	}
	if s := m.silent(c); len(s) > 0 {
		out.Quiet = quietSources(max(len(s), m.sources(c)), s)
		out.ListsAt = m.fact(c, factRefreshed)
	}
	return out, nil
}

// RunInfo is one change of packages for the history.
type RunInfo struct {
	ID       string              `json:"id"`
	Do       string              `json:"do"`
	Person   string              `json:"person"`
	At       string              `json:"at"`
	Ended    string              `json:"ended,omitempty"`
	Phase    string              `json:"phase"`
	Percent  int                 `json:"percent"`
	Now      string              `json:"now,omitempty"`
	Result   string              `json:"result"`
	Parts    []pkgapi.Part       `json:"parts"`
	Problem  *fault.Fault        `json:"problem,omitempty"`
	Broken   []Broken            `json:"broken"`
	Quiet    []int               `json:"quiet"`
	Brought  []pkgapi.NewService `json:"brought"`
	Opened   []int               `json:"opened"`
	Settings []pkgapi.Setting    `json:"settings"`
	SSH      string              `json:"ssh,omitempty"`
	Kept     bool                `json:"kept"` // removed settings wait for a return
	Left     []pkgapi.Folder     `json:"left"`
	Copies   []string            `json:"copies"` // made before
	Log      []string            `json:"log"`
}

// Broken is PKG-04-E1 with the way back.
type Broken struct {
	Unit    string         `json:"unit"`
	Problem *fault.Fault   `json:"problem"`
	Back    []pkgapi.Exact `json:"back"` // versions that the source still has
}

func (m *Module) info(ctx context.Context, r *pkgapi.Run) *RunInfo {
	out := &RunInfo{ID: r.ID, Do: r.Do, Person: r.Person, At: core.FormatTime(r.Started), Phase: r.Phase, Percent: r.Percent, Now: r.Now, Result: r.Result, Parts: r.Parts, Broken: []Broken{},
		Quiet: r.Quiet, Brought: r.Brought, Opened: r.Opened, Settings: r.Settings, SSH: r.SSH, Left: r.Plan.Left, Kept: r.Plan.Purge, Copies: []string{}, Log: r.Log}
	if r.Dead(m.k.Dirs) {
		out.Result, out.Problem = pkgapi.CutOff, fault.Spec("PKG-04-E2")
	}
	if !r.Ended.IsZero() {
		out.Ended = core.FormatTime(r.Ended)
	}
	if out.Result == pkgapi.Failed || out.Result == pkgapi.Nothing {
		out.Problem = failure(r)
	}
	back := []pkgapi.Exact{}
	for _, p := range r.Parts {
		if p.Returns && p.From != "" && p.To != "" {
			back = append(back, pkgapi.Exact{Name: p.Name, Version: p.From})
		}
	}
	for _, u := range r.Broken {
		f := fault.Spec("PKG-04-E1").With("unit", u)
		f.Message = "“" + strings.TrimSuffix(strings.TrimSuffix(u, ".service"), ".scope") + "” did not start after the update."
		if len(back) == 0 {
			f.Next = "The sources no longer have the old version. Look at the log of the service."
		}
		out.Broken = append(out.Broken, Broken{u, f, back})
	}
	if s := m.fact(ctx, "copies:"+r.ID); s != "" {
		_ = json.Unmarshal([]byte(s), &out.Copies)
	}
	lists(&out.Log)
	if out.Parts == nil {
		out.Parts = []pkgapi.Part{}
	}
	if out.Quiet == nil {
		out.Quiet = []int{}
	}
	if out.Opened == nil {
		out.Opened = []int{}
	}
	if out.Brought == nil {
		out.Brought = []pkgapi.NewService{}
	}
	if out.Settings == nil {
		out.Settings = []pkgapi.Setting{}
	}
	if out.Left == nil {
		out.Left = []pkgapi.Folder{}
	}
	return out
}

// failure is the reason of a run that did not work.
func failure(r *pkgapi.Run) *fault.Fault {
	if r.Code == "PKG-04-E2" || r.Code == "PKG-04-E3" {
		return fault.Spec(r.Code).WithDetail(r.Detail)
	}
	says := map[string][2]string{
		"PKG-CHANGED":     {"The packages have changed since the preview, so nothing was done.", "Look at the new preview and confirm it again."},
		"PKG-BUSY":        {"Another program has been changing packages all the time, so nothing was done.", "Wait until it is finished, then try again."},
		"PKG-DISK-FULL":   {"The disk is full.", "Free some space, then complete the installation."},
		"PKG-NO-ANSWER":   {"A package source does not answer.", "Check the connection of the server, then try again."},
		"PKG-NOT-STOPPED": {"A service did not stop, so nothing was removed.", "Look at its log."},
		"PKG-SLOW":        {"The package manager did not answer in time.", "The server may be very busy. Try again in a moment."},
	}[r.Code]
	if says[0] == "" {
		says = [2]string{"The package manager reported an error.", "The log shows its words."}
	}
	code := r.Code
	if code == "" {
		code = "PKG-FAILED"
	}
	return fault.New(409, code, says[0], says[1]).WithDetail(r.Detail)
}

type runIn struct {
	ID string `json:"id"`
}

func (m *Module) history(c *core.Ctx, _ struct{}) ([]RunInfo, error) {
	m.settle(c)
	rows, err := m.k.DB().QueryContext(c, `SELECT record FROM pkg_runs ORDER BY at DESC LIMIT 100`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RunInfo{}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		r := &pkgapi.Run{}
		if err := json.Unmarshal([]byte(s), r); err != nil {
			return nil, err
		}
		i := m.info(c, r)
		i.Log = []string{} // one run shows it
		out = append(out, *i)
	}
	return out, rows.Err()
}

func (m *Module) one(c *core.Ctx, in runIn) (RunInfo, error) {
	m.settle(c)
	if r, err := pkgapi.Load(m.k.Dirs); err == nil && r != nil && r.ID == in.ID {
		return *m.info(c, r), nil
	}
	var s string
	if err := m.k.DB().QueryRowContext(c, `SELECT record FROM pkg_runs WHERE id=?`, in.ID).Scan(&s); err != nil {
		return RunInfo{}, fault.NotFound()
	}
	r := &pkgapi.Run{}
	if err := json.Unmarshal([]byte(s), r); err != nil {
		return RunInfo{}, err
	}
	return *m.info(c, r), nil
}

func (m *Module) reading() {
	see := func(name, feature string) core.Action {
		return core.Action{Name: name, Feature: feature, Permission: "packages.read", Risk: core.View, Timeout: 90 * time.Second}
	}
	core.Handle(m.k, see("packages.overview", "PKG-03"), m.overview)
	core.Handle(m.k, see("packages.updates", "PKG-03"), m.listUpdates)
	core.Handle(m.k, see("packages.changes", "PKG-03"), func(c *core.Ctx, in nameIn) ([]pkgapi.Change, error) {
		if !pkgapi.ValidName(in.Name) {
			return nil, fault.Invalid("name", "This is not the name of a package.")
		}
		l, err := look(c, pkgapi.LookIn{What: pkgapi.LookChanges, Names: []string{in.Name}})
		if l.Changes == nil {
			l.Changes = []pkgapi.Change{}
		}
		return l.Changes, err
	})
	core.Handle(m.k, see("packages.installed", "PKG-02"), func(c *core.Ctx, _ struct{}) ([]pkgapi.Installed, error) {
		l, err := look(c, pkgapi.LookIn{What: pkgapi.LookInstalled})
		if l.Installed == nil {
			l.Installed = []pkgapi.Installed{}
		}
		return l.Installed, err
	})
	core.Handle(m.k, see("packages.search", "PKG-01"), m.search)
	core.Handle(m.k, see("packages.history", "PKG-04"), m.history)
	core.Handle(m.k, see("packages.run", "PKG-04"), m.one)
	a := see("packages.refresh", "PKG-03")
	a.Risk, a.Timeout = core.Change, 6*time.Minute
	core.Handle(m.k, a, func(c *core.Ctx, _ struct{}) (Refreshed, error) {
		r, err := m.refresh(c)
		if err == nil {
			_ = m.setFact(c, "sources", fmt.Sprint(r.Sources))
			c.Note("silent", len(r.Silent))
		}
		return r, err
	})
}
