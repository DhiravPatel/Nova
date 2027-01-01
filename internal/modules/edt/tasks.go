package edt

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/prj"
	"github.com/nova-desktop/nova/internal/modules/run"
	"github.com/nova-desktop/nova/internal/modules/run/follow"
	"github.com/nova-desktop/nova/internal/modules/scr"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/edt/tasks"
	"github.com/nova-desktop/nova/internal/worker/edt/trouble"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

type ProjectIn struct {
	Project string `json:"project"`
}

func (in ProjectIn) Object() core.Object {
	return core.Object{Kind: "project", ID: in.Project, Project: in.Project}
}

type TasksOut struct {
	Tasks   []tasks.Task  `json:"tasks"`
	States  []tasks.State `json:"states"`
	Partial bool          `json:"partial,omitempty"`
	Trusted bool          `json:"trusted"`
	// Missing are package managers whose dependencies are not installed.
	Missing []string `json:"missing"`
}

type TaskIn struct {
	Project string `json:"project"`
	Task    string `json:"task"`
	// Anyway starts although dependencies seem to be missing.
	Anyway bool `json:"anyway,omitempty"`
}

func (in TaskIn) Object() core.Object {
	return core.Object{Kind: "project", ID: in.Project, Project: in.Project}
}

type FollowIn struct {
	Project string `json:"project"`
	Task    string `json:"task"`
}

// OwnTask is a task that people have added in NOVA.
type OwnTask struct {
	Project string `json:"project"`
	// Task is empty for a new one.
	Task    string `json:"task,omitempty"`
	Name    string `json:"name"`
	Command string `json:"command"`
	Dir     string `json:"dir,omitempty"`
}

func (in OwnTask) Object() core.Object {
	return core.Object{Kind: "project", ID: in.Project, Project: in.Project}
}

// Finished is the result of a job.
type Finished struct {
	Project string `json:"project"`
	Task    string `json:"task"`
	Name    string `json:"name"`
	Seconds int    `json:"seconds"`
	Code    int    `json:"code"`
	// Server: it goes on and listens on these ports.
	Server bool  `json:"server,omitempty"`
	Ports  []int `json:"ports"`
}

func (m *module) project(c *core.Ctx, id string, write bool) (run.Project, error) {
	l, ok := m.projects()
	if !ok {
		return run.Project{}, fault.NotFound()
	}
	return l.ProjectOf(c, id, write)
}

