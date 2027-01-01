package dbs

import (
	"bufio"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/db/dialect"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dbs/tables"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/sto/disks"
)

const (
	uploadMax = 20 << 30
	sheetMax  = 512 << 20 // a spreadsheet of a person's folder has to be copied first
	fileLife  = 24 * time.Hour
	// importSpare stays free on the disk of the system.
	importSpare = 1 << 30
)

func (m *Module) dataActions() {
	k := m.k
	core.Stream(k, core.Action{Name: "databases.import.upload", Feature: "DBS-13", Risk: core.Change, Fresh: core.No}, m.upload)
	core.Handle(k, core.Action{Name: "databases.import.look", Feature: "DBS-13", Risk: core.View, Fresh: core.No, Timeout: 2 * time.Minute}, m.importLook)
	core.Handle(k, core.Action{Name: "databases.import", Feature: "DBS-13", Timeout: 2 * time.Minute}, m.importStart)
	core.Stream(k, core.Action{Name: "databases.import.rejected", Feature: "DBS-13", Risk: core.View, Fresh: core.No}, m.rejectedDown)
	core.Handle(k, core.Action{Name: "databases.import.back", Feature: "DBS-13", Risk: core.Change, Fresh: core.No, Timeout: 5 * time.Minute}, m.importBack)
	core.Handle(k, core.Action{Name: "databases.export.look", Feature: "DBS-14", Timeout: time.Minute}, m.exportLook)
	core.Stream(k, core.Action{Name: "databases.export", Feature: "DBS-14", Sensitive: true}, m.exportDown)
	core.Handle(k, core.Action{Name: "databases.export.file", Feature: "DBS-14", Sensitive: true, Timeout: 2 * time.Minute}, m.exportFile)
	k.OnStart(func(ctx context.Context) error {
		if err := m.sweepFiles(ctx, true); err != nil {
			k.Log.Warn("files of imports were not cleaned up", "err", err)
		}
		if _, err := k.Records.Exec(ctx, `UPDATE dbs_imports SET state='left' WHERE state='running'`); err != nil {
			return err
		}
		k.Every(10*time.Minute, func(ctx context.Context) {
			if err := errors.Join(m.sweepFiles(ctx, false), m.cleanImports(ctx)); err != nil && ctx.Err() == nil {
				k.Log.Warn("what imports have left was not cleaned up", "err", err)
			}
		})
		return nil
	})
}

// ---- files that wait in Core's own folder ----------------------------------

// Uploads and rejected lines are content of a person. They lie in the private
// folder of Core, only their owner can use them, and after a day they are gone.
func (m *Module) filesDir() string           { return filepath.Join(m.k.Dirs.Core(), "databases") }
func (m *Module) filePath(id string) string  { return filepath.Join(m.filesDir(), id) }
func (m *Module) removeFile(id string) error { return gone(os.Remove(m.filePath(id))) }

