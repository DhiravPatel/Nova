package lite

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"modernc.org/libc"
	"modernc.org/libc/sys/types"
	_ "modernc.org/sqlite" // prepares the library for several threads
	sqlite3 "modernc.org/sqlite/lib"
)

// The library is used without the driver around it. The driver turns dates
// into times and so loses how they were written, creates missing files, and
// tells neither where an error lies nor that a second statement follows.

const (
	lockTime   = 3 * time.Second // how long to wait for others
	stopCheck  = 1000            // steps of the machine between two looks at stop
	repeatTime = 50 * time.Millisecond
	valueMax   = 256 << 20 // of one value; it has to fit into memory
	scratch    = 256
)

// conn is an open file. Its methods are called one after another.
type conn struct {
	tls  *libc.TLS
	db   uintptr
	page uintptr // small memory of the library, for results
	buf  uintptr // for values on their way in
	size int

	stop atomic.Bool
	wait time.Time // since when others are waited for

	free     bool // no rules: a statement of NOVA itself
	readOnly bool
	vacuum   bool
	refused  string // what the rules have refused last
}

var conns sync.Map // by the handle of the library

// function is the address by which the library calls f, which has to be a
// declared function.
func function[T any](f T) uintptr { return *(*uintptr)(unsafe.Pointer(&struct{ f T }{f})) } //nolint:gosec // the interface of the library or the kernel

// at reads memory of the library, which the garbage collector does not know.
func at[T any](p uintptr) T { return *(*T)(*(*unsafe.Pointer)(unsafe.Pointer(&p))) } //nolint:gosec // the interface of the library or the kernel

func cstring(p uintptr) string { return strings.ToValidUTF8(libc.GoString(p), "?") }

func connOf(db uintptr) *conn {
	c, ok := conns.Load(db)
	if !ok {
		return nil
	}
	return c.(*conn)
}

func onProgress(_ *libc.TLS, db uintptr) int32 {
	if c := connOf(db); c != nil && c.stop.Load() {
		return 1
	}
	return 0
}

// onBusy waits a little and lets the library try again. The library's own way
// of waiting cannot be stopped.
func onBusy(_ *libc.TLS, db uintptr, tries int32) int32 {
	c := connOf(db)
	if c == nil || c.stop.Load() {
		return 0
	}
	if tries == 0 {
		c.wait = time.Now()
	}
	if time.Since(c.wait) > lockTime {
		return 0
	}
	time.Sleep(time.Duration(min(tries+1, 20)) * time.Millisecond)
	return 1
}

func onRule(_ *libc.TLS, db uintptr, action int32, a, b, _, _ uintptr) int32 {
	c := connOf(db)
	if c == nil {
		return sqlite3.SQLITE_DENY
	}
	if c.free {
		return sqlite3.SQLITE_OK
	}
	if r := c.rule(action, a, b); r != "" {
		c.refused = r
		return sqlite3.SQLITE_DENY
	}
	return sqlite3.SQLITE_OK
}

// failure is an error of the library.
type failure struct {
	code    int32 // extended
	message string
	at      int // byte in the statement, -1 if unknown
	refused string
}

func (f *failure) Error() string { return f.message }

func openFile(uri string, flags int32) (*conn, error) {
	c := &conn{tls: libc.NewTLS()}
	c.page = libc.Xmalloc(c.tls, scratch)
	name, err := libc.CString(uri)
	if err != nil || c.page == 0 {
		c.close()
		return nil, &failure{code: sqlite3.SQLITE_NOMEM, message: "out of memory", at: -1}
	}
	defer libc.Xfree(c.tls, name)
	rc := sqlite3.Xsqlite3_open_v2(c.tls, name, c.page, flags|sqlite3.SQLITE_OPEN_URI|sqlite3.SQLITE_OPEN_NOFOLLOW|sqlite3.SQLITE_OPEN_EXRESCODE, 0)
	c.db = at[uintptr](c.page)
	if rc != sqlite3.SQLITE_OK {
		err := c.failed(rc)
		c.close()
		return nil, err
	}
	conns.Store(c.db, c)
	sqlite3.Xsqlite3_busy_handler(c.tls, c.db, function(onBusy), c.db)
	sqlite3.Xsqlite3_progress_handler(c.tls, c.db, stopCheck, function(onProgress), c.db)
	sqlite3.Xsqlite3_set_authorizer(c.tls, c.db, function(onRule), c.db)
	sqlite3.Xsqlite3_limit(c.tls, c.db, sqlite3.SQLITE_LIMIT_LENGTH, valueMax)
	for _, o := range []struct{ option, on int32 }{
		{sqlite3.SQLITE_DBCONFIG_TRUSTED_SCHEMA, 0}, // the file may come from a stranger
		{sqlite3.SQLITE_DBCONFIG_DEFENSIVE, 1},
		{sqlite3.SQLITE_DBCONFIG_ENABLE_LOAD_EXTENSION, 0},
		// "x" is a name and never a text, as in the analysis of statements.
		{sqlite3.SQLITE_DBCONFIG_DQS_DML, 0},
		{sqlite3.SQLITE_DBCONFIG_DQS_DDL, 0},
	} {
		if err := c.option(o.option, o.on); err != nil {
			c.close()
			return nil, err
		}
	}
	return c, nil
}

