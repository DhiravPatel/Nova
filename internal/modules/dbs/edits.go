package dbs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/db/dialect"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/dbs"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

const (
	// Careful speeds of a common server disk, for estimates.
	readSpeed  = 200 << 20
	writeSpeed = 60 << 20
	// A change that blocks for longer needs an extra yes (DBS-11-E2).
	blockLong = 30 * time.Second
	editsMax  = 50
)

func (m *Module) editActions() {
	k := m.k
	core.Handle(k, core.Action{Name: "databases.edit.look", Feature: "DBS-11", Risk: core.View, Fresh: core.No, Timeout: 2 * time.Minute}, m.editLook)
	core.Handle(k, core.Action{Name: "databases.edit", Feature: "DBS-11"}, m.edit)
	core.Handle(k, core.Action{Name: "databases.edit.file", Feature: "DBS-11", Risk: core.Change, Fresh: core.No}, m.editFile)
}

type EditIn struct {
	TableIn
	Edits []dialect.Edit `json:"edits"`
	Mark  string         `json:"mark,omitempty"`
	// Long: the person has read that others will wait.
	Long bool `json:"long,omitempty"`
	// Lose: the person has read that no copy of the content can be kept.
	Lose bool `json:"lose,omitempty"`
}

func (in EditIn) Object() core.Object {
	return core.Object{Kind: "table", ID: in.Connection, Name: in.Name}
}

type Misfit struct {
	Edit    int    `json:"edit"`
	Rows    int64  `json:"rows"`
	Message string `json:"message"`
}

type EditOut struct {
	Steps   []dialect.Step `json:"steps"`
	Misfits []Misfit       `json:"misfits"`
	Seconds int            `json:"seconds"` // estimated
	Blocks  string         `json:"blocks"`  // nothing, writing, everything
	// BlockedSec is how long others would wait.
	BlockedSec int            `json:"blockedSec"`
	Users      []dialect.Name `json:"users"` // that depend on what is removed or renamed
	Final      bool           `json:"final"` // cannot be taken back as a whole if it fails
	Removes    bool           `json:"removes"`
	Files      *dbs.StepsLook `json:"files,omitempty"` // step files of the project
	Mark       string         `json:"mark"`
}

type planned struct {
	out   EditOut
	table *dialect.Table
}

func (m *Module) plan(ctx context.Context, s *db.Session, d dialect.Dialect, in EditIn) (p planned, err error) {
	p.out = EditOut{Steps: []dialect.Step{}, Misfits: []Misfit{}, Users: []dialect.Name{}, Blocks: "nothing"}
	if len(in.Edits) == 0 || len(in.Edits) > editsMax {
		return p, fault.Invalid("edits", "Choose between one and 50 changes.")
	}
	if in.Edits[0].Do != "create-table" {
		t, err := d.Table(ctx, s, in.table())
		if err != nil {
			return p, err
		}
		if in.Mark != "" && in.Mark != t.Mark {
			return p, fault.Spec("DBS-05-E2").With("mark", t.Mark)
		}
		p.table, p.out.Mark = &t, t.Mark
	}
	l, err := d.Edits(p.table, in.table(), in.Edits)
	if err != nil {
		return p, err
	}
	p.out.Steps = append(p.out.Steps, l...)
	worst := map[string]int{"nothing": 0, "writing": 1, "everything": 2}
	for _, x := range l {
		sec := 0.0
		if x.Bytes > 0 && x.Rewrites {
			sec = float64(x.Bytes)/writeSpeed + float64(x.Bytes)/readSpeed
		} else if x.Bytes > 0 && x.Reads {
			sec = float64(x.Bytes) / readSpeed
		}
		p.out.Seconds += int(sec + 0.5)
		if x.Blocks != "nothing" && x.Blocks != "" {
			p.out.BlockedSec += int(sec + 0.5)
		}
		if worst[x.Blocks] > worst[p.out.Blocks] {
			p.out.Blocks = x.Blocks
		}
		p.out.Final = p.out.Final || x.Outside && len(l) > 1
		p.out.Removes = p.out.Removes || x.Removes
	}
	if p.table == nil {
		return p, nil
	}
	for i, e := range in.Edits {
		if slices.Contains([]string{"drop-table", "drop-column", "rename-table", "rename-column", "change-type"}, e.Do) {
			p.out.Users = append(p.out.Users[:0], p.table.Users...)
		}
		q, err := d.Misfits(*p.table, e)
		if err != nil {
			return p, err
		}
		if q.SQL == "" {
			continue
		}
		n, err := counted(ctx, s, q, 60_000)
		if db.Is(err, db.FailTimeout) {
			p.out.Misfits = append(p.out.Misfits, Misfit{i, -1, "The table is too large to look at every row beforehand. If a row does not fit, the change is taken back."})
			continue
		}
		if err != nil {
			return p, err
		}
		if n > 0 {
			p.out.Misfits = append(p.out.Misfits, Misfit{i, n, misfit(e, n)})
		}
	}
	return p, nil
}

