package wire

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	my "github.com/go-sql-driver/mysql"

	"github.com/nova-desktop/nova/internal/db"
)

// client is what the connection of the driver can do. It is used directly:
// the pool of database/sql would open a second one unasked.
type client interface {
	driver.Conn
	driver.QueryerContext
	driver.ExecerContext
	driver.ConnPrepareContext
	driver.Validator
}

type mysql struct {
	w     *way
	make  driver.Connector
	c     client
	line  net.Conn
	hello db.Hello
	maria bool
	step  step
	// mine is set while a transaction of a person may be open.
	mine  bool
	limit string // the settings that the database knows
}

const (
	// markName is a savepoint that lives exactly as long as the open step.
	markName  = "nova_step"
	loadName  = "nova_load"
	noSuch    = 1305
	loadRows  = 500
	loadBytes = 2 << 20
	loadCells = 60_000 // the database allows 65535 values in one statement
)

func mysqlConfig(w *way, dialled func(net.Conn)) (driver.Connector, error) {
	c := my.NewConfig()
	c.Net, c.Addr, c.User, c.Passwd, c.DBName, c.TLS = "tcp", w.target, w.a.User, w.a.Password, w.a.Database, w.tls
	c.ConnectionAttributes = "program_name:NOVA"
	c.Logger = &my.NopLogger{} // its errors come back anyway
	// Rows found, not rows changed: saving the same value again is no failure.
	// PostgreSQL counts like this as well.
	c.ClientFoundRows = true
	c.CheckConnLiveness = false
	c.DialFunc = func(ctx context.Context, _, address string) (net.Conn, error) {
		n, err := w.dial(ctx, address)
		if err == nil && dialled != nil {
			dialled(n)
		}
		return n, err
	}
	if err := c.Apply(my.Charset("utf8mb4", "")); err != nil {
		return nil, err
	}
	return my.NewConnector(c)
}

func openMySQL(ctx context.Context, w *way) (db.Engine, error) {
	e := &mysql{w: w}
	first, err := mysqlConfig(w, func(n net.Conn) { e.line = n })
	if err != nil {
		return nil, &db.Failure{Class: db.FailOther, Message: "the connection could not be prepared"}
	}
	c, err := first.Connect(ctx)
	if err != nil {
		return nil, w.connecting(ctx, err)
	}
	e.c = c.(client)
	// Statements are stopped at the server that runs them, not at another one
	// with the same name.
	e.w.target = e.line.RemoteAddr().String()
	if e.make, err = mysqlConfig(w, nil); err != nil {
		e.Close()
		return nil, err
	}
	stop := context.AfterFunc(ctx, e.drop)
	row, err := e.row("SELECT VERSION(), CONNECTION_ID(), CURRENT_USER(), COALESCE(DATABASE(), ''), IF(@@session.time_zone = 'SYSTEM', @@system_time_zone, @@session.time_zone)")
	if err == nil {
		err = e.force()
	}
	if err == nil && w.a.ReadOnly {
		// Each statement is also put into a read-only transaction, see Run.
		err = e.exec("SET SESSION TRANSACTION READ ONLY")
	}
	if !stop() && err == nil {
		err = ctx.Err()
	}
	if err != nil {
		e.drop()
		_ = e.c.Close()
		return nil, w.connecting(ctx, err)
	}
	e.maria = strings.Contains(strings.ToLower(row[0]), "mariadb")
	id, _ := strconv.ParseInt(row[1], 10, 64)
	version, _, _ := strings.Cut(strings.TrimPrefix(row[0], "5.5.5-"), "-") // "11.8.3-MariaDB-ubu2404"
	e.hello = db.Hello{Kind: db.MySQL, Version: version, Number: number(row[0]), Session: id, User: row[2], Database: row[3], Zone: row[4]}
	if e.maria {
		e.hello.Kind = db.MariaDB
	}
	return e, nil
}

var digits = regexp.MustCompile(`(\d+)\.(\d+)(?:\.(\d+))?`)

func number(version string) int {
	x := digits.FindStringSubmatch(strings.TrimPrefix(version, "5.5.5-"))
	if x == nil {
		return 0
	}
	a, _ := strconv.Atoi(x[1])
	b, _ := strconv.Atoi(x[2])
	c, _ := strconv.Atoi(x[3])
	return a*10000 + b*100 + c
}

