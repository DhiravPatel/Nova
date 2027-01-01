package dbs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/db/dialect"
	"github.com/nova-desktop/nova/internal/db/judge"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dbs/tables"
)

const (
	pieceMin = 32 << 10 // holds fewer statements than judge takes at once
	pieceMax = 15 << 20 // of one statement
	together = 100      // statements that are tried in one go
	sqlTime  = 30 * time.Minute
)

// pieces takes a file of any length apart. The last statement of what was read
// may go on, so it waits for the next piece.
type pieces struct {
	x    *Connection
	r    io.Reader
	buf  []byte
	size int
	line int64 // before buf
	end  bool
}

func (p *pieces) next() ([]judge.Statement, error) {
	for {
		for !p.end && len(p.buf) < p.size {
			b := make([]byte, p.size-len(p.buf))
			n, err := io.ReadFull(p.r, b)
			p.buf = append(p.buf, b[:n]...)
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				p.end = true
			} else if err != nil {
				return nil, err
			}
		}
		text := p.buf
		if !p.end { // not in the middle of a sign
			for i := 0; i < utf8.UTFMax && len(text) > 0 && !utf8.RuneStart(text[len(text)-1]); i++ {
				text = text[:len(text)-1]
			}
			if len(text) > 0 && text[len(text)-1] >= utf8.RuneSelf {
				text = text[:len(text)-1]
			}
		}
		if !utf8.Valid(text) {
			return nil, fault.New(422, "DBS-FILE-CHARSET", "This file has signs that do not belong to its character set.", "Choose the right character set.").With("line", p.line+1)
		}
		l, err := judge.Split(p.x.Kind, string(text))
		if p.end {
			p.buf = nil
			if err != nil {
				return nil, p.unread(err)
			}
			if len(l) == 0 {
				return nil, io.EOF
			}
			return p.at(l), nil
		}
		if err == nil && len(l) > 1 {
			l = l[:len(l)-1]
			done := l[len(l)-1].End
			l = p.at(l)
			p.line += int64(strings.Count(string(p.buf[:done]), "\n"))
			p.buf = append(p.buf[:0], p.buf[done:]...)
			p.size = pieceMin
			return l, nil
		}
		// One statement that is longer, or a text or comment that is still open.
		if p.size *= 2; p.size > pieceMax {
			if err != nil {
				return nil, p.unread(err)
			}
			return nil, fault.New(422, "DBS-STATEMENT-LONG", fmt.Sprintf("The statement in line %d is larger than 15 MB.", p.line+1), "Divide it, or bring in the rows as CSV.").With("line", p.line+1)
		}
	}
}

func (p *pieces) at(l []judge.Statement) []judge.Statement {
	for i := range l {
		l[i].Line += int(p.line)
	}
	return l
}

func (p *pieces) unread(err error) error {
	var e *judge.Error
	if errors.As(err, &e) {
		c := *e
		c.Line += int(p.line)
		return unread(&c)
	}
	return err
}

// statements gives each statement of a file to a function.
func (m *Module) statements(ctx context.Context, x *Connection, s *source, f tables.Format, each func(judge.Statement) error) error {
	r, err := tables.Text(s.Input, f.Charset)
	if err != nil {
		return err
	}
	defer r.Close()
	p := &pieces{x: x, r: r, size: pieceMin}
	for {
		l, err := p.next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		for _, st := range l {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err := each(st); err != nil {
				return err
			}
		}
	}
}

// fitsImport holds each statement to the rules of a query window. idle statements
// change nothing or only frame others: NOVA opens the step itself.
func (m *Module) fitsImport(c *core.Ctx, x *Connection, s judge.Statement) (idle bool, err error) {
	defer func() {
		if f := fault.From(err); err != nil && f != nil {
			g := f.With("line", s.Line)
			g.Message = fmt.Sprintf("Line %d: %s", s.Line, f.Message)
			delete(g.Data, "allow") // a pass is for single statements
			err = g
		}
	}()
	if err := forbidden(s); err != nil {
		return false, err
	}
	if s.Reads {
		return true, nil
	}
	if s.Changes == judge.Step {
		if (s.Verb == "begin" || s.Verb == "commit") && s.Object == "" {
			return true, nil
		}
		return false, fault.New(422, "DBS-STEPS", "Statements that take something back or name a point to go back to do not work in an import.", "Remove them from the file. NOVA brings in everything or nothing.")
	}
	for _, p := range needed(s) {
		if !c.MayAt(p, x.place()) {
			return false, fault.Forbidden(p)
		}
	}
	return false, (&run{m: m, c: c, x: x}).judge(s, -1)
}