func (m *module) ownTasks(c *core.Ctx, project string) ([]tasks.Task, error) {
	rows, err := m.k.DB().QueryContext(c, `SELECT id, name, command, dir FROM edt_tasks WHERE project=? ORDER BY name, id`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []tasks.Task{}
	for rows.Next() {
		t := tasks.Task{From: "own"}
		if err := rows.Scan(&t.ID, &t.Name, &t.Command, &t.Dir); err != nil {
			return nil, err
		}
		t.Group = tasks.Group(t.Name)
		t.Server = tasks.Serves(t.Command)
		out = append(out, t)
	}
	return out, rows.Err()
}

func (m *module) tasks(c *core.Ctx, in ProjectIn) (TasksOut, error) {
	out := TasksOut{Tasks: []tasks.Task{}, States: []tasks.State{}, Missing: []string{}}
	p, err := m.project(c, in.Project, false)
	if err != nil {
		return out, err
	}
	out.Trusted = p.Trusted
	own, err := m.ownTasks(c, p.ID)
	if err != nil {
		return out, err
	}
	f, err := core.Call[tasks.FindOut](c, c.Worker(), "task.find", tasks.DirIn{Dir: p.Dir})
	if err != nil {
		return out, err
	}
	out.Tasks, out.Partial = append(own, f.Tasks...), f.Partial
	if out.States, err = core.Call[[]tasks.State](c, c.Worker(), "task.states", tasks.ProjectIn{Project: p.ID}); err != nil {
		return out, err
	}
	out.Missing = m.missing(c, p)
	return out, nil
}

// missing asks which dependencies are not installed.
func (m *module) missing(c *core.Ctx, p run.Project) []string {
	out := []string{}
	r, ok := core.Use[*run.Module](m.k, "run")
	if !ok {
		return out
	}
	n, err := r.Needs(c, p)
	if err != nil {
		return out
	}
	for _, s := range n.Sets {
		if s.State == "missing" {
			out = append(out, s.Manager)
		}
	}
	return out
}

// tool says which package managers a command needs.
func needs(t tasks.Task, missing []string) bool {
	first, _, _ := strings.Cut(strings.TrimSpace(t.Command), " ")
	for _, m := range missing {
		switch m {
		case "npm", "pnpm", "yarn", "bun":
			if slices.Contains([]string{"npm", "pnpm", "yarn", "bun", "npx", "node"}, first) {
				return true
			}
		case "pip", "uv", "poetry":
			if slices.Contains([]string{"python", "python3", "uv", "poetry", "poe", "pytest", "pdm"}, first) {
				return true
			}
		default:
			if first == m {
				return true
			}
		}
	}
	return false
}

func (m *module) taskStart(c *core.Ctx, in TaskIn) (core.JobInfo, error) {
	p, err := m.project(c, in.Project, true)
	if err != nil {
		return core.JobInfo{}, err
	}
	if !p.Trusted {
		return core.JobInfo{}, fault.New(403, "EDT-NOT-TRUSTED", "This project is not trusted, so nothing of it is run.", "Trust it first if you know where it comes from.").With("project", p.ID)
	}
	all, err := m.tasks(c, ProjectIn{p.ID})
	if err != nil {
		return core.JobInfo{}, err
	}
	i := slices.IndexFunc(all.Tasks, func(t tasks.Task) bool { return t.ID == in.Task })
	if i < 0 {
		return core.JobInfo{}, fault.New(404, "EDT-NO-TASK", "This task is no longer in the files of the project.", "Choose one from the list.")
	}
	t := all.Tasks[i]
	if !in.Anyway && needs(t, all.Missing) {
		return core.JobInfo{}, fault.Spec("EDT-18-E1").WithStatus(409).With("project", p.ID).With("managers", all.Missing)
	}
	c.Note("task", t.Name)
	c.Note("command", t.Command)
	st := tasks.StartIn{Ref: tasks.Ref{Project: p.ID, Task: t.ID}, Dir: p.Dir, Sub: t.Dir, Name: t.Name, Command: t.Command, Path: m.bins(c, Place{project: &p})}
	if s, ok := core.Use[prj.ForReleases](m.k, "prj.releases"); ok {
		h, _, gone, err := s.Hand(c, p.ID, scr.Development, []string{"task"}, nil)
		if err != nil {
			return core.JobInfo{}, err
		}
		if len(gone) == 0 {
			st.Hand = h
		}
	}
	o := core.Object{Kind: "project", ID: p.ID, Name: p.Name, Project: p.ID}
	if _, err := core.Call[tasks.State](c, c.Worker(), "task.start", st); err != nil {
		return core.JobInfo{}, err
	}
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "editor.task", Title: "Run “" + t.Name + "” in “" + p.Name + "”", Object: o, CanStop: true, StopEffect: "The task is ended. What it has done so far stays."}, func(j *core.Job) (any, error) {
		return m.taskWatch(j, p, t, o)
	})
}

