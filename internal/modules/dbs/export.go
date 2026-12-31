package dbs

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/db/dialect"
	"github.com/nova-desktop/nova/internal/db/judge"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dbs/tables"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/dbs"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

const (
	exportTime = 24 * time.Hour
	exportText = 1 << 20
	sampleRows = 200
)

// OutIn says what goes out: a table with filters, or the result of a query.
type OutIn struct {
	Connection string             `json:"connection"`
	Schema     string             `json:"schema,omitempty"`
	Name       string             `json:"name,omitempty"`
	Text       string             `json:"text,omitempty"`
	Values     map[string]db.Cell `json:"values,omitempty"`
	Columns    []string           `json:"columns,omitempty"`
	Filters    []dialect.Filter   `json:"filters,omitempty"`
	Sort       []dialect.Sort     `json:"sort,omitempty"`
}

func (in OutIn) Object() core.Object { return OneIn{in.Connection}.Object() }

type ExportIn struct {
	OutIn
	Format tables.Format `json:"format"`
	// Cover puts stand-ins in the place of personal data.
	Cover bool `json:"cover"`
}

type ExportFileIn struct {
	ExportIn
	Folder safefs.Name `json:"folder"`
	File   safefs.Name `json:"file"`
}

type ExportLook struct {
	Rows     int64    `json:"rows"` // -1 unknown
	Exact    bool     `json:"exact"`
	Bytes    int64    `json:"bytes"` // estimated, as separated text
	Personal []string `json:"personal"`
	Limit    int64    `json:"limit"` // of this connection, -1 without one
	// TooMany: above the limit, so the export is refused.
	TooMany bool `json:"tooMany"`
	// Approval tells whether another person can be asked to allow it.
	Approval bool `json:"approval"`
}

// outlet is one export while it runs. All its questions see the same moment.
type outlet struct {
	m    *Module
	c    *core.Ctx
	x    *Connection
	in   OutIn
	s    *db.Session
	d    dialect.Dialect
	t    *dialect.Table // nil for a query
	sql  string
	args []db.Cell
	// limited is the same with a limit, for counting and for samples.
	limited func(n int64) string
	names   []string // columns of a table
}

// out opens a read-only session with one consistent moment and lets fn use it.
func (m *Module) out(c *core.Ctx, x *Connection, in OutIn, statements bool, fn func(ctx context.Context, o *outlet) error) error {
	s, err := m.open(c, x, true)
	if err != nil {
		return err
	}
	defer s.Close() // and with it the step
	o := &outlet{m: m, c: c, x: x, in: in, s: s}
	if o.d, err = dialect.For(s.Hello); err != nil {
		return err
	}
	if err := s.Begin(c, db.Begin{ReadOnly: true, Snapshot: true, HoldMs: holdLong.Milliseconds()}); err != nil {
		return explain(err, x)
	}
	if in.Text != "" {
		err = o.query()
	} else {
		err = o.table(statements)
	}
	if err == nil {
		err = fn(c, o)
	}
	if err != nil && c.Err() != nil {
		return c.Err()
	}
	return explain(err, x)
}

func (o *outlet) table(statements bool) error {
	in := o.in
	if err := fits(in.Filters, in.Sort); err != nil {
		return err
	}
	t, err := o.d.Table(o.c, o.s, dialect.Name{Schema: in.Schema, Name: in.Name})
	if err != nil {
		return err
	}
	o.t = &t
	for _, c := range t.Columns {
		// Statements must not name what the database computes itself.
		if (len(in.Columns) == 0 || slices.Contains(in.Columns, c.Name)) && !(statements && c.Computed && !c.Counting) {
			o.names = append(o.names, c.Name)
		}
	}
	for _, n := range in.Columns {
		if !slices.ContainsFunc(t.Columns, func(c dialect.Column) bool { return c.Name == n }) {
			return fault.Invalid("columns", "The table has no column “"+n+"” any more.")
		}
	}
	if len(o.names) == 0 {
		return fault.Invalid("columns", "Choose at least one column.")
	}
	cols, err := quoted(o.d, t, o.names)
	if err != nil {
		return err
	}
	q, err := o.d.Count(t, in.Filters)
	if err != nil {
		return err
	}
	from, ok := strings.CutPrefix(q.SQL, "SELECT count(*)")
	if !ok {
		return errors.New("dbs: a count in an unknown form")
	}
	o.sql, o.args = "SELECT "+strings.Join(cols, ", ")+from, q.Args
	o.limited = func(n int64) string { return "SELECT 1" + from + " LIMIT " + strconv.FormatInt(n, 10) }
	for i, s := range in.Sort {
		if !slices.ContainsFunc(t.Columns, func(c dialect.Column) bool { return c.Name == s.Column }) {
			return fault.Invalid("sort", "The table has no column “"+s.Column+"” any more.")
		}
		n, err := o.d.Quote(s.Column)
		if err != nil {
			return err
		}
		o.sql += map[bool]string{true: " ORDER BY ", false: ", "}[i == 0] + n
		if s.Down {
			o.sql += " DESC"
		}
	}
	return nil
}

