package run

import (
	"fmt"
	"path"
	"slices"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/run/follow"
	"github.com/nova-desktop/nova/internal/worker/git"
	"github.com/nova-desktop/nova/internal/worker/run"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// BranchIn names one entry of the list of weaknesses.
type BranchIn struct {
	Project  string `json:"project"`
	Weakness string `json:"weakness"`
	Package  string `json:"package"`
	Version  string `json:"version"`
	File     string `json:"file"`
}

func (in BranchIn) Object() core.Object { return ProjectIn{in.Project}.Object() }

// BranchOut is the branch with the upgrade. The working folder is unchanged.
type BranchOut struct {
	git.BranchMade
	Changes []run.Change `json:"changes"`
	Parents []string     `json:"parents"`
}

// Brancher is offered by the GIT module as "git".
type Brancher interface {
	BranchWith(c *core.Ctx, dir safefs.Name, trusted bool, branch, message string, files map[string]string) (git.BranchMade, error)
}

func (m *Module) upgrades(k *core.Kernel) {
	core.Handle(k, core.Action{Name: "projects.weaknesses.branch", Feature: "RUN-08", Permission: "projects.edit", Risk: core.Change}, func(c *core.Ctx, in BranchIn) (core.JobInfo, error) {
		ps, err := m.projects()
		if err != nil {
			return core.JobInfo{}, err
		}
		p, err := ps.ProjectOf(c, in.Project, true)
		if err != nil {
			return core.JobInfo{}, err
		}
		c.Target = p.object()
		if !c.MayIn("git.use", p.ID) {
			return core.JobInfo{}, fault.Forbidden("git.use")
		}
		if !p.Trusted {
			return core.JobInfo{}, notTrusted()
		}
		g, ok := core.Use[Brancher](k, "git")
		if !ok {
			return core.JobInfo{}, fault.Unavailable("git")
		}
		// What to upgrade comes from the last result and not from the wish.
		r, err := m.report(c, p)
		if err != nil {
			return core.JobInfo{}, err
		}
		l := slices.Concat(r.List, r.DevList)
		i := slices.IndexFunc(l, func(w Weakness) bool {
			return w.ID == in.Weakness && w.Name == in.Package && w.Version == in.Version && w.File == in.File
		})
		if i < 0 {
			return core.JobInfo{}, fault.NotFound()
		}
		w := l[i]
		if !w.Branch {
			return core.JobInfo{}, fault.New(409, "RUN-NO-MANAGER", "NOVA can prepare upgrades for npm and pip only, and only if a corrected version exists.", "Update the package in a terminal of the project.")
		}
		n, err := m.Needs(c, p)
		if err != nil {
			return core.JobInfo{}, err
		}
		sub := path.Dir(w.File)
		up := run.UpgradeIn{Project: p.ID, Dir: p.Dir, Manager: w.Manager, Runtime: using(n)["node"], StoreMB: m.storeMB(), Package: w.Name, From: w.Version, To: w.To, Direct: w.Direct, Through: w.Through}
		if sub != "." {
			up.Dir = p.Dir.Join(safefs.Name(sub))
		}
		c.Note("weakness", w.ID)
		c.Note("package", w.Name)
		c.Note("version", w.To)
		return k.Jobs.Start(c, core.JobSpec{Kind: "projects.weaknesses.branch", Title: fmt.Sprintf("Prepare %s %s for “%s”", w.Name, w.To, p.Name), Object: p.object(), CanStop: true,
			StopEffect: "No branch is made.", Locks: []string{"git:" + p.Dir.Wire()}}, func(j *core.Job) (any, error) {
			j.Step("Working out the smallest change")
			u, err := core.Call[run.UpgradeOut](j.Ctx, j.Worker(), "run.weak-upgrade", up)
			if err != nil {
				return nil, err
			}
			files := map[string]string{}
			for _, f := range u.Files {
				files[path.Join(sub, string(f.Path))] = f.Text
			}
			name := "nova/upgrade-" + git.Plain(w.Name) + "-" + git.Plain(w.To)
			made, err := g.BranchWith(j.Ctx, p.Dir, p.Trusted, name, fmt.Sprintf("Upgrade %s from %s to %s\n\nCorrects %s: %s", w.Name, w.Version, w.To, w.ID, w.Title), files)
			if err != nil {
				return nil, err
			}
			_ = j.Record("done", core.Data{"branch": made.Branch, "commit": made.Commit})
			follow.Tell(j.Ctx, "git.committed", p.object(), core.Data{"branch": made.Branch, "commit": made.Commit[:min(8, len(made.Commit))], "description": "Upgrade " + w.Name})
			return BranchOut{made, u.Changes, u.Parents}, nil
		})
	})
}
