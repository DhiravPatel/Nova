package dbs

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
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
)

const (
	structureLife = 5 * time.Minute
	objectsPage   = 500
	bareTime      = 10 * time.Minute
	changesMax    = 5_000
	conflictsMax  = 100
	copyFrom      = 100 // changes from which a copy is kept without asking
)

func (m *Module) browseActions() {
	k := m.k
	view := func(name, feature string) core.Action {
		return core.Action{Name: name, Feature: feature, Permission: "databases.read", Risk: core.View}
	}
	core.Handle(k, view("databases.structure", "DBS-04"), m.structure)
	core.Handle(k, view("databases.table", "DBS-04"), m.table)
	core.Handle(k, core.Action{Name: "databases.rows", Feature: "DBS-05", Timeout: time.Minute}, m.rows)
	core.Handle(k, core.Action{Name: "databases.count", Feature: "DBS-05", Timeout: 5 * time.Minute}, m.count)
	core.Handle(k, core.Action{Name: "databases.value", Feature: "DBS-05"}, m.value)
	core.Handle(k, core.Action{Name: "databases.uncover", Feature: "DBS-05", Permission: "databases.export", Sensitive: true}, m.uncover)
	core.Handle(k, core.Action{Name: "databases.draft", Feature: "DBS-06", Risk: core.View}, m.draft)
	core.Handle(k, core.Action{Name: "databases.draft.set", Feature: "DBS-06", Quiet: true}, m.draftSet)
	core.Handle(k, core.Action{Name: "databases.changes.look", Feature: "DBS-06", Risk: core.View}, m.changesLook)
	core.Handle(k, core.Action{Name: "databases.changes.write", Feature: "DBS-06", Timeout: 5 * time.Minute}, m.changesWrite)
	core.Handle(k, core.Action{Name: "databases.copies", Feature: "DBS-06", Risk: core.View}, m.copies)
	core.Handle(k, core.Action{Name: "databases.copies.back", Feature: "DBS-06", Timeout: 5 * time.Minute}, m.copyBack)
	core.Handle(k, core.Action{Name: "databases.history", Feature: "DBS-07", Risk: core.View}, m.history)
	core.Handle(k, core.Action{Name: "databases.history.clear", Feature: "DBS-07"}, m.historyClear)
	core.Handle(k, core.Action{Name: "databases.words", Feature: "DBS-07", Risk: core.View}, m.words)
}

// ---- structure -------------------------------------------------------------

// kept is what was read of a structure, for some minutes.
type kept struct {
	system bool
	at     time.Time
	s      dialect.Structure
	words  *WordsOut
}

// changed forgets the structure of a connection.
func (m *Module) changed(id string) {
	p := m.pool(id)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.kept = [2]*kept{}
}

func (m *Module) structureOf(c *core.Ctx, x *Connection, system, fresh bool) (k *kept, isNew bool, err error) {
	p, i := m.pool(x.ID), 0
	if system {
		i = 1
	}
	p.mu.Lock()
	old := p.kept[i]
	p.mu.Unlock()
	if old != nil && !fresh && m.now().Sub(old.at) < structureLife {
		return old, false, nil
	}
	err = m.look(c, x, func(ctx context.Context, s *db.Session, d dialect.Dialect) error {
		v, err := d.Structure(ctx, s, system)
		if err == nil {
			k = &kept{system: system, at: m.now(), s: v}
		}
		return err
	})
	if err != nil {
		return nil, false, err
	}
	var bytes int64
	for _, o := range k.s.Objects {
		bytes += max(o.Bytes, 0)
	}
	p.mu.Lock()
	p.kept[i] = k
	p.seen.bytes = max(p.seen.bytes, bytes)
	p.mu.Unlock()
	return k, old != nil && old.s.Mark != k.s.Mark, nil
}