func (o *outlet) query() error {
	in := o.in
	if in.Name != "" || len(in.Columns)+len(in.Filters)+len(in.Sort) > 0 {
		return fault.Invalid("text", "Choose the columns and the order in the query itself.")
	}
	if len(in.Text) > exportText {
		return fault.Invalid("text", "This text is too long.")
	}
	l, err := split(o.x, in.Text)
	if err != nil {
		return err
	}
	if len(l) != 1 || !l[0].Reads {
		return fault.New(422, "DBS-ONLY-READS", "Only the result of a single query that reads can be exported.", "Choose one statement that begins with SELECT.")
	}
	if err := forbidden(l[0]); err != nil {
		return err
	}
	if o.sql, o.args, err = bind(o.x, l[0].Text, in.Values); err != nil {
		return err
	}
	o.limited = func(n int64) string {
		s, ok := l[0].Limit(int(n))
		if !ok {
			return ""
		}
		s, _, err := bind(o.x, s, in.Values)
		if err != nil {
			return ""
		}
		return s
	}
	return nil
}

// count tells how many rows there are, at most n+1, without reading all.
// known is false where only the reading itself can tell.
func (o *outlet) count(ctx context.Context, n int64, wait time.Duration) (rows int64, known bool, err error) {
	q := o.limited(n + 1)
	if q == "" {
		return 0, false, nil
	}
	// The question may fail although the query is right, for example because
	// two columns have one name. A failure must not end the step.
	err = halve(ctx, o.s, []string{q}, func(ctx context.Context, l []string) error {
		rows, err = counted(ctx, o.s, dialect.Statement{SQL: "SELECT count(*) FROM (" + l[0] + "\n) AS nova_rows", Args: o.args}, wait.Milliseconds())
		known = err == nil
		return err
	}, func(string, *db.Failure) error { return nil })
	return rows, known, err
}

// limit is how many rows may leave this connection without an approval.
func (m *Module) limit(x *Connection) int64 {
	if x.Label != Production {
		return -1
	}
	return int64(m.k.Settings.Int(setExport))
}

func (o *outlet) tooMany(limit, rows int64) error {
	f := fault.Spec("DBS-14-E1").With("limit", limit)
	if rows >= 0 {
		f = f.With("rows", rows)
	}
	f.Message = "More than " + thousands(limit) + " rows from production need an approval."
	f.Next = "Export fewer rows with a filter. Whoever may change the settings of databases can also raise the limit."
	return f
}

// personal are the columns of this export that seem to hold personal data.
func (o *outlet) personal(cols []db.Column) []string {
	l := make([]dialect.Column, len(cols))
	for i, c := range cols {
		l[i] = dialect.Column{Name: c.Name, Class: c.Class}
	}
	return personal(l)
}

// guard refuses to give away covered content: open under its own name, or on a
// detour, by a filter, by the order, or in a query under another name. Whoever
// has uncovered the columns before may do all of it.
func (o *outlet) guard(open bool, cols []db.Column) error {
	gives := open && len(o.personal(cols)) > 0
	var t dialect.Table // a query is uncovered as a table without a name
	if o.t != nil {
		t = *o.t
		gives = gives || reveals(personal(t.Columns), o.in.Filters, o.in.Sort) != nil
	} else {
		for _, n := range namesIn(o.x.Kind, o.in.Text) {
			gives = gives || !slices.ContainsFunc(cols, func(c db.Column) bool { return strings.EqualFold(c.Name, n) })
		}
	}
	_, err := o.m.covered(o.c, o.x, t, gives)
	return err
}

