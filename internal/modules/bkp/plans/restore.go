package plans

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/vault"
	work "github.com/nova-desktop/nova/internal/worker/bkp"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

const (
	folderMax  = 5000
	pathsMax   = 1000
	previewMax = 256 << 10
	frame      = 256 << 10
	recent     = 200 // copies that are looked through for the history of a file
)

// opened is a copy that is being read. It is not removed meanwhile.
type opened struct {
	*vault.Reader
	m    *Module
	copy *Copy
	full vault.Copy
}

func (m *Module) openCopy(ctx context.Context, id string) (*opened, error) {
	c, err := m.copyOf(ctx, id)
	if err != nil {
		return nil, err
	}
	if c.State == removed || c.State == running {
		return nil, fault.New(404, "BKP-GONE", "This copy does not exist any more.", "Choose another moment.")
	}
	r, ts, err := m.reader(ctx, c)
	if err != nil {
		return nil, explain(err)
	}
	o := &opened{Reader: r, m: m, copy: c}
	r.Trouble = func(i int, id vault.ID, err error) { m.trouble(ctx, ts[i], c.key, id, err) }
	if o.full, err = r.Copy(ctx, id); err != nil {
		r.Close()
		return nil, explain(err)
	}
	m.mu.Lock()
	m.reading[id]++
	m.mu.Unlock()
	return o, nil
}

func (o *opened) Close() {
	o.m.mu.Lock()
	if o.m.reading[o.copy.ID]--; o.m.reading[o.copy.ID] <= 0 {
		delete(o.m.reading, o.copy.ID)
	}
	o.m.mu.Unlock()
	o.Reader.Close()
}

func (m *Module) using(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.reading[id] > 0
}

// trouble hears about every piece that a target could not deliver. A damaged
// one is forgotten in the index, so that the next copy stores it again. That
// also heals the older copies that need it.
func (m *Module) trouble(ctx context.Context, t *Target, key string, id vault.ID, err error) {
	if !errors.Is(err, vault.ErrDamaged) && !errors.Is(err, vault.ErrAbsent) {
		return
	}
	m.k.Log.Error("a piece of the copies is damaged", "target", t.ID, "piece", id.String(), "err", err)
	x := m.index(t, key)
	e := x.lose(ctx, id)
	if errors.Is(err, vault.ErrAbsent) {
		e = errors.Join(e, x.doubt(ctx))
	}
	if e != nil {
		m.k.Log.Error("the damaged piece could not be marked", "err", e)
	}
}

// part finds a part and checks who may look into it. Records of NOVA never
// come out here: they hold the key that opens all secrets.
func (o *opened) part(c *core.Ctx, kind, id string) (*vault.Part, error) {
	for i := range o.full.Parts {
		p := &o.full.Parts[i]
		if p.Kind != kind || p.ID != id {
			continue
		}
		if kind == kindRecords {
			return nil, fault.New(403, "BKP-RECORDS", "NOVA's own records are restored at the console of the server.", "Use the program “nova-copies” there, with the words of the backup key.")
		}
		if err := o.m.mayPart(c, p.Kind, p.ID, p.Account); err != nil {
			return nil, err
		}
		return p, nil
	}
	return nil, fault.NotFound()
}

// mayPart: people see what belongs to their own account, and those who may
// restore see everything.
func (m *Module) mayPart(c *core.Ctx, kind, id, account string) error {
	restore := m.covered(c, "backups.restore", kind, id)
	if kind == kindDatabase && !restore {
		return fault.NotFound() // it holds everything, whatever single rights say
	}
	if restore || c.Person.Account != "" && c.Person.Account == account && m.covered(c, "backups.read", kind, id) {
		return nil
	}
	return fault.NotFound()
}

// PartIn names a place in a copy.
type PartIn struct {
	Copy string      `json:"copy"`
	Kind string      `json:"kind"`
	ID   string      `json:"id"`
	Path safefs.Name `json:"path,omitempty"` // relative to the part; "" is all of it
}

func (in PartIn) Object() core.Object { return core.Object{Kind: "backup-copy", ID: in.Copy} }

