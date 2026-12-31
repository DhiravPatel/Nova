package dbs

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/db/dialect"
	"github.com/nova-desktop/nova/internal/db/judge"
	"github.com/nova-desktop/nova/internal/fault"
)

const (
	historyMax  = 1000 // entries of one person
	historyText = 20_000
)

// entry is one line of the history. Its text is stored with values covered.
type entry struct {
	person, connection, kind, text, verb string
	at                                   time.Time
	rows, took                           int64
}

// remember writes the history. It must not make a query fail that has run.
func (m *Module) remember(c *core.Ctx, e *entry, state string, failure error) {
	if e == nil || e.text == "" {
		return
	}
	ctx := context.WithoutCancel(c)
	text, code := short(judge.Cover(e.kind, e.text), historyText), ""
	if failure != nil {
		code = fault.From(failure).Code
	}
	_, err := m.k.Records.Exec(ctx, `INSERT INTO dbs_history (person, connection, at, text, verb, state, rows, took, failure) VALUES (?,?,?,?,?,?,?,?,?)`,
		e.person, e.connection, core.FormatTime(e.at), text, e.verb, state, e.rows, e.took, code)
	if err == nil {
		_, err = m.k.Records.Exec(ctx, `DELETE FROM dbs_history WHERE person=?1 AND n<=(SELECT n FROM dbs_history WHERE person=?1 ORDER BY n DESC LIMIT 1 OFFSET ?2)`, e.person, historyMax)
	}
	if err != nil {
		m.k.Log.Warn("the history of queries was not written", "err", err)
	}
}

type HistoryIn struct {
	Connection string `json:"connection,omitempty"`
	Search     string `json:"search,omitempty"`
	Before     int64  `json:"before,omitempty"`
}

type HistoryEntry struct {
	ID         int64  `json:"id"`
	At         string `json:"at"`
	Connection string `json:"connection"`
	Text       string `json:"text"`
	Verb       string `json:"verb"`
	State      string `json:"state"` // done, back, failed, unsure
	Rows       int64  `json:"rows"`
	TookMs     int64  `json:"tookMs"`
	Failure    string `json:"failure,omitempty"`
}

type HistoryOut struct {
	Entries []HistoryEntry `json:"entries"`
	More    bool           `json:"more"`
}

func (m *Module) history(c *core.Ctx, in HistoryIn) (HistoryOut, error) {
	const page = 50
	out := HistoryOut{Entries: []HistoryEntry{}}
	if len(in.Search) > 200 {
		return out, fault.Invalid("search", "This is too long.")
	}
	before := in.Before
	if before <= 0 {
		before = 1 << 62
	}
	rows, err := m.k.DB().QueryContext(c, `SELECT n, at, connection, text, verb, state, rows, took, failure FROM dbs_history
		WHERE person=?1 AND n<?2 AND (?3='' OR connection=?3) AND (?4='' OR instr(lower(text), lower(?4))>0) ORDER BY n DESC LIMIT ?5`, c.Person.ID, before, in.Connection, in.Search, page+1)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var e HistoryEntry
		if err := rows.Scan(&e.ID, &e.At, &e.Connection, &e.Text, &e.Verb, &e.State, &e.Rows, &e.TookMs, &e.Failure); err != nil {
			return out, err
		}
		out.Entries = append(out.Entries, e)
	}
	if len(out.Entries) > page {
		out.Entries, out.More = out.Entries[:page], true
	}
	return out, rows.Err()
}

func (m *Module) historyClear(c *core.Ctx, _ struct{}) (struct{}, error) {
	_, err := m.k.Records.Exec(c, `DELETE FROM dbs_history WHERE person=?`, c.Person.ID)
	return struct{}{}, err
}

// finished announces a query that has read.
func (m *Module) finished(c *core.Ctx, x *Connection, verb string, d db.Done) {
	c.EmitFor("query.finished", x.object(), core.Data{"database": x.Name, "kind": verb, "duration": d.TookMs, "count": d.Rows})
}

// told announces a change that is final.
func (m *Module) told(c *core.Ctx, o *openStep) {
	name := ""
	if len(o.Targets) > 0 {
		name = o.Targets[0]
	}
	c.Emit("query.finished", core.Data{"database": c.Target.Name, "kind": o.Verb, "count": o.Affected})
	switch o.Verb {
	case "insert", "update", "delete", "replace", "merge", "truncate", "load":
		c.Emit("database.rows-changed", core.Data{"database": c.Target.Name, "table": name, "count": o.Affected})
	case "create", "alter", "drop", "rename":
		m.changed(c.Target.ID)
		c.Emit("database.structure-changed", core.Data{"database": c.Target.Name, "object": name, "kind": o.Verb})
	}
}

func (m *Module) refused(c *core.Ctx, x *Connection, rule string) {
	c.Note("refused", rule)
	c.EmitFor("database.statement-refused", x.object(), core.Data{"database": x.Name, "rule": rule})
}

// helped adds to a wrong name the one that was probably meant (DBS-07-E1).
func (m *Module) helped(c *core.Ctx, x *Connection, err error) error {
	var l *located
	if !errors.As(err, &l) || l.missing == nil || l.missing.Class != db.FailColumn && l.missing.Class != db.FailTable {
		return err
	}
	wrong := l.missing.Column
	if l.missing.Class == db.FailTable {
		wrong = l.missing.Table
	}
	if i := strings.LastIndexByte(wrong, '.'); i >= 0 {
		wrong = wrong[i+1:]
	}
	if wrong == "" {
		wrong = l.name()
	}
	if wrong == "" {
		return err
	}
	ctx, cancel := context.WithTimeout(c, 3*time.Second)
	defer cancel()
	w, werr := m.wordsOf(c.With(ctx), x)
	if werr != nil {
		return err
	}
	known, what := []string{}, "column"
	for _, t := range w.Tables {
		if l.missing.Class == db.FailTable {
			known, what = append(known, t.Name.Name), "table"
		} else {
			known = append(known, t.Columns...)
		}
	}
	f := fault.Spec("DBS-07-E1")
	f.Message = "There is no " + what + " “" + wrong + "”."
	if n, ok := judge.Near(wrong, known); ok {
		f.Message += " Did you mean “" + n + "”?"
		f = f.With("near", n)
	}
	return f.WithDetail(fault.From(err).Detail).With("wrong", wrong)
}

// activity asks who is connected and who waits for whom.
func (m *Module) activity(c *core.Ctx, x *Connection) (l []dialect.Activity, err error) {
	err = m.look(c, x, func(ctx context.Context, s *db.Session, d dialect.Dialect) error {
		l, err = d.Activity(ctx, s)
		return err
	})
	return l, err
}