var wordRule = regexp.MustCompile(`[\pL_][\pL\pN_]*`)

// namesIn are the words of a query that look like columns with personal data.
func namesIn(kind, text string) (out []string) {
	for _, w := range wordRule.FindAllString(judge.Cover(kind, text), -1) {
		if personalRule.MatchString(camel.ReplaceAllString(w, "${1}_$2")) {
			out = append(out, w)
		}
	}
	return out
}

func (m *Module) exportLook(c *core.Ctx, in OutIn) (ExportLook, error) {
	out := ExportLook{Rows: -1, Personal: []string{}}
	x, err := m.find(c, in.Connection)
	if err != nil {
		return out, err
	}
	out.Limit = m.limit(x)
	return out, m.out(c, x, in, false, func(ctx context.Context, o *outlet) error {
		// A few rows show the columns and how much a row takes.
		var n counter
		var w *tables.Writer
		q, rows := o.sql, int64(0)
		if o.t != nil {
			q += " LIMIT " + strconv.Itoa(sampleRows)
		}
		if _, err := o.s.Run(ctx, db.Query{SQL: q, Args: o.args, Rows: sampleRows, TimeoutMs: 20_000}, func(cols []db.Column) error {
			if err := o.guard(false, cols); err != nil {
				return err
			}
			out.Personal = o.personal(cols)
			w, err = tables.Write(&n, tables.Format{Kind: tables.CSV}, cols, tables.Target{})
			return err
		}, func(l [][]db.Cell) error {
			for _, r := range l {
				rows++
				for i := range r {
					if r[i].Size > 0 && !r[i].Binary { // shortened, which does not matter here
						n += counter(r[i].Size - len(r[i].Text))
						r[i].Size = 0
					} else if r[i].Binary {
						n += counter(2 * r[i].Size)
						r[i] = db.Null()
					}
				}
				if err := w.Row(r); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
		if w != nil {
			_ = w.Close()
		}
		if o.t != nil && len(in.Filters) == 0 && o.t.Rows > 1_000_000 {
			out.Rows = o.t.Rows // counting all of them would take too long
		} else {
			r, known, err := o.count(ctx, 10_000_000, 15*time.Second)
			switch {
			case db.Is(err, db.FailTimeout):
			case err != nil:
				return err
			case known:
				out.Rows, out.Exact = r, r <= 10_000_000
			}
		}
		if rows > 0 && out.Rows >= 0 {
			out.Bytes = int64(float64(n) / float64(rows) * float64(out.Rows))
		}
		out.TooMany = out.Limit >= 0 && out.Rows > out.Limit
		return nil
	})
}

type counter int64

func (n *counter) Write(p []byte) (int, error) { *n += counter(len(p)); return len(p), nil }

type ExportDone struct {
	Rows     int64       `json:"rows"`
	Bytes    int64       `json:"bytes"`
	Path     safefs.Name `json:"path,omitempty"`
	Personal bool        `json:"personal"` // personal data are in it as they are
	Lost     int64       `json:"lost"`     // signs that the character set does not have
}

// export reads and writes. begin is called when nothing can be refused any
// more, and gives the place to write to.
func (m *Module) export(c *core.Ctx, x *Connection, in ExportIn, begin func() (io.Writer, error), each func(rows int64)) (out ExportDone, err error) {
	if err := in.Format.Check(); err != nil {
		return out, err
	}
	if in.Text != "" && in.Format.Kind == tables.SQL {
		return out, fault.Invalid("format", "Statements need a table. Choose another format for the result of a query.")
	}
	limit := m.limit(x)
	var n counter
	err = m.out(c, x, in.OutIn, in.Format.Kind == tables.SQL, func(ctx context.Context, o *outlet) error {
		if limit >= 0 {
			rows, known, err := o.count(ctx, limit, 5*time.Minute)
			if err != nil {
				return err
			}
			if known && rows > limit {
				return o.tooMany(limit, rows)
			}
		}
		var w *tables.Writer
		var hide []int
		var cols []db.Column
		var stand *standIns
		start := func() error {
			target := tables.Target{Kind: x.Kind}
			if o.t != nil {
				var err error
				if target.Table, err = o.d.Named(o.t.Name); err != nil {
					return err
				}
				if target.Columns, err = quoted(o.d, *o.t, o.names); err != nil {
					return err
				}
			}
			to, err := begin()
			if err != nil {
				return err
			}
			w, err = tables.Write(io.MultiWriter(to, &n), in.Format, cols, target)
			return err
		}
		if _, err := o.s.Run(ctx, db.Query{SQL: o.sql, Args: o.args, Stream: true, Whole: true, TimeoutMs: exportTime.Milliseconds()}, func(l []db.Column) error {
			cols = l
			if err := o.guard(!in.Cover, l); err != nil {
				return err
			}
			names := o.personal(l)
			out.Personal = !in.Cover && len(names) > 0
			if in.Cover && len(names) > 0 {
				stand = newStandIns()
				for i, c := range l {
					if slices.Contains(names, c.Name) {
						hide = append(hide, i)
					}
				}
			}
			return nil
		}, func(l [][]db.Cell) error {
			if w == nil {
				if err := start(); err != nil {
					return err
				}
			}
			for _, r := range l {
				if limit >= 0 && w.Rows >= limit { // where counting was not possible
					return o.tooMany(limit, -1)
				}
				for _, i := range hide {
					r[i] = stand.of(r[i], cols[i].Class)
				}
				if err := w.Row(r); err != nil {
					return err
				}
			}
			each(w.Rows)
			return nil
		}); err != nil {
			return err
		}
		if w == nil {
			if err := start(); err != nil {
				return err
			}
		}
		if err := w.Close(); err != nil {
			return err
		}
		out.Rows, out.Bytes, out.Lost = w.Rows, int64(n), w.Lost()
		return nil
	})
	return out, err
}

// about writes down what leaves the database (DBS-14: table, columns, count and
// target), but no values and no text of a query.
func (m *Module) about(c *core.Ctx, x *Connection, in ExportIn, target string) {
	c.Note("connection", x.Name)
	if in.Text != "" {
		c.Note("query", short(judge.Cover(x.Kind, in.Text), 2000))
	} else {
		c.Note("table", in.Name)
	}
	if len(in.Columns) > 0 {
		c.Note("columns", in.Columns)
	}
	c.Note("format", in.Format.Kind)
	c.Note("target", target)
}

func (m *Module) exported(c *core.Ctx, x *Connection, in ExportIn, out ExportDone) {
	name := in.Name
	if in.Text != "" {
		name = ""
	}
	c.EmitFor("database.exported", x.object(), core.Data{"database": x.Name, "table": name, "count": out.Rows, "personal": out.Personal})
}

var endings = map[string]string{tables.CSV: ".csv", tables.XLSX: ".xlsx", tables.JSON: ".json", tables.SQL: ".sql"}

func (m *Module) exportDown(c *core.Ctx, in ExportIn, s *rpc.Stream) error {
	x, err := m.find(c, in.Connection)
	if err != nil {
		return err
	}
	m.about(c, x, in, "browser")
	name := in.Name
	if in.Text != "" {
		name = "result"
	}
	begun, rows := false, int64(0)
	out, err := m.export(c, x, in, func() (io.Writer, error) {
		begun = true
		return s, s.Send(filapi.Head{Name: strings.Map(plainSign, name) + endings[in.Format.Kind], Type: "application/octet-stream"})
	}, func(n int64) { rows = n })
	if err != nil && begun {
		// What has arrived has left the database, even if the rest did not.
		out.Rows = rows
	}
	c.Note("rows", out.Rows)
	c.Note("includesPersonal", out.Personal)
	if begun {
		m.exported(c, x, in, out)
	}
	return err
}

// plainSign keeps what every system allows in the name of a file.
func plainSign(r rune) rune {
	if r < ' ' || strings.ContainsRune(`/\:*?"<>|`, r) {
		return '_'
	}
	return r
}

func (m *Module) exportFile(c *core.Ctx, in ExportFileIn) (core.JobInfo, error) {
	x, err := m.find(c, in.Connection)
	if err != nil {
		return core.JobInfo{}, err
	}
	if err := in.Folder.CheckPath(); err != nil {
		return core.JobInfo{}, err
	}
	if in.File.Check() != nil {
		return core.JobInfo{}, fault.Invalid("file", "This is no name for a file.")
	}
	path := in.Folder.Join(in.File)
	m.about(c, x, in.ExportIn, path.Display())
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "databases.export", Title: "Export to “" + in.File.Display() + "”", Object: c.Target, CanStop: true, StopEffect: "The unfinished file is removed."}, func(j *core.Job) (any, error) {
		out, err := m.exportTo(j, x, in)
		if err != nil {
			if j.Err() != nil {
				return nil, j.Err()
			}
			return nil, err
		}
		if err := j.Record("done", core.Data{"table": in.Name, "rows": out.Rows, "includesPersonal": out.Personal, "target": path.Display()}); err != nil {
			m.k.Log.Warn("an export could not be recorded", "err", err)
		}
		m.exported(j.Ctx, x, in.ExportIn, out)
		return out, nil
	})
}

func (m *Module) exportTo(j *core.Job, x *Connection, in ExportFileIn) (out ExportDone, err error) {
	ctx, cancel := context.WithCancel(j.Ctx)
	defer cancel() // without its end the worker throws the unfinished file away
	var call *rpc.Call
	refused := func(err error) error { // the worker says why it takes no more
		if call == nil || j.Err() != nil {
			return err
		}
		if _, why := call.Result(); why != nil {
			return why
		}
		return err
	}
	broken := false
	out, err = m.export(j.Ctx, x, in.ExportIn, func() (io.Writer, error) {
		if call, err = core.Open(j.Ctx.With(ctx), j.Worker(), dbs.OpExportWrite, dbs.ExportWrite{Folder: in.Folder, File: in.File}); err != nil {
			return nil, err
		}
		j.Step("Writing the file")
		return writes(func(p []byte) (int, error) {
			n, err := call.Write(p)
			broken = broken || err != nil
			return n, err
		}), nil
	}, func(n int64) { j.Progress(n, 0, "rows") })
	if call != nil {
		defer call.Close()
	}
	if err != nil {
		if broken {
			err = refused(err)
		}
		return out, err
	}
	if err := call.CloseSend(); err != nil {
		return out, refused(err)
	}
	f, err := call.Recv()
	if err != nil {
		return out, err
	}
	var w dbs.ExportWritten
	if err := decode(f, &w); err != nil {
		return out, err
	}
	out.Path = w.Path
	return out, nil
}

type writes func([]byte) (int, error)

func (w writes) Write(p []byte) (int, error) { return w(p) }

// ---- stand-ins -------------------------------------------------------------

// standIns replaces personal data. The same value gets the same stand-in
// within one export, so that rows still belong together. The key is random and
// kept nowhere: nobody can find out the value by trying.
type standIns struct{ mac hash.Hash }

func newStandIns() *standIns {
	key := make([]byte, sha256.Size)
	_, _ = rand.Read(key)
	return &standIns{hmac.New(sha256.New, key)}
}

var plain32 = base32.NewEncoding("abcdefghijkmnpqrstuvwxyz23456789").WithPadding(base32.NoPadding)

func (s *standIns) of(c db.Cell, class string) db.Cell {
	if c.Null || c.Text == "" {
		return c
	}
	s.mac.Reset()
	s.mac.Write([]byte(c.Text))
	sum := s.mac.Sum(nil)
	n := binary.BigEndian.Uint64(sum) >> 1
	word := plain32.EncodeToString(sum[8:18])
	if c.Binary {
		return db.Bytes(sum[:16])
	}
	day := time.Date(1900, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, int(n%36_500))
	switch class {
	case db.Number:
		return db.String(strconv.FormatUint(n%1_000_000_000, 10))
	case db.Date:
		return db.String(day.Format("2006-01-02"))
	case db.Time:
		return db.String(day.Add(time.Duration(n%86_400) * time.Second).Format("2006-01-02 15:04:05"))
	case db.JSON:
		b, _ := json.Marshal(word)
		return db.String(string(b))
	}
	if at := strings.IndexByte(c.Text, '@'); at > 0 && !strings.ContainsAny(c.Text, " \n") {
		return db.String(word + "@example.invalid")
	}
	return db.String(word)
}