type StatementsLook struct {
	Count int64            `json:"count"`
	Exact bool             `json:"exact"` // the whole file was read
	Verbs map[string]int64 `json:"verbs"`
	First []string         `json:"first"`
	// Final: this database makes some of them final at once, so the import
	// cannot be taken back if a later one fails.
	Final   bool      `json:"final"`
	Refused []BadLine `json:"refused"`
}

var errEnough = errors.New("dbs: enough was seen")

func (m *Module) statementsLook(c *core.Ctx, x *Connection, s *source, f tables.Format) (*StatementsLook, error) {
	out := &StatementsLook{Exact: true, Verbs: map[string]int64{}, First: []string{}, Refused: []BadLine{}}
	until := time.Now().Add(8 * time.Second)
	err := m.statements(c, x, s, f, func(st judge.Statement) error {
		out.Count++
		out.Verbs[st.Verb]++
		if len(out.First) < 20 {
			out.First = append(out.First, short(st.Text, 200))
		}
		out.Final = out.Final || !st.Reads && st.Changes != judge.Step && !st.Reversible
		if len(out.Refused) < reasonsIn {
			if _, err := m.fitsImport(c, x, st); err != nil {
				out.Refused = append(out.Refused, BadLine{int64(st.Line), fault.From(err).Message})
			}
		}
		if time.Now().After(until) {
			return errEnough
		}
		return nil
	})
	if errors.Is(err, errEnough) {
		out.Exact, err = false, nil
	}
	return out, err
}

func (m *Module) startStatements(c *core.Ctx, x *Connection, in ImportIn, s *source, spec core.JobSpec) (core.JobInfo, error) {
	if in.Name != x.Name {
		return core.JobInfo{}, fault.New(409, "DBS-RENAMED", "A file of statements can change every table. Confirm it with the name of the connection.", "Type “"+x.Name+"”.").With("name", x.Name)
	}
	if len(in.Make) > 0 || len(in.Map) > 0 {
		return core.JobInfo{}, fault.Invalid("map", "Statements name their tables themselves.")
	}
	c.Target = x.object()
	spec.Title, spec.Object, spec.Locks = "Run “"+short(s.Name, 100)+"” in “"+x.Name+"”", c.Target, []string{"database:" + x.ID}
	return m.k.Jobs.Start(c, spec, func(j *core.Job) (any, error) {
		s, err := m.source(j.Ctx, x, in.ImportFrom)
		if err != nil {
			return nil, err
		}
		defer s.close()
		r := &intake{m: m, j: j, x: x, in: in, src: s}
		err = r.statements()
		return m.imported(j, x, in, s.Name, r.out, err)
	})
}

// statements runs a file. All of it is judged before the first one runs.
func (i *intake) statements() error {
	i.j.Step("Reading the statements")
	open, structure := true, false
	var count int64
	if err := i.m.statements(i.j, i.x, i.src, i.in.Format, func(s judge.Statement) error {
		idle, err := i.m.fitsImport(i.j.Ctx, i.x, s)
		if err != nil || idle {
			return err
		}
		if count++; !s.Reversible {
			if i.in.BadLines == Refuse {
				return fault.New(409, "DBS-FINAL", fmt.Sprintf("Line %d: this database makes such a change final at once, so the file cannot be brought in completely or not at all.", s.Line),
					"Make a backup first, and then let bad statements be left out.").With("line", s.Line)
			}
			open = false
		}
		structure = structure || s.Changes != judge.Rows
		i.j.Progress(i.src.read.Load()/10, i.src.bytes, "bytes")
		return nil
	}); err != nil {
		return err
	}
	if count == 0 {
		return fault.New(422, "DBS-FILE-EMPTY", "This file has no statements that change something.", "Choose another file.")
	}
	i.file = &rejects{m: i.m}
	defer func() { _ = i.file.drop() }()
	err := i.m.change(i.j.Ctx, i.x, func(ctx context.Context, s *db.Session, d dialect.Dialect) error {
		i.s, i.d = s, d
		if open {
			if err := s.Begin(ctx, db.Begin{HoldMs: holdLong.Milliseconds()}); err != nil {
				return err
			}
		}
		i.j.Step("Running the statements")
		if err := i.runAll(ctx, open); err != nil {
			if open {
				return i.undo(ctx, err)
			}
			return fault.From(explain(err, i.x)).WithWork(fmt.Sprintf("%s statements were run before and stay.", thousands(i.out.Statements)))
		}
		var err error
		if i.out.Rejected > 0 && (i.in.BadLines == Refuse || i.out.Statements == 0) {
			err = i.refusedStatements()
		} else if i.out.Rejected > 0 {
			i.out.File, err = i.file.keepSQL(i.j.Ctx, i.x, i.src.Name)
		}
		if !open {
			return err
		}
		if err != nil {
			return i.undo(ctx, err)
		}
		i.j.Step("Making it final")
		return s.Commit(ctx)
	})
	if structure {
		i.m.changed(i.x.ID)
		if err == nil {
			i.j.EmitFor("database.structure-changed", i.x.object(), core.Data{"database": i.x.Name, "object": "", "kind": "import"})
		}
	}
	return err
}

