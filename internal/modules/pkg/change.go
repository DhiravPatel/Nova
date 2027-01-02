package pkg

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/pkg/pkgapi"
	"github.com/nova-desktop/nova/internal/modules/alr"
)

// Preview is a plan with what it means for this server.
type Preview struct {
	pkgapi.Plan
	// Confirm is what a person types.
	Confirm string `json:"confirm"`
	Uses    []Use  `json:"uses"`
	// Problem stands in the way: PKG-01-E1 (confirm the removals), PKG-02-E1
	// (a project uses it), PKG-04-E3 (no room) or PKG-04-E2 (finish first).
	Problem *fault.Fault `json:"problem,omitempty"`
	// Server: only a restart of the server makes all of it work.
	Server bool `json:"server"`
	// Restore is the best way back that exists here, honestly.
	Restore Restore      `json:"restore"`
	Quiet   *fault.Fault `json:"quiet,omitempty"`
	SSH     bool         `json:"ssh"` // new connections will be tested
}

// Restore says which ways back there are (PKG-04).
type Restore struct {
	// Copies of projects can be made, because a target is set up.
	Copies   bool          `json:"copies"`
	Projects []core.Object `json:"projects"`
	// Returns of Updates still have their earlier version at the source.
	Returns int `json:"returns"`
	Updates int `json:"updates"`
}

type copier interface {
	Before(j *core.Job, project, note string) (copyID string, ok bool, err error)
}

