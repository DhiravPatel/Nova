package col

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/scr"
	"github.com/nova-desktop/nova/internal/redact"
)

// Comments (COL-04) belong to the identity of a thing. Who may see the thing
// and comment there reads them. When the thing is gone, they stay with the
// project that it belonged to.

const (
	longestComment = 5000
	longestAnchor  = 300
	mostOn         = 1000 // comments on one thing
	mostMentions   = 20
)

// On names a place: an object, and a line if it is a file.
type On struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// Comment is one comment as its readers see it. Body is plain text.
type Comment struct {
	ID       string      `json:"id"`
	Object   core.Object `json:"object"`
	Gone     bool        `json:"gone,omitempty"` // the object does not exist any more
	Line     int         `json:"line,omitempty"`
	Anchor   string      `json:"anchor,omitempty"` // text of the line when it was written
	Body     string      `json:"body"`
	By       string      `json:"by"`
	Mine     bool        `json:"mine"`
	At       string      `json:"at"`
	EditedAt string      `json:"editedAt,omitempty"`
	DoneBy   string      `json:"doneBy,omitempty"`
	DoneAt   string      `json:"doneAt,omitempty"`
	Mentions []Named     `json:"mentions"`

	person string
}

type Named struct {
	Person string `json:"person"`
	Name   string `json:"name"`
}

type CommentsOut struct {
	Comments []Comment `json:"comments"`
	Open     int       `json:"open"`
}

type OfProjectIn struct {
	Project string `json:"project"`
	All     bool   `json:"all,omitempty"` // also done ones
}

func (in OfProjectIn) Object() core.Object {
	return core.Object{Kind: "project", ID: in.Project, Project: in.Project}
}

type AddIn struct {
	On
	Line     int      `json:"line,omitempty"`
	Anchor   string   `json:"anchor,omitempty"`
	Text     string   `json:"text"`
	Mentions []string `json:"mentions,omitempty"`
	// Anyway: what looks like a secret is none.
	Anyway bool `json:"anyway,omitempty"`
}

type EditIn struct {
	ID       string   `json:"id"`
	Text     string   `json:"text"`
	Mentions []string `json:"mentions,omitempty"`
	Anyway   bool     `json:"anyway,omitempty"`
}

type CommentIn struct {
	ID   string `json:"id"`
	Done bool   `json:"done,omitempty"`
}

// Reader is somebody who can be mentioned.
type Reader struct {
	Person string `json:"person"`
	Name   string `json:"name"`
	// Sees: may see the object. Others are only named to who manages people.
	Sees bool `json:"sees"`
}

func (m *Module) registerComments() {
	k := m.k
	look := func(name string) core.Action {
		return core.Action{Name: name, Feature: "COL-04", Risk: core.View}
	}
	act := func(name string) core.Action { return core.Action{Name: name, Feature: "COL-04", Quiet: true} }
	core.Handle(k, look("comments.list"), func(c *core.Ctx, in On) (out CommentsOut, err error) {
		o, gone, err := m.place(c, in)
		if err != nil {
			return out, err
		}
		out.Comments, err = m.comments(c, c.Person.ID, `WHERE kind=? AND object=? ORDER BY at, id LIMIT 1000`, o.Kind, o.ID)
		for i := range out.Comments {
			if out.Comments[i].Gone = gone; out.Comments[i].DoneAt == "" {
				out.Open++
			}
		}
		return out, err
	})
	core.Handle(k, look("comments.project"), m.ofProject)
	core.Handle(k, look("comments.people"), m.readers)
	core.Handle(k, act("comments.add"), m.add)
	core.Handle(k, act("comments.edit"), m.edit)
	core.Handle(k, act("comments.remove"), func(c *core.Ctx, in CommentIn) (struct{}, error) {
		x, err := m.one(c, in.ID)
		if err != nil {
			return struct{}{}, err
		}
		if x.person != c.Person.ID && !c.MayIn("people.manage", "") {
			return struct{}{}, notYours()
		}
		err = k.Tx(c, func(tx *sql.Tx) error {
			_, err := tx.Exec(`DELETE FROM col_mention WHERE comment=?`, x.ID)
			if err == nil {
				_, err = tx.Exec(`DELETE FROM col_comment WHERE id=?`, x.ID)
			}
			return err
		})
		if err == nil {
			m.said(c, x, "removed", nil)
		}
		return struct{}{}, err
	})
	core.Handle(k, act("comments.done"), func(c *core.Ctx, in CommentIn) (Comment, error) {
		x, err := m.one(c, in.ID)
		if err != nil {
			return x, err
		}
		x.DoneBy, x.DoneAt = "", ""
		if in.Done {
			x.DoneBy, x.DoneAt = c.Person.Name, core.Now()
		}
		if _, err := k.Records.Exec(c, `UPDATE col_comment SET done_by=?, done_at=? WHERE id=?`, x.DoneBy, x.DoneAt, x.ID); err != nil {
			return x, err
		}
		m.said(c, x, "done", nil)
		return x, nil
	})
}

