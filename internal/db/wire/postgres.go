package wire

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"

	"github.com/nova-desktop/nova/internal/db"
)

// step is a transaction that Core has begun.
type step struct {
	open     bool
	readOnly bool
	// ended is set as soon as a statement of a person has ended it. What comes
	// then must not run outside of it.
	ended string // "", stepCommitted, stepBack
}

const (
	stepCommitted = "committed"
	stepBack      = "rolled back"
)

func expired(m string) error { return &db.Failure{Class: db.FailExpired, Message: m} }

func (s step) check() error {
	if s.open && s.ended != "" {
		return expired("a statement has ended the open step (" + s.ended + ")")
	}
	return nil
}

func ownOpen() error {
	return &db.Failure{Class: db.FailOpen, Message: "a transaction that was begun by hand is still open", Hint: "End it with COMMIT or ROLLBACK."}
}

type postgres struct {
	w     *way
	c     *pgconn.PgConn
	hello db.Hello
	types map[uint32]kind // looked up in this database
	step  step
	limit int64 // that the database knows, -1 if unsure
}

// postgresConfig takes nothing from the surroundings: no variable, no password
// file, no service file. The library always reads variables, and one of them
// makes it open a file, so this process gives them up.
func postgresConfig(w *way) (*pgconn.Config, error) {
	for _, v := range os.Environ() {
		if name, _, _ := strings.Cut(v, "="); strings.HasPrefix(name, "PG") {
			os.Unsetenv(name)
		}
	}
	c, err := pgconn.ParseConfig("host=nowhere port=1 user=nobody password=none dbname=none sslmode=disable passfile='' servicefile='' sslcert='' sslkey='' sslrootcert=''")
	if err != nil {
		return nil, err
	}
	a := w.a
	c.Host, c.Port, c.User, c.Password, c.Database = a.Host, uint16(a.Port), a.User, a.Password, a.Database
	c.TLSConfig, c.Fallbacks, c.ConnectTimeout = w.tls, nil, 0
	c.SSLNegotiation, c.SSLCertMode, c.ValidateConnect = "postgres", "disable", nil
	// Only what also a pooler in between knows.
	c.RuntimeParams = map[string]string{"application_name": "NOVA", "client_encoding": "UTF8", "datestyle": "ISO"}
	c.LookupFunc = func(_ context.Context, host string) ([]string, error) { return []string{host}, nil } // dial does it
	c.DialFunc = func(ctx context.Context, _, address string) (net.Conn, error) { return w.dial(ctx, address) }
	return c, nil
}

func openPostgres(ctx context.Context, w *way) (db.Engine, error) {
	conf, err := postgresConfig(w)
	if err != nil {
		return nil, &db.Failure{Class: db.FailOther, Message: "the connection could not be prepared"}
	}
	c, err := pgconn.ConnectConfig(ctx, conf)
	if err != nil {
		return nil, w.connecting(ctx, err)
	}
	e := &postgres{w: w, c: c, types: map[uint32]kind{}, limit: -1}
	about := "SELECT current_setting('server_version_num'), current_user, current_database()"
	if w.a.ReadOnly {
		// Each statement is also put into a read-only transaction, see Run.
		about = "SET default_transaction_read_only = on; " + about
	}
	r, err := c.Exec(ctx, about).ReadAll()
	if err == nil {
		stop := context.AfterFunc(ctx, e.drop)
		if err = e.force(); !stop() && err == nil {
			err = ctx.Err()
		}
	}
	if err != nil {
		e.drop()
		return nil, w.connecting(ctx, err)
	}
	row := r[len(r)-1].Rows
	if len(row) != 1 || len(row[0]) != 3 {
		e.drop()
		return nil, &db.Failure{Class: db.FailConnection, Message: "the other side is not a PostgreSQL"}
	}
	n, _ := strconv.Atoi(string(row[0][0]))
	version, _, _ := strings.Cut(c.ParameterStatus("server_version"), " ") // "18.7 (Debian 18.7-1.pgdg13+5)"
	e.hello = db.Hello{Kind: db.Postgres, Version: version, Number: n, Session: int64(c.PID()),
		User: string(row[0][1]), Database: string(row[0][2]), Zone: c.ParameterStatus("TimeZone")}
	return e, nil
}

func (e *postgres) Hello() db.Hello { return e.hello }

func (e *postgres) drop() { e.c.Conn().Close() }

// Close ends the connection; the database then takes back what is open. A
// server that no longer answers must not hold anybody up.
func (e *postgres) Close() {
	_ = e.c.Conn().SetDeadline(time.Now().Add(2 * time.Second))
	_ = e.c.Close(context.Background())
	e.w.close()
}