type StructureIn struct {
	Connection string `json:"connection"`
	System     bool   `json:"system,omitempty"`
	Fresh      bool   `json:"fresh,omitempty"`
	Search     string `json:"search,omitempty"`
	Kind       string `json:"kind,omitempty"`
	Schema     string `json:"schema,omitempty"`
	Sort       string `json:"sort,omitempty"` // name, size, changed
	After      int    `json:"after,omitempty"`
	Limit      int    `json:"limit,omitempty"`
}

func (in StructureIn) Object() core.Object { return OneIn{in.Connection}.Object() }

type StructureOut struct {
	Schemas []string         `json:"schemas"`
	Objects []dialect.Object `json:"objects"`
	Total   int              `json:"total"`
	More    bool             `json:"more"`
	Hidden  int              `json:"hidden"`
	ReadAt  string           `json:"readAt"`
	Changed bool             `json:"changed"`
}

func (m *Module) structure(c *core.Ctx, in StructureIn) (StructureOut, error) {
	out := StructureOut{Schemas: []string{}, Objects: []dialect.Object{}}
	x, err := m.find(c, in.Connection)
	if err != nil {
		return out, err
	}
	if in.Limit <= 0 || in.Limit > objectsPage {
		in.Limit = objectsPage
	}
	if in.After < 0 || len(in.Search) > 200 {
		return out, fault.Invalid("search", "This is too long.")
	}
	if !slices.Contains([]string{"", "name", "size", "changed"}, in.Sort) {
		return out, fault.Invalid("sort", "Sort by name, size or change.")
	}
	k, isNew, err := m.structureOf(c, x, in.System, in.Fresh)
	if err != nil {
		return out, err
	}
	search := strings.ToLower(in.Search)
	l := []dialect.Object{}
	for _, o := range k.s.Objects {
		if (in.Kind == "" || o.Kind == in.Kind) && (in.Schema == "" || o.Schema == in.Schema) && (search == "" || strings.Contains(strings.ToLower(o.Schema+"."+o.Name.Name), search) || strings.Contains(strings.ToLower(o.Comment), search)) {
			l = append(l, o)
		}
	}
	slices.SortStableFunc(l, func(a, b dialect.Object) int {
		n := cmp.Or(strings.Compare(a.Schema, b.Schema), strings.Compare(strings.ToLower(a.Name.Name), strings.ToLower(b.Name.Name)), strings.Compare(a.Signature, b.Signature))
		switch in.Sort {
		case "size":
			return cmp.Or(cmp.Compare(b.Bytes, a.Bytes), n)
		case "changed":
			return cmp.Or(strings.Compare(b.ChangedAt, a.ChangedAt), n)
		}
		return n
	})
	out.Total, out.Hidden, out.ReadAt, out.Changed = len(l), k.s.Hidden, core.FormatTime(k.at), isNew
	out.Schemas = append(out.Schemas, k.s.Schemas...)
	if in.After < len(l) {
		out.Objects = append(out.Objects, l[in.After:min(len(l), in.After+in.Limit)]...)
	}
	out.More = in.After+in.Limit < len(l)
	return out, nil
}

// place gives a name without a schema the one that the database would take.
func (m *Module) place(x *Connection, n judge.Name) dialect.Name {
	if n.Schema == "" {
		switch x.Kind {
		case db.Postgres:
			n.Schema = "public"
		case db.MySQL, db.MariaDB:
			n.Schema = x.Database
		}
	}
	return dialect.Name{Schema: n.Schema, Name: n.Name}
}

type TableIn struct {
	Connection string `json:"connection"`
	Schema     string `json:"schema"`
	Name       string `json:"name"`
}

func (in TableIn) Object() core.Object { return OneIn{in.Connection}.Object() }
func (in TableIn) table() dialect.Name { return dialect.Name{Schema: in.Schema, Name: in.Name} }

type TableOut struct {
	dialect.Table
	Personal []string `json:"personal"` // columns that seem to hold personal data
}

