// Package git is the GIT module of Core: who may use which repository, under
// which name, and what is recorded about it. The work itself is done by the
// Session Worker (internal/worker/git).
package git

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/run"
	"github.com/nova-desktop/nova/internal/modules/run/follow"
	"github.com/nova-desktop/nova/internal/worker/git"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

const (
	setFetch  = "git.fetch-regularly"
	setBoth   = "git.when-both-sides-changed"
	setSearch = "git.search-for-secrets-before-a-commit"
	setPoints = "git.safety-points"
	long      = 5 * time.Minute
)

var steps = []string{`
CREATE TABLE git_authors (person TEXT PRIMARY KEY, name TEXT NOT NULL, email TEXT NOT NULL) STRICT, WITHOUT ROWID;
CREATE TABLE git_marks (dir TEXT NOT NULL, mark TEXT NOT NULL, person TEXT NOT NULL, at TEXT NOT NULL, PRIMARY KEY (dir, mark)) STRICT, WITHOUT ROWID;
CREATE TABLE git_ways (person TEXT NOT NULL, dir TEXT NOT NULL, on_top INTEGER NOT NULL, PRIMARY KEY (person, dir)) STRICT, WITHOUT ROWID;
`, `
ALTER TABLE git_marks ADD COLUMN reason TEXT NOT NULL DEFAULT '';
ALTER TABLE git_marks ADD COLUMN path TEXT NOT NULL DEFAULT '';
ALTER TABLE git_marks ADD COLUMN kind TEXT NOT NULL DEFAULT '';
CREATE TABLE git_finds (dir TEXT PRIMARY KEY, project TEXT NOT NULL, at TEXT NOT NULL, result TEXT NOT NULL) STRICT, WITHOUT ROWID;
CREATE TABLE git_hosts (
  id TEXT PRIMARY KEY, host TEXT NOT NULL, kind TEXT NOT NULL CHECK (kind IN ('deploy-key','personal-key','token','app')),
  state TEXT NOT NULL CHECK (state IN ('pending','ready','removed')), person TEXT NOT NULL, project TEXT NOT NULL, secret TEXT NOT NULL, spec TEXT NOT NULL
) STRICT, WITHOUT ROWID;
CREATE INDEX git_hosts_host ON git_hosts (host, state);
`}

// Module is offered as "git".
type Module struct {
	k  *core.Kernel
	mu sync.Mutex
	// open are approvals that wait for the page of a code host, by connection.
	open map[string]*approval
}

// ---- inputs and answers ----------------------------------------------------

// Where names a repository by its project or by its folder.
type Where struct {
	Project string      `json:"project,omitempty"`
	Dir     safefs.Name `json:"dir,omitempty"`
}

func (w Where) Object() core.Object {
	if w.Project != "" {
		return core.Object{Kind: "project", ID: w.Project, Project: w.Project}
	}
	return core.Object{Kind: "repository", ID: w.Dir.Wire(), Name: w.Dir.Base().Display()}
}

type DiffIn struct {
	Where
	Path   safefs.Name `json:"path"`
	From   safefs.Name `json:"from,omitempty"`
	Commit string      `json:"commit,omitempty"`
	Spaces bool        `json:"ignoreSpaces,omitempty"`
	Around int         `json:"around,omitempty"`
}

type HistoryIn struct {
	Where
	Search string      `json:"search,omitempty"`
	Skip   int         `json:"skip,omitempty"`
	Limit  int         `json:"limit,omitempty"`
	Author string      `json:"author,omitempty"`
	Since  string      `json:"since,omitempty"` // a day, as 2028-01-31
	Until  string      `json:"until,omitempty"`
	Path   safefs.Name `json:"path,omitempty"`
	Every  bool        `json:"every,omitempty"` // of all branches
}

type CommitIn struct {
	Where
	Commit string `json:"commit"`
}

type RecordIn struct {
	Where
	All     bool       `json:"all,omitempty"`
	Files   []git.Pick `json:"files,omitempty"`
	Message string     `json:"message"`
	Amend   bool       `json:"amend,omitempty"`
	Skip    bool       `json:"skipChecks,omitempty"`
	Large   bool       `json:"large,omitempty"`
	// Harmless are marks of findings that the person has looked at, with the
	// reason that everybody can read.
	Harmless []string `json:"harmless,omitempty"`
	Reason   string   `json:"reason,omitempty"`
}

type DiscardIn struct {
	Where
	Files []git.Pick `json:"files"`
}

type PointIn struct {
	Where
	Point string `json:"point"`
}

