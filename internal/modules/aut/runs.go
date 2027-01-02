package aut

import (
	"cmp"
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	logs "github.com/nova-desktop/nova/internal/modules/log"
	"github.com/nova-desktop/nova/internal/modules/run/follow"
	"github.com/nova-desktop/nova/internal/rpc"
	worker "github.com/nova-desktop/nova/internal/worker/aut"
)

// RunView is a run with the name of its schedule.
type RunView struct {
	Run
	Name    string `json:"name"`
	Project string `json:"project,omitempty"`
	OwnerIs string `json:"ownerName"`
}

func (m *Module) runView(c *core.Ctx, r Run, s *Schedule, people map[string]*core.Person) RunView {
	v := RunView{Run: r, Name: s.Name, Project: s.Project}
	if p := m.names(c, people, r.Owner); p != nil {
		v.OwnerIs = p.Name
	}
	return v
}

type RunsIn struct {
	ID     string `json:"id,omitempty"` // of a schedule; all without it
	Show   string `json:"show"`         // all, failed, slow
	Before string `json:"before,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

type RunsOut struct {
	Runs []RunView `json:"runs"`
	More bool      `json:"more"`
}

func (m *Module) history(c *core.Ctx, in RunsIn) (RunsOut, error) {
	out := RunsOut{Runs: []RunView{}}
	cond, ok := map[string]string{"all": "", "failed": ` AND state IN ('failed','interrupted','missed')`, "slow": ` AND slow=1`}[in.Show]
	if !ok {
		return out, fault.Invalid("show", "Choose all, failed or slow.")
	}
	n := 50
	if in.Limit > 0 {
		n = min(in.Limit, 200)
	}
	if in.Before == "" {
		in.Before = "9"
	} else if core.ParseTime(in.Before).IsZero() {
		return out, fault.Invalid("before", "This is not a time.")
	}
	seen := map[string]Schedule{}
	args := []any{in.Before}
	if in.ID != "" {
		_, s, err := m.present(c, in.ID, read)
		if err != nil {
			return out, err
		}
		seen[s.ID] = s
		cond += ` AND schedule=?`
		args = append(args, s.ID)
	} else {
		ids := []string{}
		for _, x := range m.items(c, "") {
			s := m.copyOf(x)
			seen[s.ID] = s
			ids = append(ids, s.ID)
		}
		cond += ` AND schedule IN (SELECT value FROM json_each(?))`
		args = append(args, text(ids))
	}
	l, err := m.runs(c, `WHERE planned<?`+cond+` ORDER BY planned DESC, id LIMIT ?`, append(args, n+1)...)
	if err != nil {
		return out, err
	}
	if out.More = len(l) > n; out.More {
		l = l[:n]
	}
	people := map[string]*core.Person{}
	for _, r := range l {
		s := seen[r.Schedule]
		out.Runs = append(out.Runs, m.runView(c, m.present1(r), &s, people))
	}
	return out, nil
}

// present1 is a run as it is now: memory knows more than the records.
func (m *Module) present1(r Run) Run {
	m.mu.Lock()
	defer m.mu.Unlock()
	if x := m.all[r.Schedule]; x != nil && x.live != nil && x.live.run.ID == r.ID {
		return x.live.run
	}
	return r
}

type OneIn struct {
	ID   string `json:"id"` // the schedule
	Run  string `json:"run"`
	Name string `json:"name,omitempty"`
}

func (i OneIn) Object() core.Object { return core.Object{Kind: "schedule", ID: i.ID, Name: i.Name} }

func (m *Module) run(c *core.Ctx, in OneIn, permission string) (Run, *item, error) {
	x, s, err := m.present(c, in.ID, permission)
	if err != nil {
		return Run{}, nil, err
	}
	l, err := m.runs(c, `WHERE id=? AND schedule=?`, in.Run, s.ID)
	if err != nil {
		return Run{}, nil, err
	}
	if len(l) == 0 {
		return Run{}, nil, fault.NotFound()
	}
	return m.present1(l[0]), x, nil
}

func (m *Module) one(c *core.Ctx, in OneIn) (RunView, error) {
	r, x, err := m.run(c, in, read)
	if err != nil {
		return RunView{}, err
	}
	s := m.copyOf(x)
	return m.runView(c, r, &s, map[string]*core.Person{}), nil
}

type LogIn struct {
	ID      string `json:"id"`
	Run     string `json:"run"`
	Attempt int    `json:"attempt,omitempty"` // the last one without it
	logs.UnitAsk
}

// log sends the output of one attempt. The keeper has hidden secrets before
// it wrote the lines.
func (m *Module) log(c *core.Ctx, in LogIn, s *rpc.Stream) error {
	if err := in.Check(); err != nil {
		return err
	}
	r, x, err := m.run(c, OneIn{ID: in.ID, Run: in.Run}, read)
	if err != nil {
		return err
	}
	sch := m.copyOf(x)
	if !c.While(read, sch.object()) {
		return fault.NotFound()
	}
	if r.Gone {
		return fault.New(410, "AUT-OUTPUT-GONE", "The output of this run was removed, because it was too old. Its numbers are still here.", "Keep outputs longer in the settings of the schedule.")
	}
	for r.Account == "" && !r.over() && (r.draft == nil || r.draft.What.Kind != Nova) { // it waits for its turn
		m.mu.Lock()
		ch := m.changed
		m.mu.Unlock()
		select {
		case <-c.Done():
			return nil
		case <-ch:
		case <-time.After(5 * time.Second):
		}
		r = m.present1(r)
		if x.live == nil {
			if r, _, err = m.run(c, OneIn{ID: in.ID, Run: in.Run}, read); err != nil {
				return err
			}
		}
	}
	if r.Account == "" { // it never began, or NOVA did it itself
		return s.Send(logs.Message{Entries: said(&r), Live: true})
	}
	n := in.Attempt
	if n == 0 {
		n = len(r.Attempts)
	}
	if n < 1 || n > len(r.Attempts) {
		return fault.Invalid("attempt", "This attempt does not exist.")
	}
	return m.lines(c, r.Account, (&live{run: r}).name(n), !r.over() && r.Attempts[n-1].Ended == "", in.UnitAsk, s)
}

// said are the lines of a run that has no output of its own.
func said(r *Run) []logs.Entry {
	out := []logs.Entry{}
	for i, t := range r.Last {
		out = append(out, logs.Entry{ID: r.ID + "-" + strconv.Itoa(i), At: r.Ended, Text: t})
	}
	return out
}

// lines sends what a unit prints. begins: the unit may not be there yet.
func (m *Module) lines(c *core.Ctx, account, name string, begins bool, ask logs.UnitAsk, s *rpc.Stream) error {
	after, first := int64(-1), true
	if c.After != nil {
		after = *c.After
	}
	resumed := after >= 0
	sys := m.k.System(c, "automation.log", "AUT-03")
	return follow.Each(sys, sys.WorkerOf(account), "aut.log", worker.LogIn{Run: name, After: after, Limit: 20_000, Begins: begins}, func(x worker.LogOut) {
		out := ask.Message(after, x.Lines)
		out.Live, out.Resumed = first, first && resumed
		if len(x.Lines) > 0 {
			after = out.Seq
		}
		first = false
		_ = s.Send(out) // a browser that has left ends the context
	})
}

type StartIn struct {
	ID     string            `json:"id"`
	Name   string            `json:"name,omitempty"`
	As     string            `json:"as"` // real or trial
	Inputs map[string]string `json:"inputs,omitempty"`
	// Counts: it stands for a missed one.
	Counts bool `json:"counts,omitempty"`
}

func (i StartIn) Object() core.Object { return core.Object{Kind: "schedule", ID: i.ID, Name: i.Name} }

type StartOut struct {
	Run  string        `json:"run,omitempty"`
	Job  *core.JobInfo `json:"job,omitempty"`
	Look *Look         `json:"look,omitempty"`
}

// Look is the answer of a trial: what would be done, and which steps could
// not be tried (AUT-08-E1).
type Look struct {
	Steps []Step `json:"steps"`
	// Note says how many steps were skipped.
	Note *fault.Fault `json:"note,omitempty"`
	// As is the identity that it would run under.
	As string `json:"as"`
}

type Step struct {
	Name  string   `json:"name"`
	Tried bool     `json:"tried"`
	OK    bool     `json:"ok"`
	Says  []string `json:"says"`
}

type jobIn struct {
	Schedule string `json:"schedule"`
	Run      string `json:"run"`
}

func (m *Module) begins(c *core.Ctx, in StartIn) (StartOut, error) {
	x, s, err := m.present(c, in.ID, run)
	if err != nil {
		return StartOut{}, err
	}
	if in.Name != s.Name { // what was confirmed is not what would run
		return StartOut{}, stale()
	}
	if in.As != "real" && in.As != "trial" {
		return StartOut{}, fault.Invalid("as", "Choose real or trial.")
	}
	if err := s.What.inputs(in.Inputs); err != nil {
		return StartOut{}, err
	}
	c.Note("as", in.As)
	c.Note("owner", s.Owner)
	// The names and not the values: an input can be personal.
	names := []string{}
	for n := range in.Inputs {
		names = append(names, n)
	}
	slices.Sort(names)
	c.Note("inputs", names)
	r := newRun(&s, m.now())
	r.By, r.ByName, r.Counts, r.Inputs = c.Person.ID, c.Person.Name, in.Counts, in.Inputs
	if in.As == "trial" {
		look, err := m.look(c, r)
		return StartOut{Look: look}, err
	}
	if s.Why == WhyTaking {
		return StartOut{}, fault.New(409, "AUT-TAKING", "Its line in the table could not be changed yet.", "Wait a moment.")
	}
	if s.Why == WhyHanded {
		return StartOut{}, fault.New(409, "AUT-HANDED", "Its new owner has not looked at it yet.", "Ask "+m.ownerName(c, s.Owner)+" to check it and to switch it on.")
	}
	if held, _ := m.holds(c, s); held == heldUnknown {
		return StartOut{}, unknownOwner()
	} else if held != "" {
		return StartOut{}, heldFault(held)
	}
	m.mu.Lock()
	running := ""
	if x.live != nil {
		running = x.live.run.ID
	}
	next := x.next
	m.mu.Unlock()
	if running != "" {
		return StartOut{}, runs(running)
	}
	if err := m.begin(c, x, next, nil, []*Run{r}); err != nil {
		return StartOut{}, err
	}
	m.mu.Lock()
	if x.live != nil && x.live.run.ID != r.ID {
		running = x.live.run.ID
	}
	m.mu.Unlock()
	if running != "" {
		return StartOut{}, runs(running)
	}
	c.Note("run", r.ID)
	job, err := m.k.Jobs.Start(c, core.JobSpec{Kind: "automation.run", Title: "Running “" + s.Name + "”", Object: s.object(), CanStop: true, StopEffect: "The work is ended with all programs that it has started. What it has done stays.", Params: jobIn{s.ID, r.ID}}, m.follow)
	if err != nil {
		return StartOut{Run: r.ID}, err
	}
	return StartOut{Run: r.ID, Job: &job}, nil
}

func (m *Module) ownerName(ctx context.Context, id string) string {
	if p, err := m.k.IDs.Person(ctx, id); err == nil {
		return p.Name
	}
	return "its owner"
}

func runs(id string) *fault.Fault {
	return fault.New(409, "AUT-RUNNING", "It is running already.", "Watch the run that is there, or wait for its end.").With("run", id)
}

// follow shows a run that a person started in the list of jobs.
func (m *Module) follow(j *core.Job) (any, error) {
	var in jobIn
	if err := json.Unmarshal(j.Params, &in); err != nil {
		return nil, err
	}
	told := ""
	for {
		m.mu.Lock()
		ch := m.changed
		var l *live
		if x := m.all[in.Schedule]; x != nil && x.live != nil && x.live.run.ID == in.Run {
			l = x.live
		}
		var r Run
		if l != nil {
			r = l.run
			if j.Err() != nil {
				m.halt(l, "person")
			}
		}
		m.mu.Unlock()
		if l == nil {
			x, err := m.runs(context.WithoutCancel(j), `WHERE id=?`, in.Run)
			if err != nil {
				return nil, err
			}
			if len(x) == 0 {
				return nil, fault.NotFound()
			}
			r = x[0]
			if r.over() {
				switch {
				case r.State == Stopped && j.Err() != nil:
					return jobIn{in.Schedule, in.Run}, j.Err()
				case r.Error != nil:
					return jobIn{in.Schedule, in.Run}, r.Error
				}
				return jobIn{in.Schedule, in.Run}, nil
			}
		}
		if s := says(&r); s != told {
			told = s
			j.Step(s)
		}
		if j.Err() != nil {
			select {
			case <-ch:
			case <-time.After(time.Second):
			}
			if m.closing() {
				return nil, j.Err()
			}
			continue
		}
		select {
		case <-ch:
		case <-j.Done():
		case <-time.After(5 * time.Second):
		}
	}
}

func says(r *Run) string {
	switch {
	case r.Waits == "room":
		return "Waiting until other runs are finished"
	case r.Waits == "load":
		return "Waiting until the server is less busy"
	case r.Waits == "overlap":
		return "Waiting for the end of the run before"
	case r.State == Retrying:
		return "Trying again in a moment"
	case len(r.Attempts) > 1:
		return "Running, attempt " + count(len(r.Attempts), "")[:1]
	}
	return "Running"
}

func (m *Module) stop(c *core.Ctx, in OneIn) (struct{}, error) {
	var none struct{}
	r, x, err := m.run(c, in, run)
	if err != nil {
		return none, err
	}
	c.Note("run", r.ID)
	m.mu.Lock()
	defer m.mu.Unlock()
	if x.live != nil && x.live.run.ID == r.ID {
		m.halt(x.live, "person")
		return none, nil
	}
	if i := slices.IndexFunc(x.queue, func(q *Run) bool { return q.ID == r.ID }); i >= 0 {
		q := x.queue[i]
		x.queue = slices.Delete(x.queue, i, i+1)
		m.keepRun(c, *closed(q, Stopped, m.now(), nil))
		m.tell(x, q)
		m.change()
		return none, nil
	}
	return none, fault.New(409, "AUT-OVER", "This run is over already.", "Look at its result.")
}

// look says what a run would do. A command cannot tell it without doing it,
// so it is named as not tried.
func (m *Module) look(c *core.Ctx, r *Run) (*Look, error) {
	d := r.draft
	as, err := m.k.ForPerson(c, r.Owner, "automation.run", "AUT-08")
	if err != nil {
		return nil, heldFault(HeldOwner)
	}
	out := &Look{Steps: []Step{}, As: cmp.Or(as.Person.Account, as.Person.Name)}
	ready := Step{Name: "Surroundings", Tried: true, OK: true, Says: []string{}}
	if held, _ := m.holds(c, Schedule{Draft: *d, Owner: r.Owner}); held != "" {
		ready.OK = false
		ready.Says = append(ready.Says, heldFault(held).Message)
	}
	if d.What.Kind == Nova {
		do := Step{Name: d.What.Command, Says: []string{"NOVA would do this itself. What goes is only known when it runs."}}
		out.Steps = append(out.Steps, ready, do)
		f := fault.Spec("AUT-08-E1")
		f.Message, f.Next = "1 of 2 steps cannot be tried without real effect.", "It was skipped: "+do.Name
		out.Note = f
		return out, nil
	}
	work, err := m.order(as, d, r.Inputs)
	if err != nil {
		ready.OK = false
		ready.Says = append(ready.Says, fault.From(err).Message)
		out.Steps = append(out.Steps, ready)
		return out, nil
	}
	work.Run = "aut-look-look"
	hidden := 0
	if work.Hand != nil {
		hidden = len(work.Hand.Hide)
		work.Hand = nil // nothing is started, so nothing is handed over
	}
	s, err := core.Call[worker.LookOut](as, as.WorkerOf(as.Person.Account), "aut.look", work)
	if err != nil {
		return nil, err
	}
	say := func(ok bool, yes, no string) {
		if ready.OK = ready.OK && ok; !ok {
			yes = no
		}
		ready.Says = append(ready.Says, yes)
	}
	do := Step{Says: []string{}}
	if q := d.What.Request; q != nil {
		do.Name = q.Method + " " + q.URL
		do.Says = append(do.Says, "The request would be sent. What the other side does with it cannot be known before.")
	} else {
		say(s.DirOK, "It would run in "+s.Dir+".", "The folder "+s.Dir+" does not exist, or “"+out.As+"” may not open it.")
		if s.Syntax != "" {
			say(false, "", "The command contains a mistake: "+finder.Text(strings.TrimSpace(s.Syntax)))
		}
		if s.Program != "" {
			say(s.Found != "", "“"+s.Program+"” is "+s.Found+".", "The program “"+s.Program+"” was not found in the folders that are searched: "+searched(work)+".")
		}
		do.Name = finder.Text(short(d.What.Command))
		do.Says = append(do.Says, "The command would be run. It cannot say beforehand what it does.")
	}
	if n := len(work.Env); n > 0 {
		ready.Says = append(ready.Says, count(n, "variable")+" of the schedule would be set.")
	}
	if hidden > 0 {
		ready.Says = append(ready.Says, count(hidden, "secret")+" would be handed over.")
	}
	ready.Says = append(ready.Says, "It would be ended after "+span(d.Limits.Seconds)+".")
	out.Steps = append(out.Steps, ready, do)
	f := fault.Spec("AUT-08-E1")
	f.Message = "1 of 2 steps cannot be tried without real effect."
	f.Next = "It was skipped: " + do.Name
	out.Note = f
	return out, nil
}

func searched(w *worker.Work) string {
	if p := w.Env["PATH"]; p != "" {
		return p
	}
	return "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
}

func short(s string) string {
	s, _, more := strings.Cut(strings.TrimSpace(s), "\n")
	if r := []rune(s); len(r) > 120 {
		s, more = string(r[:120]), true
	}
	if more {
		s += " …"
	}
	return s
}

// Tried is the result of a test run of a draft.
type Tried struct {
	Trial string       `json:"trial"`
	State worker.State `json:"state"`
	Ms    int64        `json:"ms"`
}

type trial struct {
	person, account, name string
}

// try runs a draft once, really, in exactly the surroundings of the later
// schedule (AUT-01). It belongs to the person who tries it.
func (m *Module) try(c *core.Ctx, in SaveIn) (core.JobInfo, error) {
	d := in.Draft
	if d.What.Kind == Nova {
		return core.JobInfo{}, elsewhere()
	}
	if err := d.check(); err != nil {
		return core.JobInfo{}, err
	}
	s := Schedule{Draft: d, Owner: c.Person.ID}
	if d.ID != "" {
		if _, _, err := m.present(c, d.ID, manage); err != nil {
			return core.JobInfo{}, err
		}
	}
	if err := m.allowed(c, &s); err != nil {
		return core.JobInfo{}, err
	}
	c.Note("kind", d.What.Kind)
	id := core.NewID()
	o := Order{ID: id, Draft: d}
	m.mu.Lock()
	m.trials[id] = trial{c.Person.ID, c.Person.Account, o.name(c.Person.ID)}
	m.mu.Unlock()
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "automation.try", Title: "Trying “" + d.Name + "”", Object: s.object(), CanStop: true, StopEffect: "The trial is ended. What it has done stays.", Params: map[string]string{"trial": id}}, func(j *core.Job) (any, error) {
		j.Step("Running it in the surroundings of the schedule")
		out, err := m.RunAs(j.Ctx, o)
		res := Tried{Trial: id, State: out}
		if out.Started != "" && out.Ended != "" {
			res.Ms = core.ParseTime(out.Ended).Sub(core.ParseTime(out.Started)).Milliseconds()
		}
		if err != nil {
			if f := fault.From(explain(&d, out, err)); f != nil && j.Err() == nil {
				return res, f.With("trial", id) // its output can be looked at
			}
			return res, err
		}
		return res, nil
	})
}

// explain is AUT-01-E1 with the usual cause.
func explain(d *Draft, s worker.State, err error) error {
	f := fault.From(err)
	switch f.Code {
	case "AUT-FAILED", "AUT-START", "AUT-WORD", "AUT-07-E1", "AUT-MEMORY":
	default:
		return err
	}
	out := fault.Spec("AUT-01-E1").With("code", s.Code).With("reason", f.Code)
	out.Message, out.Next = "The trial ended with an error: "+lower(f.Message), f.Next
	last := strings.ToLower(strings.Join(s.Last, "\n"))
	where := "your home folder"
	if d.What.Dir != "" {
		where = d.What.Dir
	} else if d.Project != "" {
		where = "the folder of the project"
	}
	switch {
	case f.Code != "AUT-FAILED":
	case strings.Contains(last, "unbound variable") || strings.Contains(last, "parameter not set") || strings.Contains(last, "is not defined") || strings.Contains(last, "keyerror"):
		out.Next = "A variable that your terminal has may be missing here. Add it to the variables."
	case s.Code == 127 || strings.Contains(last, "command not found"):
		out.Message = "The trial ended with an error: a program was not found."
		out.Next = "A schedule searches fewer folders than your terminal. Write the complete path of the program, or set PATH."
	case s.Code == 126:
		out.Message = "The trial ended with an error: a program may not be run."
		out.Next = "Look whether the file is executable."
	case strings.Contains(last, "no such file") || strings.Contains(last, "cannot open") || strings.Contains(last, "enoent"):
		out.Message = "The trial ended with an error: file not found."
		out.Next = "It ran in " + where + ". Your terminal may have been in another folder: choose it, or write complete paths."
	case strings.Contains(last, "not a tty") || strings.Contains(last, "not a terminal") || strings.Contains(last, "stdin"):
		out.Next = "It seems to ask something, and nobody is there to answer. Most programs have a switch for this, such as --yes."
	case strings.Contains(last, "permission denied"):
		out.Next = "Your account may not do this. A schedule has the same rights as you."
	}
	return out
}

func lower(s string) string {
	if s == "" {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}

// cause is the usual reason behind an exit code.
func cause(s worker.State) string {
	switch s.Code {
	case 127:
		return "A program was not found. Write its complete path, or set PATH."
	case 126:
		return "A program may not be run. Look whether the file is executable."
	case 137:
		return "It was ended by force. Look whether memory was short."
	}
	return "Look at the last lines of its output."
}

type TryLogIn struct {
	Trial string `json:"trial"`
	logs.UnitAsk
}

func (m *Module) tryLog(c *core.Ctx, in TryLogIn, s *rpc.Stream) error {
	if err := in.Check(); err != nil {
		return err
	}
	m.mu.Lock()
	t, ok := m.trials[in.Trial]
	m.mu.Unlock()
	if !ok || t.person != c.Person.ID {
		return fault.NotFound()
	}
	// The trial begins in a job, so the log may be asked for first.
	sys := m.k.System(c, "automation.log", "AUT-01")
	for range 100 {
		x, err := core.Call[worker.State](sys, sys.WorkerOf(t.account), "aut.state", worker.RunIn{Run: t.name})
		if err != nil {
			return err
		}
		if x.Known {
			break
		}
		select {
		case <-c.Done():
			return nil
		case <-time.After(100 * time.Millisecond):
		}
	}
	return m.lines(c, t.account, t.name, false, in.UnitAsk, s)
}

func (m *Module) registerRuns() {
	k := m.k
	core.Handle(k, core.Action{Name: "automation.runs", Feature: "AUT-03"}, m.history)
	core.Handle(k, core.Action{Name: "automation.runs.get", Feature: "AUT-03"}, m.one)
	core.Stream(k, core.Action{Name: "automation.log", Feature: "AUT-03"}, m.log)
	core.Stream(k, core.Action{Name: "automation.try.log", Feature: "AUT-01", Risk: core.View}, m.tryLog)
	core.Handle(k, core.Action{Name: "automation.try", Feature: "AUT-01"}, m.try)
	core.Handle(k, core.Action{Name: "automation.run", Feature: "AUT-08"}, m.begins)
	core.Handle(k, core.Action{Name: "automation.stop", Feature: "AUT-08"}, m.stop)
}

func serverZone() string {
	if n := time.Local.String(); n != "Local" && n != "" { //nolint:gosmopolitan // the zone of the server is meant
		return n
	}
	if p, err := filepath.EvalSymlinks("/etc/localtime"); err == nil {
		if _, n, ok := strings.Cut(p, "zoneinfo/"); ok {
			return n
		}
	}
	return "UTC"
}
