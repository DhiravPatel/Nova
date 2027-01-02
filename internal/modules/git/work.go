package git

import (
	"maps"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	logs "github.com/nova-desktop/nova/internal/modules/log"
	"github.com/nova-desktop/nova/internal/modules/run"
	"github.com/nova-desktop/nova/internal/modules/run/follow"
	"github.com/nova-desktop/nova/internal/worker/git"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Branches (GIT-06), combining (GIT-07) and changes put aside (GIT-08).

type BranchesIn struct {
	Where
	Search string `json:"search,omitempty"`
	Skip   int    `json:"skip,omitempty"`
}

type SwitchIn struct {
	Where
	Branch  string `json:"branch"`
	New     bool   `json:"new,omitempty"`
	From    string `json:"from,omitempty"`
	Changes string `json:"changes,omitempty"` // aside, take or stop
	Anyway  bool   `json:"anyway,omitempty"`  // although programs run from the folder
}

type RenameIn struct {
	Where
	Branch string `json:"branch"`
	Name   string `json:"name"`
}

type DropIn struct {
	Where
	Branches []string `json:"branches"`
}

type CompareIn struct {
	Where
	Branch string `json:"branch"`
	With   string `json:"with,omitempty"`
}

type CopyIn struct {
	Where
	Branch string `json:"branch"`
	New    bool   `json:"new,omitempty"`
	From   string `json:"from,omitempty"`
}

type DropCopyIn struct {
	Where
	Copy safefs.Name `json:"copy"`
}

type CombineIn struct {
	Where
	Branch  string `json:"branch"`
	How     string `json:"how"`
	Aside   bool   `json:"aside,omitempty"`
	Message string `json:"message,omitempty"`
	Anyway  bool   `json:"anyway,omitempty"`
}

type PathIn struct {
	Where
	Path safefs.Name `json:"path"`
}

type SolveIn struct {
	Where
	Path    safefs.Name  `json:"path"`
	Version string       `json:"version"`
	Take    string       `json:"take,omitempty"`
	Choices []git.Choice `json:"choices,omitempty"`
}

type AsideIn struct {
	Where
	Name string `json:"name,omitempty"`
	New  *bool  `json:"new,omitempty"` // with files that git does not know; yes without a word
}

type EntryIn struct {
	Where
	ID   string      `json:"id"`
	Path safefs.Name `json:"path,omitempty"`
}

type BringIn struct {
	Where
	ID        string        `json:"id"`
	Files     []safefs.Name `json:"files,omitempty"`
	Conflicts bool          `json:"conflicts,omitempty"`
	Keep      bool          `json:"keep,omitempty"`
}

// CombinedOut adds what the project's own check has said.
type CombinedOut struct {
	git.Combined
	// Check: passed, none (the project has no check, or is not trusted) or
	// unknown (it could not run).
	Check string `json:"check,omitempty"`
}

// with is an action that only passes a question on to the worker.
func with[In, W, Out any](m *Module, a core.Action, op string, where func(In) Where, ask func(*core.Ctx, place, In) (W, error), done func(*core.Ctx, place, In, Out)) {
	core.Handle(m.k, a, func(c *core.Ctx, in In) (Out, error) {
		var none Out
		p, err := m.place(c, where(in))
		if err != nil {
			return none, err
		}
		if a.Risk > core.View {
			c.Target = p.object
		}
		w, err := ask(c, p, in)
		if err != nil {
			return none, err
		}
		out, err := core.Call[Out](c, c.Worker(), op, w)
		if err == nil && done != nil {
			done(c, p, in, out)
		}
		return out, err
	})
}

func (m *Module) days() int { return m.k.Settings.Int(setPoints) }

func (m *Module) named(c *core.Ctx) (git.Author, error) {
	a, ok := m.Author(c, c.Person.ID)
	if !ok {
		return a, fault.Spec("GIT-04-E2")
	}
	return a, nil
}

// serves stops a change of all files under the feet of a running program.
func (m *Module) serves(p place, anyway bool) error {
	if anyway || p.project == nil {
		return nil
	}
	o, ok := core.Use[logs.Origin](m.k, "logs.programs")
	if !ok {
		return nil
	}
	names := []string{}
	for _, i := range o.LogItems() {
		if i.Running && i.At.ID == p.project.ID {
			names = append(names, i.Name)
		}
	}
	if len(names) == 0 {
		return nil
	}
	f := fault.Spec("GIT-06-E2").With("programs", names)
	if d, ok := core.Use[interface {
		NamesOf(project, part string) []string
	}](m.k, "dom.names"); ok {
		if l := d.NamesOf(p.project.ID, ""); len(l) > 0 {
			return f.With("addresses", l)
		}
	}
	f.Message = "“" + names[0] + "” is running from this folder."
	return f
}

func (m *Module) registerWork(view, change func(string, string) core.Action) {
	k := m.k
	with(m, view("git.branches", "GIT-06"), "git.branches", func(in BranchesIn) Where { return in.Where }, func(_ *core.Ctx, p place, in BranchesIn) (git.BranchesIn, error) {
		return git.BranchesIn{Ref: p.ref, Search: in.Search, Skip: in.Skip}, nil
	}, (func(*core.Ctx, place, BranchesIn, git.Branches))(nil))
	with(m, view("git.branches.compare", "GIT-06"), "git.branch-compare", func(in CompareIn) Where { return in.Where }, func(_ *core.Ctx, p place, in CompareIn) (git.CompareIn, error) {
		return git.CompareIn{Ref: p.ref, Branch: in.Branch, With: in.With}, nil
	}, (func(*core.Ctx, place, CompareIn, git.Compared))(nil))
	with(m, change("git.branches.switch", "GIT-06"), "git.switch", func(in SwitchIn) Where { return in.Where }, func(c *core.Ctx, p place, in SwitchIn) (git.SwitchIn, error) {
		c.Note("branch", in.Branch)
		c.Note("new", in.New)
		if !slices.Contains([]string{"", "aside", "take", "stop"}, in.Changes) {
			return git.SwitchIn{}, fault.Invalid("changes", "Choose: put aside, take along or cancel.")
		}
		if in.Changes == "" {
			in.Changes = "aside"
		}
		// A new branch from the present state exchanges no file.
		if !in.New || in.From != "" {
			if err := m.serves(p, in.Anyway); err != nil {
				return git.SwitchIn{}, err
			}
		}
		a, _ := m.Author(c, c.Person.ID)
		if a.Name == "" {
			a = git.Author{Name: "NOVA", Email: "nova@localhost.invalid"} // only for the entry that is put aside
		}
		return git.SwitchIn{Ref: p.ref, Branch: in.Branch, New: in.New, From: in.From, Changes: in.Changes, Author: a, Days: m.days(), Path: m.bins(c, p)}, nil
	}, func(c *core.Ctx, p place, _ SwitchIn, out git.Switched) {
		c.Note("former", out.Before)
		c.Note("point", out.Point)
		follow.Tell(c, "git.branch-changed", p.object, core.Data{"former": out.Before, "new": out.Branch})
	})
	with(m, change("git.branches.rename", "GIT-06"), "git.branch-rename", func(in RenameIn) Where { return in.Where }, func(c *core.Ctx, p place, in RenameIn) (git.RenameIn, error) {
		c.Note("former", in.Branch)
		c.Note("new", in.Name)
		return git.RenameIn{Ref: p.ref, Branch: in.Branch, Name: in.Name}, nil
	}, (func(*core.Ctx, place, RenameIn, struct{}))(nil))
	with(m, change("git.branches.remove", "GIT-06"), "git.branch-remove", func(in DropIn) Where { return in.Where }, func(c *core.Ctx, p place, in DropIn) (git.DropIn, error) {
		c.Note("branches", in.Branches)
		return git.DropIn{Ref: p.ref, Branches: in.Branches, Days: m.days()}, nil
	}, func(c *core.Ctx, _ place, _ DropIn, out git.Dropped) { c.Note("points", out.Points) })
	with(m, change("git.copies.create", "GIT-06"), "git.copy", func(in CopyIn) Where { return in.Where }, func(c *core.Ctx, p place, in CopyIn) (git.CopyIn, error) {
		c.Note("branch", in.Branch)
		return git.CopyIn{Ref: p.ref, Branch: in.Branch, New: in.New, From: in.From}, nil
	}, func(c *core.Ctx, _ place, _ CopyIn, out git.CopyOut) { c.Note("folder", out.Dir) })
	with(m, change("git.copies.remove", "GIT-06"), "git.copy-remove", func(in DropCopyIn) Where { return in.Where }, func(c *core.Ctx, p place, in DropCopyIn) (git.DropCopyIn, error) {
		c.Note("folder", in.Copy)
		return git.DropCopyIn{Ref: p.ref, Copy: in.Copy}, nil
	}, (func(*core.Ctx, place, DropCopyIn, struct{}))(nil))

	with(m, view("git.combine.look", "GIT-07"), "git.combine-look", func(in CombineIn) Where { return in.Where }, func(_ *core.Ctx, p place, in CombineIn) (git.CombineIn, error) {
		return git.CombineIn{Ref: p.ref, Branch: in.Branch, How: in.How}, nil
	}, (func(*core.Ctx, place, CombineIn, git.CombineLook))(nil))
	core.Handle(k, change("git.combine", "GIT-07"), func(c *core.Ctx, in CombineIn) (core.JobInfo, error) {
		p, err := m.place(c, in.Where)
		if err != nil {
			return core.JobInfo{}, err
		}
		c.Target = p.object
		c.Note("branch", in.Branch)
		c.Note("how", in.How)
		a, err := m.named(c)
		if err != nil {
			return core.JobInfo{}, err
		}
		if err := m.serves(p, in.Anyway); err != nil {
			return core.JobInfo{}, err
		}
		w := git.CombineIn{Ref: p.ref, Branch: in.Branch, How: in.How, Aside: in.Aside, Message: in.Message, Author: a, Days: m.days(), Path: m.bins(c, p)}
		return m.combining(c, p, "git.combine", "Combine branches of “%s”", w)
	})
	core.Handle(k, change("git.combine.finish", "GIT-07"), func(c *core.Ctx, in Where) (core.JobInfo, error) {
		p, err := m.place(c, in)
		if err != nil {
			return core.JobInfo{}, err
		}
		c.Target = p.object
		a, err := m.named(c)
		if err != nil {
			return core.JobInfo{}, err
		}
		return m.combining(c, p, "git.combine-finish", "Finish combining in “%s”", git.FinishIn{Ref: p.ref, Author: a, Days: m.days(), Path: m.bins(c, p)})
	})
	with(m, change("git.combine.cancel", "GIT-07"), "git.combine-cancel", func(in Where) Where { return in }, func(c *core.Ctx, p place, _ Where) (git.FinishIn, error) {
		a, _ := m.Author(c, c.Person.ID)
		if a.Name == "" {
			a = git.Author{Name: "NOVA", Email: "nova@localhost.invalid"}
		}
		return git.FinishIn{Ref: p.ref, Author: a, Days: m.days()}, nil
	}, func(c *core.Ctx, _ place, _ Where, out git.Cancelled) { c.Note("point", out.Point) })
	with(m, view("git.conflict", "GIT-07"), "git.conflict", func(in PathIn) Where { return in.Where }, func(_ *core.Ctx, p place, in PathIn) (git.ConflictIn, error) {
		return git.ConflictIn{Ref: p.ref, Path: in.Path}, nil
	}, (func(*core.Ctx, place, PathIn, git.Conflict))(nil))
	with(m, change("git.conflict.solve", "GIT-07"), "git.conflict-solve", func(in SolveIn) Where { return in.Where }, func(c *core.Ctx, p place, in SolveIn) (git.SolveIn, error) {
		c.Note("path", in.Path)
		return git.SolveIn{Ref: p.ref, Path: in.Path, Version: in.Version, Take: in.Take, Choices: in.Choices}, nil
	}, (func(*core.Ctx, place, SolveIn, git.Solved))(nil))
	with(m, change("git.conflict.reopen", "GIT-07"), "git.conflict-reopen", func(in PathIn) Where { return in.Where }, func(c *core.Ctx, p place, in PathIn) (git.ConflictIn, error) {
		c.Note("path", in.Path)
		return git.ConflictIn{Ref: p.ref, Path: in.Path}, nil
	}, (func(*core.Ctx, place, PathIn, struct{}))(nil))
	// The list of exact versions is made anew from both sides, and decides the
	// conflict in it.
	core.Handle(k, change("git.conflict.relock", "GIT-07"), func(c *core.Ctx, in PathIn) (core.JobInfo, error) {
		p, err := m.place(c, in.Where)
		if err != nil {
			return core.JobInfo{}, err
		}
		c.Target = p.object
		c.Note("path", in.Path)
		r, ok := core.Use[*run.Module](k, "run")
		if !ok || p.project == nil {
			return core.JobInfo{}, fault.New(409, "GIT-NO-PROJECT", "Only the list of a project can be made anew.", "Add this folder as a project first.")
		}
		if in.Path != "package-lock.json" {
			return core.JobInfo{}, fault.New(409, "RUN-NO-RELOCK", "Only package-lock.json beside package.json can be made anew here.", "Take one of both versions, and install the packages afterwards.")
		}
		return k.Jobs.Start(c, m.spec(p, "git.conflict.relock", "Make the list of versions of “%s” anew", "The conflict stays open."), func(j *core.Job) (any, error) {
			if err := r.Relock(j, *p.project); err != nil {
				return nil, err
			}
			return core.Call[git.Solved](j.Ctx, j.Worker(), "git.conflict-solve", git.SolveIn{Ref: p.ref, Path: in.Path, Take: "hand"})
		})
	})

	with(m, view("git.asides", "GIT-08"), "git.asides", func(in Where) Where { return in }, func(_ *core.Ctx, p place, _ Where) (git.Ref, error) { return p.ref, nil }, (func(*core.Ctx, place, Where, []git.Aside))(nil))
	with(m, view("git.asides.files", "GIT-08"), "git.aside-files", func(in EntryIn) Where { return in.Where }, func(_ *core.Ctx, p place, in EntryIn) (git.EntryIn, error) {
		return git.EntryIn{Ref: p.ref, ID: in.ID}, nil
	}, (func(*core.Ctx, place, EntryIn, []git.File))(nil))
	with(m, view("git.asides.diff", "GIT-08"), "git.aside-diff", func(in EntryIn) Where { return in.Where }, func(_ *core.Ctx, p place, in EntryIn) (git.EntryIn, error) {
		return git.EntryIn{Ref: p.ref, ID: in.ID, Path: in.Path}, nil
	}, (func(*core.Ctx, place, EntryIn, git.Diff))(nil))
	with(m, change("git.asides.put", "GIT-08"), "git.aside", func(in AsideIn) Where { return in.Where }, func(c *core.Ctx, p place, in AsideIn) (git.AsideIn, error) {
		a, err := m.named(c)
		c.Note("name", in.Name)
		return git.AsideIn{Ref: p.ref, Name: in.Name, New: in.New == nil || *in.New, Author: a}, err
	}, func(c *core.Ctx, _ place, _ AsideIn, out git.Aside) { c.Note("files", out.Total) })
	with(m, change("git.asides.bring", "GIT-08"), "git.aside-bring", func(in BringIn) Where { return in.Where }, func(c *core.Ctx, p place, in BringIn) (git.BringIn, error) {
		a, err := m.named(c)
		return git.BringIn{Ref: p.ref, ID: in.ID, Files: in.Files, Conflicts: in.Conflicts, Keep: in.Keep, Author: a, Days: m.days()}, err
	}, func(c *core.Ctx, _ place, _ BringIn, out git.Brought) {
		c.Note("files", out.Files)
		c.Note("point", out.Point)
	})
	with(m, change("git.asides.remove", "GIT-08"), "git.aside-remove", func(in EntryIn) Where { return in.Where }, func(_ *core.Ctx, p place, in EntryIn) (git.EntryIn, error) {
		return git.EntryIn{Ref: p.ref, ID: in.ID, Days: m.days()}, nil
	}, func(c *core.Ctx, _ place, _ EntryIn, out git.Discarded) { c.Note("point", out.Point) })
}

// combining runs a step that may end the combination, and then the project's
// own check.
func (m *Module) combining(c *core.Ctx, p place, op, title string, in any) (core.JobInfo, error) {
	kind := strings.ReplaceAll(op, "combine-", "combine.")
	return m.k.Jobs.Start(c, m.spec(p, kind, title, "The state before stays in a safety copy."), func(j *core.Job) (any, error) {
		got, err := core.Call[git.Combined](j.Ctx, j.Worker(), op, in)
		if err != nil {
			return nil, err
		}
		out := CombinedOut{Combined: got}
		if got.Open > 0 || got.Commit == got.Before {
			_ = j.Record("done", core.Data{"open": got.Open, "point": got.Point})
			return out, nil
		}
		_ = j.Record("done", core.Data{"commit": got.Commit, "solved": got.Solved, "point": got.Point})
		follow.Tell(j.Ctx, "git.merged", p.object, core.Data{"branches": got.Branch, "conflicts": got.Solved})
		if out.Check, err = m.checked(j, p); err != nil {
			return nil, fault.From(err).With("point", got.Point).With("commit", got.Commit)
		}
		return out, nil
	})
}

func (m *Module) checked(j *core.Job, p place) (string, error) {
	r, ok := core.Use[*run.Module](m.k, "run")
	if !ok || p.project == nil || !p.project.Trusted {
		return "none", nil
	}
	j.Step("Running the project's own check")
	x, err := r.Check(j, *p.project)
	switch {
	case err != nil && j.Err() != nil:
		return "", err
	case err != nil:
		m.k.Log.Info("the check after combining could not run", "err", err)
		return "unknown", nil
	case x.None:
		return "none", nil
	case !x.OK:
		return "", fault.Spec("GIT-07-E2").With("command", x.Command).WithDetail(x.Output)
	}
	return "passed", nil
}

// released tells which commits were released. DEP offers them.
func (m *Module) released(c *core.Ctx, p place, l []git.Commit) map[string]string {
	out := map[string]string{}
	d, ok := core.Use[interface {
		Released(project string) map[string]string
	}](m.k, "git.released")
	if !ok || p.project == nil || !c.MayIn("projects.read", p.project.ID) {
		return out
	}
	all := d.Released(p.project.ID)
	for _, x := range l {
		if v, ok := all[x.ID]; ok {
			out[x.ID] = v
		}
	}
	return out
}

// BranchWith puts prepared files on a new branch (RUN-08). The working folder
// stays as it is.
func (m *Module) BranchWith(c *core.Ctx, dir safefs.Name, trusted bool, branch, message string, files map[string]string) (git.BranchMade, error) {
	a, err := m.named(c)
	if err != nil {
		return git.BranchMade{}, err
	}
	in := git.BranchWithIn{Ref: git.Ref{Dir: dir, Trusted: trusted}, Branch: branch, Message: message, Author: a}
	for _, n := range slices.Sorted(maps.Keys(files)) {
		in.Files = append(in.Files, git.FileText{Path: safefs.Name(n), Text: files[n]})
	}
	return core.Call[git.BranchMade](c, c.Worker(), "git.branch-with", in)
}
