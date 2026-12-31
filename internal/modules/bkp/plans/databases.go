package plans

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/vault"
)

// Databases with a server of their own are copied by their own method, which
// gives one single moment (BKP-03). DBS knows them; this module only carries
// the bytes.

const kindDatabase = "database"

// dumpFile is the name of the one file in the part of a database.
const dumpFile = vault.Path("dump")

// Database is one that can be copied on this server.
type Database struct {
	ID, Name, Project string
	Bytes             int64 // -1 if not known
}

// DatabaseInfo is written into the copy beside the content.
type DatabaseInfo struct {
	Kind     string `json:"kind"`
	Version  string `json:"version"`
	Number   int    `json:"number"`
	Database string `json:"database"` // its name in the server
	Project  string `json:"project,omitempty"`
	Bytes    int64  `json:"bytes"` // size in the server, 0 if not known
}

// Databases is offered by DBS as "bkp.databases".
type Databases interface {
	All(ctx context.Context) []Database
	// Sees tells whether the person may know of the database.
	Sees(p *core.Person, id string) bool
	// Dump writes a copy of one moment. Without an error it is whole.
	Dump(c *core.Ctx, id string, to io.Writer) (DatabaseInfo, error)
	// Try loads a copy beside the original, looks whether it answers, and
	// removes it again. tables is -1 if it cannot be tried here.
	Try(c *core.Ctx, id string, info DatabaseInfo, size int64, write func(io.Writer) error) (tables int64, err error)
	// Beside loads a copy beside the original and gives its address to another
	// project, which is a copy of the first.
	Beside(c *core.Ctx, id string, info DatabaseInfo, size int64, write func(io.Writer) error, project string) (name string, err error)
}

func (m *Module) databases() (Databases, bool) {
	return core.Use[Databases](m.k, "bkp.databases")
}

// databaseSources belong to a plan through their project, or are chosen.
func (m *Module) databaseSources(ctx context.Context, p *Plan) (out []source) {
	d, ok := m.databases()
	if !ok {
		return nil
	}
	for _, x := range d.All(ctx) {
		if p.Everything || x.Project != "" && slices.Contains(p.Projects, x.Project) || slices.Contains(p.Databases, x.ID) {
			out = append(out, source{kind: kindDatabase, id: x.ID, name: x.Name, project: x.Project, bytes: x.Bytes})
		}
	}
	return out
}

// withDatabases adds the databases of projects that are copied by themselves.
func (m *Module) withDatabases(ctx context.Context, l []source) []source {
	d, ok := m.databases()
	if !ok {
		return l
	}
	for _, s := range slices.Clone(l) {
		if s.kind != kindProject {
			continue
		}
		for _, x := range d.All(ctx) {
			if x.Project == s.id && !slices.ContainsFunc(l, func(o source) bool { return o.kind == kindDatabase && o.id == x.ID }) {
				l = append(l, source{kind: kindDatabase, id: x.ID, name: x.Name, project: x.Project, bytes: x.Bytes})
			}
		}
	}
	return l
}

func (m *Module) databasePart(j *core.Job, s source, out *vault.Writer, list *vault.List, p *vault.Part, step func(int64)) error {
	d, ok := m.databases()
	if !ok {
		return fault.Unavailable("The part for databases")
	}
	r, w := io.Pipe()
	ctx, stop := context.WithCancel(j)
	defer stop()
	var info DatabaseInfo
	dumped := make(chan error, 1)
	go func() {
		var err error
		info, err = d.Dump(j.Ctx.With(ctx), s.id, meter{w, step})
		// The end of the content arrives only after a whole copy: a cut one
		// must not become a file.
		_ = w.CloseWithError(errOr(err, io.EOF))
		dumped <- err
	}()
	ids, n, err := out.Content(r)
	_ = r.CloseWithError(errOr(err, io.ErrClosedPipe))
	if err != nil {
		stop()
	}
	derr := <-dumped
	if derr != nil && (err == nil || !errors.Is(err, vault.ErrTargets)) {
		return refused(derr)
	}
	if err != nil {
		return err
	}
	if p.Detail, err = json.Marshal(info); err != nil {
		return err
	}
	at := m.now().UnixNano()
	p.Files, p.Bytes = 1, n
	return errors.Join(list.Add(vault.File{Path: "", Kind: "folder", Mode: 0o700, MTime: at}),
		list.Add(vault.File{Path: dumpFile, Kind: "file", Mode: 0o600, MTime: at, Size: n, Pieces: ids, Method: "database"}))
}