func (m *Module) table(c *core.Ctx, in TableIn) (TableOut, error) {
	var out TableOut
	x, err := m.find(c, in.Connection)
	if err != nil {
		return out, err
	}
	err = m.look(c, x, func(ctx context.Context, s *db.Session, d dialect.Dialect) error {
		out.Table, err = d.Table(ctx, s, in.table())
		return err
	})
	out.Personal = personal(out.Columns)
	return out, err
}

type WordTable struct {
	dialect.Name
	Columns []string `json:"columns"`
}

type WordsOut struct {
	Schemas []string    `json:"schemas"`
	Tables  []WordTable `json:"tables"`
}

func (m *Module) words(c *core.Ctx, in OneIn) (WordsOut, error) {
	x, err := m.find(c, in.Connection)
	if err != nil {
		return WordsOut{Schemas: []string{}, Tables: []WordTable{}}, err
	}
	return m.wordsOf(c, x)
}

func (m *Module) wordsOf(c *core.Ctx, x *Connection) (WordsOut, error) {
	out := WordsOut{Schemas: []string{}, Tables: []WordTable{}}
	k, _, err := m.structureOf(c, x, false, false)
	if err != nil {
		return out, err
	}
	p := m.pool(x.ID)
	p.mu.Lock()
	ready := k.words
	p.mu.Unlock()
	if ready != nil {
		return *ready, nil
	}
	var cols map[dialect.Name][]string
	if err := m.look(c, x, func(ctx context.Context, s *db.Session, d dialect.Dialect) error {
		cols, err = d.Words(ctx, s)
		return err
	}); err != nil {
		return out, err
	}
	out.Schemas = append(out.Schemas, k.s.Schemas...)
	for _, o := range k.s.Objects {
		if l, ok := cols[o.Name]; ok && len(out.Tables) < 5000 {
			out.Tables = append(out.Tables, WordTable{o.Name, l})
		}
	}
	p.mu.Lock()
	k.words = &out
	p.mu.Unlock()
	return out, nil
}

// ---- rows ------------------------------------------------------------------

var personalRule = regexp.MustCompile(`(?i)(^|[_ -])(e?mail|phone|tel|telephone|mobile|fax|first_?name|last_?name|full_?name|surname|birth|birthday|birthdate|dob|address|street|zip|zipcode|postcode|postal|iban|bic|card|ssn|passport|tax_?id|ip|ip_?addr(ess)?|password|passwd|pass|pwd|hash|token|secret|salt|geburt[a-z]*|vorname|nachname|telefon|strasse|adresse)([_ -]|$)`)

var camel = regexp.MustCompile(`([a-z0-9])([A-Z])`)

// personal names columns by their names; the person can uncover them.
func personal(l []dialect.Column) []string {
	out := []string{}
	for _, x := range l {
		if x.Class != db.Bool && personalRule.MatchString(camel.ReplaceAllString(x.Name, "${1}_$2")) {
			out = append(out, x.Name)
		}
	}
	return out
}

func (m *Module) hides(x *Connection) bool {
	switch m.k.Settings.String(setHide) {
	case "never":
		return false
	case "always":
		return true
	}
	return x.Label == Production
}

func bareKey(c *core.Ctx, x *Connection, t dialect.Name) string {
	return strings.Join([]string{c.Person.ID, x.ID, t.Schema, t.Name}, "\x00")
}

// covered are the columns that this person does not see now.
func (m *Module) covered(c *core.Ctx, x *Connection, t dialect.Table, uncover bool) ([]string, error) {
	if !m.hides(x) {
		return []string{}, nil
	}
	if uncover {
		m.mu.Lock()
		until := m.bare[bareKey(c, x, t.Name)]
		m.mu.Unlock()
		if !c.MayAt("databases.export", x.place()) || m.now().After(until) {
			return nil, fault.New(403, "DBS-COVERED", "These columns are covered again.", "Show them once more. This is recorded.")
		}
		return []string{}, nil
	}
	return personal(t.Columns), nil
}

