package dialect

import (
	"context"

	"time"

	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/fault"
)

// Dialect is what NOVA can say to one kind and version of database. Functions
// with a Runner ask the database themselves; the others only write.
type Dialect interface {
	Quote(name string) (string, error)
	Named(n Name) (string, error) // a table, with its schema

	// Standing is what the rights of the connected account amount to: read,
	// normal, admin or unknown.
	Standing(ctx context.Context, r Runner) (string, error)
	Structure(ctx context.Context, r Runner, system bool) (Structure, error)
	Mark(ctx context.Context, r Runner) (string, error)
	// Table refuses with 404 DBS-NO-TABLE what does not exist or may not be seen.
	Table(ctx context.Context, r Runner, n Name) (Table, error)
	// Words are the columns of all own tables and views, at most 200,000.
	Words(ctx context.Context, r Runner) (map[Name][]string, error)

	Page(t Table, p Page) (Statement, error)
	ReadPage(ctx context.Context, r Runner, t Table, p Page) (Rows, error)
	Count(t Table, l []Filter) (Statement, error)
	// Whole reads one value; run it with Query.Whole.
	Whole(t Table, key map[string]db.Cell, column string) (Statement, error)

	Check(t Table, l []Change) []Problem
	Change(t Table, c Change) (Statement, error)
	// Apply runs a change inside of an open step and tells what became of it.
	Apply(ctx context.Context, r Runner, t Table, c Change) (Applied, error)
	// Conflict reads the present row by its key.
	Conflict(t Table, c Change) (Statement, error)
	// Copy reads the rows that changes and deletions are about and holds them
	// until the end of the step. Run them with Query.Whole.
	Copy(t Table, l []Change) ([]Statement, error)
	// Reverse brings back the state before a change. The rows are complete, as
	// Copy and Apply give them.
	Reverse(t Table, c Change, before, after map[string]db.Cell) (Change, error)
	// Insert brings in rows that may exist already. clash: skip, replace, stop.
	Insert(t Table, columns []string, rows [][]db.Cell, clash string) (Statement, error)

	// TypeFor is the usual type for a class of db.Column. length is that of the
	// longest text, 0 if unknown.
	TypeFor(class string, length int) string
	CheckType(s string) error
	CheckExpression(s string) error
	// Edits plans changes of structure; Perform runs them. t is nil for a new table.
	Edits(t *Table, n Name, l []Edit) ([]Step, error)
	// Misfits counts the rows that stand against an edit. SQL is empty if there
	// can be none or the database cannot be asked.
	Misfits(t Table, e Edit) (Statement, error)

	Accounts(ctx context.Context, r Runner) ([]Account, error)
	CreateAccount(w Who, password string) (Statement, error)
	Grants(ctx context.Context, r Runner, w Who, g Grant) (Rights, error)
	SetPassword(w Who, password string) (Statement, error)
	DropAccount(w Who) ([]Statement, error)
	// Handover gives everything that an account owns in this database to another.
	Handover(from, to Who) ([]Statement, error)
	Lock(w Who, locked bool) (Statement, error)
	// Until ends the password at a time; the zero time takes the limit away.
	Until(w Who, at time.Time) (Statement, error)

	Health(ctx context.Context, r Runner) (Health, error)
	SlowQueries(ctx context.Context, r Runner, n int) ([]Slow, error)
	Activity(ctx context.Context, r Runner) ([]Activity, error)
	// End stops the query of a connection, or the connection itself.
	End(id int64, connection bool) (Statement, error)
}

// lang is the one Dialect; what differs is decided where it differs.
type lang struct {
	kind  string
	num   int
	hello db.Hello
}

// For chooses the dialect by the greeting of a session.
func For(h db.Hello) (Dialect, error) {
	oldest, ok := map[string]int{db.Postgres: 130000, db.MySQL: 80000, db.MariaDB: 100600, db.SQLite: 0}[h.Kind]
	if !ok {
		return nil, fault.New(422, "DBS-KIND", "NOVA cannot work with this kind of database.", "Use PostgreSQL, MySQL, MariaDB or SQLite.")
	}
	if h.Number < oldest {
		return nil, fault.New(422, "DBS-OLD", "This version of the database is too old for NOVA.", "Use PostgreSQL 13, MySQL 8.0, MariaDB 10.6 or later.").WithDetail(h.Version)
	}
	return &lang{kind: h.Kind, num: h.Number, hello: h}, nil
}