func misfit(e dialect.Edit, n int64) string {
	rows := thousands(n) + " rows have"
	if n == 1 {
		rows = "One row has"
	}
	switch e.Do {
	case "require", "add-column":
		return rows + " no value, but the column requires one."
	case "add-index":
		return rows + " a value that another row has too, but it has to be unique."
	case "add-relation":
		return rows + " a value without a partner in the other table."
	case "change-type":
		return rows + " a value that does not fit the new kind."
	}
	return rows + " content that does not fit this change."
}

func (m *Module) editLook(c *core.Ctx, in EditIn) (out EditOut, err error) {
	out = EditOut{Steps: []dialect.Step{}, Misfits: []Misfit{}, Users: []dialect.Name{}}
	x, err := m.find(c, in.Connection)
	if err != nil {
		return out, err
	}
	if err := m.look(c, x, func(ctx context.Context, s *db.Session, d dialect.Dialect) error {
		p, err := m.plan(ctx, s, d, in)
		out = p.out
		return err
	}); err != nil {
		return out, err
	}
	out.Files, err = m.stepFiles(c, x)
	return out, err
}

type EditDone struct {
	Copy string `json:"copy,omitempty"`
}

func (m *Module) edit(c *core.Ctx, in EditIn) (core.JobInfo, error) {
	x, err := m.find(c, in.Connection)
	if err != nil {
		return core.JobInfo{}, err
	}
	c.Target = core.Object{Kind: "table", ID: x.ID, Name: in.Name, Project: x.Project}
	if x.Level == LevelRead {
		return core.JobInfo{}, readOnly(x)
	}
	if x.Stage {
		return core.JobInfo{}, fault.New(409, "DBS-ENDED", "This version of MySQL gets no more repairs, so NOVA only reads and copies it.", "Move to MySQL 8.4 to change data here.")
	}
	kinds := []string{}
	for _, e := range in.Edits {
		kinds = append(kinds, e.Do)
	}
	c.Note("changes", kinds)
	c.Note("connection", x.Name)
	// What can be refused is refused at once and not in a job.
	var p planned
	if err := m.look(c, x, func(ctx context.Context, s *db.Session, d dialect.Dialect) error {
		p, err = m.plan(ctx, s, d, in)
		return err
	}); err != nil {
		return core.JobInfo{}, err
	}
	for _, f := range p.out.Misfits {
		if f.Rows > 0 && in.Edits[f.Edit].Fill == nil {
			e := fault.Spec("DBS-11-E1").With("edit", f.Edit).With("rows", f.Rows)
			e.Message = f.Message
			return core.JobInfo{}, e
		}
	}
	if b := time.Duration(p.out.BlockedSec) * time.Second; b > blockLong && !in.Long {
		e := fault.Spec("DBS-11-E2").With("seconds", p.out.BlockedSec)
		e.Message = "This would block the table for about " + duration(b) + "."
		return core.JobInfo{}, e
	}
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "databases.edit", Title: "Change “" + in.Name + "”", Object: c.Target, CanStop: true,
		StopEffect: "What is not final yet is taken back.", Locks: []string{"table:" + x.ID + "/" + in.Schema + "/" + in.Name}}, func(j *core.Job) (any, error) {
		return m.runEdit(j, x, in)
	})
}