func (e *mysql) Hello() db.Hello { return e.hello }
func (e *mysql) drop()           { e.line.Close() }

func (e *mysql) Close() {
	_ = e.line.SetDeadline(time.Now().Add(2 * time.Second))
	_ = e.c.Close()
	e.line.Close()
	e.w.close()
}

func (e *mysql) exec(sql string) error {
	_, err := e.c.ExecContext(background, sql, nil)
	return err
}

func (e *mysql) row(sql string) ([]string, error) {
	r, err := e.c.QueryContext(background, sql, nil)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	v := make([]driver.Value, len(r.Columns()))
	if err := r.Next(v); err != nil {
		return nil, err
	}
	s := make([]string, len(v))
	for i, x := range v {
		s[i] = string(written(x, field{}))
	}
	return s, nil
}

// killer stops statements over a second connection, which it keeps for a
// repetition.
type killer struct {
	e *mysql
	c driver.Conn
}

func (k *killer) stop(ctx context.Context) {
	if k.c == nil {
		c, err := k.e.make.Connect(ctx)
		if err != nil {
			return
		}
		k.c = c
	}
	if _, err := k.c.(client).ExecContext(ctx, "KILL QUERY "+strconv.FormatInt(k.e.hello.Session, 10), nil); err != nil {
		k.close()
	}
}

func (k *killer) close() {
	if k.c != nil {
		_ = k.c.Close()
		k.c = nil
	}
}