func errOr(err, or error) error {
	if err != nil {
		return err
	}
	return or
}

type meter struct {
	io.Writer
	step func(int64)
}

func (m meter) Write(b []byte) (int, error) {
	n, err := m.Writer.Write(b)
	m.step(int64(n))
	return n, err
}

// refused is BKP-03-E1: the other parts are copied all the same.
func refused(err error) error {
	x := fault.From(err)
	if x.Code == "PART-UNAVAILABLE" || errors.Is(err, context.Canceled) {
		return err
	}
	f := fault.Spec("BKP-03-E1").With("reason", x.Code)
	f.Message = "The database refused the copy: " + x.Message
	if x.Detail != "" {
		f = f.WithDetail(x.Detail)
	}
	return f
}

// tryMax is how large a copy may be to be loaded as a test. Larger ones would
// burden the server for hours; they are read and compared as files.
const tryMax = 2 << 30

func (m *Module) tryDatabase(j *core.Job, r *vault.Reader, p vault.Part, out *Test, left *int64) error {
	c := Check{Part: p.Name, What: "database", Name: p.Name}
	f, ok, err := r.Find(j, p.List, dumpFile)
	if err != nil {
		return err
	}
	var info DatabaseInfo
	if !ok || json.Unmarshal(p.Detail, &info) != nil {
		c.Why = "absent"
		out.Checks = append(out.Checks, c)
		return nil //nolint:nilerr // told in the result of the check
	}
	d, there := m.databases()
	if !there || f.Size > tryMax || f.Size > *left {
		return m.tryFiles(j, r, p, out)
	}
	n, err := d.Try(j.Ctx, p.ID, info, f.Size, func(w io.Writer) error { return r.File(j, f, w) })
	if err != nil && broken(err) {
		c.Why = "damaged"
		out.Checks = append(out.Checks, c)
		return nil
	}
	if j.Err() != nil {
		return j.Err()
	}
	if err != nil && fault.From(err).Code == "DBS-LOAD" {
		j.Logf("%s: %s", p.Name, fault.From(err).Message)
		c.Why = "damaged"
		out.Checks = append(out.Checks, c)
		return nil
	}
	if err != nil || n < 0 {
		// The server of the database is away, or this kind has no second place.
		// That says nothing about the copy, so it is at least read.
		if err != nil {
			j.Logf("%s: %s", p.Name, fault.From(err).Message)
		}
		return m.tryFiles(j, r, p, out)
	}
	*left -= f.Size
	c.OK, c.N = true, n
	out.Files, out.Bytes, out.Checks = out.Files+1, out.Bytes+f.Size, append(out.Checks, c)
	return nil
}

func databasesOf(o *opened, project string) (out []vault.Part) {
	for _, p := range o.full.Parts {
		var info DatabaseInfo
		if p.Kind == kindDatabase && json.Unmarshal(p.Detail, &info) == nil && info.Project == project {
			out = append(out, p)
		}
	}
	return out
}