type UncoverIn struct {
	Connection string   `json:"connection"`
	Schema     string   `json:"schema"`
	Name       string   `json:"name"`
	Columns    []string `json:"columns"`
}

func (in UncoverIn) Object() core.Object { return OneIn{in.Connection}.Object() }

func (m *Module) uncover(c *core.Ctx, in UncoverIn) (struct{}, error) {
	x, err := m.find(c, in.Connection)
	if err != nil {
		return struct{}{}, err
	}
	if len(in.Columns) > 200 || len(strings.Join(in.Columns, "")) > 10_000 {
		return struct{}{}, fault.Invalid("columns", "These are too many columns.")
	}
	c.Note("table", in.Name)
	c.Note("columns", in.Columns)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.bare[bareKey(c, x, dialect.Name{Schema: in.Schema, Name: in.Name})] = m.now().Add(bareTime)
	return struct{}{}, nil
}

type RowsIn struct {
	TableIn
	Mark    string           `json:"mark,omitempty"`
	Filters []dialect.Filter `json:"filters,omitempty"`
	Sort    []dialect.Sort   `json:"sort,omitempty"`
	Rows    int              `json:"rows"`
	After   []db.Cell        `json:"after,omitempty"`
	Back    bool             `json:"back,omitempty"`
	Offset  int64            `json:"offset,omitempty"`
	Uncover bool             `json:"uncover,omitempty"`
}

type RowsOut struct {
	Columns  []db.Column `json:"columns"`
	Rows     [][]db.Cell `json:"rows"`
	Next     []db.Cell   `json:"next,omitempty"`
	Prev     []db.Cell   `json:"prev,omitempty"`
	Covered  []string    `json:"covered"`
	Estimate int64       `json:"estimate"` // -1 unknown
	NoIndex  bool        `json:"noIndex"`
	Mark     string      `json:"mark"`
	TookMs   int64       `json:"tookMs"`
}

func fits(l []dialect.Filter, s []dialect.Sort) error {
	if len(l) > 20 || len(s) > 8 {
		return fault.Invalid("filters", "Use at most 20 filters and 8 columns for sorting.")
	}
	return nil
}

func (m *Module) rows(c *core.Ctx, in RowsIn) (RowsOut, error) {
	out := RowsOut{Columns: []db.Column{}, Rows: [][]db.Cell{}, Covered: []string{}}
	x, err := m.find(c, in.Connection)
	if err != nil {
		return out, err
	}
	if in.Rows == 0 {
		in.Rows = 100
	}
	if in.Rows < 50 || in.Rows > 1000 {
		return out, fault.Invalid("rows", "Choose 50 to 1,000 rows for a page.")
	}
	if err := fits(in.Filters, in.Sort); err != nil {
		return out, err
	}
	err = m.look(c, x, func(ctx context.Context, s *db.Session, d dialect.Dialect) error {
		t, err := d.Table(ctx, s, in.table())
		if err != nil {
			return err
		}
		if in.Mark != "" && in.Mark != t.Mark {
			m.changed(x.ID)
			return fault.Spec("DBS-05-E2").With("mark", t.Mark)
		}
		hide, err := m.covered(c, x, t, in.Uncover)
		if err != nil {
			return err
		}
		// Whoever may not see a column must not find out its values by asking.
		if err := reveals(hide, in.Filters, in.Sort); err != nil {
			return err
		}
		r, err := d.ReadPage(ctx, s, t, dialect.Page{Filters: in.Filters, Sort: in.Sort, Rows: in.Rows, After: in.After, Back: in.Back, Offset: in.Offset})
		if err != nil {
			if db.Is(err, db.FailTimeout) {
				return fault.Spec("DBS-05-E1")
			}
			return err
		}
		cover(r.Columns, r.Rows, hide)
		out = RowsOut{Columns: r.Columns, Rows: r.Rows, Next: r.Next, Prev: r.Prev, Covered: hide, Estimate: t.Rows, NoIndex: r.NoIndex, Mark: t.Mark, TookMs: r.TookMs}
		return nil
	})
	return out, err
}