// guard runs fn, which speaks with the database. If ctx ends, the statement is
// stopped in the database; the connection stays usable. The driver must not
// see ctx, because it would close the connection.
func (e *mysql) guard(ctx context.Context, fn func() error) error {
	if !e.c.IsValid() {
		return gone()
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	k := &killer{e: e}
	stopped, err := watch(ctx, k.stop, e.drop, fn)
	if stopped {
		k.close()
		// The request may arrive after the statement. It then meets this one
		// instead of the next.
		if e.c.IsValid() {
			_ = e.exec("DO 0")
		}
	}
	return err
}

// settle tells the database how long a statement may run and how many rows
// are wanted, so that it does not make more.
func (e *mysql) settle(ms int64, rows int) error {
	n := "18446744073709551615" // no limit
	if rows > 0 {
		n = strconv.Itoa(rows + 1)
	}
	if ms < 0 || ms > int64(24*time.Hour/time.Millisecond) {
		ms = 0
	}
	s := "SET SESSION sql_select_limit = " + n + ", max_execution_time = " + strconv.FormatInt(ms, 10)
	switch {
	case e.maria:
		s = "SET SESSION sql_select_limit = " + n + ", max_statement_time = " + strconv.FormatFloat(float64(ms)/1000, 'f', 3, 64)
	case e.hello.Number < 50708:
		s = "SET SESSION sql_select_limit = " + n // has no limit of time
	}
	if s == e.limit {
		return nil
	}
	if err := e.exec(s); err != nil {
		e.limit = ""
		return err
	}
	e.limit = s
	return nil
}

func (e *mysql) begin(b db.Begin) error {
	var o []string
	if b.Snapshot {
		if err := e.exec("SET TRANSACTION ISOLATION LEVEL REPEATABLE READ"); err != nil {
			return err
		}
		o = append(o, "WITH CONSISTENT SNAPSHOT")
	}
	if b.ReadOnly {
		o = append(o, "READ ONLY")
	} else {
		o = append(o, "READ WRITE")
	}
	return e.exec("START TRANSACTION " + strings.Join(o, ", "))
}

func (e *mysql) Begin(ctx context.Context, b db.Begin) error {
	if e.step.open {
		if e.step.ended == "" {
			return &db.Failure{Class: db.FailOther, Message: "a step is already open"}
		}
		e.step = step{}
	}
	if e.mine { // a new one would silently make the old one final
		return ownOpen()
	}
	b.ReadOnly = b.ReadOnly || e.w.a.ReadOnly
	err := e.guard(ctx, func() error {
		if err := e.begin(b); err != nil {
			return err
		}
		return e.exec("SAVEPOINT " + markName)
	})
	if err != nil {
		if e.c.IsValid() {
			_ = e.exec("ROLLBACK")
		}
		return running(ctx, err, "")
	}
	e.step = step{open: true, readOnly: b.ReadOnly}
	return nil
}

func (e *mysql) Commit(ctx context.Context) error {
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
	return running(ctx, e.guard(ctx, func() error { return e.exec("COMMIT") }), "")
}

func (e *mysql) Rollback(ctx context.Context) error {
	open := e.step.open && e.step.ended == ""
	e.step = step{}
	if !open {
		return nil
	}
	return running(ctx, e.guard(ctx, func() error { return e.exec("ROLLBACK") }), "")
}

// Statements that a read-only transaction may see; the database refuses the
// changes among them itself. All others are refused here, because they get
// around it: CREATE, DROP and others first end the transaction, a procedure
// can end it and begin another one, and commands to the server are no changes
// for the database.
var reading = map[string]bool{"SELECT": true, "SHOW": true, "DESCRIBE": true, "DESC": true, "EXPLAIN": true, "WITH": true, "TABLE": true, "VALUES": true, "USE": true, "HELP": true, "DO": true, "SET": true,
	"INSERT": true, "UPDATE": true, "DELETE": true, "REPLACE": true, "COMMIT": true, "ROLLBACK": true, "SAVEPOINT": true}

var strong = regexp.MustCompile(`(?i)\b(GLOBAL|PERSIST|PERSIST_ONLY|PASSWORD|STATEMENT|TRANSACTION|TRANSACTION_READ_ONLY|TX_READ_ONLY)\b`)

func mayRead(word, sql string) error {
	if word == "" || reading[word] && (word != "SET" || !strong.MatchString(sql)) {
		return nil
	}
	return &db.Failure{Class: db.FailReadOnly, Message: "this statement is not possible where only reading is allowed"}
}

// word is the first word of a statement, in capitals, without comments before
// it. Comments that the database runs as a statement are returned as "/*!".
func word(sql string) string {
	for {
		sql = strings.TrimLeft(sql, " \t\r\n\f\v(")
		switch {
		case strings.HasPrefix(sql, "/*!"), strings.HasPrefix(sql, "/*M!"):
			return "/*!"
		case strings.HasPrefix(sql, "/*"):
			_, rest, ok := strings.Cut(sql[2:], "*/")
			if !ok {
				return ""
			}
			sql = rest
		case strings.HasPrefix(sql, "#"), strings.HasPrefix(sql, "--") && (len(sql) == 2 || sql[2] <= ' '):
			_, rest, ok := strings.Cut(sql, "\n")
			if !ok {
				return ""
			}
			sql = rest
		default:
			n := 0
			for n < len(sql) && (sql[n] >= 'a' && sql[n] <= 'z' || sql[n] >= 'A' && sql[n] <= 'Z' || sql[n] == '_') {
				n++
			}
			if n == 0 && sql != "" {
				return sql[:1]
			}
			return strings.ToUpper(sql[:n])
		}
	}
}

// Statements that never end a transaction.
var harmless = map[string]bool{"SELECT": true, "INSERT": true, "UPDATE": true, "DELETE": true, "REPLACE": true, "WITH": true, "SHOW": true, "EXPLAIN": true, "DESCRIBE": true, "DESC": true, "DO": true, "TABLE": true, "VALUES": true, "USE": true, "HELP": true, "": true}

func (e *mysql) Run(ctx context.Context, q db.Query, out db.Sink) (d db.Done, err error) {
	if err := e.step.check(); err != nil {
		return d, err
	}
	start := time.Now()
	w := word(q.SQL)
	readOnly := e.w.a.ReadOnly || e.step.open && e.step.readOnly
	if readOnly {
		if err := mayRead(w, q.SQL); err != nil {
			return d, err
		}
	}
	wrap := e.w.a.ReadOnly && !e.step.open
	rows := q.Rows
	if q.Stream {
		rows = 0
	}
	changed := false
	err = e.guard(ctx, func() (err error) {
		if wrap {
			if err := e.begin(db.Begin{ReadOnly: true}); err != nil {
				return err
			}
		}
		if err := e.settle(q.TimeoutMs, rows); err != nil {
			return err
		}
		changed, err = e.run(q, out, &d)
		return err
	})
	if err == nil && !changed { // SLEEP() that was stopped is a success for the database
		if err = ctx.Err(); err == nil && q.TimeoutMs > 0 && time.Since(start) >= time.Duration(q.TimeoutMs)*time.Millisecond {
			err = context.DeadlineExceeded
		}
	}
	if e.c.IsValid() {
		err2 := e.after(w, q.SQL, err, wrap)
		if err2 == nil && !harmless[w] {
			err2 = e.keep()
		}
		if err == nil {
			err = err2
		}
	}
	return d, running(ctx, err, q.SQL)
}

// after looks whether the statement has begun or ended a transaction. The
// database tells it only to those who ask.
func (e *mysql) after(w, sql string, failed error, wrap bool) error {
	if w == "SET" {
		e.limit = ""
	}
	if wrap {
		return e.exec("ROLLBACK")
	}
	var m *my.MySQLError
	deadlock := errors.As(failed, &m) && m.Number == 1213 // takes everything back
	if !e.step.open {
		switch {
		case w == "COMMIT" || deadlock:
			e.mine = false
		case w == "ROLLBACK":
			e.mine = e.mine && strings.Contains(strings.ToUpper(sql), "TO")
		case w == "BEGIN" || w == "START" || w == "XA" || w == "CALL" || w == "/*!":
			e.mine = failed == nil || e.mine
		case w == "SET" && strings.Contains(strings.ToLower(sql), "autocommit"):
			r, err := e.row("SELECT @@session.autocommit")
			if err != nil {
				return err
			}
			e.mine = r[0] == "0"
		}
		return nil
	}
	if deadlock {
		e.step.ended = stepBack
		return nil
	}
	if harmless[w] {
		return nil
	}
	err := e.exec("RELEASE SAVEPOINT " + markName)
	if err == nil {
		return e.exec("SAVEPOINT " + markName)
	}
	if !errors.As(err, &m) || m.Number != noSuch {
		return err
	}
	switch w {
	case "ROLLBACK":
		e.step.ended = stepBack
	case "COMMIT", "BEGIN", "START", "CALL", "XA", "SET", "/*!", "EXECUTE":
		e.step.ended = stepCommitted
	default:
		// CREATE, ALTER and others make final what was there before. What
		// follows still belongs to the step.
		if err := e.begin(db.Begin{ReadOnly: e.step.readOnly}); err != nil {
			return err
		}
		return e.exec("SAVEPOINT " + markName)
	}
	return e.exec("ROLLBACK") // of what COMMIT AND CHAIN or START has begun
}

// field is what matters of a column for writing its values.
type field struct {
	kind     string // the driver's word
	decimals int64  // of numbers with a fixed number of them, else -1
	binary   bool
}

// run tells whether the statement was one without a result.
func (e *mysql) run(q db.Query, out db.Sink, d *db.Done) (changed bool, err error) {
	var r driver.Rows
	if len(q.Args) == 0 {
		r, err = e.c.QueryContext(background, q.SQL, nil)
	} else {
		// Values go to the database beside the statement.
		var st driver.Stmt
		if st, err = e.c.PrepareContext(background, q.SQL); err != nil {
			return false, err
		}
		defer st.Close()
		if n := st.NumInput(); n != len(q.Args) {
			return false, &db.Failure{Class: db.FailValue, Message: fmt.Sprintf("the statement needs %d values and got %d", n, len(q.Args))}
		}
		var args []driver.NamedValue
		if args, err = values(nil, q.Args); err != nil {
			return false, err
		}
		r, err = st.(driver.StmtQueryContext).QueryContext(background, args)
	}
	if err != nil {
		return false, err
	}
	names := r.Columns()
	if len(names) == 0 {
		if err := r.Close(); err != nil {
			return false, err
		}
		n, err := e.row("SELECT ROW_COUNT()")
		if err != nil {
			return false, err
		}
		d.Affected, _ = strconv.ParseInt(n[0], 10, 64)
		d.Affected = max(d.Affected, 0)
		return true, nil
	}
	columns, fields := make([]db.Column, len(names)), make([]field, len(names))
	about := r.(interface {
		driver.RowsColumnTypeDatabaseTypeName
		driver.RowsColumnTypePrecisionScale
	})
	for i, n := range names {
		f := field{kind: about.ColumnTypeDatabaseTypeName(i), decimals: -1}
		if _, s, ok := about.ColumnTypePrecisionScale(i); ok && s < 31 {
			f.decimals = s
		}
		var class string
		class, f.binary = classify(f.kind)
		fields[i], columns[i] = f, db.Column{Name: n, Type: typeName(f.kind), Class: class}
	}
	stop := func(err error) error { // the rest is not wanted
		e.breakOff(r)
		return err
	}
	if err := out.Columns(columns); err != nil {
		return false, stop(err)
	}
	c := db.NewCollector(q, out)
	v := make([]driver.Value, len(names))
	for {
		err := r.Next(v)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			_ = r.Close()
			return false, err
		}
		row := make([]db.Cell, len(v))
		for i, x := range v {
			b := written(x, fields[i])
			row[i] = c.Cell(b, fields[i].binary || !utf8.Valid(b))
		}
		more, err := c.Add(row)
		if err != nil {
			return false, stop(err)
		}
		if !more {
			_ = stop(nil)
			*d, err = c.End()
			return false, err
		}
	}
	if err := r.Close(); err != nil {
		return false, err
	}
	*d, err = c.End()
	return false, err
}