type IgnoreIn struct {
	Where
	Path   safefs.Name `json:"path"`
	Folder bool        `json:"folder,omitempty"`
}

type ConnectIn struct {
	Where
	Address string `json:"address"`
}

type SyncIn struct {
	Where
	Access git.Access `json:"access,omitzero"`
}

type ReceiveIn struct {
	SyncIn
	OnTop *bool `json:"onTop,omitempty"` // remembered for this repository
	Aside bool  `json:"aside,omitempty"`
}

type CloneIn struct {
	Address string     `json:"address"`
	Parent  string     `json:"parent,omitempty"`
	Name    string     `json:"name,omitempty"`
	Latest  bool       `json:"latest,omitempty"`
	Access  git.Access `json:"access,omitzero"`
}

func (in CloneIn) Object() core.Object {
	a, err := git.ParseAddress(in.Address)
	if err != nil {
		return core.Object{Kind: "repository"}
	}
	return core.Object{Kind: "repository", ID: a.URL, Name: a.Name}
}

// HistoryOut adds which commits were released, and where they are live.
type HistoryOut struct {
	git.History
	Released map[string]string `json:"released"`
}

type StatusOut struct {
	git.Status
	Dir     safefs.Name `json:"dir"`
	Project string      `json:"project,omitempty"`
	Name    string      `json:"name"`
	OnTop   bool        `json:"onTop"`
	Fetch   int         `json:"fetchMinutes"`
}

type AuthorOut struct {
	git.Author
	Set bool `json:"set"`
}

type place struct {
	ref     git.Ref
	project *run.Project
	object  core.Object
}

// ---- actions ---------------------------------------------------------------

