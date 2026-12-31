// Package dialect writes the statements that NOVA itself sends to a database
// and reads their answers: the catalogue, rows, changes of rows and tables,
// accounts, health. Nothing here has contact with a database; everything goes
// through Runner. Names are always quoted, values always travel beside the text.
package dialect

import (
	"context"

	"github.com/nova-desktop/nova/internal/db"
)

// Runner is a *db.Session or a fake.
type Runner interface {
	All(ctx context.Context, q db.Query) (db.Result, error)
}

// Name of a table or another object. Schema is empty for SQLite and is the
// database for MySQL.
type Name struct {
	Schema string `json:"schema"`
	Name   string `json:"name"`
}

// Object is one line of the tree.
type Object struct {
	Name
	Kind string `json:"kind"` // table, partitioned, view, materialized, foreign, sequence, function, trigger, type
	// Rows is the estimate of the database, -1 if it has none.
	Rows int64 `json:"rows"`
	// Bytes are data and indexes together, IndexBytes only those; -1 unknown.
	Bytes      int64  `json:"bytes"`
	IndexBytes int64  `json:"indexBytes"`
	Comment    string `json:"comment,omitempty"`
	ChangedAt  string `json:"changedAt,omitempty"` // where the database knows it
	System     bool   `json:"system,omitempty"`
	Signature  string `json:"signature,omitempty"` // of functions
	// Part: one of the parts of a partitioned table, whose sum has its own line.
	Part bool `json:"part,omitempty"`
}

type Structure struct {
	Schemas []string `json:"schemas"`
	Objects []Object `json:"objects"`
	// Hidden counts schemas that this account may not see.
	Hidden int `json:"hidden"`
	// HiddenObjects counts tables and views in visible schemas without any right.
	HiddenObjects int `json:"hiddenObjects"`
	// Mark changes with the structure; it is cheap to ask for.
	Mark string `json:"mark"`
}

type Column struct {
	Name       string `json:"name"`
	Type       string `json:"type"` // as the database writes it: numeric(10,2)
	Class      string `json:"class"`
	Nullable   bool   `json:"nullable"`
	Default    string `json:"default,omitempty"` // expression
	HasDefault bool   `json:"hasDefault"`
	// Computed values and identities that cannot be entered.
	Computed bool     `json:"computed,omitempty"`
	Counting bool     `json:"counting,omitempty"` // serial, identity, auto_increment
	Key      int      `json:"key,omitempty"`      // place in the primary key, from 1
	Length   int      `json:"length,omitempty"`   // of text, 0 without limit
	Options  []string `json:"options,omitempty"`  // of an enumeration
	Comment  string   `json:"comment,omitempty"`
	// Collation as the statement needs it, if it is told by the catalogue. What
	// a person sends here is ignored.
	Collation string `json:"collation,omitempty"`
}

type Index struct {
	Name    string   `json:"name"`
	Columns []string `json:"columns"` // or expressions
	Unique  bool     `json:"unique"`
	Primary bool     `json:"primary"`
	Kind    string   `json:"kind"`              // btree, gin, …
	Where   string   `json:"where,omitempty"`   // of a partial one
	Bytes   int64    `json:"bytes"`             // -1 unknown
	Uses    int64    `json:"uses"`              // since the last reset, -1 unknown
	Invalid bool     `json:"invalid,omitempty"` // building it was interrupted
	Rule    bool     `json:"rule,omitempty"`    // it belongs to a rule of the table
	Text    string   `json:"text,omitempty"`    // the statement that makes it
}

// Relation between two tables. In Table.From this table refers to another one,
// in Table.To others refer to it.
type Relation struct {
	Name          string   `json:"name"`
	Table         Name     `json:"table"` // that holds the reference
	Columns       []string `json:"columns"`
	Target        Name     `json:"target"`
	TargetColumns []string `json:"targetColumns"`
	OnDelete      string   `json:"onDelete"` // nothing, refuse, cascade, null, default
	OnUpdate      string   `json:"onUpdate"`
	// Slow: Columns have no index, so deleting a target reads the whole table.
	Slow bool `json:"slow"`
}

