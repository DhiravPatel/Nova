package trm

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/redact"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/seal"
	"github.com/nova-desktop/nova/internal/worker/safefs"
	"github.com/nova-desktop/nova/internal/worker/trm"
)

// Saved output: previews, files, links to what stands in it, and parts for
// colleagues (TRM-04, TRM-05, TRM-07).

const (
	shareMost  = 512 << 10
	sharesMost = 200
)

type PathsIn struct {
	Folder  safefs.Name `json:"folder"`
	Paths   []string    `json:"paths"`
	Commits []string    `json:"commits,omitempty"`
	// Container: the output comes from inside of one.
	Container string `json:"container,omitempty"`
}

type CoverIn struct {
	Text string `json:"text"`
}

type CoverOut struct {
	Text string `json:"text"`
	// Covered counts the lines in which something was hidden.
	Covered int `json:"covered"`
}

type ShareIn struct {
	Title   string `json:"title"`
	Text    string `json:"text"`
	Hours   int    `json:"hours"`
	Project string `json:"project,omitempty"` // only for people of this project
}

// Object is in the audit log, so a title says nothing that looks like a secret.
func (in ShareIn) Object() core.Object {
	return core.Object{Kind: "output", Name: net.Text(in.Title), Project: in.Project}
}

type Share struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Project string `json:"project,omitempty"`
	By      string `json:"by"`
	Mine    bool   `json:"mine"`
	MadeAt  string `json:"madeAt"`
	Until   string `json:"until"`
	Text    string `json:"text,omitempty"`
}

func (m *module) registerOutput() {
	k := m.k
	core.Handle(k, core.Action{Name: "terminal.preview", Feature: "TRM-04"}, func(c *core.Ctx, in IDIn) (trm.TailOut, error) {
		if err := m.mayTouch(c, in.ID); err != nil {
			return trm.TailOut{Lines: []string{}}, err
		}
		return core.Call[trm.TailOut](c, c.Worker(), "term.tail", trm.TailIn{ID: in.ID, Lines: 12})
	})
	core.Handle(k, core.Action{Name: "terminal.save", Feature: "TRM-05", Risk: core.Change}, m.save)
	core.Stream(k, core.Action{Name: "terminal.output", Feature: "TRM-05"}, func(c *core.Ctx, in trm.OutputIn, s *rpc.Stream) error {
		o, _, err := m.view(c, in.ID)
		if err != nil {
			return err
		}
		defer o.over()
		call, err := core.Open(o.c, o.c.Worker(), "term.output", in)
		if err != nil {
			return err
		}
		return core.Pipe(call, s)
	})
	core.Handle(k, core.Action{Name: "terminal.cover", Feature: "TRM-05"}, func(_ *core.Ctx, in CoverIn) (CoverOut, error) { return cover(in.Text) })
	core.Handle(k, core.Action{Name: "terminal.share", Feature: "TRM-05", Risk: core.Change}, m.share)
	core.Handle(k, core.Action{Name: "terminal.shared", Feature: "TRM-05"}, m.shared)
	core.Handle(k, core.Action{Name: "terminal.shares", Feature: "TRM-05"}, m.shares)
	core.Handle(k, core.Action{Name: "terminal.unshare", Feature: "TRM-05", Risk: core.Change}, m.unshare)
	core.Handle(k, core.Action{Name: "terminal.paths", Feature: "TRM-07"}, m.paths)
	k.Every(time.Hour, func(ctx context.Context) {
		_, _ = k.Records.Exec(ctx, `DELETE FROM trm_shares WHERE until < ?`, core.Now())
	})
}

func (m *module) save(c *core.Ctx, in trm.SaveIn) (trm.SaveOut, error) {
	if err := m.mayTouch(c, in.ID); err != nil {
		return trm.SaveOut{}, err
	}
	o, err := core.Call[trm.SaveOut](c, c.Worker(), "term.save", in)
	if err != nil {
		return o, err
	}
	c.Note("path", o.Path.Display())
	c.Note("size", o.Size)
	m.k.EmitTo(c.Person.ID, "file.created", core.Object{Kind: "file", ID: o.Path.Wire(), Name: o.Path.Base().Display()},
		core.Data{"path": o.Path.Wire(), "kind": "file", "by": c.Person.Name})
	return o, nil
}

var net = redact.New(nil)

// cover hides likely secrets before anybody else sees a part of the output.
func cover(text string) (CoverOut, error) {
	if text == "" || len(text) > shareMost || !utf8.ValidString(text) {
		return CoverOut{}, fault.Invalid("text", "Choose a part of up to 512 KB.")
	}
	out := CoverOut{Text: net.Text(text)}
	was, now := strings.Split(text, "\n"), strings.Split(out.Text, "\n")
	for i := range max(len(was), len(now)) {
		if i >= len(was) || i >= len(now) || was[i] != now[i] {
			out.Covered++
		}
	}
	return out, nil
}

func (m *module) shareBox() (*seal.Box, error) {
	return seal.Load(m.k.Dirs.MasterKey(), "trm.share")
}