// Register adds the module to Core.
func Register(k *core.Kernel) error {
	err := errors.Join(
		k.Migrate("GIT", steps),
		k.Setting(core.SettingDef{Key: setFetch, Kind: core.Int, Default: 15, Min: 0, Max: 1440, Unit: "minutes", Check: func(v any) error {
			if n, ok := v.(int); ok && n > 0 && n < 5 {
				return fault.Invalid("value", "Choose 0 for never, or at least 5 minutes.")
			}
			return nil
		}}),
		k.Setting(core.SettingDef{Key: setBoth, Kind: core.Choice, Default: "combine", Options: []string{"combine", "on-top"}}),
		k.Setting(core.SettingDef{Key: setSearch, Kind: core.Choice, Default: "known", Options: []string{"warn", "known", "all"}}),
		k.Setting(core.SettingDef{Key: setPoints, Kind: core.Int, Default: 30, Min: 7, Max: 90, Unit: "days"}),
	)
	if err != nil {
		return err
	}
	m := &Module{k: k, open: map[string]*approval{}}
	k.Provide("git", m)
	view := func(name, feature string) core.Action {
		return core.Action{Name: name, Feature: feature, Permission: "git.use", Risk: core.View}
	}
	change := func(name, feature string) core.Action {
		return core.Action{Name: name, Feature: feature, Permission: "git.use", Risk: core.Change, Timeout: long}
	}

	core.Handle(k, view("git.status", "GIT-03"), func(c *core.Ctx, in Where) (StatusOut, error) {
		p, err := m.place(c, in)
		if err != nil {
			return StatusOut{}, err
		}
		s, err := core.Call[git.Status](c, c.Worker(), "git.status", p.ref)
		out := StatusOut{Status: s, Dir: p.ref.Dir, Name: p.object.Name, OnTop: m.onTop(c, p, nil), Fetch: k.Settings.Int(setFetch)}
		if p.project != nil {
			out.Project = p.project.ID
		}
		return out, err
	})
	core.Handle(k, view("git.diff", "GIT-03"), func(c *core.Ctx, in DiffIn) (json.RawMessage, error) {
		p, err := m.place(c, in.Where)
		if err != nil {
			return nil, err
		}
		return core.Call[json.RawMessage](c, c.Worker(), "git.diff", git.DiffIn{Ref: p.ref, Path: in.Path, From: in.From, Commit: in.Commit, Spaces: in.Spaces, Around: in.Around})
	})
	core.Handle(k, view("git.history", "GIT-03"), func(c *core.Ctx, in HistoryIn) (HistoryOut, error) {
		p, err := m.place(c, in.Where)
		if err != nil {
			return HistoryOut{}, err
		}
		h, err := core.Call[git.History](c, c.Worker(), "git.history", git.HistoryIn{Ref: p.ref, Search: in.Search, Skip: in.Skip, Limit: in.Limit, Author: in.Author, Since: in.Since, Until: in.Until, Path: in.Path, Every: in.Every})
		return HistoryOut{h, m.released(c, p, h.Commits)}, err
	})
	core.Handle(k, view("git.commit.files", "GIT-03"), func(c *core.Ctx, in CommitIn) (json.RawMessage, error) {
		p, err := m.place(c, in.Where)
		if err != nil {
			return nil, err
		}
		return core.Call[json.RawMessage](c, c.Worker(), "git.commit-files", git.CommitIn{Ref: p.ref, Commit: in.Commit})
	})

	core.Handle(k, change("git.commit", "GIT-04"), func(c *core.Ctx, in RecordIn) (git.Recorded, error) {
		p, err := m.place(c, in.Where)
		if err != nil {
			return git.Recorded{}, err
		}
		c.Target = p.object
		a, _ := m.Author(c, c.Person.ID)
		w := git.RecordIn{Ref: p.ref, All: in.All, Files: in.Files, Message: in.Message, Author: a, Amend: in.Amend, Skip: in.Skip, Large: in.Large, Strict: k.Settings.String(setSearch), Path: m.bins(c, p)}
		if w.Marks, err = m.marks(c, p.ref.Dir); err != nil {
			return git.Recorded{}, err
		}
		if err := checkMarks(in.Harmless, in.Reason); err != nil {
			return git.Recorded{}, err
		}
		if w.Prints, err = m.prints(c, p); err != nil {
			return git.Recorded{}, err
		}
		w.Marks = append(w.Marks, in.Harmless...)
		out, err := core.Call[git.Recorded](c, c.Worker(), "git.commit", w)
		if err != nil {
			m.stopped(c, p, err)
			return out, err
		}
		if err := m.harmless(c, p, in.Harmless, in.Reason, nil); err != nil {
			return out, err
		}
		c.Note("branch", out.Branch)
		c.Note("commit", out.Commit)
		c.Note("files", out.Files)
		c.Note("amended", in.Amend)
		c.Note("checksSkipped", in.Skip)
		c.Note("markedHarmless", len(in.Harmless))
		follow.Tell(c, "git.committed", c.Target, core.Data{"branch": out.Branch, "commit": out.Short, "description": out.Subject})
		return out, nil
	})
	core.Handle(k, change("git.commit.undo", "GIT-04"), func(c *core.Ctx, in CommitIn) (git.Commit, error) {
		p, err := m.place(c, in.Where)
		if err != nil {
			return git.Commit{}, err
		}
		c.Target = p.object
		c.Note("commit", in.Commit)
		return core.Call[git.Commit](c, c.Worker(), "git.take-back", git.TakeBackIn{Ref: p.ref, Commit: in.Commit})
	})
	core.Handle(k, change("git.discard", "GIT-03"), func(c *core.Ctx, in DiscardIn) (git.Discarded, error) {
		p, err := m.place(c, in.Where)
		if err != nil {
			return git.Discarded{}, err
		}
		c.Target = p.object
		out, err := core.Call[git.Discarded](c, c.Worker(), "git.discard", git.DiscardIn{Ref: p.ref, Files: in.Files, Days: k.Settings.Int(setPoints)})
		c.Note("files", len(in.Files))
		c.Note("point", out.Point)
		return out, err
	})
	core.Handle(k, view("git.points", "GIT-03"), func(c *core.Ctx, in Where) ([]git.Point, error) {
		p, err := m.place(c, in)
		if err != nil {
			return nil, err
		}
		return core.Call[[]git.Point](c, c.Worker(), "git.points", p.ref)
	})
	core.Handle(k, change("git.restore", "GIT-03"), func(c *core.Ctx, in PointIn) (git.Discarded, error) {
		p, err := m.place(c, in.Where)
		if err != nil {
			return git.Discarded{}, err
		}
		c.Target = p.object
		c.Note("point", in.Point)
		return core.Call[git.Discarded](c, c.Worker(), "git.restore", git.PointIn{Ref: p.ref, Point: in.Point})
	})
	core.Handle(k, change("git.ignore", "GIT-03"), func(c *core.Ctx, in IgnoreIn) (struct{}, error) {
		p, err := m.place(c, in.Where)
		if err != nil {
			return struct{}{}, err
		}
		c.Target = p.object
		c.Note("path", in.Path)
		return core.Call[struct{}](c, c.Worker(), "git.ignore", git.IgnoreIn{Ref: p.ref, Path: in.Path, Folder: in.Folder})
	})
	core.Handle(k, change("git.ignore.modes", "GIT-03"), func(c *core.Ctx, in Where) (struct{}, error) {
		p, err := m.place(c, in)
		if err != nil {
			return struct{}{}, err
		}
		c.Target = p.object
		return core.Call[struct{}](c, c.Worker(), "git.ignore-modes", p.ref)
	})

	core.Handle(k, view("git.author", "GIT-04"), func(c *core.Ctx, _ struct{}) (AuthorOut, error) {
		a, ok := m.Author(c, c.Person.ID)
		if !ok {
			a.Name = c.Person.Name
		}
		return AuthorOut{a, ok}, nil
	})
	core.Handle(k, change("git.author.set", "GIT-04"), func(c *core.Ctx, in git.Author) (AuthorOut, error) {
		if err := in.Check(); err != nil {
			return AuthorOut{}, err
		}
		_, err := k.Records.Exec(c, `INSERT INTO git_authors VALUES (?,?,?) ON CONFLICT DO UPDATE SET name=excluded.name, email=excluded.email`, c.Person.ID, in.Name, in.Email)
		return AuthorOut{in, true}, err
	})

	core.Handle(k, view("git.news", "GIT-05"), func(c *core.Ctx, in Where) (git.News, error) {
		p, err := m.place(c, in)
		if err != nil {
			return git.News{}, err
		}
		return core.Call[git.News](c, c.Worker(), "git.news", p.ref)
	})
	fetch := change("git.fetch", "GIT-05")
	fetch.Quiet = true // only looks; it would fill the record every quarter of an hour
	core.Handle(k, fetch, func(c *core.Ctx, in SyncIn) (git.News, error) {
		p, err := m.place(c, in.Where)
		if err != nil {
			return git.News{}, err
		}
		a, err := m.access(c, p, in.Access, false)
		if err != nil {
			return git.News{}, err
		}
		return exchange[git.News](c, "git.fetch", git.SyncIn{Ref: p.ref, Access: a}, nil)
	})
	core.Handle(k, change("git.connect", "GIT-05"), func(c *core.Ctx, in ConnectIn) (git.Address, error) {
		p, err := m.place(c, in.Where)
		if err != nil {
			return git.Address{}, err
		}
		c.Target = p.object
		out, err := core.Call[git.Address](c, c.Worker(), "git.connect", git.RemoteIn{Ref: p.ref, Address: in.Address})
		c.Note("address", out.URL)
		return out, err
	})
	core.Handle(k, change("git.receive", "GIT-05"), func(c *core.Ctx, in ReceiveIn) (core.JobInfo, error) {
		p, err := m.place(c, in.Where)
		if err != nil {
			return core.JobInfo{}, err
		}
		c.Target = p.object
		a, ok := m.Author(c, c.Person.ID)
		if !ok {
			return core.JobInfo{}, fault.Spec("GIT-04-E2")
		}
		acc, err := m.access(c, p, in.Access, false)
		if err != nil {
			return core.JobInfo{}, err
		}
		w := git.ReceiveIn{SyncIn: git.SyncIn{Ref: p.ref, Access: acc}, OnTop: m.onTop(c, p, in.OnTop), Aside: in.Aside, Author: a, Days: k.Settings.Int(setPoints)}
		return k.Jobs.Start(c, m.spec(p, "git.receive", "Receive commits for “%s”", "Nothing changes in the project."), func(j *core.Job) (any, error) {
			out, err := exchange[git.Received](j.Ctx, "git.receive", w, j)
			if err != nil {
				return nil, err
			}
			_ = j.Record("done", core.Data{"branch": out.Branch, "count": out.Count, "point": out.Point})
			if out.Count > 0 {
				follow.Tell(j.Ctx, "git.pulled", p.object, core.Data{"branch": out.Branch, "count": out.Count})
			}
			return out, nil
		})
	})
	core.Handle(k, change("git.send", "GIT-05"), func(c *core.Ctx, in SyncIn) (core.JobInfo, error) {
		p, err := m.place(c, in.Where)
		if err != nil {
			return core.JobInfo{}, err
		}
		c.Target = p.object
		acc, err := m.access(c, p, in.Access, true)
		if err != nil {
			return core.JobInfo{}, err
		}
		w := git.SendIn{SyncIn: git.SyncIn{Ref: p.ref, Access: acc}, Path: m.bins(c, p), Strict: k.Settings.String(setSearch)}
		if w.Marks, err = m.marks(c, p.ref.Dir); err != nil {
			return core.JobInfo{}, err
		}
		if w.Prints, err = m.prints(c, p); err != nil {
			return core.JobInfo{}, err
		}
		return k.Jobs.Start(c, m.spec(p, "git.send", "Send commits of “%s”", "Either all commits arrive at the code host or none."), func(j *core.Job) (any, error) {
			out, err := exchange[git.Sent](j.Ctx, "git.send", w, j)
			if err != nil {
				m.stopped(j.Ctx, p, err)
				return nil, err
			}
			_ = j.Record("done", core.Data{"branch": out.Target, "count": out.Count})
			if out.Count > 0 {
				follow.Tell(j.Ctx, "git.pushed", p.object, core.Data{"branch": out.Target, "count": out.Count})
			}
			return out, nil
		})
	})

	core.Handle(k, view("git.address", "GIT-01"), func(c *core.Ctx, in git.AddressIn) (git.Address, error) { return git.ParseAddress(in.Address) })
	core.Handle(k, change("git.clone", "GIT-01"), func(c *core.Ctx, in CloneIn) (core.JobInfo, error) {
		if _, err := git.ParseAddress(in.Address); err != nil {
			return core.JobInfo{}, err
		}
		if !in.Access.Typed() {
			return core.JobInfo{}, notTyped()
		}
		c.Note("address", in.Object().ID)
		return k.Jobs.Start(c, core.JobSpec{Kind: "git.clone", Title: "Get “" + in.Object().Name + "”", Object: in.Object(), CanStop: true, StopEffect: "Nothing is left behind."}, func(j *core.Job) (any, error) {
			out, err := m.Clone(j, in)
			if err != nil {
				return nil, err
			}
			return out, nil
		})
	})
	core.Handle(k, view("git.host", "GIT-01"), func(c *core.Ctx, in git.HostIn) (git.HostOut, error) {
		return core.Call[git.HostOut](c, c.Worker(), "git.host", git.HostIn{Host: in.Host})
	})
	core.Handle(k, change("git.host.trust", "GIT-01"), func(c *core.Ctx, in git.HostIn) (struct{}, error) {
		c.Note("host", in.Host)
		c.Note("fingerprint", in.Fingerprint)
		return core.Call[struct{}](c, c.Worker(), "git.host-trust", in)
	})
	core.Handle(k, view("git.keys", "GIT-01"), func(c *core.Ctx, _ struct{}) ([]git.PublicKey, error) {
		return core.Call[[]git.PublicKey](c, c.Worker(), "git.keys", struct{}{})
	})
	core.Handle(k, change("git.forget", "GIT-01"), func(c *core.Ctx, _ struct{}) (struct{}, error) {
		return core.Call[struct{}](c, c.Worker(), "git.forget", struct{}{})
	})
	m.registerWork(view, change)
	m.registerPast(view, change)
	m.registerFinds(view, change)
	m.registerHosts(change)
	return nil
}