// Seen is a file in a copy.
type Seen struct {
	Name    safefs.Name `json:"name"`
	Kind    string      `json:"kind"`
	Size    int64       `json:"size"`
	MTime   string      `json:"mtime"`
	Mode    uint32      `json:"mode"`
	Link    safefs.Name `json:"link,omitempty"`
	Changed bool        `json:"changed,omitempty"` // changed while it was copied
	Error   string      `json:"error,omitempty"`   // not in the copy
}

type BrowseOut struct {
	Copy    *Copy         `json:"copy"`
	Part    Part          `json:"part"`
	Entries []Seen        `json:"entries"`
	Partial bool          `json:"partial"`
	Failed  []safefs.Name `json:"failed"`
}

func seenOf(f vault.File) Seen {
	return Seen{Name: safefs.Name(f.Path).Base(), Kind: f.Kind, Size: f.Size, MTime: core.FormatTime(time.Unix(0, f.MTime)), Mode: f.Mode, Link: safefs.Name(f.Link), Changed: f.Changed, Error: f.Error}
}

// browse shows a folder as it was (BKP-07).
func (m *Module) browse(c *core.Ctx, in PartIn) (BrowseOut, error) {
	out := BrowseOut{Entries: []Seen{}, Failed: []safefs.Name{}}
	if !m.covered(c, "backups.read", in.Kind, in.ID) {
		return out, fault.NotFound() // before the copy is opened, so that a missing key says nothing about it
	}
	o, err := m.openCopy(c, in.Copy)
	if err != nil {
		return out, err
	}
	defer o.Close()
	p, err := o.part(c, in.Kind, in.ID)
	if err != nil {
		return out, err
	}
	l, partial, err := o.Folder(c, p.List, vault.Path(in.Path), folderMax)
	if err != nil {
		return out, explain(err)
	}
	for _, f := range l {
		out.Entries = append(out.Entries, seenOf(f))
	}
	for _, x := range p.Failed {
		out.Failed = append(out.Failed, safefs.Name(x))
	}
	out.Copy, out.Part, out.Partial = o.copy, partOf(*p), partial
	out.Copy.Parts = m.visible(c, out.Copy.Parts)
	return out, nil
}

type ViewOut struct {
	Seen
	// Text is the beginning of the file, empty for anything but text.
	Text   string `json:"text"`
	Binary bool   `json:"binary"`
	Cut    bool   `json:"cut"`
}

var errEnough = errors.New("enough")

type head struct {
	b   []byte
	max int
}

func (h *head) Write(p []byte) (int, error) {
	n := min(len(p), h.max-len(h.b))
	if h.b = append(h.b, p[:n]...); n < len(p) {
		return n, errEnough
	}
	return n, nil
}

// peek shows the content of a file as it was. Only people with the account may
// do that without restoring it, because contents can be private.
func (m *Module) peek(c *core.Ctx, in PartIn) (ViewOut, error) {
	out := ViewOut{}
	if !m.covered(c, "backups.read", in.Kind, in.ID) {
		return out, fault.NotFound() // before the copy is opened, so that a missing key says nothing about it
	}
	o, err := m.openCopy(c, in.Copy)
	if err != nil {
		return out, err
	}
	defer o.Close()
	p, err := o.part(c, in.Kind, in.ID)
	if err != nil {
		return out, err
	}
	if c.Person.Account != p.Account {
		return out, fault.New(403, "BKP-PRIVATE", "This file belongs to the account “"+p.Account+"”.", "Only people with this account can look into it.")
	}
	f, ok, err := o.Find(c, p.List, vault.Path(in.Path))
	if err != nil {
		return out, explain(err)
	}
	if !ok || f.Kind != "file" || f.Error != "" {
		return out, fault.NotFound()
	}
	h := &head{max: previewMax}
	if err := o.File(c, f, h); err != nil && !errors.Is(err, errEnough) {
		return out, explain(err)
	}
	b := h.b
	out.Seen, out.Cut = seenOf(f), f.Size > int64(len(b))
	for out.Cut && len(b) > 0 && len(b) > len(h.b)-utf8.UTFMax && !utf8.Valid(b) {
		b = b[:len(b)-1] // a character was cut in two
	}
	if out.Binary = !utf8.Valid(b) || slices.Contains(b, 0); !out.Binary {
		out.Text = string(b)
	}
	return out, nil
}