func (i *intake) refusedStatements() error {
	id, err := i.file.keepSQL(i.j.Ctx, i.x, i.src.Name)
	if err != nil {
		return err
	}
	of := i.out.Statements + i.out.Rejected
	f := fault.Spec("DBS-13-E1").With("rejected", i.out.Rejected).With("lines", of).With("file", id).With("reasons", i.reasons)
	f.Message = strings.Replace(rejectedOf(i.out.Rejected, of), "line", "statement", 1)
	return f.WithWork("Nothing was changed.")
}

func (i *intake) runAll(ctx context.Context, open bool) error {
	one := func(ctx context.Context, l []judge.Statement) error {
		rows := int64(0)
		for _, s := range l {
			d, err := i.s.Run(ctx, db.Query{SQL: s.Text, TimeoutMs: sqlTime.Milliseconds()}, nil, nil)
			if err != nil {
				return err
			}
			if s.Changes == judge.Rows {
				rows += d.Affected
			}
		}
		i.out.Rows += rows
		i.out.Statements += int64(len(l))
		return nil
	}
	bad := func(s judge.Statement, f *db.Failure) error {
		i.out.Rejected++
		if len(i.reasons) < reasonsIn {
			i.reasons = append(i.reasons, BadLine{int64(s.Line), reasonOf(f)})
		}
		if err := i.file.addSQL(s, reasonOf(f)); err != nil {
			return err
		}
		if i.out.Rejected >= 1_000 { // the first ones explain the others
			return i.refusedStatements()
		}
		return nil
	}
	var wait []judge.Statement
	most := together
	if i.my() { // see halve
		most = 1
	}
	flush := func() error {
		l := slices.Clone(wait)
		wait = wait[:0]
		i.j.Progress(i.src.read.Load(), i.src.bytes, "bytes")
		if open {
			return halve(ctx, i.s, l, one, bad)
		}
		for _, s := range l {
			err := one(ctx, []judge.Statement{s})
			if f := db.Failed(err); f != nil && faulty(f) && ctx.Err() == nil {
				err = bad(s, f)
			}
			if err != nil {
				return err
			}
		}
		return nil
	}
	if err := i.m.statements(ctx, i.x, i.src, i.in.Format, func(s judge.Statement) error {
		// The file is read a second time and could be another one by now.
		idle, err := i.m.fitsImport(i.j.Ctx, i.x, s)
		if err != nil || idle {
			return err
		}
		if open && !s.Reversible {
			return fault.New(409, "DBS-FILE-CHANGED", "The file has changed in the meantime.", "Look at it again.")
		}
		if wait = append(wait, s); len(wait) >= most {
			return flush()
		}
		return nil
	}); err != nil {
		return err
	}
	return flush()
}

// addSQL keeps a rejected statement with its reason as a comment.
func (r *rejects) addSQL(s judge.Statement, reason string) error {
	if r.f == nil {
		var err error
		if r.id, r.f, err = r.m.newFile(); err != nil {
			return err
		}
	}
	_, err := fmt.Fprintf(r.f, "-- Line %d: %s\n%s;\n\n", s.Line, strings.Join(strings.Fields(reason), " "), s.Text)
	return err
}

func (r *rejects) keepSQL(c *core.Ctx, x *Connection, name string) (string, error) {
	if r.kept || r.f == nil {
		return r.id, nil
	}
	i, err := r.f.Stat()
	if err = errors.Join(err, r.f.Close()); err != nil {
		return "", err
	}
	name = strings.TrimSuffix(name, ".sql") + "-rejected.sql"
	if err := r.m.noteFile(context.WithoutCancel(c), c.Person.ID, x.ID, r.id, name, "rejected", i.Size()); err != nil {
		return "", err
	}
	r.kept = true
	return r.id, nil
}