func notYours() error {
	return fault.New(403, "COL-NOT-YOURS", "This comment was written by somebody else.", "Mark it as done, or answer it.")
}

// place finds the object and asks for the right to comment there. If the
// object is gone, its comments are kept under the project it belonged to.
func (m *Module) place(c *core.Ctx, in On) (o core.Object, gone bool, err error) {
	if o, err = m.locate(c, c.Person, in.Kind, in.ID); err == nil {
		if !m.mayAt(c, o) {
			return o, false, fault.NotFound()
		}
		return o, false, nil
	}
	if _, exists := m.k.Places(c, c.Person, core.Object{Kind: in.Kind, ID: in.ID}); exists || !placeable[in.Kind] {
		return o, false, fault.NotFound()
	}
	o = core.Object{Kind: in.Kind, ID: in.ID}
	if err := m.k.DB().QueryRowContext(c, `SELECT name, project FROM col_comment WHERE kind=? AND object=? ORDER BY at DESC LIMIT 1`, in.Kind, in.ID).Scan(&o.Name, &o.Project); err != nil {
		return o, false, fault.NotFound()
	}
	if !m.mayAt(c, o) {
		return o, false, fault.NotFound()
	}
	return o, true, nil
}

// mayAt asks with the project of the object. Files have no permission kind of
// their own for comments, so the project decides; without one the right has
// to cover the whole server.
func (m *Module) mayAt(c *core.Ctx, o core.Object) bool { return c.MayIn(comment, o.Project) }

func (m *Module) readsAt(p *core.Person, o core.Object) bool {
	return m.k.MayIn(p, comment, o.Project) && m.k.Visible(p, o)
}