// HistoryIn asks for the earlier states of a file: by its place in a part, or
// by its path on the server, as the file manager knows it.
type HistoryIn struct {
	Kind string      `json:"kind,omitempty"`
	ID   string      `json:"id,omitempty"`
	Path safefs.Name `json:"path"`
}

// Moment is a copy with another state of the file than the one before.
type Moment struct {
	Copy string      `json:"copy"`
	At   string      `json:"at"`
	Kind string      `json:"kind"`
	ID   string      `json:"id"`
	Path safefs.Name `json:"path"` // within the part
	// Gone: it was not there at this moment.
	Gone bool `json:"gone,omitempty"`
	// What it was: file, folder or link. Kind is that of the part.
	What string `json:"what,omitempty"`
	Seen
}

type HistoryOut struct {
	Moments []Moment `json:"moments"` // the newest first
	Partial bool     `json:"partial"`
}

func (m *Module) history(c *core.Ctx, in HistoryIn) (HistoryOut, error) {
	out := HistoryOut{Moments: []Moment{}}
	l, err := m.copies(c, `WHERE c.state IN ('complete','tested','damaged') ORDER BY c.at DESC LIMIT ?`, recent+1)
	if err != nil {
		return out, err
	}
	if len(l) > recent {
		l, out.Partial = l[:recent], true
	}
	ctx, cancel := context.WithTimeout(c, 20*time.Second)
	defer cancel()
	last := ""
	for _, x := range l {
		kind, id, path := m.within(c, x, in)
		if kind == "" {
			continue
		}
		f, ok, err := m.stateIn(ctx, c, x, kind, id, path)
		if err != nil {
			if ctx.Err() != nil {
				out.Partial = true
				break
			}
			continue // the others still help
		}
		is := "gone"
		if ok {
			is = fmt.Sprint(f.Kind, f.Pieces, f.Link)
			if f.Kind == "folder" {
				is = "folder"
			}
		}
		z := Moment{Copy: x.ID, At: x.At, Kind: kind, ID: id, Path: path, Gone: !ok}
		if ok {
			z.Seen, z.What = seenOf(f), f.Kind
		}
		if n := len(out.Moments); n > 0 && last == is {
			out.Moments[n-1] = z // the same state: its first moment tells when it began
			continue
		}
		out.Moments, last = append(out.Moments, z), is
	}
	if n := len(out.Moments); n > 0 && out.Moments[n-1].Gone {
		out.Moments = out.Moments[:n-1] // before it was created
	}
	return out, nil
}

func (m *Module) stateIn(ctx context.Context, c *core.Ctx, x *Copy, kind, id string, path safefs.Name) (vault.File, bool, error) {
	o, err := m.openCopy(ctx, x.ID)
	if err != nil {
		return vault.File{}, false, err
	}
	defer o.Close()
	p, err := o.part(c, kind, id)
	if err != nil {
		return vault.File{}, false, err
	}
	return o.Find(ctx, p.List, vault.Path(path))
}

// within finds the part of a copy that holds a path of the server.
func (m *Module) within(c *core.Ctx, x *Copy, in HistoryIn) (kind, id string, path safefs.Name) {
	for _, p := range x.Parts {
		if p.Kind == kindRecords || p.Kind == kindDatabase || p.Error != nil {
			continue
		}
		if in.Kind != "" {
			if p.Kind == in.Kind && p.ID == in.ID {
				return p.Kind, p.ID, in.Path
			}
			continue
		}
		if p.Account != c.Person.Account {
			continue // the same path may be private to somebody else
		}
		if in.Path == p.Dir {
			return p.Kind, p.ID, ""
		}
		if r, ok := strings.CutPrefix(string(in.Path), string(p.Dir)+"/"); ok {
			return p.Kind, p.ID, safefs.Name(r)
		}
	}
	return "", "", ""
}