func reveals(hide []string, l []dialect.Filter, s []dialect.Sort) error {
	for _, f := range l {
		if slices.Contains(hide, f.Column) {
			return coveredFault(f.Column)
		}
	}
	for _, f := range s {
		if slices.Contains(hide, f.Column) {
			return coveredFault(f.Column)
		}
	}
	return nil
}

func coveredFault(column string) error {
	return fault.New(403, "DBS-COVERED", "The column “"+column+"” is covered, because it seems to hold personal data.", "Show it first. This is recorded.").With("column", column)
}

// cover replaces values by nothing but the fact that there is one.
func cover(cols []db.Column, rows [][]db.Cell, hide []string) {
	for i, x := range cols {
		if !slices.Contains(hide, x.Name) {
			continue
		}
		for _, r := range rows {
			if !r[i].Null {
				r[i] = db.String("•••")
			}
		}
	}
}

type CountIn struct {
	TableIn
	Filters []dialect.Filter `json:"filters,omitempty"`
}

type CountOut struct {
	Count int64 `json:"count"`
}

func (m *Module) count(c *core.Ctx, in CountIn) (out CountOut, err error) {
	x, err := m.find(c, in.Connection)
	if err != nil {
		return out, err
	}
	if err := fits(in.Filters, nil); err != nil {
		return out, err
	}
	return out, m.look(c, x, func(ctx context.Context, s *db.Session, d dialect.Dialect) error {
		t, err := d.Table(ctx, s, in.table())
		if err != nil {
			return err
		}
		if m.hides(x) {
			if err := reveals(personal(t.Columns), in.Filters, nil); err != nil {
				return err
			}
		}
		q, err := d.Count(t, in.Filters)
		if err != nil {
			return err
		}
		out.Count, err = counted(ctx, s, q, 240_000)
		return err
	})
}

func counted(ctx context.Context, s dialect.Runner, q dialect.Statement, ms int64) (int64, error) {
	r, err := s.All(ctx, db.Query{SQL: q.SQL, Args: q.Args, Rows: 1, TimeoutMs: ms})
	if err != nil {
		return 0, err
	}
	if len(r.Rows) != 1 || len(r.Rows[0]) < 1 {
		return 0, errors.New("dbs: a count without a number")
	}
	return strconv.ParseInt(r.Rows[0][0].Text, 10, 64)
}

type ValueIn struct {
	TableIn
	Key     map[string]db.Cell `json:"key"`
	Column  string             `json:"column"`
	Uncover bool               `json:"uncover,omitempty"`
}

type ValueOut struct {
	Value db.Cell `json:"value"`
	Type  string  `json:"type"`
	Class string  `json:"class"`
}

func (m *Module) value(c *core.Ctx, in ValueIn) (out ValueOut, err error) {
	x, err := m.find(c, in.Connection)
	if err != nil {
		return out, err
	}
	out.Value = db.Null()
	return out, m.look(c, x, func(ctx context.Context, s *db.Session, d dialect.Dialect) error {
		t, err := d.Table(ctx, s, in.table())
		if err != nil {
			return err
		}
		hide, err := m.covered(c, x, t, in.Uncover)
		if err != nil {
			return err
		}
		if slices.Contains(hide, in.Column) {
			return coveredFault(in.Column)
		}
		for n := range in.Key {
			if slices.Contains(hide, n) {
				return coveredFault(n)
			}
		}
		q, err := d.Whole(t, in.Key, in.Column)
		if err != nil {
			return err
		}
		r, err := s.All(ctx, db.Query{SQL: q.SQL, Args: q.Args, Rows: 1, Whole: true, TimeoutMs: 20_000})
		if err != nil {
			return err
		}
		if len(r.Rows) != 1 {
			return fault.New(404, "DBS-ROW-GONE", "This row no longer exists.", "Load the table again.")
		}
		out = ValueOut{r.Rows[0][0], r.Columns[0].Type, r.Columns[0].Class}
		return nil
	})
}