func gone(err error) error {
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// room makes the folder and tells how much may be written there.
func (m *Module) room() (int64, error) {
	if err := os.MkdirAll(m.filesDir(), 0o700); err != nil {
		return 0, err
	}
	d, err := os.Open(m.filesDir())
	if err != nil {
		return 0, err
	}
	defer d.Close()
	s, err := disks.Of(int(d.Fd()))
	return s.Free - importSpare, err
}

func noRoom(need int64) error {
	return fault.New(507, "DBS-FILE-SPACE", "There is not enough space on this server for the file.", "Make room, or put the file into a folder on a larger disk and choose it there.").With("need", need)
}

// newFile creates an empty private file. The record comes when it is complete.
func (m *Module) newFile() (id string, f *os.File, err error) {
	if err := os.MkdirAll(m.filesDir(), 0o700); err != nil {
		return "", nil, err
	}
	id = core.NewID()
	f, err = os.OpenFile(m.filePath(id), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	return id, f, err
}

func (m *Module) noteFile(ctx context.Context, person, connection, id, name, kind string, size int64) error {
	_, err := m.k.Records.Exec(ctx, `INSERT INTO dbs_files (id, person, connection, name, kind, size, at, until) VALUES (?,?,?,?,?,?,?,?)`,
		id, person, connection, name, kind, size, core.Now(), core.FormatTime(m.now().Add(fileLife)))
	return err
}

type keptFile struct {
	connection, name string
	size             int64
}

// fileOf finds a file of this person. That of another one does not exist.
func (m *Module) fileOf(c *core.Ctx, id, kind string) (f keptFile, err error) {
	err = m.k.DB().QueryRowContext(c, `SELECT connection, name, size FROM dbs_files WHERE id=? AND person=? AND kind=? AND until>?`, id, c.Person.ID, kind, core.FormatTime(m.now())).Scan(&f.connection, &f.name, &f.size)
	if errors.Is(err, sql.ErrNoRows) {
		err = fault.New(404, "DBS-FILE-GONE", "This file is no longer here. NOVA keeps such files for a day.", "Choose the file again.")
	}
	return f, err
}

// sweepFiles removes what is over a day old, and files without a record that
// an interrupted upload or export has left.
func (m *Module) sweepFiles(ctx context.Context, start bool) error {
	now := core.FormatTime(m.now())
	rows, err := m.k.DB().QueryContext(ctx, `SELECT id, until<? FROM dbs_files`, now)
	if err != nil {
		return err
	}
	defer rows.Close()
	known := map[string]bool{}
	var old []string
	for rows.Next() {
		var id string
		var over bool
		if err := rows.Scan(&id, &over); err != nil {
			return err
		}
		if known[id] = !over; over {
			old = append(old, id)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range old {
		if err := m.removeFile(id); err != nil {
			return err
		}
		if _, err := m.k.Records.Exec(ctx, `DELETE FROM dbs_files WHERE id=?`, id); err != nil {
			return err
		}
	}
	if _, err := m.k.Records.Exec(ctx, `DELETE FROM dbs_imports WHERE until<?`, now); err != nil {
		return err
	}
	l, err := os.ReadDir(m.filesDir())
	if err != nil {
		return gone(err)
	}
	for _, e := range l {
		// While Core runs, a file without a record may still be growing.
		i, err := e.Info()
		if err != nil || known[e.Name()] || !start && m.now().Sub(i.ModTime()) < fileLife {
			continue
		}
		if err := m.removeFile(e.Name()); err != nil {
			return err
		}
	}
	return nil
}

type UploadIn struct {
	Connection string `json:"connection"`
	Name       string `json:"name"`
	Size       int64  `json:"size"`
}

func (in UploadIn) Object() core.Object { return OneIn{in.Connection}.Object() }

type UploadOut struct {
	File string `json:"file"`
}

func (m *Module) upload(c *core.Ctx, in UploadIn, s *rpc.Stream) error {
	x, err := m.importable(c, in.Connection)
	if err != nil {
		return err
	}
	if in.Name == "" || len(in.Name) > 1000 || strings.ContainsAny(in.Name, "/\x00") {
		return fault.Invalid("name", "This is no name of a file.")
	}
	if in.Size <= 0 {
		return fault.New(422, "DBS-FILE-EMPTY", "This file is empty.", "Choose another file.")
	}
	if in.Size > uploadMax {
		return fault.New(413, "DBS-FILE-LARGE", "Files up to 20 GB can be sent through the browser.", "Copy the file to the server and choose it there.")
	}
	free, err := m.room()
	if err != nil {
		return err
	}
	if in.Size > free {
		return noRoom(in.Size)
	}
	id, f, err := m.newFile()
	if err != nil {
		return err
	}
	n, err := io.CopyBuffer(struct{ io.Writer }{f}, io.LimitReader(s.Reader(), in.Size+1), make([]byte, 256<<10))
	if err = errors.Join(err, f.Close()); err == nil && n != in.Size {
		err = fault.New(400, "INCOMPLETE", "The file did not arrive completely.", "Send it again.")
	}
	if err == nil {
		err = m.noteFile(c, c.Person.ID, x.ID, id, in.Name, "upload", n)
	}
	if err != nil {
		_ = m.removeFile(id)
		return err
	}
	c.Note("file", in.Name)
	c.Note("bytes", n)
	return s.Send(UploadOut{id})
}

type FileIn struct {
	File string `json:"file"`
}

// rejectedDown hands out the lines that were left out, with their reasons.
func (m *Module) rejectedDown(c *core.Ctx, in FileIn, s *rpc.Stream) error {
	k, err := m.fileOf(c, in.File, "rejected")
	if err != nil {
		return err
	}
	if _, err := m.find(c, k.connection); err != nil {
		return err
	}
	f, err := os.Open(m.filePath(in.File))
	if err != nil {
		return err
	}
	defer f.Close()
	if err := s.Send(filapi.Head{Name: k.name, Size: &k.size, Type: "application/octet-stream"}); err != nil {
		return err
	}
	_, err = io.CopyBuffer(struct{ io.Writer }{s}, f, make([]byte, 256<<10))
	return err
}

// ---- reading a file --------------------------------------------------------

// ImportFrom names the file: one that was sent before, or one on the server.
type ImportFrom struct {
	File string      `json:"file,omitempty"`
	Path filapi.Name `json:"path,omitempty"`
}

// source can be read several times. read counts the bytes for the progress.
type source struct {
	tables.Input
	read  atomic.Int64
	bytes int64 // of the file as it lies there
	close func()
}

func (m *Module) source(c *core.Ctx, x *Connection, in ImportFrom) (*source, error) {
	s := &source{close: func() {}}
	if (in.File == "") == (in.Path == "") {
		return nil, fault.Invalid("file", "Choose a file.")
	}
	if in.File != "" {
		k, err := m.fileOf(c, in.File, "upload")
		if err != nil {
			return nil, err
		}
		if k.connection != x.ID {
			return nil, fault.NotFound()
		}
		f, err := os.Open(m.filePath(in.File))
		if err != nil {
			return nil, err
		}
		s.close = func() { f.Close() }
		s.of(c, k.name, k.size, f)
		return s, nil
	}
	if err := in.Path.CheckPath(); err != nil {
		return nil, err
	}
	h, r, err := m.fromWorker(c, in.Path, "")
	if err != nil {
		return nil, err
	}
	defer r.Close()
	b := bufio.NewReader(r)
	if p, _ := b.Peek(4); string(p) == "PK\x03\x04" {
		// A spreadsheet has its table of contents at the end.
		if h.Full > sheetMax {
			return nil, fault.New(422, "DBS-FILE-SHEET", "This spreadsheet is too large to be read.", "Save the sheet as separated text (CSV) and choose that file.")
		}
		free, err := m.room()
		if err != nil {
			return nil, err
		}
		if h.Full > free {
			return nil, noRoom(h.Full)
		}
		id, f, err := m.newFile()
		if err != nil {
			return nil, err
		}
		_ = m.removeFile(id) // it lives as long as it is open
		s.close = func() { f.Close() }
		if _, err := io.Copy(f, b); err != nil {
			f.Close()
			return nil, err
		}
		s.of(c, h.Name, h.Full, f)
		return s, nil
	}
	s.Name, s.Size, s.bytes = h.Name, h.Full, h.Full
	s.Open = func() (io.ReadCloser, error) {
		_, r, err := m.fromWorker(c, in.Path, h.Version)
		if err != nil {
			return nil, err
		}
		return s.unpacked(r)
	}
	if p, _ := b.Peek(2); string(p) == "\x1f\x8b" {
		s.Size, s.Name = -1, strings.TrimSuffix(s.Name, ".gz")
	}
	return s, nil
}

func (s *source) of(ctx context.Context, name string, size int64, f *os.File) {
	s.Name, s.Size, s.bytes, s.At = name, size, size, reads{ctx, f}
	head := make([]byte, 2)
	if _, err := f.ReadAt(head, 0); err == nil && string(head) == "\x1f\x8b" {
		s.Size, s.Name = -1, strings.TrimSuffix(name, ".gz")
	}
	s.Open = func() (io.ReadCloser, error) {
		return s.unpacked(io.NopCloser(io.NewSectionReader(s.At, 0, size)))
	}
}

// reads stops when the wish is over.
type reads struct {
	ctx context.Context
	f   io.ReaderAt
}

func (r reads) ReadAt(p []byte, at int64) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.f.ReadAt(p, at)
}

type counting struct {
	io.ReadCloser
	n *atomic.Int64
}

func (c counting) Read(p []byte) (int, error) {
	n, err := c.ReadCloser.Read(p)
	c.n.Add(int64(n))
	return n, err
}

type unzipped struct {
	*gzip.Reader
	c io.Closer
}

func (u unzipped) Close() error { return u.c.Close() }

// unpacked reads through the usual compression of a single file.
func (s *source) unpacked(r io.ReadCloser) (io.ReadCloser, error) {
	s.read.Store(0)
	r = counting{r, &s.read}
	if s.Size >= 0 {
		return r, nil
	}
	z, err := gzip.NewReader(r)
	if err != nil {
		r.Close()
		return nil, fault.New(422, "DBS-FILE-DAMAGED", "This file is damaged or is not what its name says.", "Save it again in the program that made it.").WithDetail(err.Error())
	}
	return unzipped{z, r}, nil
}

// fromWorker reads a file with the rights of the person. version refuses a file
// that has changed since it was looked at.
func (m *Module) fromWorker(c *core.Ctx, path filapi.Name, version string) (h filapi.Head, r io.ReadCloser, err error) {
	call, err := core.Open(c, c.Worker(), "fil.download", filapi.DownloadIn{Paths: []filapi.Name{path}})
	if err != nil {
		return h, nil, err
	}
	f, err := call.Recv()
	if err == nil {
		err = decode(f, &h)
	}
	if err == nil && h.Version == "" {
		err = fault.Invalid("path", "Choose a single file.") // a folder would be packed
	}
	if err == nil && version != "" && h.Version != version {
		err = fault.New(409, "DBS-FILE-CHANGED", "The file has changed in the meantime.", "Look at it again.")
	}
	if err != nil {
		call.Close()
		return h, nil, err
	}
	return h, &workerFile{call: call}, nil
}

// workerFile are the raw pieces of a download, without the message at its end.
type workerFile struct {
	call *rpc.Call
	rest []byte
}

func (w *workerFile) Read(p []byte) (int, error) {
	for len(w.rest) == 0 {
		f, err := w.call.Recv()
		if err != nil {
			return 0, err
		}
		w.rest = f.Data
	}
	n := copy(p, w.rest)
	w.rest = w.rest[n:]
	return n, nil
}

func (w *workerFile) Close() error { w.call.Close(); return nil }

// ---- looking ---------------------------------------------------------------

// importable finds a connection into which data can be brought.
func (m *Module) importable(c *core.Ctx, id string) (*Connection, error) {
	x, err := m.find(c, id)
	switch {
	case err != nil:
		return nil, err
	case x.Level == LevelRead:
		return nil, readOnly(x)
	case x.Stage:
		return nil, ended()
	}
	return x, nil
}

func ended() error {
	return fault.New(409, "DBS-ENDED", "This version of MySQL gets no more repairs, so NOVA only reads and copies it.", "Move to MySQL 8.4 to change data here.")
}

type ImportLookIn struct {
	Connection string `json:"connection"`
	ImportFrom
	Format tables.Format `json:"format"`
	Sheet  string        `json:"sheet,omitempty"`
}

func (in ImportLookIn) Object() core.Object { return OneIn{in.Connection}.Object() }

type FileColumn struct {
	Name     string   `json:"name"`
	Type     string   `json:"type"` // the usual one of this database
	Class    string   `json:"class"`
	Empty    bool     `json:"empty"` // some rows have nothing here
	Examples []string `json:"examples"`
	// Ambiguous values are asked for: NOVA does not guess.
	Ambiguous *tables.Unsure `json:"ambiguous,omitempty"`
}

type BadLine struct {
	Line   int64  `json:"line"`
	Reason string `json:"reason"`
}

type ImportLook struct {
	Format  tables.Format `json:"format"`
	Columns []FileColumn  `json:"columns"`
	Rows    [][]db.Cell   `json:"rows"`
	Lines   *int64        `json:"lines,omitempty"`
	Exact   bool          `json:"exact"` // Lines are counted, not estimated
	Bad     []BadLine     `json:"bad"`   // among the shown rows
	Sheets  []string      `json:"sheets"`
	// Statements is only there for files of statements.
	Statements *StatementsLook `json:"statements,omitempty"`
	// BackRows is how many rows can be taken back as a whole in a table that
	// exists. A new table can always be removed again while nobody changed it.
	BackRows int `json:"backRows"`
}

func (m *Module) importLook(c *core.Ctx, in ImportLookIn) (ImportLook, error) {
	out := ImportLook{Columns: []FileColumn{}, Rows: [][]db.Cell{}, Sheets: []string{}, Bad: []BadLine{}, BackRows: copyRemoved}
	x, err := m.importable(c, in.Connection)
	if err != nil {
		return out, err
	}
	s, err := m.source(c, x, in.ImportFrom)
	if err != nil {
		return out, err
	}
	defer s.close()
	if in.Sheet != "" {
		in.Format.Sheet = in.Sheet
	}
	l, err := tables.See(s.Input, in.Format)
	if err != nil {
		return out, stopped(c, err)
	}
	out.Format = l.Format
	if l.Dump != nil {
		return out, m.dump(c, x, l.Dump)
	}
	if l.Format.Kind == tables.SQL {
		out.Statements, err = m.statementsLook(c, x, s, l.Format)
		return out, stopped(c, err)
	}
	out.Exact, out.Sheets = l.Exact, l.Sheets
	if out.Lines = &l.Lines; !l.Exact && l.Format.Kind == tables.XLSX {
		out.Lines = nil // the size of a packed file says nothing
	}
	for _, r := range l.Rows {
		out.Rows = append(out.Rows, r.Cells)
		if r.Bad != "" {
			out.Bad = append(out.Bad, BadLine{r.Line, r.Bad})
		}
	}
	return out, m.look(c, x, func(_ context.Context, _ *db.Session, d dialect.Dialect) error {
		for _, g := range l.Columns {
			out.Columns = append(out.Columns, FileColumn{Name: g.Name, Type: typeOf(d, x.Kind, g), Class: g.Class, Empty: g.Empty, Examples: g.Examples, Ambiguous: g.Unsure})
		}
		return nil
	})
}

// typeOf narrows the usual type by what all examples have in common.
func typeOf(d dialect.Dialect, kind string, g tables.Guess) string {
	switch {
	case g.Class == db.Number && g.Whole && g.Length <= 18:
		if kind == db.SQLite {
			return "INTEGER"
		}
		return "bigint"
	case g.Class == db.Time && !g.Zoned && kind == db.Postgres:
		return "timestamp without time zone"
	}
	return d.TypeFor(g.Class, g.Length)
}

// stopped tells a stop by a person or a time limit from a damaged file.
func stopped(ctx context.Context, err error) error {
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// dump answers for a copy of a whole database: which version it needs, and
// whether this one can take it.
func (m *Module) dump(c *core.Ctx, x *Connection, d *tables.Dump) error {
	if d.Kind != x.Kind && !(d.Kind == db.MySQL && x.Kind == db.MariaDB) {
		return fault.New(422, "DBS-COPY-KIND", "This is a copy of a database of another kind: "+kindNames[d.Kind]+" "+d.Version+".", "Choose a connection to such a database.").With("kind", d.Kind).With("version", d.Version)
	}
	if err := m.look(c, x, func(_ context.Context, s *db.Session, _ dialect.Dialect) error {
		major, minor := s.Hello.Number/10000, 0
		if x.Kind != db.Postgres { // PostgreSQL counts only the first number
			minor = s.Hello.Number / 100 % 100
		} else {
			d.Minor = 0
		}
		if d.Major > major || d.Major == major && d.Minor > minor {
			f := fault.Spec("DBS-13-E2").With("needs", d.Version).With("version", s.Hello.Version)
			f.Next = "It needs " + kindNames[d.Kind] + " " + d.Version + " or later. This one is " + s.Hello.Version + "."
			return f
		}
		return nil
	}); err != nil {
		return err
	}
	// Such a file may hold any statement, also for the server itself.
	return fault.New(422, "DBS-COPY-WHOLE", "This is a copy of a whole database, made from "+strings.TrimSpace(kindNames[d.Kind]+" "+d.Version)+". It cannot be loaded into a table.", "Load it with the program that made it, or export single tables as CSV and bring these in.").With("version", d.Version)
}

var kindNames = map[string]string{db.Postgres: "PostgreSQL", db.MySQL: "MySQL", db.MariaDB: "MariaDB", db.SQLite: "SQLite"}

// ---- starting --------------------------------------------------------------

const (
	Refuse = "refuse" // one bad line refuses the whole file
	Leave  = "leave"  // bad lines are left out
)

type ImportIn struct {
	TableIn
	ImportFrom
	Format   tables.Format     `json:"format"`
	Make     []dialect.Column  `json:"make,omitempty"` // of a new table
	Map      map[string]string `json:"map,omitempty"`  // column of the file: column of the table
	Exists   string            `json:"exists,omitempty"`
	BadLines string            `json:"badLines,omitempty"`
}

// Object is the table. A file of statements names its tables itself, so the
// person confirms the name of the connection.
func (in ImportIn) Object() core.Object {
	return core.Object{Kind: "table", ID: in.Connection, Name: in.Name}
}

type ImportDone struct {
	Rows       int64    `json:"rows"`    // written
	Skipped    int64    `json:"skipped"` // existed already
	Rejected   int64    `json:"rejected"`
	Statements int64    `json:"statements,omitempty"`
	File       string   `json:"file,omitempty"` // of the rejected lines
	Copy       string   `json:"copy,omitempty"` // takes the whole import back
	Unread     []string `json:"unread"`         // names in JSON that no column was chosen for
}

func (m *Module) importStart(c *core.Ctx, in ImportIn) (core.JobInfo, error) {
	x, err := m.importable(c, in.Connection)
	if err != nil {
		return core.JobInfo{}, err
	}
	if in.Exists == "" {
		in.Exists = "stop"
	}
	if in.BadLines == "" {
		in.BadLines = Refuse
	}
	switch {
	case !slices.Contains([]string{"skip", "replace", "stop"}, in.Exists):
		return core.JobInfo{}, fault.Invalid("exists", "Choose whether rows that exist are skipped, replaced or stop the import.")
	case in.BadLines != Refuse && in.BadLines != Leave:
		return core.JobInfo{}, fault.Invalid("badLines", "Choose whether bad lines are left out or refuse the file.")
	}
	s, err := m.source(c, x, in.ImportFrom)
	if err != nil {
		return core.JobInfo{}, err
	}
	defer s.close()
	// What is not said is seen again, for example without an earlier look.
	f := in.Format
	if f.Kind == "" || f.Kind == tables.Copy || f.Kind == tables.CSV && (f.Header == nil || f.Separator == "" || f.Charset == "") || f.Kind == tables.XLSX && f.Header == nil {
		l, err := tables.See(s.Input, f)
		if err != nil {
			return core.JobInfo{}, stopped(c, err)
		}
		if in.Format = l.Format; l.Dump != nil {
			return core.JobInfo{}, m.dump(c, x, l.Dump)
		}
	}
	if err := in.Format.Check(); err != nil {
		return core.JobInfo{}, err
	}
	c.Note("file", s.Name)
	c.Note("connection", x.Name)
	c.Note("table", in.Name)
	spec := core.JobSpec{Kind: "databases.import", CanStop: true, StopEffect: "What was brought in so far is taken back.", Heavy: true}
	if in.Format.Kind == tables.SQL {
		return m.startStatements(c, x, in, s, spec)
	}
	c.Target = core.Object{Kind: "table", ID: x.ID, Name: in.Name, Project: x.Project}
	if len(in.Make) > 0 && !c.MayAt("databases.structure", x.place()) {
		return core.JobInfo{}, fault.Forbidden("databases.structure")
	}
	// What can be refused is refused at once and not in a job.
	if err := m.look(c, x, func(ctx context.Context, q *db.Session, d dialect.Dialect) error {
		if len(in.Make) > 0 {
			if _, err := makeTable(d, in); err != nil {
				return err
			}
			if _, err := d.Table(ctx, q, in.table()); err == nil {
				return fault.New(409, "DBS-TABLE-EXISTS", "There is a table “"+in.Name+"” already.", "Choose another name, or bring the data into the existing table.")
			}
			return checkMap(in, madeOf(in))
		}
		t, err := d.Table(ctx, q, in.table())
		if err != nil {
			return err
		}
		if t.Kind == "view" || t.Kind == "materialized" {
			return fault.New(422, "DBS-VIEW", "“"+in.Name+"” is a view and holds no rows of its own.", "Choose a table.")
		}
		return checkMap(in, t)
	}); err != nil {
		return core.JobInfo{}, err
	}
	src, err := tables.Open(s.Input, in.Format, mapped(in))
	if err != nil {
		return core.JobInfo{}, stopped(c, err)
	}
	defer src.Close()
	if in.Format.Kind != tables.JSON {
		for n := range in.Map {
			if !slices.Contains(src.Columns(), n) {
				return core.JobInfo{}, fault.Invalid("map", "The file has no column “"+n+"”. Look at it again.")
			}
		}
	}
	spec.Title, spec.Object = "Bring “"+short(s.Name, 100)+"” into “"+in.Name+"”", c.Target
	spec.Locks = []string{"table:" + x.ID + "/" + in.Schema + "/" + in.Name}
	return m.k.Jobs.Start(c, spec, func(j *core.Job) (any, error) {
		s, err := m.source(j.Ctx, x, in.ImportFrom)
		if err != nil {
			return nil, err
		}
		defer s.close()
		out, err := (&intake{m: m, j: j, x: x, in: in, src: s}).rows()
		return m.imported(j, x, in, s.Name, out, err)
	})
}

// imported records how it went.
func (m *Module) imported(j *core.Job, x *Connection, in ImportIn, file string, out ImportDone, err error) (any, error) {
	if out.Unread == nil {
		out.Unread = []string{}
	}
	if err != nil {
		if j.Err() != nil {
			return nil, j.Err()
		}
		return nil, explain(err, x)
	}
	name := in.Name
	if in.Format.Kind == tables.SQL {
		name = ""
	}
	if err := j.Record("done", core.Data{"file": file, "table": name, "rows": out.Rows, "skipped": out.Skipped, "rejected": out.Rejected}); err != nil {
		m.k.Log.Warn("an import could not be recorded", "err", err)
	}
	j.EmitFor("database.imported", x.object(), core.Data{"database": x.Name, "table": name, "count": out.Rows, "rejected": out.Rejected})
	return out, nil
}

// mapped are the columns of the file that are wanted, in a steady order.
func mapped(in ImportIn) []string {
	l := make([]string, 0, len(in.Map))
	for n := range in.Map {
		l = append(l, n)
	}
	slices.Sort(l)
	return l
}

// madeOf is the table as it will be.
func madeOf(in ImportIn) dialect.Table {
	return dialect.Table{Object: dialect.Object{Name: in.table(), Kind: "table"}, Columns: in.Make}
}

func makeTable(d dialect.Dialect, in ImportIn) ([]dialect.Step, error) {
	return d.Edits(nil, in.table(), []dialect.Edit{{Do: "create-table", Columns: in.Make}})
}

func checkMap(in ImportIn, t dialect.Table) error {
	if len(in.Map) == 0 {
		return fault.Invalid("map", "Choose which column of the file goes into which column of the table.")
	}
	taken := map[string]bool{}
	for _, from := range mapped(in) {
		to := in.Map[from]
		i := slices.IndexFunc(t.Columns, func(c dialect.Column) bool { return c.Name == to })
		switch {
		case i < 0:
			return fault.Invalid("map", "The table has no column “"+to+"”.").With("column", to)
		case t.Columns[i].Computed && !t.Columns[i].Counting:
			return fault.Invalid("map", "The database computes “"+to+"” itself.").With("column", to)
		case taken[to]:
			return fault.Invalid("map", "Two columns of the file go into “"+to+"”.").With("column", to)
		}
		taken[to] = true
	}
	for _, c := range t.Columns {
		if !taken[c.Name] && !c.Nullable && !c.HasDefault && !c.Counting && !c.Computed {
			return fault.Invalid("map", "“"+c.Name+"” always needs a value, but no column of the file goes there.").With("column", c.Name)
		}
	}
	return nil
}

func rejectedOf(n, of int64) string {
	line, verb := "lines", "were"
	if of == 1 {
		line = "line"
	}
	if n == 1 {
		verb = "was"
	}
	return fmt.Sprintf("%s of %s %s %s rejected.", thousands(n), thousands(of), line, verb)
}

func decode(f rpc.Frame, out any) error {
	if f.Message == nil {
		return errors.New("dbs: an answer without its beginning")
	}
	return json.Unmarshal(f.Message, out)
}