// taskWatch goes along until the task is over, or until it turns out to be a
// server. Then the task goes on without the job.
func (m *module) taskWatch(j *core.Job, p run.Project, t tasks.Task, o core.Object) (any, error) {
	ref := tasks.Ref{Project: p.ID, Task: t.ID}
	out := Finished{Project: p.ID, Task: t.ID, Name: t.Name, Ports: []int{}}
	began := time.Now()
	ctx, cancel := context.WithCancel(j.Ctx)
	defer cancel()
	c := j.With(ctx)
	var last tasks.State
	problems := 0
	first := ""
	err := follow.Each(c, c.Worker(), "task.follow", tasks.FollowIn{Ref: ref, Dir: p.Dir, Sub: t.Dir, After: 1 << 60}, func(n tasks.News) {
		for _, x := range n.Problems {
			if x.Severity == "error" {
				if problems++; first == "" {
					first = place(x)
				}
			}
		}
		if n.State != nil {
			last = *n.State
			if len(last.Ports) > 0 && last.Running() {
				out.Server, out.Ports = true, last.Ports
				cancel()
			}
		}
	})
	if out.Server {
		j.Step("It serves on port " + ports(out.Ports))
		return out, nil
	}
	if j.Err() != nil { // a person has stopped the job
		stop := j.With(context.WithoutCancel(j.Ctx))
		if s, e := core.Call[tasks.State](stop, stop.Worker(), "task.stop", ref); e == nil {
			last = s
		}
		m.finished(j.Ctx, o, t, time.Since(began), "stopped", 0)
		return nil, j.Err()
	}
	if err != nil {
		return nil, err
	}
	took := time.Since(began)
	if last.EndedAt != nil {
		took = last.EndedAt.Sub(last.StartedAt)
	}
	out.Seconds, out.Code = int(took.Round(time.Second)/time.Second), last.Code
	if last.Reason == "stop" {
		m.finished(j.Ctx, o, t, took, "stopped", problems)
		return out, nil
	}
	if last.Reason != "exit" {
		m.finished(j.Ctx, o, t, took, "failed", problems)
		f := fault.Spec("EDT-18-E2").WithStatus(409).With("task", t.Name).With("seconds", out.Seconds).With("code", last.Code)
		f.Message = "The task \"" + t.Name + "\" failed after " + seconds(out.Seconds) + "."
		switch {
		case last.Reason == "memory":
			f.Next = "It needed more memory than it may have."
		case first != "":
			f.Next = "The first error is in " + first + "."
		default:
			f.Next = "Read its output."
		}
		return nil, f.WithDetail(last.Detail)
	}
	m.finished(j.Ctx, o, t, took, "done", problems)
	return out, nil
}

func (m *module) finished(c *core.Ctx, o core.Object, t tasks.Task, took time.Duration, result string, problems int) {
	follow.Tell(c, "project.task-finished", o, core.Data{"task": t.Name, "id": t.ID, "seconds": int(took.Seconds()), "result": result, "problems": problems})
}

func seconds(n int) string {
	switch {
	case n == 1:
		return "1 second"
	case n >= 120:
		return strconv.Itoa(n/60) + " minutes"
	}
	return strconv.Itoa(n) + " seconds"
}

func place(p trouble.Problem) string { return p.Path + ", line " + strconv.Itoa(p.Line) }

func ports(l []int) string {
	out := make([]string, len(l))
	for i, p := range l {
		out[i] = strconv.Itoa(p)
	}
	return strings.Join(out, ", ")
}

var ownRule = regexp.MustCompile(`^[0-9a-f]{12}$`)

func (m *module) taskSave(c *core.Ctx, in OwnTask) (TasksOut, error) {
	p, err := m.project(c, in.Project, true)
	if err != nil {
		return TasksOut{}, err
	}
	in.Name, in.Command, in.Dir = strings.TrimSpace(in.Name), strings.TrimSpace(in.Command), strings.Trim(strings.TrimSpace(in.Dir), "/")
	switch {
	case in.Name == "" || len(in.Name) > 100 || strings.ContainsAny(in.Name, "\r\n\x00"):
		err = fault.Invalid("name", "Give the task a name of at most 100 characters.")
	case in.Command == "" || len(in.Command) > 4000 || strings.ContainsAny(in.Command, "\r\n\x00"):
		err = fault.Invalid("command", "Write one line with the command.")
	case in.Dir != "" && safefs.Name(in.Dir).CheckRelative() != nil:
		err = fault.Invalid("dir", "The folder of a task lies inside of the project.")
	case in.Task != "" && !ownRule.MatchString(in.Task):
		err = fault.NotFound()
	}
	if err != nil {
		return TasksOut{}, err
	}
	c.Note("task", in.Name)
	ctx := context.WithoutCancel(c)
	if in.Task != "" {
		r, err := m.k.Records.Exec(ctx, `UPDATE edt_tasks SET name=?, command=?, dir=?, at=? WHERE id=? AND project=?`, in.Name, in.Command, in.Dir, core.Now(), in.Task, p.ID)
		if err != nil {
			return TasksOut{}, err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return TasksOut{}, fault.NotFound()
		}
		return m.tasks(c, ProjectIn{p.ID})
	}
	var n int
	if err := m.k.DB().QueryRowContext(c, `SELECT count(*) FROM edt_tasks WHERE project=?`, p.ID).Scan(&n); err != nil {
		return TasksOut{}, err
	}
	if n >= 50 {
		return TasksOut{}, fault.New(409, "EDT-TASKS-MANY", "This project has 50 own tasks already.", "Remove one that is not needed.")
	}
	if _, err := m.k.Records.Exec(ctx, `INSERT INTO edt_tasks(id, project, name, command, dir, person, at) VALUES (?,?,?,?,?,?,?)`, tasks.ID("own", p.ID, core.NewID()), p.ID, in.Name, in.Command, in.Dir, c.Person.ID, core.Now()); err != nil {
		return TasksOut{}, err
	}
	return m.tasks(c, ProjectIn{p.ID})
}