// ---- changing rows ---------------------------------------------------------

type ChangesIn struct {
	TableIn
	Mark    string           `json:"mark,omitempty"`
	Changes []dialect.Change `json:"changes"`
	Copy    *bool            `json:"copy,omitempty"`
}

type DraftOut struct {
	Changes []dialect.Change `json:"changes"`
	At      string           `json:"at,omitempty"`
}

func (m *Module) draft(c *core.Ctx, in TableIn) (DraftOut, error) {
	out := DraftOut{Changes: []dialect.Change{}}
	x, err := m.find(c, in.Connection)
	if err != nil {
		return out, err
	}
	var body []byte
	err = m.k.DB().QueryRowContext(c, `SELECT changes, at FROM dbs_drafts WHERE person=? AND connection=? AND schema=? AND name=?`, c.Person.ID, x.ID, in.Schema, in.Name).Scan(&body, &out.At)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	b, err := m.box()
	if err != nil {
		return out, err
	}
	if body, err = b.Open(body, "draft", c.Person.ID, x.ID, in.Schema, in.Name); err != nil {
		return out, err
	}
	return out, json.Unmarshal(body, &out.Changes)
}

func (m *Module) draftSet(c *core.Ctx, in ChangesIn) (struct{}, error) {
	x, err := m.find(c, in.Connection)
	if err != nil {
		return struct{}{}, err
	}
	if len(in.Changes) == 0 {
		return struct{}{}, m.dropDraft(c, x, in.TableIn)
	}
	body, err := json.Marshal(in.Changes)
	if err != nil {
		return struct{}{}, err
	}
	if len(in.Changes) > changesMax || len(body) > 8<<20 || len(in.Schema)+len(in.Name) > 1000 {
		return struct{}{}, tooMany()
	}
	b, err := m.box()
	if err != nil {
		return struct{}{}, err
	}
	_, err = m.k.Records.Exec(c, `INSERT INTO dbs_drafts VALUES (?1,?2,?3,?4,?5,?6) ON CONFLICT DO UPDATE SET changes=?5, at=?6`, c.Person.ID, x.ID, in.Schema, in.Name, b.Seal(body, "draft", c.Person.ID, x.ID, in.Schema, in.Name), core.Now())
	return struct{}{}, err
}

func (m *Module) dropDraft(ctx *core.Ctx, x *Connection, in TableIn) error {
	_, err := m.k.Records.Exec(ctx, `DELETE FROM dbs_drafts WHERE person=? AND connection=? AND schema=? AND name=?`, ctx.Person.ID, x.ID, in.Schema, in.Name)
	return err
}

func tooMany() error {
	return fault.Invalid("changes", "One step holds up to 5,000 changes. Write these first.")
}

type ProblemView struct {
	dialect.Problem
	Message string `json:"message"`
}

type LookOut struct {
	Statements []dialect.Statement `json:"statements"`
	Problems   []ProblemView       `json:"problems"`
	Copy       bool                `json:"copy"` // the old rows are kept
	Production bool                `json:"production"`
}

var problems = map[string]string{
	"empty": "This column needs a value.", "too-long": "This text is too long for the column.", "number": "This is not a number that fits.", "date": "This is not a date.",
	"time": "This is not a time.", "option": "This is not one of the allowed values.", "json": "This is not valid JSON.", "bool": "Choose yes or no.", "computed": "The database fills this column itself.",
	"unknown-column": "This column no longer exists.", "no-key": "This table has no unique key, so single rows cannot be changed.", "twice": "This row is changed twice.",
}

