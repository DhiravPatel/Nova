// Package db is the protocol by which Core speaks with databases.
//
// Core has no contact with the network and opens no file of a person. A
// session therefore lives in another process: in the part `nova data` for
// servers, in the person's worker for SQLite files. That process only carries:
// every statement is written in Core. A session is one stream, so it ends with
// whoever holds it, and the database takes back what was left open
// (docs/decisions/databases.md).
package db

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"path/filepath"

	"github.com/nova-desktop/nova/internal/paths"
)

// Kinds of databases with sessions.
const (
	Postgres = "postgresql"
	MySQL    = "mysql"
	MariaDB  = "mariadb"
	SQLite   = "sqlite"
)

// Operations of the part.
const (
	OpTest    = "databases.test"
	OpSession = "databases.session"
)

// Socket is where the part `nova data` listens.
func Socket(d paths.Dirs) string { return filepath.Join(d.Run, "data.sock") }

// How a connection is encrypted.
const (
	Plain     = "off"
	Encrypted = "on"     // encrypted, whoever answers
	Verified  = "verify" // and the certificate has to belong to the name
)

// Address is everything needed to open a session. It holds secrets: it is
// never logged and never goes to the browser.
type Address struct {
	Kind     string `json:"kind"`
	Host     string `json:"host,omitempty"`
	Port     int    `json:"port,omitempty"`
	Database string `json:"database,omitempty"`
	User     string `json:"user,omitempty"`
	Password string `json:"password,omitempty"`
	TLS      string `json:"tls,omitempty"`
	CA       string `json:"ca,omitempty"` // PEM, beside the usual ones
	Via      *Via   `json:"via,omitempty"`
	File     string `json:"file,omitempty"` // SQLite, absolute
	// ReadOnly makes the database itself refuse every change in this session.
	ReadOnly bool `json:"readOnly,omitempty"`
}

// Via is another machine that the connection goes through, by SSH.
type Via struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	User     string `json:"user"`
	Password string `json:"password,omitempty"`
	Key      string `json:"key,omitempty"` // PEM
	// HostKey is the known key in the form of authorized_keys. Without it a
	// test only tells which key the machine has, and nothing is opened.
	HostKey string `json:"hostKey,omitempty"`
}

// Hello is the first answer of a session.
type Hello struct {
	Kind    string `json:"kind"` // MariaDB may answer where MySQL was expected
	Version string `json:"version"`
	// Number is comparable: 160004 for PostgreSQL 16.4, 80036 for MySQL 8.0.36.
	Number   int    `json:"number"`
	Session  int64  `json:"session,omitempty"` // the database's number of it
	User     string `json:"user,omitempty"`
	Database string `json:"database,omitempty"`
	// Zone is the time zone of the session, in which the database writes times.
	Zone string `json:"zone,omitempty"`
}

// Steps of a test, in this order.
const (
	StepVia      = "via"
	StepName     = "name"
	StepPort     = "port"
	StepTLS      = "encryption"
	StepAccount  = "account"
	StepDatabase = "database"
)

type Step struct {
	Name   string `json:"name"`
	State  string `json:"state"` // ok, failed, skipped
	TookMs int64  `json:"tookMs"`
	// Detail is the address found, the version of TLS or what the other side said.
	Detail string `json:"detail,omitempty"`
}