func (m *Module) comments(ctx context.Context, me, tail string, args ...any) ([]Comment, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT id, kind, object, name, project, line, anchor, body, person, by_name, at, edited_at, done_by, done_at FROM col_comment `+tail, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out, at := []Comment{}, map[string]int{}
	for rows.Next() {
		x := Comment{Mentions: []Named{}}
		if err := rows.Scan(&x.ID, &x.Object.Kind, &x.Object.ID, &x.Object.Name, &x.Object.Project, &x.Line, &x.Anchor, &x.Body, &x.person, &x.By, &x.At, &x.EditedAt, &x.DoneBy, &x.DoneAt); err != nil {
			return nil, err
		}
		x.Mine = x.person == me
		at[x.ID] = len(out)
		out = append(out, x)
	}
	if err := rows.Err(); err != nil || len(out) == 0 {
		return out, err
	}
	_ = rows.Close()
	l, err := m.k.DB().QueryContext(ctx, `SELECT comment, person, name FROM col_mention WHERE comment IN (SELECT id FROM col_comment `+tail+`) ORDER BY name`, args...)
	if err != nil {
		return nil, err
	}
	defer l.Close()
	for l.Next() {
		var id string
		var n Named
		if err := l.Scan(&id, &n.Person, &n.Name); err != nil {
			return nil, err
		}
		if i, ok := at[id]; ok {
			out[i].Mentions = append(out[i].Mentions, n)
		}
	}
	return out, l.Err()
}

// one finds a comment that the person may read now.
func (m *Module) one(c *core.Ctx, id string) (Comment, error) {
	l, err := m.comments(c, c.Person.ID, `WHERE id=?`, id)
	if err != nil {
		return Comment{}, err
	}
	if len(l) != 1 {
		return Comment{}, fault.NotFound()
	}
	x := l[0]
	o, gone, err := m.place(c, On{x.Object.Kind, x.Object.ID})
	if err != nil {
		return Comment{}, err
	}
	x.Object, x.Gone = o, gone
	return x, nil
}

func (m *Module) ofProject(c *core.Ctx, in OfProjectIn) (out CommentsOut, err error) {
	out.Comments = []Comment{}
	if in.Project == "" || !c.MayIn(comment, in.Project) {
		return out, fault.NotFound()
	}
	tail := `WHERE project=? AND done_at='' ORDER BY at DESC, id LIMIT 500`
	if in.All {
		tail = `WHERE project=? ORDER BY at DESC, id LIMIT 500`
	}
	l, err := m.comments(c, c.Person.ID, tail, in.Project)
	if err != nil {
		return out, err
	}
	for _, x := range l {
		// A right can leave out a part of the project, and things move.
		o, gone, err := m.place(c, On{x.Object.Kind, x.Object.ID})
		if err != nil || o.Project != in.Project {
			continue
		}
		x.Object, x.Gone = o, gone
		if x.DoneAt == "" {
			out.Open++
		}
		out.Comments = append(out.Comments, x)
	}
	return out, nil
}

func (m *Module) readers(c *core.Ctx, in On) ([]Reader, error) {
	o, _, err := m.place(c, in)
	if err != nil {
		return nil, err
	}
	l, err := dsk.People(c, m.k)
	if err != nil {
		return nil, err
	}
	out := []Reader{}
	all := c.MayAll("people.manage")
	for _, p := range l {
		if p.ID == c.Person.ID {
			continue
		}
		if sees := m.readsAt(p, o); sees || all {
			out = append(out, Reader{p.ID, p.Name, sees})
		}
	}
	slices.SortFunc(out, func(a, b Reader) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return out, nil
}

// text checks what somebody wrote and looks for secrets in it.
func (m *Module) text(c *core.Ctx, s, project string, anyway bool) (string, error) {
	if len(s) > 8*longestComment {
		return "", fault.Invalid("text", "A comment can have up to 5,000 characters.")
	}
	s = clean(s)
	if s == "" {
		return "", fault.Invalid("text", "Write something first.")
	}
	if length(s) > longestComment {
		return "", fault.Invalid("text", "A comment can have up to 5,000 characters.")
	}
	if anyway {
		return s, nil
	}
	r := redact.New(nil)
	if x, ok := core.Use[*scr.Module](m.k, "scr"); ok && project != "" {
		if p, err := x.PrintsOf(c, project); err == nil {
			r = redact.New(nil, p)
		}
	}
	if h := r.Text(s); h != s {
		return "", fault.New(409, "COL-SECRET", "This comment seems to contain a secret.", "Hide it. Everybody who sees this thing could read it.").With("hidden", h)
	}
	return s, nil
}

// mentioned checks who is mentioned. Somebody who may not see the object is
// named only if the author may know them (COL-04-E1); otherwise the answer is
// the one for a person that does not exist.
func (m *Module) mentioned(c *core.Ctx, o core.Object, ids []string) ([]Named, error) {
	out := []Named{}
	if len(ids) > mostMentions {
		return nil, fault.Invalid("mentions", "Mention up to 20 people.")
	}
	for _, id := range ids {
		if slices.ContainsFunc(out, func(n Named) bool { return n.Person == id }) {
			continue
		}
		p, err := m.k.IDs.Person(c, id)
		if err != nil || p.State != "active" || !m.readsAt(p, o) {
			if err == nil && p.State == "active" && m.knows(c.Person, p) {
				what := "this"
				if o.Project != "" {
					what = "this project"
				}
				f := fault.Spec("COL-04-E1").WithStatus(409).With("person", p.ID).With("name", p.Name).With("project", o.Project).With("manage", c.MayIn("projects.members", o.Project))
				f.Message = p.Name + " cannot see " + what + "."
				return nil, f
			}
			return nil, fault.Invalid("mentions", "There is nobody here with this name.")
		}
		out = append(out, Named{p.ID, p.Name})
	}
	return out, nil
}

func (m *Module) add(c *core.Ctx, in AddIn) (x Comment, err error) {
	o, gone, err := m.place(c, in.On)
	if err != nil {
		return x, err
	}
	if in.Line < 0 || in.Line > 10_000_000 || in.Line > 0 && o.Kind != "file" || len(in.Anchor) > 4*longestAnchor {
		return x, fault.Invalid("line", "This line does not exist.")
	}
	body, err := m.text(c, in.Text, o.Project, in.Anyway)
	if err != nil {
		return x, err
	}
	people, err := m.mentioned(c, o, in.Mentions)
	if err != nil {
		return x, err
	}
	if err := m.often("comment "+c.Person.ID, 30, time.Minute); err != nil {
		return x, err
	}
	// The line may hold a secret, whoever wrote the comment.
	anchor := redact.New(nil).Text(clean(in.Anchor))
	if r := []rune(anchor); len(r) > longestAnchor {
		anchor = string(r[:longestAnchor])
	}
	x = Comment{ID: core.NewID(), Object: o, Gone: gone, Line: in.Line, Anchor: anchor, Body: body, By: c.Person.Name, Mine: true, At: core.Now(), Mentions: people, person: c.Person.ID}
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		n := 0
		if err := tx.QueryRow(`SELECT count(*) FROM col_comment WHERE kind=? AND object=?`, o.Kind, o.ID).Scan(&n); err != nil {
			return err
		}
		if n >= mostOn {
			return fault.New(409, "COL-FULL", "There are 1,000 comments here, and that is the limit.", "Delete old ones first.")
		}
		if _, err := tx.Exec(`INSERT INTO col_comment (id,kind,object,name,project,line,anchor,body,person,by_name,at) VALUES (?,?,?,?,?,?,?,?,?,?,?)`, x.ID, o.Kind, o.ID, o.Name, o.Project, x.Line, x.Anchor, x.Body, x.person, x.By, x.At); err != nil {
			return err
		}
		return mention(tx, x)
	})
	if err != nil {
		return x, err
	}
	m.said(c, x, "added", people)
	return x, nil
}

func mention(tx *sql.Tx, x Comment) error {
	if _, err := tx.Exec(`DELETE FROM col_mention WHERE comment=?`, x.ID); err != nil {
		return err
	}
	for _, p := range x.Mentions {
		if _, err := tx.Exec(`INSERT INTO col_mention VALUES (?,?,?)`, x.ID, p.Person, p.Name); err != nil {
			return err
		}
	}
	return nil
}

func (m *Module) edit(c *core.Ctx, in EditIn) (x Comment, err error) {
	if x, err = m.one(c, in.ID); err != nil {
		return x, err
	}
	if x.person != c.Person.ID {
		return x, notYours()
	}
	if x.Body, err = m.text(c, in.Text, x.Object.Project, in.Anyway); err != nil {
		return x, err
	}
	before := x.Mentions
	if x.Mentions, err = m.mentioned(c, x.Object, in.Mentions); err != nil {
		return x, err
	}
	if err := m.often("comment "+c.Person.ID, 30, time.Minute); err != nil {
		return x, err
	}
	x.EditedAt = core.Now()
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE col_comment SET body=?, edited_at=? WHERE id=?`, x.Body, x.EditedAt, x.ID); err != nil {
			return err
		}
		return mention(tx, x)
	})
	if err != nil {
		return x, err
	}
	// Only who is new learns of it.
	m.said(c, x, "changed", slices.DeleteFunc(slices.Clone(x.Mentions), func(n Named) bool {
		return slices.ContainsFunc(before, func(b Named) bool { return b.Person == n.Person })
	}))
	return x, nil
}

// said announces a change without the words of it, and tells who is mentioned.
func (m *Module) said(c *core.Ctx, x Comment, change string, tell []Named) {
	ids := []string{}
	for _, n := range tell {
		ids = append(ids, n.Person)
	}
	c.EmitFor("comment.added", x.Object, core.Data{"comment": x.ID, "author": x.person, "mentioned": ids, "change": change, "line": x.Line})
	for _, n := range tell {
		if n.Person == c.Person.ID {
			continue
		}
		m.tell(c, n.Person, dsk.Note{Need: comment, Kind: dsk.KindRequest, Severity: dsk.Info, Object: x.Object, Title: c.Person.Name + " mentioned you: " + x.Object.Name, Body: "There is a comment for you."})
	}
}