type Rule struct {
	Name string `json:"name"`
	Text string `json:"text"`
}

type Table struct {
	Object
	Columns  []Column   `json:"columns"`
	Indexes  []Index    `json:"indexes"`
	From     []Relation `json:"from"`
	To       []Relation `json:"to"`
	Checks   []Rule     `json:"checks"`
	Triggers []Rule     `json:"triggers"`
	// Unique names the columns that tell one row from every other: the primary
	// key, else a unique index without empty values, else none.
	Unique []string `json:"unique"`
	// Text of a view, and of a table where the database has one.
	Text string `json:"text,omitempty"`
	// Used by views and others: they break if something is removed here.
	Users []Name `json:"users"`
	Mark  string `json:"mark"` // of the columns, to notice a new structure
	// Rights of the connected account.
	CanInsert bool `json:"canInsert"`
	CanUpdate bool `json:"canUpdate"`
	CanDelete bool `json:"canDelete"`
	// Rebuild: everything about the table is in this description, so that it can
	// be made again after it was removed. Keep gives owner and rights back.
	Rebuild bool     `json:"rebuild,omitempty"`
	Keep    []string `json:"keep,omitempty"`
}

// Filter of rows. Op: is, is-not, less, at-most, more, at-least, contains,
// begins, ends, empty (no value), not-empty, one-of.
type Filter struct {
	Column string    `json:"column"`
	Op     string    `json:"op"`
	Value  db.Cell   `json:"value"`
	Values []db.Cell `json:"values,omitempty"`
}

type Sort struct {
	Column string `json:"column"`
	Down   bool   `json:"down"`
}

// Page asks for rows after (or before) a known one instead of counting an
// offset, so page one thousand takes as long as page one.
type Page struct {
	Filters []Filter `json:"filters"`
	Sort    []Sort   `json:"sort"` // Unique is added at the end
	Rows    int      `json:"rows"`
	// After holds the values of the sorting of the last row shown, as Rows.Next
	// or Rows.Prev gave them.
	After []db.Cell `json:"after,omitempty"`
	Back  bool      `json:"back,omitempty"`
	// Offset is only for tables without a unique key.
	Offset int64 `json:"offset,omitempty"`
	// Bare gives no values, only the columns of Only, for exports.
	Only []string `json:"only,omitempty"`
}

type Rows struct {
	db.Result
	Next []db.Cell `json:"next,omitempty"` // empty if there is nothing more
	Prev []db.Cell `json:"prev,omitempty"`
	// NoIndex: sorting had to read the whole table.
	NoIndex bool `json:"noIndex,omitempty"`
}

// Change of one row. Key and Old hold the values as they were read: if one of
// them is different by now, the statement finds nothing and the conflict shows.
type Change struct {
	Kind string             `json:"kind"` // insert, update, delete
	Key  map[string]db.Cell `json:"key,omitempty"`
	Old  map[string]db.Cell `json:"old,omitempty"`
	New  map[string]db.Cell `json:"new,omitempty"`
}

// Statement is one that NOVA wrote. Shown is the same with its values in it,
// for people to read; it is never run.
type Statement struct {
	SQL   string    `json:"-"`
	Args  []db.Cell `json:"-"`
	Shown string    `json:"shown"`
	// Returns: the result holds the new row, with the columns of the table.
	Returns bool `json:"-"`
}

// Problem is a value that cannot be written, found before anything is sent.
// Code: unknown-column, computed, empty (a value is required), too-long,
// too-large, number, date, time, bool, json, option, binary, shortened (only
// the beginning is known), no-key, twice (two changes of one row), nothing.
type Problem struct {
	Row    int    `json:"row"` // which of the changes, from 0
	Column string `json:"column,omitempty"`
	Code   string `json:"code"`
	Limit  int    `json:"limit,omitempty"` // of too-long
}