// databasesAnew gives a restored project databases of its own, so that it does
// not write into those of the present one.
func (m *Module) databasesAnew(j *core.Job, o *opened, project string, out *ProjectOut) error {
	d, ok := m.databases()
	for _, p := range databasesOf(o, project) {
		if !ok {
			out.Notes = append(out.Notes, "database:"+p.Name)
			continue
		}
		j.Step("Restoring the database " + p.Name)
		var info DatabaseInfo
		f, there, err := o.Find(j, p.List, dumpFile)
		if err == nil && there {
			_ = json.Unmarshal(p.Detail, &info) // databasesOf has read it
			_, err = d.Beside(j.Ctx, p.ID, info, f.Size, func(w io.Writer) error { return o.File(j, f, w) }, out.Project)
		}
		if j.Err() != nil {
			return j.Err()
		}
		if err != nil || !there {
			if err != nil {
				j.Logf("%s: %s", p.Name, fault.From(explain(err)).Message)
			}
			out.Notes = append(out.Notes, "database:"+p.Name)
		}
	}
	return nil
}

// ---- For DBS (BKP-08) ------------------------------------------------------

// DatabaseCopy is one moment of a database.
type DatabaseCopy struct {
	Copy    string `json:"copy"`
	Name    string `json:"name"`
	At      string `json:"at"`
	Version string `json:"version"`
	Bytes   int64  `json:"bytes"`
	Tested  string `json:"tested,omitempty"`
}

// DatabaseCopies lists the copies that hold a database, the newest first.
func (m *Module) DatabaseCopies(ctx context.Context, id string) ([]DatabaseCopy, error) {
	out := []DatabaseCopy{}
	l, err := m.copies(ctx, `WHERE c.state IN ('complete','tested','damaged') ORDER BY c.at DESC LIMIT 500`)
	if err != nil {
		return out, err
	}
	for _, c := range l {
		if !slices.ContainsFunc(c.Held, func(h Held) bool { return h.State == "there" }) {
			continue
		}
		for _, p := range c.Parts {
			if p.Kind == kindDatabase && p.ID == id && p.Error == nil {
				out = append(out, DatabaseCopy{Copy: c.ID, Name: c.name(), At: c.At, Version: p.Version, Bytes: p.Bytes, Tested: c.Tested})
			}
		}
	}
	return out, nil
}

// LastDatabases tells when each database was copied last.
func (m *Module) LastDatabases(ctx context.Context) (map[string]string, error) {
	l, err := m.copies(ctx, `WHERE c.state IN ('complete','tested') ORDER BY c.at DESC LIMIT 200`)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, c := range l {
		for _, p := range c.Parts {
			if p.Kind == kindDatabase && p.Error == nil && out[p.ID] == "" {
				out[p.ID] = c.At
			}
		}
	}
	return out, nil
}

// OpenedDatabase is the content of a database in a copy.
type OpenedDatabase struct {
	Info DatabaseInfo
	Size int64
	At   time.Time
	Name string // the moment
	// Read writes the whole content. Close ends the reading of the copy.
	Read  func(ctx context.Context, w io.Writer) error
	Close func()
}

// OpenDatabase opens it for reading; Close it afterwards.
func (m *Module) OpenDatabase(ctx context.Context, copyID, id string) (*OpenedDatabase, error) {
	o, err := m.openCopy(ctx, copyID)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(o.full.Parts, func(p vault.Part) bool { return p.Kind == kindDatabase && p.ID == id })
	if i < 0 {
		o.Close()
		return nil, fault.NotFound()
	}
	p := o.full.Parts[i]
	x := &OpenedDatabase{Close: o.Close, At: core.ParseTime(o.copy.At), Name: o.copy.name()}
	f, ok, err := o.Find(ctx, p.List, dumpFile)
	if err == nil && !ok {
		err = vault.ErrDamaged
	}
	if err == nil {
		err = json.Unmarshal(p.Detail, &x.Info)
	}
	if err != nil {
		o.Close()
		return nil, explain(err)
	}
	x.Size, x.Read = f.Size, func(ctx context.Context, w io.Writer) error { return explain(o.File(ctx, f, w)) }
	return x, nil
}