var background = context.Background()

// guard runs fn, which speaks with the database. If ctx ends, the database is
// asked to stop the statement; the connection stays usable.
func (e *postgres) guard(ctx context.Context, fn func() error) error {
	if e.c.IsClosed() {
		return gone()
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	stopped, err := watch(ctx, func(ctx context.Context) { _ = e.c.CancelRequest(ctx) }, e.drop, fn)
	if stopped && !e.c.IsClosed() {
		// The request may arrive after the statement. It then meets this empty
		// one instead of the next.
		_ = e.simple("")
		e.limit = -1
	}
	return err
}

func (e *postgres) simple(sql string) error {
	_, err := e.c.Exec(background, sql).ReadAll()
	return err
}

// limitTo sets the time limit inside the database as well, in case this
// process disappears.
func (e *postgres) limitTo(ms int64) error {
	if ms < 0 || ms > int64(24*time.Hour/time.Millisecond) {
		ms = 0
	}
	if e.limit == ms || e.c.TxStatus() == 'E' {
		return nil
	}
	if err := e.simple("SET statement_timeout = " + strconv.FormatInt(ms, 10)); err != nil {
		return err
	}
	e.limit = ms
	return nil
}

// begin starts a transaction. A read-only one is fixed at once: after its
// first statement PostgreSQL refuses to make it writable again, whatever a
// later statement asks for.
func (e *postgres) begin(b db.Begin) error {
	sql := "BEGIN"
	if b.Snapshot {
		sql += " ISOLATION LEVEL REPEATABLE READ"
	}
	if b.ReadOnly {
		sql += " READ ONLY; SELECT 1"
	} else {
		sql += " READ WRITE"
		if b.Snapshot {
			sql += "; SELECT 1"
		}
	}
	return e.simple(sql)
}

func (e *postgres) Begin(ctx context.Context, b db.Begin) error {
	if e.step.open {
		if e.step.ended == "" {
			return &db.Failure{Class: db.FailOther, Message: "a step is already open"}
		}
		e.step = step{}
	}
	if e.c.TxStatus() != 'I' {
		return ownOpen()
	}
	b.ReadOnly = b.ReadOnly || e.w.a.ReadOnly
	if err := e.guard(ctx, func() error { return e.begin(b) }); err != nil {
		if !e.c.IsClosed() && e.c.TxStatus() != 'I' {
			_ = e.end("ROLLBACK")
		}
		return running(ctx, err, "")
	}
	e.step = step{open: true, readOnly: b.ReadOnly}
	return nil
}

// end finishes a transaction and forgets the time limit, which a transaction
// that is taken back takes with it.
func (e *postgres) end(sql string) error {
	e.limit = -1
	return e.simple(sql)
}

func (e *postgres) Commit(ctx context.Context) error {
	s := e.step
	e.step = step{}
	switch {
	case !s.open:
		return expired("no step is open")
	case s.ended == stepCommitted:
		return nil
	case s.ended != "":
		return s.check()
	}
	failed := e.c.TxStatus() == 'E' // PostgreSQL then takes back and calls it a success
	if err := e.guard(ctx, func() error { return e.end("COMMIT") }); err != nil {
		return running(ctx, err, "")
	}
	if failed {
		return expired("a statement of the step has failed, so all of it was taken back")
	}
	return nil
}

func (e *postgres) Rollback(ctx context.Context) error {
	open := e.step.open && e.step.ended == ""
	e.step = step{}
	if !open {
		return nil
	}
	return running(ctx, e.guard(ctx, func() error { return e.end("ROLLBACK") }), "")
}

func (e *postgres) Run(ctx context.Context, q db.Query, out db.Sink) (d db.Done, err error) {
	start := time.Now()
	if err := e.step.check(); err != nil {
		return d, err
	}
	// In a session that only reads, a changed default would be enough to
	// write, so each statement gets a transaction that cannot be changed.
	wrap := e.w.a.ReadOnly && !e.step.open
	err = e.guard(ctx, func() error {
		if wrap {
			if err := e.begin(db.Begin{ReadOnly: true}); err != nil {
				return err
			}
		}
		if err := e.limitTo(q.TimeoutMs); err != nil {
			return err
		}
		return e.run(q, out, &d)
	})
	if wrap && !e.c.IsClosed() && e.c.TxStatus() != 'I' {
		end := "COMMIT" // keeps settings of the session
		if err != nil {
			end = "ROLLBACK"
		}
		if err2 := e.end(end); err == nil {
			err = err2
		}
	}
	if what := e.kept(); what != "" && !e.c.IsClosed() {
		// In a failed transaction this is refused, and so is everything else
		// until its end, which brings the old setting back.
		if err2 := e.force(); err2 != nil && e.c.TxStatus() != 'E' {
			e.drop()
			_ = e.c.Close(background)
			err = unsafe(what)
		} else if err == nil {
			err = changedSetting(what)
		}
	}
	err = running(ctx, err, q.SQL)
	f := db.Failed(err)
	// One number for the time limit and for an administrator who stops it.
	if f != nil && f.Code == "57014" && q.TimeoutMs > 0 && time.Since(start) >= time.Duration(q.TimeoutMs)*time.Millisecond {
		f.Class = db.FailTimeout
	}
	if f != nil && wrap && f.Code == "25001" {
		f.Class = db.FailReadOnly // only statements that change something refuse a transaction
	}
	return d, err
}

type portal struct {
	kinds []kind
	c     *db.Collector
	each  uint32 // rows of one portion, 0 for all
	n     int64  // rows received
	bytes int64
}

func (e *postgres) run(q db.Query, out db.Sink, d *db.Done) error {
	st, err := e.c.Prepare(background, "", q.SQL, nil)
	if err != nil {
		return err
	}
	var kinds []kind
	if known, missing := e.kinds(st.Fields); len(missing) == 0 {
		kinds = known
	} else {
		if err := e.lookUp(missing); err != nil {
			return err
		}
		kinds, _ = e.kinds(st.Fields)
		// The question has replaced the unnamed statement.
		if st, err = e.c.Prepare(background, "", q.SQL, nil); err != nil {
			return err
		}
		if len(st.Fields) != len(kinds) {
			return &db.Failure{Class: db.FailOther, Message: "the table was changed at this moment"}
		}
	}
	if len(q.Args) != len(st.ParamOIDs) {
		return &db.Failure{Class: db.FailValue, Message: fmt.Sprintf("the statement needs %d values and got %d", len(st.ParamOIDs), len(q.Args))}
	}
	b := &pgproto3.Bind{Parameters: make([][]byte, len(q.Args)), ParameterFormatCodes: make([]int16, len(q.Args)), ResultFormatCodes: make([]int16, len(kinds))}
	for i, a := range q.Args {
		if a.Null {
			continue
		}
		raw, err := a.Raw()
		if err != nil {
			return &db.Failure{Class: db.FailValue, Message: "a binary value cannot be read"}
		}
		if raw == nil {
			raw = []byte{} // nil would be NULL
		}
		b.Parameters[i] = raw
		if a.Binary && st.ParamOIDs[i] == oidBytes {
			b.ParameterFormatCodes[i] = binaryFormat
		}
	}
	columns := make([]db.Column, len(kinds))
	for i, k := range kinds {
		columns[i] = db.Column{Name: st.Fields[i].Name, Type: k.name, Class: k.class}
		if k.oid == oidBytes {
			b.ResultFormatCodes[i] = binaryFormat // the text would be twice as long
		}
	}
	p := &portal{kinds: kinds, c: db.NewCollector(q, out)}
	if !q.Stream && len(kinds) > 0 {
		p.each = uint32(min(q.Rows+1, 200))
	}
	if len(columns) > 0 {
		if err := out.Columns(columns); err != nil {
			return err
		}
	}
	return e.fetch(b, q, p, d)
}

const binaryFormat = 1

// fetch runs the statement in portions, so that no more rows are made than are
// wanted, without having to break off a statement: that would also take back
// the step around it.
func (e *postgres) fetch(b *pgproto3.Bind, q db.Query, p *portal, d *db.Done) error {
	f := e.c.Frontend()
	f.SendBind(b)
	f.SendExecute(&pgproto3.Execute{MaxRows: p.each})
	synced := false
	sync := func() {
		if !synced {
			synced = true
			f.SendSync(&pgproto3.Sync{})
		}
	}
	if p.each == 0 {
		sync()
	} else {
		f.Send(&pgproto3.Flush{})
	}
	var failed error
	enough := false
	fail := func(err error) {
		if failed == nil {
			failed = err
		}
	}
	if err := f.Flush(); err != nil {
		e.drop()
		return err
	}
	tag := ""
	for {
		m, err := e.c.ReceiveMessage(background)
		if err != nil {
			// Also at a time limit of the network the connection is over.
			e.drop()
			_ = e.c.Close(background)
			return err
		}
		switch m := m.(type) {
		case *pgproto3.DataRow:
			if enough || failed != nil {
				continue
			}
			row := make([]db.Cell, len(m.Values))
			for i, v := range m.Values {
				p.bytes += int64(len(v))
				row[i] = p.c.Cell(v, i < len(p.kinds) && p.kinds[i].oid == oidBytes || !utf8.Valid(v))
			}
			p.n++
			more, err := p.c.Add(row)
			if err != nil {
				fail(err)
			}
			if enough = !more; (enough || err != nil) && p.each == 0 {
				// Everything is on its way already.
				ctx, cancel := context.WithTimeout(background, dropTime)
				_ = e.c.CancelRequest(ctx)
				cancel()
			}
		case *pgproto3.PortalSuspended:
			if enough || failed != nil {
				f.SendClose(&pgproto3.Close{ObjectType: 'P'})
				sync()
			} else {
				// Large rows come one by one, small ones by the thousand.
				room := max(q.Bytes-p.bytes, 0) / max(p.bytes/max(p.n, 1), 1)
				p.each = uint32(min(max(min(room+1, int64(q.Rows)+1-p.n), 1), 5000))
				f.SendExecute(&pgproto3.Execute{MaxRows: p.each})
				f.Send(&pgproto3.Flush{})
			}
		case *pgproto3.CommandComplete:
			tag = string(m.CommandTag)
			sync()
		case *pgproto3.EmptyQueryResponse:
			sync()
		case *pgproto3.CopyInResponse:
			fail(noCopy())
			f.Send(&pgproto3.CopyFail{Message: "not possible here"})
			synced = false // what was sent before counts as part of the copy
			sync()
		case *pgproto3.CopyOutResponse:
			fail(noCopy())
			ctx, cancel := context.WithTimeout(background, dropTime)
			_ = e.c.CancelRequest(ctx)
			cancel()
		case *pgproto3.ErrorResponse:
			fail(pgconn.ErrorResponseToPgError(m))
			sync()
		case *pgproto3.ReadyForQuery:
			e.after(tag)
			if failed != nil {
				return failed
			}
			done, err := p.c.End()
			if done.Affected = pgconn.NewCommandTag(tag).RowsAffected(); strings.HasPrefix(tag, "SELECT") {
				done.Affected = 0
			}
			*d = done
			return err
		}
		if err := f.Flush(); err != nil {
			e.drop()
			return err
		}
	}
}

func noCopy() error {
	return &db.Failure{Class: db.FailOther, Message: "COPY with STDIN or STDOUT is not possible here", Hint: "Use the import or the export."}
}

// after looks whether the statement has ended the open step or changed the
// time limit.
func (e *postgres) after(tag string) {
	switch tag {
	case "SET", "RESET", "DISCARD ALL", "ROLLBACK", "COMMIT", "BEGIN", "START TRANSACTION", "DO", "CALL":
		e.limit = -1
	}
	if !e.step.open {
		return
	}
	if e.c.TxStatus() == 'I' {
		e.step.ended = stepBack
		if tag == "COMMIT" {
			e.step.ended = stepCommitted
		}
		return
	}
	if e.step.readOnly && (tag == "COMMIT" || tag == "ROLLBACK") && e.c.TxStatus() == 'T' {
		// COMMIT AND CHAIN has begun a new transaction, with the same
		// qualities but not yet fixed.
		_ = e.simple("SELECT 1")
	}
}

// Load uses COPY, by far the fastest way. All rows count or none.
func (e *postgres) Load(ctx context.Context, l db.Load, next func() ([][]db.Cell, error)) (d db.Done, err error) {
	if err := e.step.check(); err != nil {
		return d, err
	}
	if e.w.a.ReadOnly {
		return d, &db.Failure{Class: db.FailReadOnly, Message: "this session can only read"}
	}
	sql := "COPY " + quote(l.Schema, l.Table)
	if len(l.Columns) > 0 {
		c := make([]string, len(l.Columns))
		for i, n := range l.Columns {
			c[i] = quote("", n)
		}
		sql += " (" + strings.Join(c, ", ") + ")"
	}
	sql += " FROM STDIN"
	r := &copyReader{next: next, width: len(l.Columns)}
	err = e.guard(ctx, func() error {
		if err := e.limitTo(l.TimeoutMs); err != nil {
			return err
		}
		tag, err := e.c.CopyFrom(background, r, sql)
		d.Affected = tag.RowsAffected()
		return err
	})
	if r.err != nil && !e.c.IsClosed() { // the reason is here, not in the database
		err = r.err
	}
	return d, running(ctx, err, "")
}

func quote(schema, name string) string {
	q := func(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }
	if schema == "" {
		return q(name)
	}
	return q(schema) + "." + q(name)
}

// copyReader writes rows in the text form of COPY.
type copyReader struct {
	next  func() ([][]db.Cell, error)
	width int
	buf   bytes.Buffer
	end   bool
	err   error
}

var copyEscapes = strings.NewReplacer("\\", `\\`, "\t", `\t`, "\n", `\n`, "\r", `\r`)

func (r *copyReader) Read(p []byte) (int, error) {
	for r.buf.Len() == 0 {
		if r.end {
			return 0, io.EOF
		}
		rows, err := r.next()
		if err != nil {
			r.err = err
			return 0, errors.New("the import was ended") // the database gets to know no more
		}
		r.end = len(rows) == 0
		for _, row := range rows {
			if r.width > 0 && len(row) != r.width {
				r.err = &db.Failure{Class: db.FailValue, Message: fmt.Sprintf("a row has %d values instead of %d", len(row), r.width)}
				return 0, r.err
			}
			for i, c := range row {
				if i > 0 {
					r.buf.WriteByte('\t')
				}
				switch {
				case c.Null:
					r.buf.WriteString(`\N`)
				case c.Binary:
					raw, err := c.Raw()
					if err != nil {
						r.err = &db.Failure{Class: db.FailValue, Message: "a binary value cannot be read"}
						return 0, r.err
					}
					r.buf.WriteString(`\\x`)
					_, _ = hex.NewEncoder(&r.buf).Write(raw)
				default:
					_, _ = copyEscapes.WriteString(&r.buf, c.Text)
				}
			}
			r.buf.WriteByte('\n')
		}
	}
	return r.buf.Read(p)
}

const oidBytes = 17

// kind is a type of the database.
type kind struct {
	oid         uint32
	name, class string
}

// kinds of columns; those that are not known are returned as missing.
func (e *postgres) kinds(l []pgconn.FieldDescription) (known []kind, missing []string) {
	for _, f := range l {
		k, ok := builtin[f.DataTypeOID]
		if !ok {
			k, ok = e.types[f.DataTypeOID]
		}
		if !ok {
			missing = append(missing, strconv.FormatUint(uint64(f.DataTypeOID), 10))
		}
		k.oid = f.DataTypeOID
		known = append(known, k)
	}
	return known, missing
}

func (e *postgres) lookUp(oids []string) error {
	r, err := e.c.Exec(background, `SELECT t.oid, CASE WHEN t.typcategory = 'A' AND a.typname IS NOT NULL THEN a.typname || '[]' ELSE t.typname END, t.typcategory
		FROM pg_catalog.pg_type t LEFT JOIN pg_catalog.pg_type a ON a.oid = t.typelem WHERE t.oid IN (`+strings.Join(oids, ",")+`)`).ReadAll()
	if err != nil {
		return err
	}
	for _, o := range oids { // even if the type was dropped meanwhile
		n, _ := strconv.ParseUint(o, 10, 32)
		e.types[uint32(n)] = kind{name: o, class: db.Other}
	}
	for _, row := range r[0].Rows {
		n, _ := strconv.ParseUint(string(row[0]), 10, 32)
		k := kind{name: string(row[1]), class: db.Other}
		switch string(row[2]) {
		case "S", "E":
			k.class = db.Text
		case "N":
			k.class = db.Number
		case "B":
			k.class = db.Bool
		}
		e.types[uint32(n)] = k
	}
	return nil
}

// The usual types have the same numbers in every database.
var builtin = map[uint32]kind{
	16: {name: "bool", class: db.Bool}, oidBytes: {name: "bytea", class: db.Binary}, 18: {name: "char", class: db.Text}, 19: {name: "name", class: db.Text},
	20: {name: "int8", class: db.Number}, 21: {name: "int2", class: db.Number}, 23: {name: "int4", class: db.Number}, 26: {name: "oid", class: db.Number},
	700: {name: "float4", class: db.Number}, 701: {name: "float8", class: db.Number}, 1700: {name: "numeric", class: db.Number}, 790: {name: "money", class: db.Other},
	25: {name: "text", class: db.Text}, 1042: {name: "bpchar", class: db.Text}, 1043: {name: "varchar", class: db.Text}, 705: {name: "unknown", class: db.Text},
	1082: {name: "date", class: db.Date}, 1114: {name: "timestamp", class: db.Time}, 1184: {name: "timestamptz", class: db.Time},
	1083: {name: "time", class: db.Other}, 1266: {name: "timetz", class: db.Other}, 1186: {name: "interval", class: db.Other},
	114: {name: "json", class: db.JSON}, 3802: {name: "jsonb", class: db.JSON}, 2950: {name: "uuid", class: db.Text},
	2278: {name: "void", class: db.Other},
}