// Applied is what became of a change. If nothing was written, Conflict is true
// and Now is the present row, or nil if it is gone.
type Applied struct {
	Conflict bool               `json:"conflict"`
	New      map[string]db.Cell `json:"new,omitempty"` // nil if the database cannot tell
	Now      map[string]db.Cell `json:"now,omitempty"`
}

// Edit of a structure. Several belong together. Do: create-table, drop-table,
// rename-table, add-column, drop-column, rename-column, change-type,
// set-default, drop-default, require, allow-empty, comment, add-index,
// drop-index, add-relation, drop-relation, add-check, drop-check.
// add-index takes a condition in Text, and Kind "primary" for the primary key.
type Edit struct {
	Do      string    `json:"do"`
	Name    string    `json:"name,omitempty"` // of the column, index, relation or rule
	To      string    `json:"to,omitempty"`   // new name
	Column  *Column   `json:"column,omitempty"`
	Columns []Column  `json:"columns,omitempty"` // of a new table
	On      []string  `json:"on,omitempty"`      // columns of an index or relation
	Unique  bool      `json:"unique,omitempty"`
	Kind    string    `json:"kind,omitempty"`
	Target  *Relation `json:"target,omitempty"`
	Text    string    `json:"text,omitempty"` // default, condition or comment
	// Fill is the value for present rows when a column begins to require one.
	Fill *db.Cell `json:"fill,omitempty"`
}

// Step of a change of structure with what it does to others.
type Step struct {
	Statement
	// Outside cannot run in an open step (CREATE INDEX CONCURRENTLY, and every
	// change of structure in MySQL), so it cannot be taken back.
	Outside bool `json:"outside"`
	// Blocks: nothing, writing or everything, while it runs.
	Blocks string `json:"blocks"`
	// Rewrites: the whole table is written anew; the duration follows its size.
	Rewrites bool  `json:"rewrites"`
	Reads    bool  `json:"reads"` // the whole table is read
	Bytes    int64 `json:"bytes"` // to read or write
	// Removes: content is lost. If Undo is empty then, there is no way back but
	// a copy of the whole table.
	Removes bool `json:"removes"`
	// Undo is the way back, empty if there is none.
	Undo string `json:"undo,omitempty"`
	// UndoLast runs after Undo, one by one, when the removed content has been
	// written back: what is required, indexes, relations, comments, rights.
	UndoLast []string `json:"undoLast,omitempty"`
	// Part: steps of one part count together. Between two parts the lock is
	// given back, so a long check does not hold up others.
	Part int `json:"part"`
	// Always runs even after a failure: it cleans up or restores a setting.
	Always bool `json:"always,omitempty"`
	// Empty: a row in the result means that the change has to be taken back.
	Empty bool `json:"-"`
	// OnFail removes what a failed step outside leaves behind.
	OnFail string `json:"-"`
}

// Account inside a database.
type Account struct {
	Name string `json:"name"`
	Host string `json:"host,omitempty"` // MySQL: from where
	// Kind is what the rights amount to: admin, own (owns its tables),
	// app (reads and writes rows), read, none, group, other.
	Kind     string `json:"kind"`
	CanLogin bool   `json:"canLogin"`
	// Password: set, none, outside (certificate, system account), unknown.
	Password  string   `json:"password"`
	Owns      int      `json:"owns"`      // objects
	Databases []string `json:"databases"` // that it may open
	Members   []string `json:"members"`   // groups it belongs to
	Until     string   `json:"until,omitempty"`
	Sessions  int      `json:"sessions"` // now
	Limit     int      `json:"limit"`    // of connections, -1 without
	System    bool     `json:"system"`   // of the database itself
	Me        bool     `json:"me"`       // the connection uses it
	// Weak: no-password, too-many-rights, from-anywhere, old-password-method.
	Weak   []string `json:"weak"`
	Rights []string `json:"rights"` // in the words of the database
}