// FilesIn brings files back (BKP-07).
type FilesIn struct {
	Copy string `json:"copy"`
	Name string `json:"name"` // the moment, as it is confirmed
	Kind string `json:"kind"`
	ID   string `json:"id"`
	// Paths within the part, all from the same folder; none means everything.
	Paths []safefs.Name `json:"paths"`
	// How: beside or replace, at the place where they were; or into another folder.
	How string      `json:"how"`
	To  safefs.Name `json:"to,omitempty"`
	// Account that owns what comes back; the one of the copy if empty.
	Account string `json:"account,omitempty"`
}

func (in FilesIn) Object() core.Object {
	return core.Object{Kind: "backup-copy", ID: in.Copy, Name: in.Name}
}

type FilesOut struct {
	work.WriteOut
	// Missing are files that the copy does not have, or whose pieces are damaged.
	Missing  []safefs.Name `json:"missing"`
	MissingN int           `json:"missingN"`
	Undo     string        `json:"undo,omitempty"`
}

func (m *Module) namedCopy(c *core.Ctx, id, name string) (*Copy, error) {
	x, err := m.copyOf(c, id)
	if err != nil {
		return nil, err
	}
	if !c.MayAll("backups.read") && len(m.visible(c, x.Parts)) == 0 {
		return nil, fault.NotFound()
	}
	if x.name() != name {
		return nil, fault.Invalid("name", "This is not the moment of the copy.").With("object", x.name())
	}
	c.Target = x.object()
	return x, nil
}

func (m *Module) restoreFiles(c *core.Ctx, in FilesIn) (core.JobInfo, error) {
	none := core.JobInfo{}
	x, err := m.namedCopy(c, in.Copy, in.Name)
	if err != nil {
		return none, err
	}
	i := slices.IndexFunc(x.Parts, func(p Part) bool { return p.Kind == in.Kind && p.ID == in.ID })
	if i < 0 || in.Kind == kindRecords || in.Kind == kindDatabase {
		return none, fault.NotFound()
	}
	p := x.Parts[i]
	if !m.covered(c, "backups.restore", p.Kind, p.ID) {
		return none, fault.NotFound()
	}
	if in.To != "" && !c.May("backups.restore", core.Object{Kind: "file", ID: string(in.To)}) {
		return none, fault.Invalid("to", "Choose a folder of a project in which you may restore.")
	}
	if in.How != "beside" && in.How != "replace" {
		return none, fault.Invalid("how", "Choose beside or replace.")
	}
	if len(in.Paths) > pathsMax {
		return none, fault.Invalid("paths", "Choose up to 1000 entries, or the folder around them.")
	}
	parent := safefs.Name("")
	for n, q := range in.Paths {
		if q == "" || strings.HasPrefix(string(q), "/") || slices.Contains(strings.Split(string(q), "/"), "..") {
			return none, fault.Invalid("paths", "Choose files of the copy.")
		}
		up := above(q)
		if n > 0 && up != parent {
			return none, fault.Invalid("paths", "Choose files from one folder at a time.")
		}
		parent = up
	}
	if in.Account == "" {
		in.Account = p.Account
	}
	if in.Account != p.Account && in.Account != c.Person.Account {
		return none, fault.Invalid("account", "Choose your own account or the one of the copy.")
	}
	to := p.Dir
	if parent != "" {
		to = to.Join(parent)
	}
	if in.To != "" {
		// Another folder belongs to whoever acts, or an administrator could
		// place files anywhere in the name of somebody else.
		if in.Account != c.Person.Account {
			return none, fault.Invalid("to", "Files of another account can only come back to their own place, or into your own folders under your account.")
		}
		to = in.To
	}
	c.Note("moment", x.At)
	c.Note("part", p.Name)
	c.Note("paths", in.Paths[:min(len(in.Paths), 50)])
	c.Note("to", to)
	c.Note("how", in.How)
	c.Note("account", in.Account)
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "backups.restore", Title: "Bring back “" + title(p, in.Paths) + "”", Object: x.object(), CanStop: true, StopEffect: "Nothing is changed.", Locks: []string{"restore:" + in.Kind + in.ID}}, func(j *core.Job) (any, error) {
		o, err := m.openCopy(j, x.ID)
		if err != nil {
			return nil, err
		}
		defer o.Close()
		q, err := o.part(j.Ctx, in.Kind, in.ID)
		if err != nil {
			return nil, err
		}
		out, err := m.write(j, o, q, in.Paths, parent, work.WriteIn{To: to, How: in.How, Label: label(x)}, in.Account)
		if err != nil {
			return nil, err
		}
		if in.Account == j.Person.Account {
			out.Undo = m.back(j.Ctx, title(p, in.Paths), out.WriteOut)
		}
		_ = j.Record("done", core.Data{"files": out.Files, "failed": out.FailedN, "missing": out.MissingN, "replaced": out.Aside != ""})
		m.k.Emit("backup.restored", x.object(), core.Data{"kind": "files", "moment": x.At, "place": to})
		return out, nil
	})
}

