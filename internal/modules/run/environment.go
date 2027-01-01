package run

import (
	"errors"
	"slices"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/run/follow"
	"github.com/nova-desktop/nova/internal/worker/run"
)

// EnvIn makes the environment of a Python project anew.
type EnvIn struct {
	Project string `json:"project"`
	// Place: inside (the project) or central. Empty leaves it as it is.
	Place string `json:"place,omitempty"`
}

func (in EnvIn) Object() core.Object { return ProjectIn{in.Project}.Object() }

// EnvOut tells what was made. Packages is the result of installing the list of
// the project, if it has one that NOVA can install.
type EnvOut struct {
	Env      run.Env      `json:"env"`
	Packages *run.DepsOut `json:"packages,omitempty"`
}

func (m *Module) environments(k *core.Kernel) {
	core.Handle(k, core.Action{Name: "projects.environment.make", Feature: "RUN-04"}, func(c *core.Ctx, in EnvIn) (core.JobInfo, error) {
		p, err := m.project(c, in.Project, true)
		if err != nil {
			return core.JobInfo{}, err
		}
		if in.Place != "" && in.Place != run.Inside && in.Place != run.Central {
			return core.JobInfo{}, fault.Invalid("place", "Choose inside the project or the central folder.")
		}
		if !p.Trusted {
			return core.JobInfo{}, notTrusted()
		}
		n, err := m.Needs(c, p)
		if err != nil {
			return core.JobInfo{}, err
		}
		i := slices.IndexFunc(n.Needs, func(x run.Need) bool { return x.Lang == "python" })
		if i < 0 {
			return core.JobInfo{}, fault.Invalid("project", "This is no project with Python.")
		}
		if n.Needs[i].Use == "" {
			return core.JobInfo{}, Missing(n.Needs[i])
		}
		c.Target = p.object()
		c.Note("place", in.Place)
		return k.Jobs.Start(c, core.JobSpec{Kind: "projects.environment", Title: "Make the environment of “" + p.Name + "” anew", Object: p.object(), CanStop: true, Heavy: true,
			StopEffect: "The earlier environment stays as long as the new one is not ready.", Locks: []string{"project:" + p.ID}}, func(j *core.Job) (any, error) {
			if x := m.choices(j.Ctx, p.ID); in.Place != "" && x.Place != in.Place {
				x.Place = in.Place
				if err := m.choose(j.Ctx, p.ID, x); err != nil {
					return nil, err
				}
			}
			return m.makeEnv(j, p, n, true)
		})
	})
	core.Handle(k, core.Action{Name: "projects.environment.remove", Feature: "RUN-04", Timeout: long}, func(c *core.Ctx, in ProjectIn) (run.RemoveOut, error) {
		p, err := m.project(c, in.Project, true)
		if err != nil {
			return run.RemoveOut{}, err
		}
		c.Target = p.object()
		out, err := core.Call[run.RemoveOut](c, c.Worker(), "run.env-remove", run.DirIn{Dir: p.Dir, Project: p.ID, Place: m.place(c, p.ID)})
		if err == nil {
			c.Note("size", out.Freed)
		}
		return out, err
	})
}

// makeEnv makes the environment and installs the packages of the project.
func (m *Module) makeEnv(j *core.Job, p Project, n run.NeedsOut, fresh bool) (out EnvOut, err error) {
	if slices.ContainsFunc(n.Sets, func(s run.Set) bool { return s.Lang == "python" && s.Works }) {
		o, err := m.InstallDeps(j, p, DepsIn{Project: p.ID, Manager: "pip", fresh: fresh})
		if err != nil {
			return out, err
		}
		out.Packages = &o
		now, err := m.Needs(j.Ctx, p)
		if err == nil && now.Env != nil {
			out.Env = *now.Env
		}
		return out, err
	}
	in := run.DepsIn{Project: p.ID, Dir: p.Dir, Runtime: using(n)["python"], Place: m.place(j.Ctx, p.ID), Fresh: fresh}
	var env *run.Env
	err = follow.Each(j.Ctx, j.Worker(), "run.env-make", in, func(x run.EnvMsg) {
		if x.Step != nil {
			say(j, x.Step)
		}
		if x.Env != nil {
			env = x.Env
		}
	})
	if err == nil && env == nil {
		err = errors.New("the worker gave no result")
	}
	if err != nil {
		return out, err
	}
	out.Env = *env
	follow.Tell(j.Ctx, "project.runtime-changed", p.object(), core.Data{"language": "python", "version": env.Version})
	return out, nil
}

// Environment makes the environment of a Python project that has none or
// whose own one no longer works, before the project is started. Projects with
// a list of packages get it together with them.
func (m *Module) Environment(j *core.Job, p Project, n run.NeedsOut) error {
	e := n.Env
	if e == nil || !p.Trusted || using(n)["python"] == "" || e.Usable() && (e.State == run.EnvOK || e.Yours) {
		return nil
	}
	if slices.ContainsFunc(n.Sets, func(s run.Set) bool { return s.Lang == "python" && s.Works }) {
		return nil
	}
	if e.Yours {
		return fault.Spec("RUN-04-E1").With("path", e.Path)
	}
	_, err := m.makeEnv(j, p, n, false)
	return err
}