// breakOff ends a result early. Mostly the row that was too many was the last
// one; otherwise the statement is stopped after a moment. The transaction
// around it is not touched by that.
func (e *mysql) breakOff(r driver.Rows) {
	ctx, cancel := context.WithTimeout(background, 30*time.Millisecond)
	defer cancel()
	k := &killer{e: e}
	defer k.close()
	if stopped, _ := watch(ctx, k.stop, e.drop, r.Close); stopped && e.c.IsValid() {
		_ = e.exec("DO 0") // see guard
	}
}

func values(to []driver.NamedValue, l []db.Cell) ([]driver.NamedValue, error) {
	for _, c := range l {
		n := driver.NamedValue{Ordinal: len(to) + 1}
		switch {
		case c.Null:
		case c.Binary:
			raw, err := c.Raw()
			if err != nil {
				return nil, &db.Failure{Class: db.FailValue, Message: "a binary value cannot be read"}
			}
			n.Value = append([]byte{}, raw...) // empty is not NULL
		default:
			n.Value = c.Text
		}
		to = append(to, n)
	}
	return to, nil
}

// written gives a value the form in which the database writes it. The driver
// has made numbers of some.
func written(v driver.Value, f field) []byte {
	switch x := v.(type) {
	case nil:
		return nil
	case []byte:
		if x == nil {
			return []byte{}
		}
		return x
	case string:
		return []byte(x)
	case int64:
		if f.kind == "YEAR" {
			return fmt.Appendf(nil, "%04d", x)
		}
		return strconv.AppendInt(nil, x, 10)
	case float32:
		if f.decimals >= 0 {
			return strconv.AppendFloat(nil, float64(x), 'f', int(f.decimals), 64)
		}
		return general(strconv.FormatFloat(float64(x), 'e', 5, 64)) // it shows six digits
	case float64:
		if f.decimals >= 0 {
			return strconv.AppendFloat(nil, x, 'f', int(f.decimals), 64)
		}
		return general(strconv.FormatFloat(x, 'e', -1, 64))
	}
	return fmt.Append(nil, v)
}