func above(p safefs.Name) safefs.Name {
	i := strings.LastIndexByte(string(p), '/')
	if i < 0 {
		return ""
	}
	return p[:i]
}

func title(p Part, paths []safefs.Name) string {
	if len(paths) == 0 {
		return p.Name
	}
	s := paths[0].Base().Display()
	if len(paths) > 1 {
		s = fmt.Sprintf("%s (+%d)", s, len(paths)-1)
	}
	return s
}

func label(c *Copy) string { return core.ParseTime(c.At).Local().Format("2006-01-02 15.04") }

// back stores how what was replaced can be taken back.
func (m *Module) back(c *core.Ctx, title string, o work.WriteOut) string {
	b, ok := core.Use[interface {
		Remember(c *core.Ctx, kind, title string, count int, steps []filapi.Step, roots []safefs.Name) string
	}](m.k, "files.back")
	if !ok || c.Person == nil {
		return ""
	}
	return b.Remember(c, "restore", title, len(o.Names), o.Steps, o.Roots)
}

// write streams files of a copy to the worker of an account, which puts them
// into place only when everything has arrived.
func (m *Module) write(j *core.Job, o *opened, p *vault.Part, paths []safefs.Name, parent safefs.Name, to work.WriteIn, account string) (FilesOut, error) {
	out := FilesOut{Missing: []safefs.Name{}}
	o.Whole = true
	total := int64(0)
	if len(paths) == 0 {
		total = p.Bytes
	}
	call, err := core.Open(j.Ctx, j.WorkerOf(account), work.OpWrite, to)
	if err != nil {
		return out, err
	}
	defer call.Close()
	done, any := int64(0), false
	lost := func(f vault.File) {
		if out.MissingN++; len(out.Missing) < 100 {
			out.Missing = append(out.Missing, safefs.Name(f.Path))
		}
	}
	// said replaces our own error by the reason of the worker, which ends the
	// stream when it cannot go on.
	said := func(err error) error {
		if _, e := call.Result(); e != nil && j.Err() == nil {
			return e
		}
		return err
	}
	send := func(f vault.File) (bool, error) {
		e := entryOf(f)
		if parent != "" {
			e.Path = safefs.Name(strings.TrimPrefix(string(e.Path), string(parent)+"/"))
		}
		any = true
		if f.Kind != "file" {
			return true, call.Send(work.WriteMsg{Entry: &e})
		}
		if f.Error != "" && len(f.Pieces) == 0 && f.Size > 0 {
			lost(f)
			return true, nil
		}
		ids, err := o.Pieces(j, f)
		if err == nil && len(ids) > 0 {
			// The first piece is fetched before the file is announced: damage
			// mostly concerns the whole file.
			_, err = o.Piece(j, ids[0])
		}
		if err != nil {
			if !broken(err) {
				return false, err
			}
			lost(f)
			return true, nil
		}
		if err := call.Send(work.WriteMsg{Entry: &e}); err != nil {
			return false, said(err)
		}
		for _, id := range ids {
			b, err := o.Piece(j, id)
			if err != nil {
				if !broken(err) {
					return false, err
				}
				lost(f) // the worker sees that the content is too short
				break
			}
			for c := range slices.Chunk(b, frame) {
				if _, err := call.Write(c); err != nil {
					return false, said(err)
				}
			}
			done += int64(len(b))
			j.Progress(done, total, "bytes")
		}
		if err := call.Send(work.WriteMsg{End: true}); err != nil {
			return false, said(err)
		}
		return true, nil
	}
	j.Step("Fetching the files")
	if len(paths) == 0 {
		paths = []safefs.Name{""}
	}
	slices.SortFunc(paths, func(a, b safefs.Name) int {
		switch {
		case a == b:
			return 0
		case work.Before(a, b):
			return -1
		}
		return 1
	})
	for _, q := range slices.Compact(paths) {
		if err := o.Walk(j, p.List, vault.Path(q), send); err != nil {
			return out, explain(err)
		}
	}
	if !any {
		return out, fault.New(404, "BKP-NOTHING", "The copy does not contain this.", "Choose another moment.")
	}
	j.Step("Putting them into place")
	if err := call.Send(work.WriteMsg{Last: true}); err != nil {
		return out, said(err)
	}
	if out.WriteOut, err = message[work.WriteOut](call); err != nil {
		return out, said(err)
	}
	if out.Files == 0 && out.MissingN > 0 {
		return out, fault.Spec("BKP-07-E2")
	}
	return out, nil
}

