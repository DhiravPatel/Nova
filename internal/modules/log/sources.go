package logs

import (
	"cmp"
	"context"
	"database/sql"
	"regexp"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/log/logapi"
	"github.com/nova-desktop/nova/internal/logline"
	"github.com/nova-desktop/nova/internal/logline/fields"
	"github.com/nova-desktop/nova/internal/logline/scan"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// A source has a key that stays the same: its kind, a colon and its name.
// Views, groups and links use it. "project:ID" stands for everything of a
// project that the person may read.
const (
	keyJournal = "journal"
	keyKernel  = "kernel"
	mostAtOnce = 50
)

// Listed is a source in the list (LOG-01, LOG-07).
type Listed struct {
	Key         string `json:"key"`
	Kind        string `json:"kind"` // journal, kernel, service, file, added, container, program, release, path
	Name        string `json:"name"`
	Project     string `json:"project,omitempty"`
	ProjectName string `json:"projectName,omitempty"`
	Path        string `json:"path,omitempty"`
	Service     string `json:"service,omitempty"`
	Running     bool   `json:"running,omitempty"`
	Size        int64  `json:"size,omitempty"`
	Meta
	// Helper: the Privileged Helper reads it, not the account of the person.
	Helper bool `json:"helper,omitempty"`
	Age    int  `json:"age,omitempty"`
}

// Meta is what people have set for one source.
type Meta struct {
	Zone   string `json:"zone,omitempty"`
	Format string `json:"format,omitempty"` // "" is detected
	Own    string `json:"own,omitempty"`
	// Kept: a rule or a contract forbids to shorten it (LOG-08).
	Kept bool `json:"kept,omitempty"`
	// Seen is the format that was found the last time, to notice a change.
	Seen string `json:"-"`
}

// from is a source that was found and may be read.
type from struct {
	Listed
	at     core.Object
	needs  []string
	origin Origin
	id     string
	target logapi.Target
	worker bool
	// account of the person who has added a file that their account can read.
	account string
	reader  fields.Reader
}

// part reads the files of a person: their own account, and for the collector,
// which nobody has asked, the account that has added the file.
func (x *from) part(c *core.Ctx) core.Part {
	if c.Person == nil && x.account != "" {
		return c.WorkerOf(x.account)
	}
	return c.Worker()
}

var originNames = map[string]string{"container": "logs.containers", "program": "logs.programs", "release": "logs.releases"}

func (m *Module) origin(kind string) Origin {
	if n := originNames[kind]; n != "" {
		if o, ok := core.Use[Origin](m.k, n); ok {
			return o
		}
	}
	return nil
}

type places interface {
	Of(path string) (core.Object, bool)
	Folder(project string) string
	All() []core.Object
}

func (m *Module) places() places {
	p, _ := core.Use[places](m.k, "prj.where")
	return p
}

func (m *Module) projectName(id string) string {
	if p := m.places(); p != nil && id != "" {
		for _, o := range p.All() {
			if o.ID == id {
				return o.Name
			}
		}
	}
	return ""
}

// may tells whether the person of a wish may read a source. A stream asks
// with while, so that it ends when the right does.
func (x *from) may(c *core.Ctx, stream bool) bool {
	for _, p := range append([]string{"logs.read"}, x.needs...) {
		if !c.MayAt(p, x.at) {
			return false
		}
		if stream && !c.While(p, x.at) {
			return false
		}
	}
	return true
}

var gone = fault.NotFound()

// known finds a source by its key, whoever asks. The right is not judged.
func (m *Module) known(ctx context.Context, key string) (*from, error) {
	kind, name, _ := strings.Cut(key, ":")
	x := &from{id: name}
	x.Key, x.Kind, x.Name = key, kind, name
	switch kind {
	case keyJournal, keyKernel:
		if name != "" || key != kind {
			return nil, gone
		}
		x.at, x.target = core.Object{Kind: "log", ID: key + ":", Name: key}, logapi.Target{Kind: kind}
	case logapi.Service:
		x.at, x.target = core.Object{Kind: "service", ID: name, Name: name}, logapi.Target{Kind: kind, Name: name}
	case logapi.File:
		x.at, x.target = core.Object{Kind: "log", ID: key, Name: name}, logapi.Target{Kind: kind, Name: name}
	case logapi.Added:
		a, err := m.addedOne(ctx, name)
		if err != nil {
			return nil, err
		}
		x.Name, x.Path, x.Project, x.Helper, x.Age = a.Name, a.Path, a.Project, a.Helper, a.Age
		x.at = a.place()
		if a.Helper {
			x.target = logapi.Target{Kind: logapi.Added, Name: a.Path, Age: a.Age}
		} else {
			p, err := safefs.FromWire(a.Path)
			if err != nil {
				return nil, gone
			}
			x.worker, x.account, x.target = true, a.Account, logapi.Target{Kind: logapi.Path, Path: p, Age: a.Age}
		}
	case logapi.Path:
		p, err := safefs.FromWire(name)
		if err != nil || p.CheckPath() != nil {
			return nil, gone
		}
		x.Name, x.Path, x.worker = p.Base().Display(), p.Display(), true
		x.at, x.needs, x.target = core.Object{Kind: "file", ID: p.Wire(), Name: x.Name}, []string{"files.read"}, logapi.Target{Kind: kind, Path: p}
		if w := m.places(); w != nil {
			if o, ok := w.Of(string(p)); ok {
				x.Project = o.Project
			}
		}
	default:
		o := m.origin(kind)
		if o == nil {
			return nil, gone
		}
		i := slices.IndexFunc(o.LogItems(), func(i Item) bool { return i.ID == name })
		if i < 0 {
			return nil, gone
		}
		x.item(o, o.LogItems()[i])
	}
	meta, err := m.meta(ctx)
	if err != nil {
		return nil, err
	}
	x.Meta = meta[key]
	return x, x.understand()
}

func (x *from) item(o Origin, i Item) {
	x.Key, x.Kind, x.Name, x.id = i.Kind+":"+i.ID, i.Kind, i.Name, i.ID
	x.Project, x.Running, x.origin, x.at, x.needs = i.At.Project, i.Running, o, i.At, i.Needs
}

// understand takes the format and the zone that people have set.
func (x *from) understand() error {
	x.target.Zone, x.target.Format, x.target.Own = x.Zone, x.Format, x.Own
	r, err := logapi.Reader(x.target)
	x.reader = r
	return err
}

// find returns the sources behind keys that the person may read, and the
// keys of the others. An unknown source and a hidden one look the same.
func (m *Module) find(c *core.Ctx, keys []string, stream bool) (out []*from, missing []string, err error) {
	if len(keys) == 0 || len(keys) > 200 {
		return nil, nil, fault.Invalid("sources", "Choose at least one source.")
	}
	seen := map[string]bool{}
	add := func(x *from) {
		if !seen[x.Key] {
			seen[x.Key] = true
			out = append(out, x)
		}
	}
	for _, k := range keys {
		if len(k) > 5000 {
			return nil, nil, fault.Invalid("sources", "Choose one of the listed logs.")
		}
		if project, ok := strings.CutPrefix(k, "project:"); ok {
			l, err := m.all(c, project)
			if err != nil {
				return nil, nil, err
			}
			n := 0
			for _, x := range l {
				if x.may(c, stream) {
					add(x)
					n++
				}
			}
			if n == 0 {
				missing = append(missing, k)
			}
			continue
		}
		x, err := m.known(c, k)
		if err != nil && fault.From(err).Code != "NOT-FOUND" {
			return nil, nil, err
		}
		if err != nil || !x.may(c, stream) {
			missing = append(missing, k)
			continue
		}
		add(x)
	}
	if len(out) > mostAtOnce {
		return nil, nil, fault.New(422, "LOG-MANY-SOURCES", "These are more than 50 sources.", "Choose fewer of them, or the whole journal.")
	}
	return out, missing, nil
}

// all are the sources of a project, or of every project and none with "*".
// What the helper lists is not among them.
func (m *Module) all(ctx context.Context, project string) (out []*from, err error) {
	meta, err := m.meta(ctx)
	if err != nil {
		return nil, err
	}
	for _, kind := range []string{"container", "program", "release"} {
		o := m.origin(kind)
		if o == nil {
			continue
		}
		for _, i := range o.LogItems() {
			if project != "*" && (project == "" || i.At.Project != project) {
				continue
			}
			x := &from{}
			x.item(o, i)
			x.Meta = meta[x.Key]
			if x.understand() == nil {
				out = append(out, x)
			}
		}
	}
	l, err := m.added(ctx, false)
	if err != nil {
		return nil, err
	}
	for _, a := range l {
		if project != "*" && (project == "" || a.Project != project) {
			continue
		}
		if x, err := m.known(ctx, logapi.Added+":"+a.ID); err == nil {
			out = append(out, x)
		}
	}
	return out, nil
}

// ---- reading one source ------------------------------------------------------

func (x *from) source(c *core.Ctx, columns []string) (Source, error) {
	s := Source{Object: x.at, Name: x.Name, File: x.Kind == logapi.File || x.Kind == logapi.Added || x.Kind == logapi.Path}
	if x.origin != nil {
		var err error
		if s, err = x.origin.LogSource(c, x.id); err != nil {
			return s, err
		}
		s.Name = x.Name
	} else {
		s.Open = func(p logapi.Place) (*rpc.Call, error) {
			p.Zone, p.Age, p.Named = x.Zone, x.Age, true
			if s.File { // a view asks for times, not for places
				p.At, p.Since = p.Since, 0
			}
			if x.worker {
				return core.Open(c, c.Worker(), logapi.OpFollow, logapi.FileIn{Path: x.target.Path, Place: p})
			}
			return core.Open(c, c.Helper(), logapi.OpFollow, logapi.FollowIn{Kind: x.target.Kind, Name: x.target.Name, Place: p})
		}
	}
	s.Key, s.Read, s.Columns = x.Key, x.reader, columns
	return s, nil
}

func (x *from) around(c *core.Ctx, m *Module, in logapi.AroundIn) (logapi.AroundOut, error) {
	in.Hide = m.hides()
	if x.origin != nil {
		return x.origin.LogAround(c, x.id, in)
	}
	in.Target = x.target
	if x.worker {
		in.Hide = scan.Hide{}
		return core.Call[logapi.AroundOut](c, c.Worker(), logapi.OpAround, in)
	}
	return core.Call[logapi.AroundOut](c, c.Helper(), logapi.OpAround, in)
}

// hides are the rules for secrets for the helper and the broker. They never go
// to a worker, which belongs to the account of a person.
func (m *Module) hides() (h scan.Hide) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stored != nil {
		h.Prints = append(h.Prints, *m.stored)
	}
	h.Own = slices.Clone(m.own)
	return h
}