func (c *conn) option(option, on int32) error {
	rc := sqlite3.Xsqlite3_db_config(c.tls, c.db, option, libc.VaList(c.page, on, uintptr(0)))
	if rc != sqlite3.SQLITE_OK {
		return c.failed(rc)
	}
	return nil
}

func (c *conn) close() {
	if c.db != 0 {
		// Closing may bring the log into the file, but waits for nobody.
		c.stop.Store(true)
		sqlite3.Xsqlite3_close_v2(c.tls, c.db)
		conns.Delete(c.db)
		c.db = 0
	}
	libc.Xfree(c.tls, c.buf)
	libc.Xfree(c.tls, c.page)
	c.tls.Close()
}

func (c *conn) failed(rc int32) error {
	f := &failure{code: rc, at: -1, refused: c.refused}
	if c.db == 0 {
		f.message = "out of memory"
		return f
	}
	f.message = libc.GoString(sqlite3.Xsqlite3_errmsg(c.tls, c.db))
	if e := sqlite3.Xsqlite3_extended_errcode(c.tls, c.db); e&0xff == rc&0xff {
		f.code = e
	}
	f.at = int(sqlite3.Xsqlite3_error_offset(c.tls, c.db))
	return f
}

// guard runs fn and stops it when ctx ends. The connection stays usable.
func (c *conn) guard(ctx context.Context, fn func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.stop.Store(false)
	finished, done := make(chan struct{}), make(chan struct{})
	release := context.AfterFunc(ctx, func() {
		defer close(done)
		c.stop.Store(true)
		tls := libc.NewTLS()
		defer tls.Close()
		for {
			sqlite3.Xsqlite3_interrupt(tls, c.db)
			select {
			case <-finished:
				return
			case <-time.After(repeatTime): // it may have come between two statements
			}
		}
	})
	err := fn()
	close(finished)
	if !release() {
		<-done // it must not meet the next statement
		c.stop.Store(false)
		var f *failure
		if errors.As(err, &f) && (f.code&0xff == sqlite3.SQLITE_INTERRUPT || f.code&0xff == sqlite3.SQLITE_BUSY) {
			return ctx.Err()
		}
	}
	return err
}

// auto tells whether no transaction is open.
func (c *conn) auto() bool { return sqlite3.Xsqlite3_get_autocommit(c.tls, c.db) != 0 }

// put copies a value into the memory of the library. It is valid until the
// next call.
func (c *conn) put(s string) (uintptr, error) {
	if len(s)+1 > c.size {
		libc.Xfree(c.tls, c.buf)
		c.size = 0
		n := max(4096, len(s)+1)
		if c.buf = libc.Xmalloc(c.tls, types.Size_t(n)); c.buf == 0 {
			return 0, &failure{code: sqlite3.SQLITE_NOMEM, message: "out of memory", at: -1}
		}
		c.size = n
	}
	b := libc.GoBytes(c.buf, len(s)+1)
	copy(b, s)
	b[len(s)] = 0
	return c.buf, nil
}

type stmt struct {
	c *conn
	p uintptr
}

// prepare returns the statement, which is nil if there is only a comment, and
// what follows it.
func (c *conn) prepare(sql string) (*stmt, string, error) {
	c.refused = ""
	text, err := c.put(sql)
	if err != nil {
		return nil, "", err
	}
	rc := sqlite3.Xsqlite3_prepare_v3(c.tls, c.db, text, int32(len(sql)+1), 0, c.page, c.page+8)
	p, tail := at[uintptr](c.page), at[uintptr](c.page+8)
	if rc != sqlite3.SQLITE_OK {
		return nil, "", c.failed(rc)
	}
	rest := ""
	if n := int(tail - text); tail != 0 && n >= 0 && n < len(sql) {
		rest = sql[n:]
	}
	if p == 0 {
		return nil, rest, nil
	}
	return &stmt{c, p}, rest, nil
}