func duration(d time.Duration) string {
	if d < 2*time.Minute {
		return fmt.Sprintf("%d seconds", int(d.Seconds()))
	}
	return fmt.Sprintf("%d minutes", int(d.Minutes()+0.5))
}

func (m *Module) runEdit(j *core.Job, x *Connection, in EditIn) (EditDone, error) {
	var out EditDone
	err := m.change(j.Ctx, x, func(ctx context.Context, s *db.Session, d dialect.Dialect) error {
		p, err := m.plan(ctx, s, d, in)
		if err != nil {
			return err
		}
		if p.out.Removes && p.table != nil {
			j.Step("Keeping a copy of what is removed")
			k, err := m.beforeRemoval(ctx, s, d, *p.table, in.Edits, p.out.Steps)
			if err != nil {
				return err
			}
			if k == nil && !in.Lose {
				return fault.New(409, "DBS-NO-COPY", "What is removed is too large for a copy, or its rows cannot be told apart.", "Make a backup of the database first. Then confirm that no copy is kept.").With("lose", true)
			}
			if k != nil {
				if out.Copy, err = m.saveCopy(j.Ctx, x, k); err != nil {
					return err
				}
			}
		}
		start, final := m.now(), 0
		final, err = dialect.Perform(ctx, s, p.out.Steps, func(i int) {
			j.Step(short(p.out.Steps[i].Shown, 200))
			j.Progress(int64(i), int64(len(p.out.Steps)), "steps")
		})
		for i, q := range p.out.Steps {
			state := "done"
			if i >= final {
				state = "failed"
			}
			if i > final {
				break
			}
			m.remember(j.Ctx, &entry{person: j.Person.ID, connection: x.ID, kind: x.Kind, text: q.Shown, verb: "alter", at: start, took: m.now().Sub(start).Milliseconds()}, state, nil)
		}
		if err != nil && final > 0 {
			// This database makes each step final by itself, so some of them stay.
			f := fault.From(explain(err, x))
			return f.With("final", final).WithWork(fmt.Sprintf("%d of %d steps were done and stay.", final, len(p.out.Steps)))
		}
		return err
	})
	if err != nil {
		if f := new(fault.Fault); out.Copy != "" && (!errors.As(err, &f) || f.Data["final"] == nil) {
			_ = m.dropCopy(context.WithoutCancel(j), out.Copy)
		}
		if f := new(fault.Fault); errors.As(err, &f) && f.Data["final"] != nil {
			m.changed(x.ID)
		}
		return EditDone{}, err
	}
	for _, e := range in.Edits {
		j.EmitFor("database.structure-changed", x.object(), core.Data{"database": x.Name, "object": in.Name, "kind": e.Do})
	}
	return out, nil
}