func (m *Module) checkChanges(t dialect.Table, d dialect.Dialect, l []dialect.Change) []ProblemView {
	out := []ProblemView{}
	for _, p := range d.Check(t, l) {
		msg := problems[p.Code]
		if msg == "" {
			msg = "This value does not fit the column."
		}
		out = append(out, ProblemView{p, msg})
	}
	return out
}

func (m *Module) changesLook(c *core.Ctx, in ChangesIn) (LookOut, error) {
	out := LookOut{Statements: []dialect.Statement{}, Problems: []ProblemView{}}
	x, err := m.find(c, in.Connection)
	if err != nil {
		return out, err
	}
	if len(in.Changes) == 0 || len(in.Changes) > changesMax {
		return out, tooMany()
	}
	out.Production, out.Copy = x.Label == Production, len(in.Changes) > copyFrom
	return out, m.look(c, x, func(ctx context.Context, s *db.Session, d dialect.Dialect) error {
		t, err := d.Table(ctx, s, in.table())
		if err != nil {
			return err
		}
		if out.Problems = m.checkChanges(t, d, in.Changes); len(out.Problems) > 0 {
			return nil
		}
		for i, ch := range in.Changes {
			if i == 500 {
				break // nobody reads more; all are run
			}
			q, err := d.Change(t, ch)
			if err != nil {
				return err
			}
			out.Statements = append(out.Statements, q)
		}
		return nil
	})
}

type WriteOut struct {
	Changed int    `json:"changed"`
	Copy    string `json:"copy,omitempty"`
	// Rows are the new states, where the database tells them; empty otherwise.
	Rows []map[string]db.Cell `json:"rows"`
}

func (m *Module) changesWrite(c *core.Ctx, in ChangesIn) (WriteOut, error) {
	out := WriteOut{Rows: []map[string]db.Cell{}}
	x, err := m.find(c, in.Connection)
	if err != nil {
		return out, err
	}
	if x.Stage {
		return out, fault.New(409, "DBS-ENDED", "This version of MySQL gets no more repairs, so NOVA only reads and copies it.", "Move to MySQL 8.4 to change data here.")
	}
	if len(in.Changes) == 0 || len(in.Changes) > changesMax {
		return out, tooMany()
	}
	c.Note("table", in.Name)
	c.Note("rows", len(in.Changes))
	wantCopy := len(in.Changes) > copyFrom
	if in.Copy != nil {
		wantCopy = *in.Copy
	}
	err = m.change(c, x, func(ctx context.Context, s *db.Session, d dialect.Dialect) error {
		t, err := d.Table(ctx, s, in.table())
		if err != nil {
			return err
		}
		if in.Mark != "" && in.Mark != t.Mark {
			return fault.Spec("DBS-05-E2").With("mark", t.Mark)
		}
		if p := m.checkChanges(t, d, in.Changes); len(p) > 0 {
			return fault.New(422, "DBS-VALUES", "Some values do not fit, so nothing was written.", "Correct the marked fields.").With("problems", p)
		}
		var keep func([]dialect.Change) error
		if wantCopy {
			keep = func(back []dialect.Change) error {
				out.Copy, err = m.saveCopy(c, x, &copyOf{table: t, why: "grid", back: back})
				return err
			}
		}
		_, out.Rows, err = m.apply(ctx, s, d, t, in.Changes, keep)
		return err
	})
	if err != nil {
		if out.Copy != "" {
			_ = m.dropCopy(context.WithoutCancel(c), out.Copy)
		}
		return WriteOut{Rows: []map[string]db.Cell{}}, err
	}
	out.Changed = len(in.Changes)
	c.Emit("database.rows-changed", core.Data{"database": x.Name, "table": in.Name, "count": out.Changed})
	return out, m.dropDraft(c.With(context.WithoutCancel(c)), x, in.TableIn)
}