func (m *Module) spec(p place, kind, title, effect string) core.JobSpec {
	s := core.JobSpec{Kind: kind, Title: fmt.Sprintf(title, p.object.Name), Object: p.object, CanStop: true, StopEffect: effect, Locks: []string{"git:" + p.ref.Dir.Wire()}}
	if p.project != nil {
		s.Locks = append(s.Locks, "project:"+p.project.ID)
	}
	return s
}

// place finds the folder and whether it is trusted. Trust belongs to the
// project and never comes from the browser.
func (m *Module) place(c *core.Ctx, in Where) (place, error) {
	ps, ok := core.Use[run.Projects](m.k, "run.projects")
	if in.Project != "" {
		if !ok {
			return place{}, fault.Unavailable("projects")
		}
		p, err := ps.ProjectOf(c, in.Project, false)
		if err != nil {
			return place{}, err
		}
		return of(p), nil
	}
	if err := in.Dir.CheckPath(); err != nil {
		return place{}, fault.Invalid("dir", "Name a project or a folder.")
	}
	if ok {
		if p, found := ps.ByFolder(c, in.Dir); found {
			return of(p), nil
		}
	}
	return place{ref: git.Ref{Dir: in.Dir}, object: in.Object()}, nil
}

func of(p run.Project) place {
	return place{git.Ref{Dir: p.Dir, Trusted: p.Trusted}, &p, core.Object{Kind: "project", ID: p.ID, Name: p.Name, Project: p.ID}}
}