func broken(err error) bool {
	return errors.Is(err, vault.ErrDamaged) || errors.Is(err, vault.ErrAbsent)
}

// ProjectIn restores a whole project (BKP-09).
type ProjectIn struct {
	Copy    string `json:"copy"`
	Name    string `json:"name"` // the moment, as it is confirmed
	Project string `json:"project"`
	// As: copy (beside the present one) or place (instead of it).
	As      string `json:"as"`
	NewName string `json:"newName,omitempty"`
	// Files and Settings choose the parts for "place"; a copy has both.
	Files    bool `json:"files"`
	Settings bool `json:"settings"`
	// OldSecrets takes the values from the copy where today's differ.
	OldSecrets bool `json:"oldSecrets,omitempty"`
	Start      bool `json:"start,omitempty"`
}

func (in ProjectIn) Object() core.Object {
	return core.Object{Kind: "backup-copy", ID: in.Copy, Name: in.Name, Project: in.Project}
}

type ProjectOut struct {
	Project string    `json:"project"`
	Name    string    `json:"name"`
	Files   *FilesOut `json:"files,omitempty"`
	// Notes: secrets-today, open:<what>, no-start, not-in-plan.
	Notes []string     `json:"notes"`
	Port  int          `json:"port,omitempty"`
	Start *fault.Fault `json:"start,omitempty"` // why it does not run
}