type Conflict struct {
	Change int                `json:"change"`
	Now    map[string]db.Cell `json:"now"` // empty if the row is gone
}

// apply writes all changes in one step or none of them. keep gets the way
// back before the step becomes final.
func (m *Module) apply(ctx context.Context, s *db.Session, d dialect.Dialect, t dialect.Table, l []dialect.Change, keep func([]dialect.Change) error) (int, []map[string]db.Cell, error) {
	if err := s.Begin(ctx, db.Begin{HoldMs: (5 * time.Minute).Milliseconds()}); err != nil {
		return 0, nil, err
	}
	fail := func(err error) (int, []map[string]db.Cell, error) {
		rctx, end := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer end()
		if s.Rollback(rctx) != nil {
			s.Close()
		}
		return 0, nil, err
	}
	var old map[string]map[string]db.Cell
	if keep != nil {
		var err error
		if old, err = m.oldRows(ctx, s, d, t, l); err != nil {
			return fail(err)
		}
	}
	back, rows, conflicts := []dialect.Change{}, make([]map[string]db.Cell, 0, len(l)), []Conflict{}
	for i, x := range l {
		a, err := d.Apply(ctx, s, t, x)
		if err != nil {
			f := db.Failed(err)
			if f != nil && f.Class == db.FailReference {
				return fail(fault.Spec("DBS-06-E2").With("change", i).With("column", f.Column).With("constraint", f.Constraint).WithDetail(short(f.Message+"\n"+f.Detail, 2000)))
			}
			if f != nil {
				return fail(fault.From(explain(err, &Connection{})).With("change", i))
			}
			return fail(err)
		}
		if a.Conflict {
			now := a.Now
			if now == nil {
				now = map[string]db.Cell{}
			}
			if conflicts = append(conflicts, Conflict{i, now}); len(conflicts) >= conflictsMax {
				break
			}
			continue
		}
		if keep != nil && len(conflicts) == 0 {
			b, err := d.Reverse(t, x, old[keyOf(t, x)], a.New)
			if err != nil {
				return fail(err)
			}
			back = append(back, b)
		}
		if a.New == nil {
			a.New = map[string]db.Cell{}
		}
		rows = append(rows, a.New)
	}
	if len(conflicts) > 0 {
		f := fault.Spec("DBS-06-E1").With("conflicts", conflicts)
		f.Message = "These rows were changed by someone else in the meantime."
		if len(conflicts) == 1 {
			f.Message = "This row was changed by someone else in the meantime."
		}
		return fail(f)
	}
	if keep != nil {
		if err := keep(back); err != nil {
			return fail(err)
		}
	}
	if err := s.Commit(ctx); err != nil {
		return 0, nil, err
	}
	return len(l), rows, nil
}

func keyOf(t dialect.Table, x dialect.Change) string {
	b, _ := json.Marshal(only(x.Key, t.Unique))
	return string(b)
}

// oldRows reads the rows that will be changed or removed and holds them.
func (m *Module) oldRows(ctx context.Context, s *db.Session, d dialect.Dialect, t dialect.Table, l []dialect.Change) (map[string]map[string]db.Cell, error) {
	q, err := d.Copy(t, l)
	if err != nil {
		return nil, err
	}
	out := map[string]map[string]db.Cell{}
	for _, x := range q {
		r, err := s.All(ctx, db.Query{SQL: x.SQL, Args: x.Args, Whole: true, TimeoutMs: 60_000})
		if err != nil {
			return nil, err
		}
		if r.Cut || broken(r) {
			return nil, fault.New(413, "DBS-COPY-SIZE", "The old rows are too large to be kept.", "Write fewer changes at once, or write without a copy.")
		}
		for _, row := range r.Rows {
			n := named(r.Columns, row)
			out[keyOf(t, dialect.Change{Key: n})] = n
		}
	}
	return out, nil
}
