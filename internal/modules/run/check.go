package run

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/run/follow"
	"github.com/nova-desktop/nova/internal/worker/run"
)

// CheckOut is the result of a project's own check.
type CheckOut = run.CheckOut

func notTrusted() error {
	return fault.New(409, "PRJ-NOT-TRUSTED", "This runs code of the project, and it is not trusted yet.", "Look at it, then trust the project if you know where it comes from.")
}

// using are the versions that a project gets, by language.
func using(n run.NeedsOut) map[string]string {
	out := map[string]string{}
	for _, x := range n.Needs {
		if x.Use != "" {
			out[x.Lang] = x.Use
		}
	}
	return out
}

// Check runs the project's own check inside of a job: the script "check" or
// "test" of package.json, or pytest. None says that there is none; that is no
// error. The output may hold what the program of the person printed, so it is
// given to this person and never recorded.
func (m *Module) Check(j *core.Job, p Project) (CheckOut, error) {
	if !p.Trusted {
		return CheckOut{}, notTrusted()
	}
	n, err := m.Needs(j.Ctx, p)
	if err != nil {
		return CheckOut{}, err
	}
	return m.checkIn(j, run.CheckIn{Project: p.ID, Dir: p.Dir, Use: using(n), Place: m.place(j.Ctx, p.ID)})
}

func (m *Module) checkIn(j *core.Job, in run.CheckIn) (CheckOut, error) {
	var out *CheckOut
	err := follow.Each(j.Ctx, j.Worker(), "run.check", in, func(x run.CheckMsg) {
		if x.Step != nil {
			say(j, x.Step)
		}
		if x.Out != nil {
			out = x.Out
		}
	})
	if err == nil && out == nil {
		err = errors.New("the worker gave no result")
	}
	if err != nil {
		return CheckOut{}, err
	}
	return *out, nil
}

// Relock writes package-lock.json anew from package.json and the present lock
// file, also when that one holds the marks of a conflict. Other package
// managers get a clear answer.
func (m *Module) Relock(j *core.Job, p Project) error {
	if !p.Trusted {
		return notTrusted()
	}
	n, err := m.Needs(j.Ctx, p)
	if err != nil {
		return err
	}
	in := run.DepsIn{Project: p.ID, Dir: p.Dir, Runtime: using(n)["node"], StoreMB: m.storeMB()}
	for _, s := range n.Sets {
		if s.Lang == "node" {
			in.Manager = s.Manager
		}
	}
	if in.Manager == "" {
		return fault.New(409, "RUN-NO-RELOCK", "This project has no lock file of npm.", "")
	}
	if in.Manager == "npm" && in.Runtime == "" {
		for _, x := range n.Needs {
			if x.Lang == "node" {
				return Missing(x)
			}
		}
	}
	return follow.Each(j.Ctx, j.Worker(), "run.relock", in, func(x run.DepsMsg) {
		if x.Step != nil {
			say(j, x.Step)
		}
	})
}

func (m *Module) storeMB() int64 { return int64(m.k.Settings.Int(setStore)) << 10 }

// ---- What is remembered for a project ----------------------------------------

// choices are the settings of this module for one project. Empty or zero means
// that the setting of the server counts.
type choices struct {
	Place string `json:"place,omitempty"` // of the environment for Python
	Warn  int    `json:"warn,omitempty"`  // days before the end of support
	Level string `json:"level,omitempty"` // weaknesses from this severity on
	Dev   string `json:"dev,omitempty"`   // development tools: apart, yes, no
}

func (m *Module) choices(ctx context.Context, project string) (c choices) {
	var b string
	if m.k.DB().QueryRowContext(ctx, `SELECT value FROM run_projects WHERE project=?`, project).Scan(&b) == nil {
		_ = json.Unmarshal([]byte(b), &c)
	}
	return c
}

func (m *Module) choose(ctx context.Context, project string, c choices) error {
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	_, err = m.k.Records.Exec(ctx, `INSERT INTO run_projects VALUES (?,?) ON CONFLICT DO UPDATE SET value=excluded.value`, project, string(b))
	return err
}

func (m *Module) place(ctx context.Context, project string) string {
	if p := m.choices(ctx, project).Place; p != "" {
		return p
	}
	return run.Inside
}