// columns reads the fields that a person wants to see beside the text.
func columns(r *fields.Reader, e *Entry, names []string) (level string, out map[string]string) {
	level = e.Level
	if level == "" || level == logline.Info {
		level = cmp.Or(scan.Level(r, e.Text), level)
	}
	if len(names) == 0 {
		return level, nil
	}
	l, _ := r.Read(e.Text)
	for _, n := range names {
		if v := l.Get(n); len(v) > 0 && v[0] != "" {
			if out == nil {
				out = map[string]string{}
			}
			out[n] = cut(v[0], 200)
		}
	}
	return level, out
}

func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "…"
}

// ---- what people have set for sources ----------------------------------------

func (m *Module) meta(ctx context.Context) (map[string]Meta, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT key,zone,format,own,kept,seen FROM log_meta`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Meta{}
	for rows.Next() {
		var k string
		var x Meta
		if err := rows.Scan(&k, &x.Zone, &x.Format, &x.Own, &x.Kept, &x.Seen); err != nil {
			return nil, err
		}
		out[k] = x
	}
	return out, rows.Err()
}

type listIn struct {
	Project string `json:"project,omitempty"`
}

type listOut struct {
	Sources  []Listed      `json:"sources"`
	Projects []core.Object `json:"projects"` // that have at least one source
	// Missing says why the logs of the system are not in the list.
	Missing *fault.Fault `json:"missing,omitempty"`
	Formats []string     `json:"formats"`
}

// list shows all sources that the person may read.
func (m *Module) list(c *core.Ctx, in listIn) (out listOut, err error) {
	out.Sources, out.Projects, out.Formats = []Listed{}, []core.Object{}, fields.Formats()
	which := cmp.Or(in.Project, "*")
	l, err := m.all(c, which)
	if err != nil {
		return out, err
	}
	names := map[string]string{}
	if w := m.places(); w != nil {
		for _, o := range w.All() {
			names[o.ID] = o.Name
		}
	}
	seen := map[string]bool{}
	for _, x := range l {
		if !x.may(c, false) {
			continue
		}
		x.ProjectName = names[x.Project]
		if x.Project != "" && !seen[x.Project] {
			seen[x.Project] = true
			out.Projects = append(out.Projects, core.Object{Kind: "project", ID: x.Project, Name: x.ProjectName, Project: x.Project})
		}
		out.Sources = append(out.Sources, x.Listed)
	}
	if in.Project == "" {
		meta, err := m.meta(c)
		if err != nil {
			return out, err
		}
		sys, err := core.Call[[]logapi.Source](c, c.Helper(), logapi.OpSources, struct{}{})
		if err != nil {
			out.Missing = fault.From(err)
		}
		everything := c.MayAll("logs.read")
		for _, s := range sys {
			key := s.Kind
			if s.Name != "" {
				key += ":" + s.Name
			}
			if !everything && (s.Kind != logapi.Service || !c.May("logs.read", core.Object{Kind: "service", ID: s.Name})) {
				continue
			}
			out.Sources = append(out.Sources, Listed{Key: key, Kind: s.Kind, Name: cmp.Or(s.Name, s.Kind), Path: s.Path, Service: s.Service, Size: s.Size, Meta: meta[key]})
		}
	}
	slices.SortStableFunc(out.Projects, func(a, b core.Object) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// SetIn changes how a source is read (LOG-01-E2, LOG-04) or marks it as one
// that is never shortened (LOG-08).
type SetIn struct {
	Key    string  `json:"key"`
	Zone   *string `json:"zone,omitempty"`
	Format *string `json:"format,omitempty"`
	Own    *string `json:"own,omitempty"`
	Kept   *bool   `json:"kept,omitempty"`
}

func (m *Module) set(c *core.Ctx, in SetIn) (Meta, error) {
	x, err := m.known(c, in.Key)
	if err != nil || !x.may(c, false) || !c.MayAt("logs.manage", x.at) {
		return Meta{}, gone
	}
	n := x.Meta
	if in.Zone != nil {
		if _, err := scan.ZoneBy(*in.Zone); err != nil {
			return n, err
		}
		n.Zone = *in.Zone
	}
	if in.Format != nil {
		n.Format, n.Own, n.Seen = *in.Format, "", ""
	}
	if in.Own != nil && *in.Own != "" {
		if err := ownPattern(*in.Own); err != nil {
			return n, err
		}
		n.Format, n.Own = fields.Own, *in.Own
	}
	if in.Kept != nil {
		n.Kept = *in.Kept
	}
	if _, err := logapi.Reader(logapi.Target{Format: n.Format, Own: n.Own}); err != nil {
		return n, err
	}
	if n.Format == fields.Own && n.Own == "" {
		return n, fault.Invalid("own", "Enter a pattern.")
	}
	c.Note("source", x.Name)
	c.Note("zone", n.Zone)
	c.Note("format", n.Format)
	c.Note("kept", n.Kept)
	return n, m.k.Tx(c, func(tx *sql.Tx) error {
		if n == (Meta{}) {
			_, err := tx.Exec(`DELETE FROM log_meta WHERE key=?`, in.Key)
			return err
		}
		_, err := tx.Exec(`INSERT INTO log_meta VALUES (?,?,?,?,?,?) ON CONFLICT (key) DO UPDATE SET zone=excluded.zone, format=excluded.format, own=excluded.own, kept=excluded.kept, seen=excluded.seen`, in.Key, n.Zone, n.Format, n.Own, n.Kept, n.Seen)
		return err
	})
}

var named = regexp.MustCompile(`\(\?P?<[A-Za-z_]\w*>`)

func ownPattern(s string) error {
	if len(s) > 1000 {
		return fault.Invalid("own", "Enter a pattern of at most 1,000 characters.")
	}
	if _, err := regexp.Compile(s); err != nil {
		return fault.Invalid("own", "This pattern cannot be read.").WithDetail(err.Error())
	}
	if !named.MatchString(s) {
		return fault.Invalid("own", "Name at least one field, such as (?P<status>\\d+).")
	}
	return nil
}
