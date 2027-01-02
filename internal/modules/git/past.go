package git

import (
	"slices"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/run/follow"
	"github.com/nova-desktop/nova/internal/worker/git"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// History and origin of lines (GIT-09), undoing (GIT-10) and the list of files
// that stay out (GIT-16).

type OriginIn struct {
	Where
	Path   safefs.Name `json:"path"`
	Commit string      `json:"commit,omitempty"`
	From   int         `json:"from,omitempty"`
	To     int         `json:"to,omitempty"`
	All    bool        `json:"all,omitempty"`
}

type SkipIn struct {
	Where
	Commit string `json:"commit"`
	Off    bool   `json:"off,omitempty"`
}

type ThenIn struct {
	Where
	Path   safefs.Name `json:"path"`
	Commit string      `json:"commit"`
}

type UndoIn struct {
	Where
	What    string      `json:"what"`
	Commit  string      `json:"commit,omitempty"`
	Path    safefs.Name `json:"path,omitempty"`
	Message string      `json:"message,omitempty"`
}

type IgnoreLookIn struct {
	Where
	Entries []string `json:"entries,omitempty"`
}

type IgnoreSetIn struct {
	Where
	Add      []string `json:"add,omitempty"`
	Remove   []string `json:"remove,omitempty"`
	Mine     bool     `json:"mine,omitempty"`
	Recorded string   `json:"recorded,omitempty"`
	Anyway   bool     `json:"anyway,omitempty"`
}

func (in UndoIn) check() error {
	if !slices.Contains([]string{"last", "commit", "file", "since"}, in.What) {
		return fault.Invalid("what", "Choose: the last commit, one commit, one file, or everything since a point.")
	}
	return nil
}

func (m *Module) registerPast(view, change func(string, string) core.Action) {
	k := m.k
	core.Handle(k, change("git.init", "GIT-01"), func(c *core.Ctx, in Where) (git.Recorded, error) {
		p, err := m.place(c, in)
		if err != nil {
			return git.Recorded{}, err
		}
		c.Target = p.object
		out, _, err := m.Init(c, p.ref.Dir)
		return out, err
	})
	with(m, view("git.origin", "GIT-09"), "git.origin", func(in OriginIn) Where { return in.Where }, func(_ *core.Ctx, p place, in OriginIn) (git.OriginIn, error) {
		return git.OriginIn{Ref: p.ref, Path: in.Path, Commit: in.Commit, From: in.From, To: in.To, All: in.All}, nil
	}, (func(*core.Ctx, place, OriginIn, git.Origins))(nil))
	with(m, view("git.file.then", "GIT-09"), "git.file-then", func(in ThenIn) Where { return in.Where }, func(_ *core.Ctx, p place, in ThenIn) (git.ThenIn, error) {
		return git.ThenIn{Ref: p.ref, Path: in.Path, Commit: in.Commit}, nil
	}, (func(*core.Ctx, place, ThenIn, git.Then))(nil))
	with(m, change("git.origin.skip", "GIT-09"), "git.origin-skip", func(in SkipIn) Where { return in.Where }, func(c *core.Ctx, p place, in SkipIn) (git.SkipIn, error) {
		c.Note("commit", in.Commit)
		c.Note("skipped", !in.Off)
		return git.SkipIn{Ref: p.ref, Commit: in.Commit, Off: in.Off}, nil
	}, (func(*core.Ctx, place, SkipIn, struct{}))(nil))
	core.Handle(k, change("git.deepen", "GIT-09"), func(c *core.Ctx, in SyncIn) (core.JobInfo, error) {
		p, err := m.place(c, in.Where)
		if err != nil {
			return core.JobInfo{}, err
		}
		c.Target = p.object
		a, err := m.access(c, p, in.Access, false)
		if err != nil {
			return core.JobInfo{}, err
		}
		return k.Jobs.Start(c, m.spec(p, "git.deepen", "Get the older history of “%s”", "Nothing changes in the project."), func(j *core.Job) (any, error) {
			return exchange[git.News](j.Ctx, "git.deepen", git.SyncIn{Ref: p.ref, Access: a}, j)
		})
	})

	with(m, view("git.undo.look", "GIT-10"), "git.undo-look", func(in UndoIn) Where { return in.Where }, func(_ *core.Ctx, p place, in UndoIn) (git.UndoIn, error) {
		return git.UndoIn{Ref: p.ref, What: in.What, Commit: in.Commit, Path: in.Path}, in.check()
	}, (func(*core.Ctx, place, UndoIn, git.UndoLook))(nil))
	with(m, view("git.formers", "GIT-10"), "git.formers", func(in Where) Where { return in }, func(_ *core.Ctx, p place, _ Where) (git.Ref, error) { return p.ref, nil }, (func(*core.Ctx, place, Where, []git.Former))(nil))
	with(m, change("git.undo", "GIT-10"), "git.undo", func(in UndoIn) Where { return in.Where }, func(c *core.Ctx, p place, in UndoIn) (git.UndoIn, error) {
		if err := in.check(); err != nil {
			return git.UndoIn{}, err
		}
		c.Note("action", in.What)
		c.Note("commit", in.Commit)
		if in.Path != "" {
			c.Note("path", in.Path)
		}
		a, err := m.named(c)
		if err != nil {
			return git.UndoIn{}, err
		}
		return git.UndoIn{Ref: p.ref, What: in.What, Commit: in.Commit, Path: in.Path, Message: in.Message, Author: a, Days: m.days(), Bins: m.bins(c, p)}, nil
	}, func(c *core.Ctx, p place, in UndoIn, out git.Undone) {
		c.Note("point", out.Point)
		follow.Tell(c, "git.restored", p.object, core.Data{"action": in.What, "point": out.Point})
	})

	with(m, view("git.ignore.look", "GIT-16"), "git.ignore-look", func(in IgnoreLookIn) Where { return in.Where }, func(_ *core.Ctx, p place, in IgnoreLookIn) (git.IgnoreLookIn, error) {
		return git.IgnoreLookIn{Ref: p.ref, Entries: in.Entries}, nil
	}, (func(*core.Ctx, place, IgnoreLookIn, git.IgnoreLook))(nil))
	with(m, view("git.ignore.why", "GIT-16"), "git.ignore-why", func(in PathIn) Where { return in.Where }, func(_ *core.Ctx, p place, in PathIn) (git.ConflictIn, error) {
		return git.ConflictIn{Ref: p.ref, Path: in.Path}, nil
	}, (func(*core.Ctx, place, PathIn, git.Why))(nil))
	with(m, change("git.ignore.set", "GIT-16"), "git.ignore-set", func(in IgnoreSetIn) Where { return in.Where }, func(c *core.Ctx, p place, in IgnoreSetIn) (git.IgnoreSetIn, error) {
		if in.Recorded != "" && in.Recorded != "leave" && in.Recorded != "remove" {
			return git.IgnoreSetIn{}, fault.Invalid("recorded", "Choose: leave, or remove from version control.")
		}
		c.Note("added", in.Add)
		c.Note("removed", in.Remove)
		c.Note("personal", in.Mine)
		return git.IgnoreSetIn{Ref: p.ref, Add: in.Add, Remove: in.Remove, Mine: in.Mine, Recorded: in.Recorded, Anyway: in.Anyway}, nil
	}, func(c *core.Ctx, _ place, _ IgnoreSetIn, out git.IgnoreSet) { c.Note("files", out.Dropped) })
}