// share covers again what the browser has shown, so that nobody can leave it
// out by accident.
func (m *module) share(c *core.Ctx, in ShareIn) (Share, error) {
	if strings.TrimSpace(in.Title) == "" {
		return Share{}, fault.Invalid("title", "Give this part a title.")
	}
	if err := checkName(in.Title); err != nil {
		return Share{}, fault.Invalid("title", "Use up to 60 visible characters.")
	}
	if net.Text(in.Title) != in.Title {
		return Share{}, fault.Invalid("title", "This looks like a secret. Choose another title.")
	}
	if in.Hours < 1 || in.Hours > 30*24 {
		return Share{}, fault.Invalid("hours", "Choose from one hour to 30 days.")
	}
	if in.Project != "" && !c.MayAt("terminal.use", core.Object{Kind: "project", ID: in.Project, Project: in.Project}) {
		return Share{}, fault.NotFound()
	}
	t, err := cover(in.Text)
	if err != nil {
		return Share{}, err
	}
	box, err := m.shareBox()
	if err != nil {
		return Share{}, err
	}
	s := Share{ID: core.NewID(), Title: in.Title, Project: in.Project, By: c.Person.Name, Mine: true, MadeAt: core.Now(), Until: core.FormatTime(time.Now().Add(time.Duration(in.Hours) * time.Hour))}
	c.Note("until", s.Until)
	return s, m.k.Tx(c, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRow(`SELECT count(*) FROM trm_shares WHERE person=?`, c.Person.ID).Scan(&n); err != nil {
			return err
		}
		if n >= sharesMost {
			return fault.New(409, "TRM-SHARES", "You have shared 200 parts of output, which is the limit.", "Take one back that nobody needs any more.")
		}
		_, err := tx.Exec(`INSERT INTO trm_shares VALUES (?,?,?,?,?,?,?)`, s.ID, c.Person.ID, s.Title, s.Project, box.Seal([]byte(t.Text), s.ID), s.MadeAt, s.Until)
		return err
	})
}

func (m *module) shared(c *core.Ctx, in IDIn) (Share, error) {
	s := Share{ID: in.ID}
	var person string
	var sealed []byte
	err := m.k.DB().QueryRowContext(c, `SELECT person,title,project,sealed,made_at,until FROM trm_shares WHERE id=? AND until>?`, in.ID, core.Now()).
		Scan(&person, &s.Title, &s.Project, &sealed, &s.MadeAt, &s.Until)
	if errors.Is(err, sql.ErrNoRows) {
		return s, fault.New(404, "TRM-SHARE-GONE", "This part of an output is no longer shared.", "Ask the person who sent the link.")
	}
	if err != nil {
		return s, err
	}
	s.Mine = person == c.Person.ID
	if !s.Mine && s.Project != "" && !c.Sees(core.Object{Kind: "project", ID: s.Project, Project: s.Project}) {
		return Share{}, fault.New(404, "TRM-SHARE-GONE", "This part of an output is no longer shared.", "Ask the person who sent the link.")
	}
	if p, err := m.k.IDs.Person(c, person); err == nil {
		s.By = p.Name
	}
	box, err := m.shareBox()
	if err != nil {
		return s, err
	}
	t, err := box.Open(sealed, s.ID)
	s.Text = string(t)
	return s, err
}

func (m *module) shares(c *core.Ctx, _ struct{}) ([]Share, error) {
	rows, err := m.k.DB().QueryContext(c, `SELECT id,title,project,made_at,until FROM trm_shares WHERE person=? AND until>? ORDER BY made_at DESC`, c.Person.ID, core.Now())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Share{}
	for rows.Next() {
		s := Share{By: c.Person.Name, Mine: true}
		if err := rows.Scan(&s.ID, &s.Title, &s.Project, &s.MadeAt, &s.Until); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (m *module) unshare(c *core.Ctx, in IDIn) (struct{}, error) {
	r, err := m.k.Records.Exec(c, `DELETE FROM trm_shares WHERE id=? AND person=?`, in.ID, c.Person.ID)
	if err == nil {
		if n, _ := r.RowsAffected(); n == 0 {
			err = fault.NotFound()
		}
	}
	return struct{}{}, err
}

// Mounts is offered by the CTR module as "ctr.mounts": the folders of the
// server that a container shows, and the folder in which its shells begin.
type Mounts interface {
	MountsOf(c *core.Ctx, container string) (mounts []trm.Mount, folder string, err error)
}

func (m *module) paths(c *core.Ctx, in PathsIn) (trm.PathsOut, error) {
	w := trm.PathsIn{Folder: in.Folder, Paths: in.Paths, Commits: in.Commits}
	if in.Container != "" {
		none := trm.PathsOut{Found: []trm.Target{}, Commits: []string{}}
		p, ok := core.Use[Mounts](m.k, "ctr.mounts")
		if !ok {
			return none, nil
		}
		l, folder, err := p.MountsOf(c, in.Container)
		if err != nil || len(l) == 0 {
			return none, err
		}
		if w.Mounts = l; w.Folder == "" {
			w.Folder = safefs.Name(folder)
		}
	}
	if w.Folder == "" {
		w.Folder = "/"
	}
	return core.Call[trm.PathsOut](c, c.Worker(), "term.paths", w)
}