// beforeRemoval keeps the content of a table or column that will be removed,
// with the statements that make room for it again. nil: it is not possible.
func (m *Module) beforeRemoval(ctx context.Context, s *db.Session, d dialect.Dialect, t dialect.Table, l []dialect.Edit, steps []dialect.Step) (*copyOf, error) {
	k := &copyOf{table: t, d: d, why: "structure"}
	for i := len(steps) - 1; i >= 0; i-- {
		if u := steps[i].Undo; u != "" {
			k.undo = append(k.undo, u)
		} else if steps[i].Removes {
			return nil, nil
		}
	}
	whole, cols := false, []string{}
	for _, e := range l {
		switch e.Do {
		case "drop-table":
			whole = true
		case "drop-column":
			cols = append(cols, e.Name)
		}
	}
	if !whole && len(cols) == 0 {
		return k, nil // only indexes and rules: the statements are enough
	}
	if t.Rows > copyRemoved || !whole && (len(t.Unique) == 0 || slices.ContainsFunc(cols, func(n string) bool { return slices.Contains(t.Unique, n) })) {
		return nil, nil
	}
	page := dialect.Page{Rows: copyRemoved}
	if !whole {
		page.Only = append(slices.Clone(t.Unique), cols...)
	}
	q, err := d.Page(t, page)
	if err != nil {
		return nil, err
	}
	r, err := s.All(ctx, db.Query{SQL: q.SQL, Args: q.Args, Rows: copyRemoved + 1, Bytes: copyBytes, Whole: true, TimeoutMs: 120_000})
	if err != nil {
		return nil, err
	}
	if r.Cut || len(r.Rows) > copyRemoved || broken(r) {
		return nil, nil
	}
	for _, row := range r.Rows {
		all := named(r.Columns, row)
		if whole {
			for _, c := range t.Columns {
				if c.Computed {
					delete(all, c.Name) // the database fills it itself
				}
			}
			k.back = append(k.back, dialect.Change{Kind: "insert", New: all})
			continue
		}
		x := dialect.Change{Kind: "update", Key: only(all, t.Unique), New: map[string]db.Cell{}}
		for _, n := range cols {
			// Empty is what a new column holds anyway, unless it has a default.
			if !all[n].Null || slices.ContainsFunc(t.Columns, func(c dialect.Column) bool { return c.Name == n && c.HasDefault }) {
				x.New[n] = all[n]
			}
		}
		if len(x.New) > 0 {
			k.back = append(k.back, x)
		}
	}
	return k, nil
}

// ---- step files of the project ---------------------------------------------

// stepFiles looks whether the project manages its structure with files. A
// change made only here would be missing in every other environment.
func (m *Module) stepFiles(c *core.Ctx, x *Connection) (*dbs.StepsLook, error) {
	p, err := m.project(c.Person, x.Project)
	if err != nil || c.Person.Account != p.Account {
		return nil, nil //nolint:nilerr // without a project there are no files
	}
	l, err := core.Call[dbs.StepsLook](c, c.Worker(), dbs.OpStepsLook, dbs.StepsIn{Dir: safefs.Name(p.Dir)})
	if err != nil || l.Tool == "" {
		return nil, nil //nolint:nilerr // not knowing it stops nobody
	}
	return &l, nil
}

type EditFileOut struct {
	Path string `json:"path"`
}

func (m *Module) editFile(c *core.Ctx, in EditIn) (out EditFileOut, err error) {
	x, err := m.find(c, in.Connection)
	if err != nil {
		return out, err
	}
	p, err := m.project(c.Person, x.Project)
	if err != nil {
		return out, err
	}
	var up, down []string
	if err := m.look(c, x, func(ctx context.Context, s *db.Session, d dialect.Dialect) error {
		pl, err := m.plan(ctx, s, d, in)
		for _, q := range pl.out.Steps {
			up = append(up, q.Shown+";")
			if q.Undo != "" {
				down = append([]string{q.Undo + ";"}, down...)
			}
		}
		return err
	}); err != nil {
		return out, err
	}
	name := in.Edits[0].Do + "-" + in.Name
	r, err := core.Call[dbs.StepsWritten](c, c.Worker(), dbs.OpStepsWrite, dbs.StepsWrite{Dir: safefs.Name(p.Dir), Name: name, Up: strings.Join(up, "\n") + "\n", Down: strings.Join(down, "\n") + "\n"})
	return EditFileOut{r.Path}, err
}

func undoList(s string) (l []string) { _ = json.Unmarshal([]byte(s), &l); return l }