// general rewrites d.ddde±xx as MySQL does: with an exponent only for very
// large and very small numbers.
func general(s string) []byte {
	m, x, ok := strings.Cut(s, "e")
	if !ok {
		return []byte(s)
	}
	exp, _ := strconv.Atoi(x)
	neg := strings.HasPrefix(m, "-")
	d := strings.TrimRight(strings.Replace(strings.TrimPrefix(m, "-"), ".", "", 1), "0")
	if d == "" {
		d, exp = "0", 0
	}
	var b []byte
	if neg {
		b = append(b, '-')
	}
	point := exp + 1
	switch {
	case point < -14 || point > 15:
		b = append(b, d[0])
		if len(d) > 1 {
			b = append(append(b, '.'), d[1:]...)
		}
		return append(append(b, 'e'), strconv.Itoa(exp)...)
	case point <= 0:
		return append(append(append(b, "0."...), strings.Repeat("0", -point)...), d...)
	case len(d) <= point:
		return append(append(b, d...), strings.Repeat("0", point-len(d))...)
	}
	return append(append(append(b, d[:point]...), '.'), d[point:]...)
}

func typeName(k string) string {
	k = strings.ToLower(k)
	if r, ok := strings.CutPrefix(k, "unsigned "); ok {
		return r + " unsigned"
	}
	return k
}