func (m *module) registerTasks() {
	k := m.k
	read := core.Action{Feature: "EDT-18", Permission: "projects.read", Risk: core.View}
	name := func(a core.Action, n string) core.Action { a.Name = n; return a }
	core.Handle(k, name(read, "editor.tasks"), m.tasks)
	core.Handle(k, core.Action{Name: "editor.task.start", Feature: "EDT-18", Permission: "projects.run", Risk: core.Change, Timeout: time.Minute}, m.taskStart)
	core.Handle(k, core.Action{Name: "editor.task.stop", Feature: "EDT-18", Permission: "projects.run", Risk: core.Change, Timeout: time.Minute}, func(c *core.Ctx, in TaskIn) (tasks.State, error) {
		p, err := m.project(c, in.Project, true)
		if err != nil {
			return tasks.State{}, err
		}
		s, err := core.Call[tasks.State](c, c.Worker(), "task.stop", tasks.Ref{Project: p.ID, Task: in.Task})
		if err == nil {
			c.Note("task", s.Name)
		}
		return s, err
	})
	core.Handle(k, core.Action{Name: "editor.task.save", Feature: "EDT-18", Permission: "projects.run", Risk: core.Change}, m.taskSave)
	core.Handle(k, core.Action{Name: "editor.task.remove", Feature: "EDT-18", Permission: "projects.run", Risk: core.Change}, func(c *core.Ctx, in TaskIn) (TasksOut, error) {
		p, err := m.project(c, in.Project, true)
		if err != nil {
			return TasksOut{}, err
		}
		var n string
		if err := m.k.DB().QueryRowContext(c, `SELECT name FROM edt_tasks WHERE id=? AND project=?`, in.Task, p.ID).Scan(&n); err != nil {
			return TasksOut{}, fault.NotFound()
		}
		c.Note("task", n)
		if _, err := m.k.Records.Exec(context.WithoutCancel(c), `DELETE FROM edt_tasks WHERE id=? AND project=?`, in.Task, p.ID); err != nil {
			return TasksOut{}, err
		}
		return m.tasks(c, ProjectIn{p.ID})
	})
	core.Stream(k, name(read, "editor.task.follow"), func(c *core.Ctx, in FollowIn, s *rpc.Stream) error {
		p, err := m.project(c, in.Project, false)
		if err != nil {
			return err
		}
		all, err := m.tasks(c, ProjectIn{p.ID})
		if err != nil {
			return err
		}
		q := tasks.FollowIn{Ref: tasks.Ref{Project: p.ID, Task: in.Task}, Dir: p.Dir}
		for _, t := range all.Tasks {
			if t.ID == in.Task {
				q.Sub = t.Dir
			}
		}
		if c.After != nil {
			q.After = *c.After
		}
		return m.pipe(c, "task.follow", q, s)
	})
	core.Stream(k, name(read, "editor.task.changes"), func(c *core.Ctx, in ProjectIn, s *rpc.Stream) error {
		p, err := m.project(c, in.Project, false)
		if err != nil {
			return err
		}
		return m.pipe(c, "task.changes", tasks.DirIn{Dir: p.Dir}, s)
	})
}