// bins lets the project's own checks find its runtime.
func (m *Module) bins(c *core.Ctx, p place) []string {
	if r, ok := core.Use[*run.Module](m.k, "run"); ok && p.project != nil && p.project.Trusted {
		return r.Bins(c, *p.project)
	}
	return nil
}

// Author is the name under which a person records changes.
func (m *Module) Author(ctx context.Context, person string) (git.Author, bool) {
	var a git.Author
	err := m.k.DB().QueryRowContext(ctx, `SELECT name, email FROM git_authors WHERE person=?`, person).Scan(&a.Name, &a.Email)
	return a, err == nil
}

func (m *Module) marks(ctx context.Context, dir safefs.Name) ([]string, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT mark FROM git_marks WHERE dir=?`, dir.Wire())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// onTop is the way of combining: chosen now, remembered, or the setting.
func (m *Module) onTop(ctx context.Context, p place, now *bool) bool {
	c, _ := ctx.(*core.Ctx)
	if c == nil || c.Person == nil {
		return false
	}
	if now != nil {
		_, _ = m.k.Records.Exec(ctx, `INSERT INTO git_ways VALUES (?,?,?) ON CONFLICT DO UPDATE SET on_top=excluded.on_top`, c.Person.ID, p.ref.Dir.Wire(), *now)
		return *now
	}
	var on bool
	err := m.k.DB().QueryRowContext(ctx, `SELECT on_top FROM git_ways WHERE person=? AND dir=?`, c.Person.ID, p.ref.Dir.Wire()).Scan(&on)
	if errors.Is(err, sql.ErrNoRows) {
		return m.k.Settings.String(setBoth) == "on-top"
	}
	return on
}

var stepText = map[string]string{"counting": "Counting", "receiving": "Receiving", "resolving": "Putting together", "sending": "Sending", "modules": "Fetching the repositories inside", "checkout": "Writing the files"}

// exchange follows a long operation; j may be nil.
func exchange[Out any](c *core.Ctx, op string, in any, j *core.Job) (out Out, err error) {
	var got *Out
	err = follow.Each(c, c.Worker(), op, in, func(x git.Msg[Out]) {
		if x.Step != nil && j != nil {
			t := stepText[x.Step.Step]
			if x.Step.Text != "" {
				t += ": " + x.Step.Text
			}
			j.Step(t)
			if x.Step.Step == "receiving" || x.Step.Step == "sending" {
				j.Progress(int64(x.Step.Percent), 100, "steps")
			}
		}
		if x.Out != nil {
			got = x.Out
		}
	})
	if err != nil {
		return out, err
	}
	if got == nil {
		return out, errors.New("the worker gave no result")
	}
	return *got, nil
}

// Clone gets a repository inside of a job, also for the PRJ module.
func (m *Module) Clone(j *core.Job, in CloneIn) (git.Cloned, error) {
	if in.Parent == "" {
		in.Parent = "projects"
		if _, ok := m.k.Settings.Def("prj.projects-folder"); ok {
			in.Parent = m.k.Settings.String("prj.projects-folder")
		}
	}
	acc, err := m.accessTo(j.Ctx, "", in.Address, in.Access, false)
	if err != nil {
		return git.Cloned{}, err
	}
	out, err := exchange[git.Cloned](j.Ctx, "git.clone", git.CloneIn{Address: in.Address, Parent: in.Parent, Name: in.Name, Latest: in.Latest, Access: acc}, j)
	if err != nil {
		return out, err
	}
	_ = j.Record("done", core.Data{"address": out.Address.URL, "folder": out.Path})
	follow.Tell(j.Ctx, "git.cloned", core.Object{Kind: "repository", ID: out.Path.Wire(), Name: out.Path.Base().Display()}, core.Data{"host": out.Address.Host, "repository": out.Address.Path, "folder": out.Path})
	return out, nil
}

// Init puts a new folder under version control, with a first commit if the
// person has a name for it.
func (m *Module) Init(c *core.Ctx, dir safefs.Name) (git.Recorded, bool, error) {
	a, ok := m.Author(c, c.Person.ID)
	in := git.InitIn{Dir: dir, Author: a}
	if ok {
		in.Message = "First commit"
	}
	out, err := core.Call[git.Recorded](c, c.Worker(), "git.init", in)
	return out, ok, err
}

// State is what the dialog for deleting has to know.
func (m *Module) State(c *core.Ctx, dir safefs.Name, trusted bool) (git.Status, error) {
	return core.Call[git.Status](c, c.Worker(), "git.status", git.Ref{Dir: dir, Trusted: trusted})
}