func (m *Module) preview(c *core.Ctx, in pkgapi.PreviewIn) (Preview, error) {
	var none Preview
	p, err := core.Call[pkgapi.Plan](c, c.Helper(), pkgapi.OpPreview, in)
	if err != nil {
		return none, err
	}
	out := Preview{Plan: p, Confirm: p.Name(), Uses: m.named(c, p.Users), Restore: Restore{Projects: []core.Object{}}}
	whole(&out.Plan)
	for _, u := range out.Uses {
		if u.Project != "" && !slices.ContainsFunc(out.Restore.Projects, func(o core.Object) bool { return o.ID == u.Project }) {
			out.Restore.Projects = append(out.Restore.Projects, core.Object{Kind: "project", ID: u.Project, Name: u.ProjectName})
		}
	}
	_, out.Restore.Copies = core.Use[copier](m.k, "backups")
	out.Restore.Copies = out.Restore.Copies && len(out.Restore.Projects) > 0
	for _, x := range p.Update {
		out.Restore.Updates++
		if x.Returns {
			out.Restore.Returns++
		}
		out.Server = out.Server || central(x.Name)
		out.SSH = out.SSH || strings.HasPrefix(x.Name, "openssh")
	}
	for _, x := range p.Install {
		out.Server = out.Server || x.Kernel
	}
	if l := m.silent(c); len(l) > 0 && p.Do != pkgapi.Remove {
		out.Quiet = quietSources(max(len(l), m.sources(c)), l)
	}
	switch {
	case p.Do == pkgapi.Remove && len(users(out.Uses)) > 0:
		out.Problem = needed(users(out.Uses))
	case p.Do != pkgapi.Remove && p.Free >= 0 && p.Need() > p.Free:
		out.Problem = fault.Spec("PKG-04-E3").With("need", p.Need()).With("free", p.Free)
		out.Problem.Message = "The update needs " + mb(p.Need()) + ", and " + mb(p.Free) + " are free."
	case p.Do != pkgapi.Remove && len(p.Remove) > 0:
		out.Problem = fault.Spec("PKG-01-E1").With("removes", p.Name())
		out.Problem.Message = "Installing this would remove “" + p.Name() + "”."
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, x := range m.plans {
		if m.now().Sub(x.Made) > time.Hour {
			delete(m.plans, id)
		}
	}
	m.plans[p.ID] = &out
	return out, nil
}

func mb(n int64) string { return strconv.FormatInt((n+999_999)/1_000_000, 10) + " MB" }

func whole(p *pkgapi.Plan) {
	for _, l := range []*[]pkgapi.Part{&p.Install, &p.Update, &p.Remove, &p.Idle} {
		if *l == nil {
			*l = []pkgapi.Part{}
		}
	}
	if p.Services == nil {
		p.Services = []pkgapi.Brings{}
	}
	if p.Parents == nil {
		p.Parents = []pkgapi.Parent{}
	}
	if p.Left == nil {
		p.Left = []pkgapi.Folder{}
	}
	p.Users = []pkgapi.User{} // the names for people are in Uses
}

// users are the names of applications that somebody would miss.
func users(l []Use) []string {
	out := []string{}
	for _, u := range l {
		n := u.ProjectName
		if n == "" && u.Kind == "personal" {
			n = u.Title
		}
		if n != "" && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

func needed(l []string) *fault.Fault {
	f := fault.Spec("PKG-02-E1").With("projects", l)
	f.Message = "“" + l[0] + "” uses this package."
	if len(l) > 1 {
		f.Message = "“" + strings.Join(l[:min(len(l), 5)], "”, “") + "” use this package."
	}
	return f
}

// planned is a wish to carry out what was shown. Name is what the person
// typed; it has to be the one of this preview.
type planned struct {
	Plan string `json:"plan"`
	Name string `json:"name"`
}

func (in planned) Object() core.Object {
	return core.Object{Kind: "packages", ID: in.Plan, Name: orNobody(in.Name)}
}

// nobody stands for a name that is missing, so that the wish is refused for
// what is missing in it.
const nobody = "(nothing)"

func orNobody(s string) string {
	if strings.TrimSpace(s) == "" {
		return nobody
	}
	return s
}

func (m *Module) planOf(in planned, do ...string) (*Preview, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.plans[in.Plan]
	if p == nil || m.now().Sub(p.Made) > time.Hour {
		return nil, fault.New(409, "PKG-PLAN-OLD", "This preview is too old.", "Look at it again and confirm it then.")
	}
	if !slices.Contains(do, p.Do) {
		return nil, fault.Invalid("plan", "The preview was for something else.")
	}
	if in.Name != p.Confirm {
		return nil, fault.Invalid("name", "This is not the name that the preview shows.")
	}
	return p, nil
}

type installIn struct {
	planned
	// Start lets new services start at once; from the start they wait.
	Start bool `json:"start,omitempty"`
}

type updateIn struct {
	planned
	// Restore is none or copies; empty is the best that is available.
	Restore string `json:"restore,omitempty"`
	// Settings is show (from the start), mine or new.
	Settings string `json:"settings,omitempty"`
	// Keep leaves services running with the old files.
	Keep bool `json:"keep,omitempty"`
}

type removeIn struct {
	planned
	// Anyway: also if an application uses it.
	Anyway bool `json:"anyway,omitempty"`
}

// carried is what the job has to remember.
type carried struct {
	Run     string         `json:"run"` // empty while nothing has begun
	Apply   pkgapi.ApplyIn `json:"apply"`
	Copy    []core.Object  `json:"copy"`
	Restart bool           `json:"restart"`
	Title   string         `json:"title"`
	// Stops are the things that an update interrupts on purpose.
	Stops []core.Object `json:"stops,omitempty"`
	By    string        `json:"by,omitempty"`
}

// stops names what runs with the packages, for the quiet time of the alerts.
func stops(l []Use) []core.Object {
	out := []core.Object{}
	add := func(o core.Object) {
		if o.ID != "" && !slices.Contains(out, o) {
			out = append(out, o)
		}
	}
	for _, u := range l {
		add(core.Object{Kind: "project", ID: u.Project})
		if u.Kind == "service" {
			add(core.Object{Kind: "service", ID: u.Name})
		}
	}
	return out
}

func (m *Module) note(c *core.Ctx, p *Preview) {
	l := []string{}
	for _, x := range slices.Concat(p.Install, p.Update, p.Remove) {
		s := x.Name
		if x.From != "" {
			s += " " + x.From
		}
		if x.To != "" {
			s += " → " + x.To
		}
		l = append(l, s)
	}
	c.Note("count", len(l))
	c.Note("packages", some(l))
	src := []string{}
	for _, x := range slices.Concat(p.Install, p.Update) {
		if x.Source != "" && !slices.Contains(src, x.Source) {
			src = append(src, x.Source)
		}
	}
	if len(src) > 0 {
		c.Note("sources", src)
	}
	if len(p.Remove) > 0 {
		c.Note("removes", len(p.Remove))
		c.Note("settingsToo", p.Purge)
	}
}

func (m *Module) start(c *core.Ctx, x carried) (core.JobInfo, error) {
	var none core.JobInfo
	m.settle(c)
	x.By = c.Person.Name
	if len(x.Copy) == 0 {
		// Refusals are told at once; what follows goes on without us.
		if err := m.free(c); err != nil {
			return none, err
		}
		r, err := core.Call[pkgapi.Run](c, c.Helper(), pkgapi.OpApply, x.Apply)
		if err != nil {
			return none, err
		}
		x.Run = r.ID
		c.Note("run", r.ID)
	}
	j, err := m.k.Jobs.Start(c, core.JobSpec{Kind: jobKind, Title: x.Title, Object: core.Object{Kind: "packages", ID: x.Run, Name: x.Title}, Locks: []string{lock}, Params: x}, func(j *core.Job) (any, error) {
		return m.follow(j, x)
	})
	if err != nil && x.Run != "" {
		// The run goes on by itself and comes into the history later.
		m.k.Log.Error("a change of packages runs without its job", "err", err)
	}
	return j, err
}

// free refuses while the job of another run is not over yet.
func (m *Module) free(ctx context.Context) error {
	if id := m.jobOf(ctx); id != "" || pkgapi.Live(m.k.Dirs) {
		return fault.New(409, "PKG-BUSY", "Packages are being changed right now.", "Wait until this is finished. It goes on by itself.").With("job", id)
	}
	return nil
}

// resume continues after a restart of Core, which an update may have caused.
func (m *Module) resume(j *core.Job) (any, error) {
	var x carried
	if err := json.Unmarshal(j.Params, &x); err != nil {
		return nil, err
	}
	if x.Run == "" {
		r, err := pkgapi.Load(m.k.Dirs)
		if err != nil || r == nil || x.Apply.Plan == "" || r.Wish.Plan != x.Apply.Plan {
			return nil, fault.New(409, "PKG-NOT-BEGUN", "NOVA was restarted before the installation began. Nothing was changed.", "Look at the preview again and confirm it.")
		}
		x.Run = r.ID
	}
	return m.follow(j, x)
}

// Done is the result of the job.
type Done struct {
	RunInfo
	// Restarted are services that run with the new files now, Failed those
	// that did not come back, Later those that only a restart of the server or
	// a decision renews.
	Restarted []string `json:"restarted"`
	Failed    []string `json:"failed"`
	Later     []string `json:"later"`
	Server    bool     `json:"server"`
}

func (m *Module) follow(j *core.Job, x carried) (any, error) {
	c := j.With(j)
	began := time.Now()
	finish := func(d core.Data, err error) {
		phase := "done"
		if err != nil {
			phase, d["error"] = "failed", fault.From(err).Code
		}
		d["ms"] = time.Since(began).Milliseconds()
		if err := j.Record(phase, d); err != nil {
			m.k.Log.Error("the result of a change of packages is not in the audit log", "err", err)
		}
	}
	if a, ok := core.Use[*alr.Module](m.k, "alerts"); ok && len(x.Stops) > 0 {
		// What is still broken afterwards is reported then.
		defer a.Pause(j, alr.Work{Key: "packages", Objects: x.Stops, For: time.Hour, Reason: "the update of packages", By: x.By})()
	}
	copies := []string{}
	if x.Run == "" {
		b, _ := core.Use[copier](m.k, "backups")
		for _, p := range x.Copy {
			if b == nil {
				break
			}
			j.Step("Making a copy of " + p.Name)
			id, ok, err := b.Before(j, p.ID, "Before "+x.Title)
			if err != nil {
				finish(core.Data{"step": "copy"}, err)
				return nil, err
			}
			if ok {
				copies = append(copies, id)
			}
		}
		r, err := core.Call[pkgapi.Run](c, c.Helper(), pkgapi.OpApply, x.Apply)
		if err != nil {
			finish(core.Data{"copies": copies}, err)
			return nil, err
		}
		x.Run = r.ID
		b2, _ := json.Marshal(copies)
		_ = m.setFact(c, "copies:"+r.ID, string(b2))
	}
	r, err := m.wait(j, x.Run)
	if err != nil {
		finish(core.Data{"run": x.Run}, err)
		return nil, err
	}
	out := Done{RunInfo: *m.info(c, r), Restarted: []string{}, Failed: []string{}, Later: []string{}}
	out.Log = []string{}
	m.settle(c)
	if len(r.Parts) > 0 {
		j.Step("Looking what needs a restart")
		if l, err := look(c, pkgapi.LookIn{What: pkgapi.LookRunning}); err == nil && l.Running != nil {
			out.Server = l.Running.Restart() || l.Running.Marked
			if x.Restart && r.Do == pkgapi.Updates && (r.Result == pkgapi.Worked || r.Result == pkgapi.Partly) {
				for _, s := range m.sorted(c, l.Running) {
					if !s.Alone {
						out.Later = append(out.Later, s.Name)
						continue
					}
					j.Step("Restarting " + s.Title)
					if err := m.again(j, s.Name); err != nil {
						j.Logf("%s: %s", s.Name, fault.From(err).Message)
						out.Failed = append(out.Failed, s.Name)
						break // the rest keeps running with the old files
					}
					out.Restarted = append(out.Restarted, s.Name)
				}
				l, err = look(c, pkgapi.LookIn{What: pkgapi.LookRunning})
			}
			if err == nil && l.Running != nil {
				m.seen(c, l.Running)
			}
		}
		if _, err := m.fresh(c); err != nil {
			m.k.Log.Warn("the updates were not read again", "err", err)
		}
	}
	d := core.Data{"run": r.ID, "result": r.Result, "packages": some(said(r.Parts)), "count": len(r.Parts), "broken": r.Broken, "restarted": out.Restarted, "server": out.Server, "copies": copies}
	if out.Problem != nil {
		finish(d, out.Problem)
		return out, out.Problem
	}
	finish(d, nil)
	return out, nil
}

func said(l []pkgapi.Part) []string {
	out := []string{}
	for _, x := range l {
		s := x.Name
		if x.From != "" {
			s += " " + x.From
		}
		if x.To != "" {
			s += " → " + x.To
		} else {
			s += " removed"
		}
		out = append(out, s)
	}
	return out
}

var phases = map[string]string{pkgapi.Waiting: "Waiting for another package manager", pkgapi.Fetching: "Fetching the packages", pkgapi.Changing: "Changing the packages", pkgapi.Checking: "Comparing services and ports with before"}

// wait follows the record of the run. The run does not need anybody to look.
func (m *Module) wait(j *core.Job, id string) (*pkgapi.Run, error) {
	seen, last := map[string]bool{}, ""
	for {
		r, err := pkgapi.Load(m.k.Dirs)
		if err != nil {
			return nil, err
		}
		if r == nil || r.ID != id {
			// A later run took its place while nobody looked.
			var s string
			if err := m.k.DB().QueryRowContext(j, `SELECT record FROM pkg_runs WHERE id=?`, id).Scan(&s); err != nil {
				return nil, fault.New(409, "PKG-LOST", "It is not known how this change ended.", "Look at the list of packages.")
			}
			r = &pkgapi.Run{}
			return r, json.Unmarshal([]byte(s), r)
		}
		for _, l := range r.Log {
			if !seen[l] {
				seen[l] = true
				j.Logf("%s", l)
			}
		}
		if r.Result != "" || r.Dead(m.k.Dirs) {
			return r, nil
		}
		s := phases[r.Phase]
		if r.Phase == pkgapi.Waiting && r.Now == "" {
			s = "Beginning"
		} else if r.Now != "" {
			s += ": " + r.Now
		}
		if s != last {
			last = s
			j.Step(s)
		}
		// The parts of the whole, as people experience them.
		base := map[string]int{pkgapi.Waiting: 0, pkgapi.Fetching: 0, pkgapi.Changing: 40, pkgapi.Checking: 90}[r.Phase]
		part := map[string]int{pkgapi.Fetching: 40, pkgapi.Changing: 50}[r.Phase]
		j.Progress(int64(base+part*r.Percent/100), 100, "percent")
		select {
		case <-j.Done():
			return nil, j.Err()
		case <-time.After(m.step):
		}
	}
}

// settle puts a run that is over into the history and tells the others, once,
// also if Core was not there when it ended.
func (m *Module) settle(ctx context.Context) {
	m.storing.Lock()
	defer m.storing.Unlock()
	r, err := pkgapi.Load(m.k.Dirs)
	if err != nil || r == nil {
		return
	}
	dead := r.Dead(m.k.Dirs)
	if r.Result == "" && !dead {
		return
	}
	if dead {
		r.Result, r.Ended = pkgapi.CutOff, r.Changed
	}
	b, err := json.Marshal(r)
	if err != nil {
		return
	}
	fresh := false
	err = m.k.Tx(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRow(`SELECT count(*) FROM pkg_runs WHERE id=?`, r.ID).Scan(&n); err != nil || n > 0 {
			return err
		}
		fresh = true
		if _, err := tx.Exec(`INSERT INTO pkg_runs VALUES (?,?,?,?,?,?,?)`, r.ID, core.FormatTime(r.Started), core.FormatTime(r.Ended), r.Do, r.Person, r.Result, string(b)); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM pkg_runs WHERE id NOT IN (SELECT id FROM pkg_runs ORDER BY at DESC LIMIT 500)`)
		_, err2 := tx.Exec(`DELETE FROM pkg_facts WHERE key LIKE 'copies:%' AND substr(key, 8) NOT IN (SELECT id FROM pkg_runs) AND substr(key, 8) <> ?`, r.ID)
		return errors.Join(err, err2)
	})
	if err != nil {
		m.k.Log.Error("a change of packages is not in the history", "err", err)
		return
	}
	if !fresh || len(r.Parts) == 0 && r.Do != pkgapi.Updates {
		return
	}
	in, gone, src := []string{}, []string{}, []string{}
	for _, p := range r.Parts {
		if p.To == "" {
			gone = append(gone, p.Name)
		} else if p.From == "" {
			in = append(in, p.Name+" "+p.To)
		}
		if p.Source != "" && !slices.Contains(src, p.Source) {
			src = append(src, p.Source)
		}
	}
	o := core.Object{Kind: "packages", ID: r.ID, Name: r.Plan.Name()}
	new := []string{}
	for _, b := range r.Brought {
		new = append(new, b.Name)
	}
	if len(in) > 0 {
		m.k.Emit("package.installed", o, core.Data{"packages": some(in), "count": len(in), "sources": src, "services": new, "ports": r.Opened})
	}
	if len(gone) > 0 {
		left := []string{}
		for _, f := range r.Plan.Left {
			left = append(left, f.Path)
		}
		var freed int64
		for _, p := range r.Parts {
			if p.To == "" {
				freed += p.Disk
			}
		}
		m.k.Emit("package.removed", o, core.Data{"packages": some(gone), "count": len(gone), "settings": !r.Plan.Purge, "data": left, "freed": freed})
	}
	if r.Do == pkgapi.Updates || r.Do == pkgapi.Back {
		server := slices.ContainsFunc(r.Parts, func(p pkgapi.Part) bool { return central(p.Name) })
		m.k.Emit("update.finished", o, core.Data{"packages": some(said(r.Parts)), "count": len(r.Parts), "result": r.Result, "restart": server})
	}
}

// Packages runs a preview for another module, for example for the libraries
// that a language needs (RUN-01). It changes nothing: the person confirms it
// in the window of the packages.
func (m *Module) Packages(c *core.Ctx, names []string) (Preview, error) {
	in := pkgapi.PreviewIn{Do: pkgapi.Install}
	for _, n := range names {
		in.Packages = append(in.Packages, pkgapi.Exact{Name: n})
	}
	return m.preview(c, in)
}

func (m *Module) changing() {
	core.Handle(m.k, core.Action{Name: "packages.preview", Feature: "PKG-03", Timeout: 2 * time.Minute}, m.preview)
	do := func(name, feature string) core.Action {
		return core.Action{Name: name, Feature: feature, Timeout: 2 * time.Minute}
	}
	core.Handle(m.k, do("packages.install", "PKG-01"), func(c *core.Ctx, in installIn) (core.JobInfo, error) {
		p, err := m.planOf(in.planned, pkgapi.Install)
		if err != nil {
			return core.JobInfo{}, err
		}
		m.note(c, p)
		c.Note("start", in.Start)
		return m.start(c, carried{Title: "Installing " + titled(p), Apply: pkgapi.ApplyIn{Plan: p.ID, Do: p.Do, Hold: !in.Start, Removes: len(p.Remove) > 0}})
	})
	core.Handle(m.k, do("packages.update", "PKG-04"), func(c *core.Ctx, in updateIn) (core.JobInfo, error) {
		p, err := m.planOf(in.planned, pkgapi.Updates, pkgapi.Back)
		if err != nil {
			return core.JobInfo{}, err
		}
		if !slices.Contains([]string{"", "none", "copies"}, in.Restore) {
			return core.JobInfo{}, fault.Invalid("restore", "Choose none or copies of the projects. Snapshots of the disk are not available here.")
		}
		if !slices.Contains([]string{"", "show", "mine", "new"}, in.Settings) {
			return core.JobInfo{}, fault.Invalid("settings", "Choose show, mine or new.")
		}
		if in.Restore == "copies" && !p.Restore.Copies {
			return core.JobInfo{}, fault.Invalid("restore", "No project uses these packages, or no place for copies is set up.")
		}
		x := carried{Title: "Updating " + titled(p), Restart: !in.Keep, Copy: []core.Object{}, Stops: stops(p.Uses), Apply: pkgapi.ApplyIn{Plan: p.ID, Do: p.Do, Hold: true, New: in.Settings == "new", Removes: len(p.Remove) > 0}}
		if p.Do == pkgapi.Back {
			x.Title = "Going back with " + titled(p)
		}
		if p.Restore.Copies && in.Restore != "none" {
			x.Copy = p.Restore.Projects
		}
		m.note(c, p)
		c.Note("settings", in.Settings)
		c.Note("copies", len(x.Copy))
		return m.start(c, x)
	})
	core.Handle(m.k, do("packages.remove", "PKG-02"), func(c *core.Ctx, in removeIn) (core.JobInfo, error) {
		p, err := m.planOf(in.planned, pkgapi.Remove)
		if err != nil {
			return core.JobInfo{}, err
		}
		m.note(c, p)
		if l := users(p.Uses); len(l) > 0 {
			if !in.Anyway {
				return core.JobInfo{}, needed(l)
			}
			c.Note("usedBy", l)
		}
		return m.start(c, carried{Title: "Removing " + titled(p), Apply: pkgapi.ApplyIn{Plan: p.ID, Do: p.Do}})
	})
	core.Handle(m.k, do("packages.finish", "PKG-04"), func(c *core.Ctx, _ finishIn) (core.JobInfo, error) {
		return m.start(c, carried{Title: "Completing the last installation", Apply: pkgapi.ApplyIn{Do: pkgapi.Finish, Hold: true}})
	})
	// PKG-05: the mechanism of the system itself, as one package.
	core.Handle(m.k, do("packages.automatic", "PKG-05"), func(c *core.Ctx, in planned) (core.JobInfo, error) {
		p, err := m.planOf(in, pkgapi.Install, pkgapi.Remove)
		if err != nil {
			return core.JobInfo{}, err
		}
		l, err := look(c, pkgapi.LookIn{What: pkgapi.LookState})
		if err != nil {
			return core.JobInfo{}, err
		}
		for _, x := range slices.Concat(p.Install, p.Update, p.Remove) {
			if x.Asked && x.Name != l.State.Auto.Package || !x.Asked && len(p.Remove) > 0 {
				return core.JobInfo{}, fault.Invalid("plan", "This only switches the automatic updates on or off.")
			}
		}
		if l.State.Family != pkgapi.Apt {
			return core.JobInfo{}, fault.Unsupported("Switching the automatic updates here (it needs a command on this system)")
		}
		m.note(c, p)
		c.Note("on", p.Do == pkgapi.Install)
		title := "Switching the automatic updates on"
		if p.Do == pkgapi.Remove {
			title = "Switching the automatic updates off"
		}
		// Its service is what makes it work, so it starts at once.
		return m.start(c, carried{Title: title, Apply: pkgapi.ApplyIn{Plan: p.ID, Do: p.Do}})
	})
}

type finishIn struct{}

func (finishIn) Object() core.Object {
	return core.Object{Kind: "packages", ID: "last", Name: "last installation"}
}

func titled(p *Preview) string { return p.Confirm }