func classify(k string) (class string, binary bool) {
	switch strings.TrimPrefix(k, "UNSIGNED ") {
	case "TINYINT", "SMALLINT", "MEDIUMINT", "INT", "BIGINT", "DECIMAL", "FLOAT", "DOUBLE", "YEAR":
		return db.Number, false
	case "CHAR", "VARCHAR", "TINYTEXT", "TEXT", "MEDIUMTEXT", "LONGTEXT", "ENUM", "SET":
		return db.Text, false
	case "DATETIME", "TIMESTAMP":
		return db.Time, false
	case "DATE":
		return db.Date, false
	case "JSON":
		return db.JSON, false
	case "BINARY", "VARBINARY", "TINYBLOB", "BLOB", "MEDIUMBLOB", "LONGBLOB", "BIT", "GEOMETRY", "VECTOR":
		return db.Binary, true
	}
	return db.Other, false
}

func quoteMy(schema, name string) string {
	q := func(s string) string { return "`" + strings.ReplaceAll(s, "`", "``") + "`" }
	if schema == "" {
		return q(name)
	}
	return q(schema) + "." + q(name)
}

// Load inserts many rows with one statement. LOAD DATA LOCAL would be faster,
// but servers have it switched off. All rows count or none.
func (e *mysql) Load(ctx context.Context, l db.Load, next func() ([][]db.Cell, error)) (d db.Done, err error) {
	if err := e.step.check(); err != nil {
		return d, err
	}
	if e.w.a.ReadOnly || e.step.open && e.step.readOnly {
		return d, &db.Failure{Class: db.FailReadOnly, Message: "this session can only read"}
	}
	if len(l.Columns) == 0 {
		return d, &db.Failure{Class: db.FailValue, Message: "no columns are given"}
	}
	inside := e.step.open || e.mine
	begin, end, back := "START TRANSACTION", "COMMIT", "ROLLBACK"
	if inside {
		begin, end, back = "SAVEPOINT "+loadName, "RELEASE SAVEPOINT "+loadName, "ROLLBACK TO SAVEPOINT "+loadName
	}
	err = e.guard(ctx, func() error {
		if err := e.settle(0, 0); err != nil {
			return err
		}
		if err := e.exec(begin); err != nil {
			return err
		}
		if err := e.load(ctx, l, next, &d); err != nil {
			return err
		}
		return e.exec(end)
	})
	if err != nil {
		d.Affected = 0
		if e.c.IsValid() {
			var m *my.MySQLError
			if errors.As(err, &m) && m.Number == 1213 && inside {
				e.mine, e.step.ended = false, stepBack
			} else {
				_ = e.exec(back)
			}
		}
	}
	return d, running(ctx, err, "")
}

func (e *mysql) load(ctx context.Context, l db.Load, next func() ([][]db.Cell, error), d *db.Done) error {
	names := make([]string, len(l.Columns))
	for i, n := range l.Columns {
		names[i] = quoteMy("", n)
	}
	head := "INSERT INTO " + quoteMy(l.Schema, l.Table) + " (" + strings.Join(names, ", ") + ") VALUES "
	one := "(?" + strings.Repeat(", ?", len(names)-1) + ")"
	per := max(1, min(loadRows, loadCells/len(names)))
	var full driver.Stmt // for a full portion, which is the usual one
	defer func() {
		if full != nil {
			full.Close()
		}
	}()
	insert := func(rows int, args []driver.NamedValue) error {
		st := full
		if st == nil || rows != per {
			var err error
			if st, err = e.c.PrepareContext(background, head+one+strings.Repeat(", "+one, rows-1)); err != nil {
				return err
			}
			if rows == per {
				full = st
			} else {
				defer st.Close()
			}
		}
		if _, err := st.(driver.StmtExecContext).ExecContext(background, args); err != nil {
			return err
		}
		d.Affected += int64(rows)
		return nil
	}
	var args []driver.NamedValue
	rows, size := 0, 0
	flush := func() error {
		if rows == 0 {
			return nil
		}
		err := insert(rows, args)
		args, rows, size = args[:0], 0, 0
		return err
	}
	for {
		portion, err := next()
		if err != nil {
			return err
		}
		if len(portion) == 0 {
			return flush()
		}
		for _, row := range portion {
			if len(row) != len(names) {
				return &db.Failure{Class: db.FailValue, Message: fmt.Sprintf("a row has %d values instead of %d", len(row), len(names))}
			}
			if args, err = values(args, row); err != nil {
				return err
			}
			for _, c := range row {
				size += len(c.Text)
			}
			if rows++; rows == per || size > loadBytes {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if err := flush(); err != nil {
					return err
				}
			}
		}
	}
}