// Test takes the way to a database apart. Failure explains the failed step.
type Test struct {
	Steps   []Step   `json:"steps"`
	Hello   *Hello   `json:"hello,omitempty"`
	Failure *Failure `json:"failure,omitempty"`
	// HostKey is what the machine in between showed.
	HostKey string `json:"hostKey,omitempty"`
	// Certificate is the PEM of an unknown issuer, to be accepted by a person.
	Certificate string `json:"certificate,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
}

// Classes of columns, by which values are drawn and compared.
const (
	Number = "number"
	Text   = "text"
	Bool   = "bool"
	Time   = "time" // with date, with or without a zone
	Date   = "date"
	JSON   = "json"
	Binary = "binary"
	Other  = "other"
)

type Column struct {
	Name  string `json:"name"`
	Type  string `json:"type"` // the database's word
	Class string `json:"class"`
}

// Cell is one value as the database writes it, so that no number loses a
// digit. In JSON it is null, a string, or for binary and shortened values
// {"text":…,"binary":true,"size":n}; binary text is base64.
type Cell struct {
	Null   bool
	Text   string
	Binary bool
	Size   int // of the whole value, if Text is only its beginning
}

type cell struct {
	Text   string `json:"text"`
	Binary bool   `json:"binary,omitempty"`
	Size   int    `json:"size,omitempty"`
}

func Null() Cell           { return Cell{Null: true} }
func String(s string) Cell { return Cell{Text: s} }
func Bytes(b []byte) Cell {
	return Cell{Text: base64.StdEncoding.EncodeToString(b), Binary: true, Size: len(b)}
}

// Raw are the bytes of a binary value.
func (c Cell) Raw() ([]byte, error) {
	if !c.Binary {
		return []byte(c.Text), nil
	}
	return base64.StdEncoding.DecodeString(c.Text)
}

func (c Cell) MarshalJSON() ([]byte, error) {
	switch {
	case c.Null:
		return []byte("null"), nil
	case !c.Binary && c.Size == 0:
		return json.Marshal(c.Text)
	}
	return json.Marshal(cell{c.Text, c.Binary, c.Size})
}

func (c *Cell) UnmarshalJSON(b []byte) error {
	*c = Cell{}
	if len(b) == 0 {
		return errors.New("db: empty value")
	}
	switch b[0] {
	case 'n':
		c.Null = true
		return nil
	case '"':
		return json.Unmarshal(b, &c.Text)
	}
	var x cell
	if err := json.Unmarshal(b, &x); err != nil {
		return err
	}
	c.Text, c.Binary, c.Size = x.Text, x.Binary, x.Size
	return nil
}

// Limits that no wish can exceed.
const (
	RowsMax   = 100_000
	BytesMax  = 50 << 20
	CellMax   = 64 << 10 // longer values are shortened, unless Whole
	WholeMax  = 4 << 20  // of one value with Whole
	batchRows = 500
	BatchSize = 1 << 20 // bytes of one message, roughly
)

// Query is one statement. Values are handed over beside the text, so a value
// can never become a statement. Placeholders are those of the database: $1 for
// PostgreSQL, ? for the others.
type Query struct {
	SQL  string `json:"sql"`
	Args []Cell `json:"args,omitempty"`
	// Rows and Bytes end the result early; the rest is not fetched. 0 is the
	// largest allowed value, except for a stream.
	Rows  int   `json:"rows,omitempty"`
	Bytes int64 `json:"bytes,omitempty"`
	// Stream has no limit of rows and bytes, for exports that are written on.
	Stream bool `json:"stream,omitempty"`
	// Whole does not shorten long values.
	Whole     bool  `json:"whole,omitempty"`
	TimeoutMs int64 `json:"timeoutMs"`
}

// Begin opens a step in which several statements count together.
type Begin struct {
	ReadOnly bool `json:"readOnly,omitempty"`
	// Snapshot sees one consistent moment, for exports.
	Snapshot bool `json:"snapshot,omitempty"`
	// HoldMs takes the step back by itself if nothing happens for so long. It
	// is counted where the connection is, so it also holds if Core is stuck.
	HoldMs int64 `json:"holdMs"`
}

// Load brings many rows into a table by the fast way of the database.
type Load struct {
	Schema  string   `json:"schema,omitempty"`
	Table   string   `json:"table"`
	Columns []string `json:"columns"`
	// Classes belong to Columns.
	Classes   []string `json:"classes"`
	TimeoutMs int64    `json:"timeoutMs"`
}

type Done struct {
	Rows     int64 `json:"rows"`     // delivered
	Affected int64 `json:"affected"` // changed
	Cut      bool  `json:"cut"`      // there would have been more
	TookMs   int64 `json:"tookMs"`
}

// Classes of failures, equal for all databases.
const (
	FailSyntax     = "syntax"
	FailColumn     = "no-column"
	FailTable      = "no-table"
	FailUnique     = "unique"
	FailReference  = "reference"
	FailEmpty      = "not-null"
	FailCheck      = "check"
	FailValue      = "value" // does not fit the kind or the length
	FailDenied     = "denied"
	FailReadOnly   = "read-only"
	FailTimeout    = "timeout"
	FailStopped    = "stopped"
	FailLock       = "lock" // waited too long for others
	FailDeadlock   = "deadlock"
	FailExpired    = "expired" // the open step was taken back
	FailOpen       = "open"    // a transaction that a person began is still open
	FailPassword   = "password"
	FailAddress    = "address-refused"   // no connections from here
	FailForbidden  = "address-forbidden" // NOVA itself never connects there
	FailTLS        = "certificate"
	FailNoTLS      = "no-encryption"
	FailDatabase   = "no-database"
	FailMany       = "too-many"
	FailName       = "name"
	FailPort       = "port"
	FailHostKey    = "host-key"
	FailVia        = "via"
	FailConnection = "connection" // lost
	FailDamaged    = "damaged"
	FailSpace      = "space"
	FailOther      = "other"
)

// Failure is what a database said about a statement.
type Failure struct {
	Class   string `json:"class"`
	Code    string `json:"code,omitempty"` // SQLSTATE or number
	Message string `json:"message"`        // the database's own words
	Detail  string `json:"detail,omitempty"`
	Hint    string `json:"hint,omitempty"`
	// Position is the character (from 1) in the statement, 0 if unknown.
	Position   int    `json:"position,omitempty"`
	Schema     string `json:"schema,omitempty"`
	Table      string `json:"table,omitempty"`
	Column     string `json:"column,omitempty"`
	Constraint string `json:"constraint,omitempty"`
}

func (f *Failure) Error() string { return f.Class + ": " + f.Message }

// Failed returns the failure in err, or nil.
func Failed(err error) *Failure {
	var f *Failure
	if errors.As(err, &f) {
		return f
	}
	return nil
}

// Is tells whether err is a failure of one of these classes.
func Is(err error, classes ...string) bool {
	f := Failed(err)
	if f == nil {
		return false
	}
	for _, c := range classes {
		if f.Class == c {
			return true
		}
	}
	return false
}

const (
	doRun      = "run"
	doBegin    = "begin"
	doCommit   = "commit"
	doRollback = "rollback"
	doLoad     = "load"
	doRows     = "rows"
	doEnd      = "end"  // of the rows
	doStop     = "stop" // what runs with this number
)

type ask struct {
	ID    int64    `json:"id"`
	Do    string   `json:"do"`
	Query *Query   `json:"query,omitempty"`
	Begin *Begin   `json:"begin,omitempty"`
	Load  *Load    `json:"load,omitempty"`
	Rows  [][]Cell `json:"rows,omitempty"`
}

type answer struct {
	ID      int64    `json:"id"`
	Hello   *Hello   `json:"hello,omitempty"`
	Columns []Column `json:"columns,omitempty"`
	Rows    [][]Cell `json:"rows,omitempty"`
	Done    *Done    `json:"done,omitempty"`
	Failure *Failure `json:"failure,omitempty"`
}