// Who names an account. Host is only for MySQL and MariaDB; empty means %.
type Who struct {
	Name string `json:"name"`
	Host string `json:"host,omitempty"`
}

// Rights are the statements of a Grant and what they do not reach.
type Rights struct {
	Statements []Statement `json:"statements"`
	// Owners whose later tables stay closed, because the connected account may
	// not decide for them.
	Owners []string `json:"owners"`
	// Open are schemas in which everyone may create tables, so this account too.
	Open []string `json:"open"`
}

// Grant is what a new account gets.
type Grant struct {
	Kind     string   `json:"kind"` // app, read, own
	Database string   `json:"database"`
	Schemas  []string `json:"schemas,omitempty"` // empty: all own ones
	Tables   []Name   `json:"tables,omitempty"`  // empty: all
	Future   bool     `json:"future"`            // tables that come later too
}

// Health is one look. Absent values are -1.
type Health struct {
	Connections    int     `json:"connections"`
	ConnectionsMax int     `json:"connectionsMax"`
	Active         int     `json:"active"`
	Waiting        int     `json:"waiting"`
	OpenIdle       int     `json:"openIdle"` // open steps in which nothing happens
	OldestOpenSec  int64   `json:"oldestOpenSec"`
	LongestSec     int64   `json:"longestSec"` // running query
	Hit            float64 `json:"hit"`        // 0…1 from memory
	Commits        int64   `json:"commits"`    // counters since the start
	Rollbacks      int64   `json:"rollbacks"`
	Deadlocks      int64   `json:"deadlocks"`
	Bytes          int64   `json:"bytes"`
	Dead           float64 `json:"dead"` // 0…1 old invisible rows in the worst table
	DeadTable      *Name   `json:"deadTable,omitempty"`
	// Counters that run out, the fullest first.
	Counters []Counter `json:"counters"`
	// Copies on other servers.
	Followers []Follower `json:"followers"`
	Follows   bool       `json:"follows"`
	DelaySec  int64      `json:"delaySec"`
	StartedAt string     `json:"startedAt,omitempty"`
	// SlowKnown: the database records slow queries.
	SlowKnown bool `json:"slowKnown"`
}

type Counter struct {
	What string  `json:"what"` // column, transactions
	Name string  `json:"name"`
	Used float64 `json:"used"` // 0…1
}

type Follower struct {
	Name     string `json:"name"`
	State    string `json:"state"`
	DelaySec int64  `json:"delaySec"`
	Bytes    int64  `json:"bytes"` // behind
}

type Slow struct {
	Text    string  `json:"text"` // without values
	Calls   int64   `json:"calls"`
	TotalMs float64 `json:"totalMs"`
	MeanMs  float64 `json:"meanMs"`
	Rows    int64   `json:"rows"`
}

// Activity is one connection.
type Activity struct {
	ID       int64  `json:"id"`
	User     string `json:"user"`
	Database string `json:"database"`
	Program  string `json:"program,omitempty"`
	Address  string `json:"address,omitempty"`
	Port     int    `json:"port,omitempty"`
	State    string `json:"state"`          // running, open (a step without work), idle, undoing, other
	Text     string `json:"text,omitempty"` // of the query; Core covers values
	Kind     string `json:"kind,omitempty"`
	SinceMs  int64  `json:"sinceMs"` // in this state
	OpenMs   int64  `json:"openMs"`  // age of the open step, 0 without
	// Waits for these connections.
	BlockedBy []int64 `json:"blockedBy"`
	WaitsFor  string  `json:"waitsFor,omitempty"` // the thing
	Backup    bool    `json:"backup,omitempty"`   // a copy is being made
	System    bool    `json:"system,omitempty"`
}