func (m *Module) restoreProject(c *core.Ctx, in ProjectIn) (core.JobInfo, error) {
	none := core.JobInfo{}
	x, err := m.namedCopy(c, in.Copy, in.Name)
	if err != nil {
		return none, err
	}
	pr, ok := m.projects()
	if !ok {
		return none, fault.Unavailable("projects")
	}
	i := slices.IndexFunc(x.Parts, func(p Part) bool { return p.Kind == kindProject && p.ID == in.Project && p.Error == nil })
	if i < 0 {
		f := fault.Spec("BKP-09-E1")
		f.Message = "This copy does not contain the project."
		f.Next = "Choose another moment."
		return none, f
	}
	p := x.Parts[i]
	if !m.covered(c, "backups.restore", kindProject, p.ID) || in.As == "copy" && !c.MayAll("projects.create") {
		return none, fault.NotFound()
	}
	at := slices.IndexFunc(pr.All(c), func(q Project) bool { return q.ID == in.Project })
	acting := c.Person.ID
	switch in.As {
	case "copy":
		if in.NewName == "" {
			in.NewName = p.Name + "-copy"
			if at < 0 {
				in.NewName = p.Name
			}
		}
		in.Files, in.Settings = true, true
	case "place":
		if at < 0 {
			return none, fault.New(409, "BKP-NO-PROJECT", "This project does not exist here any more.", "Restore it as a new project.")
		}
		if !in.Files && !in.Settings {
			return none, fault.Invalid("files", "Choose what comes back.")
		}
		acting = pr.All(c)[at].Person
	default:
		return none, fault.Invalid("as", "Choose a copy or the place of the present project.")
	}
	c.Note("moment", x.At)
	c.Note("project", p.Name)
	c.Note("as", in.As)
	c.Note("files", in.Files)
	c.Note("settings", in.Settings)
	c.Note("oldSecrets", in.OldSecrets)
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "backups.restore", Title: "Restore “" + p.Name + "”", Object: x.object(), CanStop: true, StopEffect: "The present project stays as it is until everything has arrived.", Locks: []string{"project:" + in.Project}, Heavy: true}, func(j *core.Job) (any, error) {
		o, err := m.openCopy(j, x.ID)
		if err != nil {
			return nil, err
		}
		defer o.Close()
		q, err := o.part(j.Ctx, kindProject, in.Project)
		if err != nil {
			return nil, err
		}
		// Files, programs and variables belong to the person of the project.
		as := j.Ctx
		if acting != j.Person.ID {
			if as, err = m.k.ForPerson(j.Ctx, acting, "backups.restore.project", "BKP-09"); err != nil {
				return nil, err
			}
		}
		out := ProjectOut{Project: in.Project, Name: p.Name, Notes: []string{}}
		if in.As == "copy" {
			if err = m.anew(j, pr, o, q, in, &out); err == nil {
				err = m.databasesAnew(j, o, in.Project, &out)
			}
		} else {
			err = m.instead(j, as, pr, o, q, pr.All(j)[at], in, &out)
		}
		if err != nil {
			return nil, err
		}
		_ = j.Record("done", core.Data{"project": out.Project, "notes": out.Notes})
		m.k.Emit("backup.restored", x.object(), core.Data{"kind": "project", "moment": x.At, "place": out.Name, "project": out.Project})
		if in.Start {
			j.Step("Starting it")
			if out.Port, err = m.beginAs(j, as, pr, out.Project); err != nil {
				if j.Err() != nil {
					return nil, err
				}
				// It is restored; that it does not start yet is an answer.
				out.Start = fault.From(err)
			}
		}
		return out, nil
	})
}

func (m *Module) anew(j *core.Job, pr Projects, o *opened, q *vault.Part, in ProjectIn, out *ProjectOut) error {
	name, dir, err := pr.Place(j.Ctx, in.NewName)
	if err != nil {
		return err
	}
	f, err := m.write(j, o, q, nil, "", work.WriteIn{To: dir, How: "new"}, j.Person.Account)
	if err != nil {
		return err
	}
	f.Steps, f.Roots = nil, nil
	out.Files, out.Name = &f, name
	j.Step("Setting it up")
	id, notes, err := pr.Recreate(j.Ctx, in.Project, name, dir, q.Detail, in.OldSecrets)
	if out.Notes = append(out.Notes, notes...); id != "" {
		out.Project = id
	}
	if err != nil {
		// The files are there; the person can bring in the folder by hand.
		return fault.From(err).With("dir", dir)
	}
	return nil
}

func (m *Module) instead(j *core.Job, as *core.Ctx, pr Projects, o *opened, q *vault.Part, now Project, in ProjectIn, out *ProjectOut) error {
	if err := pr.Stop(as, now.ID); err != nil {
		return err
	}
	if in.Files {
		f, err := m.write(j, o, q, nil, "", work.WriteIn{To: now.Dir, How: "exchange"}, now.Account)
		if err != nil {
			return err
		}
		f.Undo = m.back(as, now.Name, f.WriteOut)
		if as.Person.ID != j.Person.ID {
			f.Undo = "" // only its owner can take it back
		}
		out.Files = &f
	}
	if in.Settings {
		j.Step("Setting it up")
		notes, err := pr.Settle(as, now.ID, q.Detail, in.OldSecrets)
		if err != nil {
			return err
		}
		out.Notes = append(out.Notes, notes...)
	}
	// The present database goes on: what was written since would be lost. It is
	// restored beside it and compared first (BKP-08).
	for _, p := range databasesOf(o, now.ID) {
		out.Notes = append(out.Notes, "database:"+p.Name)
	}
	return nil
}

func (m *Module) beginAs(j *core.Job, as *core.Ctx, pr Projects, id string) (int, error) {
	if as == j.Ctx {
		return pr.Begin(j, id)
	}
	return 0, fault.New(409, "BKP-START", "The project belongs to somebody else, so it was not started.", "Its owner can start it.")
}