func (s *stmt) close() { sqlite3.Xsqlite3_finalize(s.c.tls, s.p) }

func (s *stmt) reset() { sqlite3.Xsqlite3_reset(s.c.tls, s.p) }

// step tells whether there is a row.
func (s *stmt) step() (bool, error) {
	switch rc := sqlite3.Xsqlite3_step(s.c.tls, s.p); rc {
	case sqlite3.SQLITE_ROW:
		return true, nil
	case sqlite3.SQLITE_DONE:
		return false, nil
	default:
		return false, s.c.failed(rc)
	}
}

func (s *stmt) check(rc int32) error {
	if rc != sqlite3.SQLITE_OK {
		return s.c.failed(rc)
	}
	return nil
}

func (s *stmt) null(i int) error {
	return s.check(sqlite3.Xsqlite3_bind_null(s.c.tls, s.p, int32(i+1)))
}

func (s *stmt) int(i int, v int64) error {
	return s.check(sqlite3.Xsqlite3_bind_int64(s.c.tls, s.p, int32(i+1), v))
}

func (s *stmt) real(i int, v float64) error {
	return s.check(sqlite3.Xsqlite3_bind_double(s.c.tls, s.p, int32(i+1), v))
}

func (s *stmt) text(i int, v string) error {
	p, err := s.c.put(v)
	if err != nil {
		return err
	}
	return s.check(sqlite3.Xsqlite3_bind_text(s.c.tls, s.p, int32(i+1), p, int32(len(v)), sqlite3.SQLITE_TRANSIENT))
}

func (s *stmt) blob(i int, v []byte) error {
	p, err := s.c.put(string(v))
	if err != nil {
		return err
	}
	return s.check(sqlite3.Xsqlite3_bind_blob(s.c.tls, s.p, int32(i+1), p, int32(len(v)), sqlite3.SQLITE_TRANSIENT))
}

func (s *stmt) columns() int { return int(sqlite3.Xsqlite3_column_count(s.c.tls, s.p)) }

func (s *stmt) kind(i int) int32 { return sqlite3.Xsqlite3_column_type(s.c.tls, s.p, int32(i)) }

func (s *stmt) int64(i int) int64 { return sqlite3.Xsqlite3_column_int64(s.c.tls, s.p, int32(i)) }

func (s *stmt) float(i int) float64 { return sqlite3.Xsqlite3_column_double(s.c.tls, s.p, int32(i)) }

// bytes is the text or the bytes of a value, valid until the next step.
func (s *stmt) bytes(i int) []byte {
	var p uintptr
	if s.kind(i) == sqlite3.SQLITE_BLOB {
		p = sqlite3.Xsqlite3_column_blob(s.c.tls, s.p, int32(i))
	} else {
		p = sqlite3.Xsqlite3_column_text(s.c.tls, s.p, int32(i))
	}
	n := sqlite3.Xsqlite3_column_bytes(s.c.tls, s.p, int32(i))
	if p == 0 || n == 0 {
		return []byte{}
	}
	return libc.GoBytes(p, int(n))
}

func (s *stmt) string(i int) string { return string(s.bytes(i)) }

// each runs a statement of NOVA itself, to which the rules do not apply.
func (c *conn) each(sql string, row func(*stmt) error, args ...string) error {
	defer func(was bool) { c.free = was }(c.free)
	c.free = true
	s, _, err := c.prepare(sql)
	if err != nil {
		return err
	}
	defer s.close()
	for i, a := range args {
		if err := s.text(i, a); err != nil {
			return err
		}
	}
	for {
		more, err := s.step()
		if err != nil || !more {
			return err
		}
		if row != nil {
			if err := row(s); err != nil {
				return err
			}
		}
	}
}

func (c *conn) exec(sql string) error { return c.each(sql, nil) }

func (c *conn) one(sql string, args ...string) (out string, err error) {
	err = c.each(sql, func(s *stmt) error { out = s.string(0); return nil }, args...)
	return out, err
}

// blank tells whether only spaces, semicolons and comments are left.
func blank(sql string) bool {
	for {
		sql = strings.TrimLeft(sql, " \t\r\n\f;")
		var ok bool
		switch {
		case sql == "":
			return true
		case strings.HasPrefix(sql, "--"):
			_, sql, ok = strings.Cut(sql, "\n")
		case strings.HasPrefix(sql, "/*"):
			_, sql, ok = strings.Cut(sql[2:], "*/")
		default:
			return false
		}
		if !ok {
			return true
		}
	}
}
